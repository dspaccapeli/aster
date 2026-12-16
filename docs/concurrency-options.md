# Concurrency in Aster: the options

**Status: decided (D12): A first, then B.** It compares ways Aster could do threads and many concurrent tasks,
measured against P1 (fast builds), P2 (safety without lifetimes), P3 (no GC), P5 (no special cases), P6 (small
compiler), D2 (panics abort) and D4 (references cannot be stored or returned). [concurrency-examples.md](concurrency-examples.md)
writes the same server and parallel sort in each option.

## What exists

- `thread.spawn(f: once fn() -> i32)` starts an OS thread; what the closure captures with `sink` moves to it (slice 09).
- `MutexI32`, `ChannelI32` and `AtomicI64` exist only for those types, and threads share them through a raw handle in
  `unsafe` code. Nothing stops one from being freed while another thread uses it (SPEC §10.1).

## One rule that every option below shares

D4 already means a value moved to another thread cannot be reached from the old one. The remaining danger is state
that two threads *share*. If the language keeps two rules:

1. **Every shared count is atomic.** There is a `Shared<T>` (like Rust's `Arc`) and no single-thread `Rc`; `str`
   already counts atomically. Swift makes the same trade.
2. **Code that wraps a `Ptr` answers for its thread safety**, as it already answers for memory safety under `unsafe`.

then every safe type may be moved to or shared between threads, and Aster needs **no `Send`/`Sync` traits**. The cost
is an atomic increment where a value is shared. `Shared<T>` gives read-only access; changes go through `Mutex<T>`,
locked with a closure (`m.lock(|inout v| v.n += 1)`) because a lock guard would be a stored reference (D4).

## The toolkit: mutex, channels and the rest

These types are the same under A and B (and E is built from them), so they can be designed now. Each choice below
answers a complaint that users of other languages raise often.

### What users of other languages complain about

- **Go: channels are overused, and cause the bugs that block.** A study of 171 real concurrency bugs in Docker,
  Kubernetes, etcd and other Go programs found that 58% of the bugs that hang a program came from message passing, not
  shared memory: a goroutine waits forever on a channel nobody will use again ([Tu et al., ASPLOS 2019](https://songlh.github.io/paper/go-study.pdf)).
  Go's own wiki says overusing channels is a common beginner mistake, and suggests a mutex for caches and state and
  channels for handing data over ([Go wiki](https://go.dev/wiki/MutexOrChannel)).
- **Go: closing a channel.** Sending on a closed channel panics, closing it twice panics, and no check before a send can
  avoid it, because another goroutine can close the channel in between. The convention "only the sender closes" breaks
  down with several senders ([golang-nuts](https://groups.google.com/g/golang-nuts/c/RmfHSHE9e30)).
- **Unbounded queues hide overload.** A producer faster than its consumer fills memory instead of slowing down; this
  argument has been made for Rust, Kotlin and .NET channels alike ([rust-dev, 2013](https://mail-archive.com/rust-dev@mozilla.org/msg07394.html),
  [Kotlin](https://slack-chats.kotlinlang.org/t/13682421/unbounded-is-not-a-good-default-either-there-is-no-backpress)).
- **Rust: lock guards.** `Arc<Mutex<T>>` with `.lock().unwrap()` is noisy (the `unwrap` exists for lock poisoning), and a
  guard held across an `.await` either fails to compile or deadlocks; the usual fix is to scope guards by hand
  ([Rust async working group](https://rust-lang.github.io/wg-async/vision/submitted_stories/status_quo/alan_thinks_he_needs_async_locks.html),
  [Tokio docs](https://docs.rs/tokio/latest/src/tokio/sync/mutex.rs.html)).
- **Swift: actor reentrancy.** An actor method that awaits lets other calls run in between, so state checked before the
  await may have changed after it. Users call it "a very racy programming experience", and note that, unlike a lock,
  nothing in the code's shape shows where the critical section ends ([Swift forums](https://forums.swift.org/t/writing-tests-to-demonstrate-actor-re-entrance-bugs/73969/5),
  [Michael Tsai](https://mjtsai.com/blog/2024/07/29/actor-reentrancy-in-swift)).
- **Detached tasks leak.** Nathaniel Smith's ["Go statement considered harmful"](https://vorpus.org/blog/notes-on-structured-concurrency-or-go-statement-considered-harmful/)
  argues that a spawn that outlives its caller is concurrency's `goto`; Trio's nurseries, Swift's task groups and
  Kotlin's `coroutineScope` all wait for their children before returning.

### What Aster would offer

**`Mutex<T>`, locked with a closure.** Swift's newer `Mutex` (SE-0433) chose the same shape
([forums](https://forums.swift.org/t/accepted-se-0433-synchronous-mutual-exclusion-lock/71463)). In Aster, D4 makes it
the only possible shape, and that removes the guard problems entirely: a guard cannot be stored, returned or kept past
the closure, and the critical section is visibly the closure's body.

```
let hits = m.lock(|inout c| {
    c.hits += 1
    return c.hits
})
```

- **No poisoning:** a panic aborts the program (D2), so there is no half-updated state for another thread to find, and
  no `unwrap` on every lock.
- **Locking the same mutex again inside its closure** is a deadlock; the runtime records the owner and panics with a
  clear message instead, as Swift does on Darwin and Linux.
- **Deadlocks between two mutexes taken in opposite orders are not prevented** (no mainstream language prevents them).
- `RwLock<T>`: `read(|v| ...)` for many readers at once, `write(|inout v| ...)` for one writer.
- Under B, a task that waits for a lock parks instead of blocking its thread.

**`Shared<T>`**: read-only shared ownership with an atomic count, like Rust's `Arc`; `Shared<Mutex<T>>` for state that
changes. `clone()` adds one to the count. *Open question:* a capture list could copy a `Shared` the way it copies a
`str` today (both only change a count), saving the `let c = cache.clone()` line before every spawn that Rust users
complain about.

**Channels: bounded, with separate ends, and closed by dropping.** The rules come from Rust's and crossbeam's channels,
which avoid all of Go's closing panics:

```
let rx = chan.Receiver<Job>.new(64)     // capacity is required: 0 is a rendezvous, as in Go's unbuffered channels
let tx = rx.sender()                     // one end per value: no tuples, and no partial moves (D5)
thread.spawn([sink rx] || worker(sink rx))
tx.send(sink job)                        // waits while 64 jobs are queued: the producer slows to the consumer's pace
```

- **A channel has no `close`.** When every `Sender` has been dropped, `recv` returns `None` after the queued values:
  `for job in rx { ... }` ends by itself. Several senders need no agreement about who closes.
- **Sending to a channel whose receivers are all gone returns `Err(value)`**, giving the value back (P4), instead of
  panicking or blocking forever. That turns Go's most common hang, a sender nobody will ever receive from, into an
  error at the send.
- `Sender` and `Receiver` can both be cloned: several workers can take jobs from one channel.
- Values are moved in (`sink`), so sender and receiver can never reach the same value (D4); no copy is made.
- An unbounded channel exists, under a name that says so (`chan.unbounded<T>()`).

**Waiting on several things: `select` as a library call** with one scoped closure per case, not a new statement (P5):

```
chan.select()
    .recv(jobs, |sink job| run(sink job))
    .recv(quit, |sink q| stop = true)
    .after(time.seconds(5), || io.eprintln("idle"))
    .wait()
```

**`Atomic<T>`** for integers and `bool`: `load`, `store`, `add`, `compare_exchange`, always sequentially consistent.
Weaker orderings are rarely worth their bugs; they could come later under `unsafe` names.

**Structured groups instead of detached spawns.** `task.group` (and `thread.group`) waits for every child before it
returns, so a child cannot be leaked or outlive what it uses. The children are `once fn`s that own their captures, so
spawning in a loop needs no exclusivity check:

```
task.group(|inout g| {
    for url in urls {
        g.spawn([url] || fetch_and_store(url))
    }
}) // returns when every fetch has finished
```

A detached `spawn` still exists for the server's accept loop, but most code would use groups. `thread.join` and
`thread.each` are the fork-join form, which may borrow the caller's variables.

**Cancellation** is the part still open. Go threads a `context` through every call, which is a common complaint;
Trio and Swift attach it to the group. With stackful tasks (B), cancelling a group can make each child's next wait
(`recv`, `read_line`, `lock`) return `Err(Cancelled)`, which `?` passes up like any other error.

### Why this avoids the reported problems

| Complaint | Aster's answer |
| :--- | :--- |
| Channels hang programs (Go study) | Bounded channels, `Err` on send when no receiver remains, end-of-stream when no sender remains, groups that wait |
| Closing panics | No `close`; dropping the last sender ends the stream |
| Lock guards held too long | No guards: the closure is the critical section (D4) |
| `lock().unwrap()` | No poisoning, since panics abort (D2) |
| Actor reentrancy | No `await` and no reentrant objects: state two tasks can reach is behind a `Mutex`, and stays as it was for the whole closure body |
| Leaked tasks | Groups wait for their children |
| `Arc::clone` before every spawn | Open: capture `Shared` by copy, like `str` |

## The stack question (why Go's stacks don't carry over)

A Go goroutine starts with a 2-8 KB stack. When it runs out, the runtime **copies the stack** to one twice the size
and fixes every pointer into it, which it can do because the garbage collector knows where every pointer is. That is
why goroutines are cheap and still allow deep recursion (up to 1 GB by default).

Aster cannot copy a stack: the C compiler keeps pointers to locals wherever it likes, and nothing records where. The
choices for a task that has its own stack:

| Stack kind | How it works | Cost | Verdict |
| :--- | :--- | :--- | :--- |
| Copied (Go) | Grow by copying | Needs precise pointer maps | Not possible from C |
| Segmented (early Go and Rust) | Chain new blocks on overflow | Calls at a block edge get slow ("hot split"); both languages dropped it | No |
| **Reserved virtual** | Reserve e.g. 256 KB to 1 MB of address space per task, guard page below | Only touched pages use memory: 4 KB (Linux) or 16 KB (Apple) per page | **Yes** |

With reserved stacks a task uses about as much real memory as a goroutine (100k tasks: roughly 0.4-1.6 GB, against
0.2-0.8 GB for Go), and the limit is the same one OS threads already have: very deep recursion needs a bigger
reservation (`spawn` could take one), and an overflow hits the guard page, which the runtime reports as a clean
panic. So it is a limit, but not a new one: every thread in Rust or C has it.

Stackless tasks (option C) have no stack at all, which is how Rust avoids the question.

## The options

### A. OS threads, structured (Rust's std + rayon, without lifetimes)

- `thread.spawn(once fn)` (done), `Shared<T>`, `Mutex<T>`, `Channel<T>`, `Atomic`.
- **Fork-join in one call**, checked by the existing exclusivity rule (§4.4), because all the closures are arguments
  of the same call: `thread.join(|| a(inout x), || b(inout y))`, `thread.each(inout v, |inout e| e.n += k)`. The
  closures borrow local variables safely because the call returns only when they have all finished. This is new:
  Rust needs lifetimes for scoped threads; here per-call exclusivity is enough.
- A work-stealing pool runs fork-join work, so `each` over a million elements does not start a million threads.
- **Good:** smallest runtime, nothing new in the compiler beyond library code; fastest option for CPU-bound work.
- **Limit:** one OS thread per blocking task. Fine for thousands of connections, not for a million.

### B. A plus Go-style tasks (stackful, M:N)

- `task.spawn(once fn)` with the same closure and sharing rules as threads; a scheduler multiplexes tasks over one OS
  thread per core; network calls park the task, not the thread (`kqueue`/`epoll`).
- **Compiler unchanged**: no colored functions, no rewriting. Tasks and threads follow the same safety rules, so which
  one runs a piece of code is a runtime choice.
- **Cost:** a runtime of perhaps 2-3k lines of C (scheduler, context switch in assembly for arm64 and x86-64, timers,
  network poller); reserved stacks as above; a C call that blocks holds a worker until spare workers are added (as Go
  does); sanitizers must be told about each stack switch (both have APIs for it).
- **Speed:** switching tasks takes tens of nanoseconds against microseconds for threads; starting one, about a
  microsecond.

### C. Stackless async/await (Rust + Tokio, C#, JavaScript)

- The compiler turns each `async fn` into a state machine; a task is exactly as big as its live variables.
- **Against it here:** functions split into async and plain ("coloring"); an async function's frame that holds a
  `let` or `inout` parameter across an `await` is a stored reference, which D4 forbids, so async functions could take
  only owned parameters; the state-machine rewrite is the largest compiler change of all the options (P1, P6).
  SPEC §1 already lists it as a non-goal.

### D. Event loop and callbacks (Node, libuv)

- `net.listen(port, owned fn(Conn))`: one thread runs callbacks as I/O completes. Slice 09 is everything the language
  needs; the rest is library.
- **Good:** no scheduler, no stacks, very little memory per connection.
- **Against:** logic split across callbacks; one slow callback stalls the loop; uses one core unless combined with
  thread-per-core (F).

### E. Actors (Erlang, Pony, Swift actors)

- Each actor owns its state and handles one message at a time; messages are moved in (`send(sink msg)`), which D4
  makes safe with no further checks. No shared state means no `Mutex`.
- Built on A or B as a library pattern, not a language feature.
- **Against:** request/response between actors needs a reply channel; since panics abort (D2), there is no Erlang-style
  supervision.

### F. Thread-per-core shards (Seastar, glommio)

- One thread per core, each running its own tasks with nothing shared; shards talk only by moving values over
  channels. Inside a shard, counts and locks need no atomics.
- **Good:** the fastest design for servers; simple to reason about.
- **Against:** work is not balanced between cores automatically; a different style from the rest of the language.

## What people say about the models

- **Java went back from the event-loop style to threads.** Java servers had moved to asynchronous, callback-based
  frameworks because OS threads were too expensive for one per request. JEP 444 (virtual threads, Java 21) adds
  stackful tasks, option B, so that "the simple thread-per-request style" scales again, and notes that with asynchronous
  pipelines the debugger and profiler no longer follow a request, because the thread is no longer the unit of work
  ([JEP 444](https://openjdk.org/jeps/444)).
- **Function coloring is the standard complaint about async/await and callbacks:** a function that waits cannot be
  called like the others, does not compose in expressions, and handles errors differently
  ([Nystrom, "What color is your function?"](https://journal.stuffwithstuff.com/2015/02/01/what-color-is-your-function)).
  Go is the usual counterexample. Armin Ronacher (Flask) argues that threads beat async/await in most languages and
  that virtual threads are the better direction ([2024](https://lucumr.pocoo.org/2024/11/18/threads-beat-async-await/),
  [2025](https://lucumr.pocoo.org/2025/7/26/virtual-threads/)).
- **Async Rust's pain is mostly sharing:** spawned tasks must be `'static` and `Send`, which pushes code to wrap values
  in `Arc` and `Mutex` and clone them everywhere ([Rust 2026 goals](https://goals.rust-lang.org/2026/roadmap-just-add-async.html),
  [async working group stories](https://rust-lang.github.io/wg-async/vision/submitted_stories/status_quo.html),
  ["Async Rust can be a pleasure to work with"](https://emschwartz.me/async-rust-can-be-a-pleasure-to-work-with-without-send-sync-static/)).
- **Zig removed async/await** in 0.15 because it "never felt finished", and is rebuilding concurrency behind an `Io`
  interface that the caller chooses, so the same code can run on threads or on an event loop, specifically to avoid
  coloring ([Andrew Kelley](https://andrewkelley.me/post/zig-new-async-io-text-version.html),
  [Loris Cro](https://kristoff.it/blog/zig-new-async-io/), [LWN](https://lwn.net/Articles/1046084/)).
- **Node vs Go, from people who used both:** Node's event loop is called clever and is good for I/O-bound APIs; its
  failure mode is a CPU-heavy handler that delays every other request, fixed with worker threads that are "heavier and
  more complex to manage". Go is preferred for pipelines and blocking work, at the cost of bounding goroutines yourself
  ([dev.to](https://dev.to/oliviasparker/nodejs-vs-go-for-backend-services-an-honest-comparison-from-someone-whos-used-both-2kae),
  [Encore](https://encore.dev/articles/nodejs-vs-go-backend)). These are opinions, not measurements.

The direction is consistent: languages that tried callbacks or async/await are adding stackful tasks (Java) or
removing the coloring (Zig), and the event loop survives where its single thread is a feature, not a limit.

## Comparison

| | Compiler work | Runtime work | Many I/O tasks | CPU parallelism | Simplicity for users |
| :--- | :--- | :--- | :--- | :--- | :--- |
| A threads + fork-join | none | small | thousands | best | high |
| B + Go-style tasks | none | large | millions | best | high |
| C async/await | large | medium | millions | good | low (coloring) |
| D event loop | none | medium | millions | one core | medium |
| E actors | none | on A/B | as A/B | good | medium |
| F thread-per-core | none | medium | millions | best | medium |

## Recommendation

**A now, built so that B can follow without changing the language.** A gives safe, fast parallelism with only
library and runtime work, and its fork-join part is the one idea here no other language has in this form. B later
reuses A's types and rules unchanged (a task is a thread as far as safety is concerned), and E is a library on top.
C is ruled out by D4 and P6.

Next steps for A:

1. `Shared<T>`, generic `Mutex<T>` (closure locking), `Channel<T>`, `Atomic`; remove the raw-handle functions.
2. `thread.join` and `thread.each` on a work-stealing pool.
3. Decide the two shared rules above (atomic counts only; `Ptr` wrappers answer for thread safety) as a D-entry.
