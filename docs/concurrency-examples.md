# Concurrency in Aster: the same programs in each option

**Status: reference for D12 (A, then B).** Companion to [concurrency-options.md](concurrency-options.md). The libraries used here
(`std/net`, `std/sync`, `std/task`, `std/event`, `std/shard`, `std/chan`) do not exist; their APIs are sketches, chosen
to follow the language's rules: D4 (no stored or returned references), D9 (owning `match`), D10 (`owned fn` and
`once fn` own their captures).

Two programs:

1. **A cache server.** 100 000 clients stay connected, mostly idle. A client sends one request per line:
   `GET key` answers the value, fetching it from a slow backend (about 10 ms) on a miss; `SET key value` answers `OK`.
2. **A parallel sort** of a large `Slice<i64>`, which is CPU work, not waiting.

Program 1 shows how each option handles many waiting tasks; program 2, how it uses the cores.

---

## The parts every version shares

Parsing is plain code and the same everywhere:

```
enum Request {
    Get(str),
    Set(Pair),
    Bad,
}

struct Pair {
    key: str,
    value: str,
}

fn parse(line: str) -> Request {
    // "GET k" or "SET k v"; anything else is Bad
    ...
}

const BACKEND = "10.0.0.5:9000"
```

The thread and task versions (A, B, E) share the cache through `Shared<Mutex<...>>`. A `Mutex` is locked with a scoped
closure, because a lock guard would be a stored reference (D4). The closure may read `key`, a local of the caller,
because it cannot outlive the call:

```
import "std/sync"
import "std/map"

// A handle to one cache. Copies made with clone() reach the same map; the map is freed when the last one goes.
struct Cache {
    inner: sync.Shared<sync.Mutex<map.Map<str, str>>>,
}

impl Cache {
    fn new() -> Cache {
        return Cache { inner: sync.Shared.new(sync.Mutex.new(map.Map<str, str>.new())) }
    }

    fn clone(self) -> Cache {
        return Cache { inner: self.inner.clone() } // one atomic increment
    }

    fn get(self, key: str) -> Option<str> {
        return self.inner.lock(|inout m| m.get(key))
    }

    fn set(self, key: str, value: str) {
        self.inner.lock(|inout m| m.insert(key, value))
    }
}

// Asks the backend for one key. The caller waits: a thread blocks, a task parks.
fn fetch(key: str) -> Result<str, net.Error> {
    var b = net.connect(BACKEND)?
    b.write_line(key)?
    match b.read_line()? {
        Option.Some(v) => return Result.Ok(v)
        Option.None => return Result.Err(net.Error.closed())
    }
}
```

---

## A. OS threads

```
import "std/io"
import "std/net"
import "std/thread"

fn main() -> i32 {
    let cache = Cache.new()
    let listener = net.listen(7000).unwrap()
    while true {
        match listener.accept() {
            Result.Err(e) => io.eprintln(e)
            Result.Ok(conn) => {
                let c = cache.clone()
                // The closure owns the connection and its cache handle; the spawner can no longer touch `conn`.
                thread.spawn([sink conn, sink c] || {
                    match serve(sink conn, c) {
                        Result.Err(e) => io.eprintln(e)
                        Result.Ok(n) => {}
                    }
                    return 0
                })
            }
        }
    }
    return 0
}

fn serve(sink conn: net.Conn, cache: Cache) -> Result<i32, net.Error> {
    var served = 0
    while true {
        match conn.read_line()? { // blocks this thread until the client sends a line
            Option.None => return Result.Ok(served) // the client hung up
            Option.Some(line) => {
                conn.write_line(answer(line, cache)?)?
                served += 1
            }
        }
    }
    return Result.Ok(served)
}

fn answer(line: str, cache: Cache) -> Result<str, net.Error> {
    match parse(line) {
        Request.Get(key) => {
            match cache.get(key) {
                Option.Some(v) => return Result.Ok(v)
                Option.None => {}
            }
            let v = fetch(key)? // blocks this thread for about 10 ms
            cache.set(key, v)
            return Result.Ok(v)
        }
        Request.Set(p) => {
            cache.set(p.key, p.value)
            return Result.Ok("OK")
        }
        Request.Bad => return Result.Ok("ERR bad request")
    }
}
```

**What happens with 100 000 clients:** 100 000 OS threads, each blocked in `read_line`.

- macOS stops a process at about 4 000 threads (`kern.num_taskthreads`), so this server serves about 4 000 clients
  there.
- Linux allows more after raising `threads-max`, `pid_max` and `vm.max_map_count`. Each thread costs a kernel object
  and at least one touched stack page plus a guard: roughly 1-2 GB for 100 000, and the scheduler slows down well before
  that.
- The code is the simplest of all the options, and it is correct.

**Program 2 in A: fork-join.** `thread.join` runs two closures in parallel and returns when both are done, so they may
use the caller's variables: each borrows a different one, which the exclusivity rule (§4.4) checks like any other call
with two `inout` arguments. `split` gives the two halves of a slice to a scoped closure, since a slice view cannot be
returned (D4):

```
fn psort(inout v: Slice<i64>) {
    if v.len() < 10000 {
        sort_serial(inout v)
        return
    }
    let mid = partition(inout v)
    v.split(mid, |inout left, inout right| {
        thread.join(|| psort(inout left), || psort(inout right))
    })
}
```

`thread.join` hands its closures to a pool of one thread per core, so the recursion makes thousands of small jobs, not
thousands of threads. Writing `thread.join(|| psort(inout left), || psort(inout left))` is an error: `left` passed
`inout` twice.

---

## B. Go-style tasks

**The server is the A code with one word changed:**

```
                task.spawn([sink conn, sink c] || {   // was thread.spawn
```

`serve`, `answer`, `fetch` and `Cache` are unchanged. `read_line` and `fetch` now park the task instead of blocking the
thread: the scheduler runs other tasks on that core and resumes this one when the socket is ready.

**What happens with 100 000 clients:** 100 000 tasks on one thread per core.

- Each parked task holds the stack pages it touched: one 16 KB page on Apple chips or one or two 4 KB pages on Linux,
  so roughly 0.4-1.6 GB, against 0.2-0.8 GB for the same Go program.
- Switching tasks takes tens of nanoseconds, so the cores spend their time on requests, not on switching.

**Where you still have to think:**

```
// A C library call that blocks (a database driver, a file read on some systems) holds a whole worker thread.
// Wrapping it lets the scheduler start another worker meanwhile, as Go's runtime does for system calls:
let rows = task.blocking(|| db.query(sql))

// Deep recursion needs a bigger stack than the default reservation:
task.spawn_with(task.Options { stack: 64 * 1024 * 1024 }, [sink job] || parse_huge(sink job))
```

A stack overflow hits the guard page and aborts with a clear message, as in A.

**Program 2 in B** is the same `psort`: `thread.join` still runs on the CPU pool, and a task may call it. A task doing
long CPU work without waiting would hold its core; Go preempts such tasks, and Aster's scheduler could do the same with
a timer signal, or ask for long loops to go through `thread.join`/`thread.each`.

---

## C. async/await (for comparison; ruled out)

Every function on the path to a wait becomes `async`, and every caller awaits it:

```
async fn serve(sink conn: net.Conn, sink cache: Cache) -> Result<i32, net.Error> {
    var served = 0
    while true {
        match conn.read_line().await? {
            Option.None => return Result.Ok(served)
            Option.Some(line) => {
                let reply = answer(line, cache.clone()).await?
                conn.write_line(reply).await?
                served += 1
            }
        }
    }
    return Result.Ok(served)
}

async fn answer(sink line: str, sink cache: Cache) -> Result<str, net.Error> { ... fetch(key).await? ... }
async fn fetch(sink key: str) -> Result<str, net.Error> { ... }
```

Two costs show up even in this small program:

- **Coloring:** `answer` and `fetch` are now async, so a plain function cannot call them, and a library has to choose
  which kind it offers.
- **Everything is `sink`.** The suspended function keeps its parameters in a heap object. A `let` parameter there would
  be a stored reference (D4), so async functions can take only owned values, and callers clone or give away what they
  pass: note `cache.clone()` at every call.

---

## D. Event loop and callbacks

One thread runs everything, so there is no mutex: the loop owns the server's state and passes it `inout` to each
callback. A callback must never block, so a cache miss starts the backend request and returns; the answer is written
by a second callback when the backend replies. Connections are referred to by id, since a callback cannot keep a
reference to one (D4).

```
import "std/event"
import "std/map"

struct Server {
    cache: map.Map<str, str>,
}

fn main() -> i32 {
    var ev = event.Loop<Server>.new(Server { cache: map.Map<str, str>.new() })
    ev.listen(7000, on_line) // calls on_line for every line from every client
    ev.run()
    return 0
}

fn on_line(inout s: Server, inout ev: event.Ctx<Server>, conn: event.ConnId, line: str) {
    match parse(line) {
        Request.Get(key) => {
            match s.cache.get(key) {
                Option.Some(v) => {
                    ev.write_line(conn, v)
                    return
                }
                Option.None => {}
            }
            // A miss: ask the backend and return at once. The closure runs later, when it answers.
            ev.request(BACKEND, key, [conn, key] |inout s: Server, inout ev: event.Ctx<Server>, reply: Result<str, net.Error>| {
                match reply {
                    Result.Ok(v) => {
                        s.cache.insert(key, v)
                        ev.write_line(conn, v)
                    }
                    Result.Err(e) => ev.write_line(conn, "ERR backend")
                }
            })
        }
        Request.Set(p) => {
            s.cache.insert(p.key, p.value)
            ev.write_line(conn, "OK")
        }
        Request.Bad => ev.write_line(conn, "ERR bad request")
    }
}
```

**What happens with 100 000 clients:** one thread, a few hundred bytes per connection. Memory is the lowest of all.

**What gets harder:**

- Anything that waits splits the function at that point. A request that needs three backend calls in a row becomes
  three nested callbacks, and a loop over backend calls becomes a recursive callback chain.
- One slow callback (a big sort, a blocking C call) stalls every client.
- It uses one core. Program 2 needs threads anyway (A's `thread.join`), with its result posted back to the loop.

---

## E. Actors (a library on B)

The cache becomes a task that owns the map and handles one message at a time, so nothing is shared and there is no
mutex. A request carries a channel for the answer:

```
import "std/chan"

enum CacheMsg {
    Get(GetMsg),
    Set(Pair),
}

struct GetMsg {
    key: str,
    reply: chan.Sender<Option<str>>,
}

fn cache_actor(sink inbox: chan.Receiver<CacheMsg>) -> i32 {
    var m = map.Map<str, str>.new()
    while true {
        match inbox.recv() {
            Option.None => return 0 // every sender is gone
            Option.Some(msg) => match msg {
                CacheMsg.Get(g) => g.reply.send(m.get(g.key))
                CacheMsg.Set(p) => m.insert(p.key, p.value)
            }
        }
    }
    return 0
}

// In answer(), instead of cache.get(key):
let r = chan.Channel<Option<str>>.new()
cache.send(CacheMsg.Get(GetMsg { key: key, reply: r.sender() }))
match r.recv() { ... }
```

**Compared with B:** the same scaling, more code per request (a message type and a reply channel for each kind of
question), and one actor serializes all cache traffic, which becomes the bottleneck on many cores unless the cache is
split across several actors. Since panics abort (D2), there is no Erlang-style restart of a failed actor.

---

## F. Thread-per-core shards

One thread per core, each with its own tasks (B-style inside a shard) and its own part of the cache. A key belongs to
shard `hash(key) % n`. Inside a shard nothing is shared, so no atomics and no mutex; a request for a key on another
shard sends a closure there and parks until it answers:

```
import "std/shard"

fn main() -> i32 {
    // Runs start() once on every core; each gets its own Store.
    shard.run(|| Store { cache: map.Map<str, str>.new() }, start)
    return 0
}

fn start(inout me: shard.Here<Store>) {
    me.listen(7000, serve_conn) // the kernel spreads connections over the shards (SO_REUSEPORT)
}

fn get(inout me: shard.Here<Store>, key: str) -> Option<str> {
    let owner = shard.owner(key)
    if owner == me.id() {
        return me.state.cache.get(key)
    }
    // Moves the closure to the owner's thread, runs it there with that shard's Store, and parks until it returns.
    return me.call(owner, [key] |inout s: Store| s.cache.get(key))
}
```

**What happens with 100 000 clients:** as in B for memory, with the best cache locality of all the options.

**What gets harder:** every piece of shared state needs an owner shard and goes through `call`; a hot key overloads
its shard while others idle; and code written for B does not run unchanged, since state is reached through `me`.

---

## Side by side

| | A threads | B tasks | C async | D event loop | E actors | F shards |
| :--- | :--- | :--- | :--- | :--- | :--- | :--- |
| Server code compared with A | — | 1 word | every waiting fn, all `sink` | rewritten as callbacks | + messages and replies | + owner routing |
| 100 000 idle clients | no (about 4 000 on macOS) | yes | yes | yes | yes | yes |
| Uses every core | yes | yes | yes | no | yes | yes |
| Shared state | `Shared<Mutex<T>>` | same | same, cloned per call | owned by the loop | owned by an actor | owned by a shard |
| A blocking C call | blocks one thread (fine) | wrap in `task.blocking` | wrap in `spawn_blocking` | stalls everything | as B | stalls one core |
| Compiler work | none | none | state-machine rewrite | none | none | none |
| Runtime work | small | scheduler, poller, ~30 lines of assembly per CPU | executor, poller | poller | on B | on B |

## What the examples suggest

- **B is the only option where the many-clients server is the simple version.** A, B and E read the same; of those, only B
  and E scale, and E costs more code per request.
- **D and F scale with no assembly**, but they change how every waiting function is written. D also gives up the other
  cores.
- **Fork-join (program 2) is the same in A and B**, so it can be built first and kept.
- **Nothing in A has to change for B**: `Shared`, `Mutex`, channels, `thread.join` and the server code carry over.
  Building A's types first and B's scheduler next loses nothing; leaving B out leaves the 100 000-client server
  impossible on macOS and costly on Linux.

---

## Channels and locks under the event loop (D)

In D one thread runs every callback, so the questions change:

- **Inside the loop, nothing is shared.** The loop owns the program's state and passes it `inout` to each callback, one
  callback at a time. There is no `Mutex` and no `Shared` in loop code at all, and no data race is possible.
- **Nothing in the loop may wait.** A `recv` that waits, a `lock` that waits or a blocking `send` would stall every client.
  So a channel is not read with `recv`: the loop calls a callback when a message arrives, as it does when a socket has
  data. Sending from the loop never waits either: it succeeds or reports that the channel is full.
- **Channels connect the loop to threads,** for CPU work (D uses one core) and for libraries that block.

### A chat server

Every line a client sends goes to every other client; `/nick name` renames; computing a "summary" of the room is slow
CPU work. This kind of program is where an event loop is at its best:

```
import "std/event"
import "std/map"

struct Room {
    names: map.Map<event.ConnId, str>,
    history: vec.Vec<str>,
}

fn main() -> i32 {
    var ev = event.Loop<Room>.new(Room { names: map.Map.new(), history: vec.Vec.new() })
    ev.listen(7000, on_connect, on_line, on_close)
    ev.run()
    return 0
}

fn on_connect(inout r: Room, inout ev: event.Ctx<Room>, conn: event.ConnId) {
    r.names.insert(conn, "guest")
}

fn on_close(inout r: Room, inout ev: event.Ctx<Room>, conn: event.ConnId) {
    r.names.remove(conn)
}

fn on_line(inout r: Room, inout ev: event.Ctx<Room>, conn: event.ConnId, line: str) {
    if line.starts_with("/nick ") {
        r.names[conn] = line.slice_from(6)
        return
    }
    if line == "/summary" {
        // Slow work goes to the thread pool. The first closure runs on a pool thread and owns its captures; the second
        // runs back on the loop, with the Room, when the first has finished.
        let text = r.history.clone()
        ev.compute([sink text] || summarize(sink text),
                   [conn] |inout r: Room, inout ev: event.Ctx<Room>, sink summary: str| ev.write_line(conn, summary))
        return
    }
    let msg = r.names[conn] + ": " + line
    r.history.push(msg)
    for e in r.names {
        if e.key != conn {
            ev.write_line(e.key, msg) // queues the bytes; never waits
        }
    }
}
```

The broadcast is a plain loop over a map: no lock, no per-client channel, and no question of what happens if a client
leaves during it, because nothing else runs until `on_line` returns.

**The same server under B** needs one task per client, each blocked in `read_line`, so the room is shared:
`Shared<Mutex<Room>>`, and each client gets a channel of outgoing lines plus a writer task, so that a slow client
cannot hold the lock while its socket is full. That is about twice the code, with a lock and a channel per client.

### Channels between threads and the loop

A thread posts to the loop through a `Sender` the loop hands out; the loop handles each message in a callback:

```
// In main: messages from a thread that tails a log file with blocking reads.
let tx = ev.mailbox(on_log_line) // on_log_line(inout r: Room, inout ev: event.Ctx<Room>, sink line: str)
thread.spawn([sink tx] || {
    var f = fs.open("/var/log/app.log").unwrap()
    while true {
        match f.read_line() {
            Result.Ok(Option.Some(l)) => match tx.send(sink l) { // a thread may wait for room in the mailbox
                Result.Ok(_) => {}
                Result.Err(_) => return 0 // the loop has stopped
            }
            _ => return 0
        }
    }
    return 0
})
```

The other direction, the loop sending to a thread, uses an ordinary `chan.Sender`, but only `try_send`, which never
waits:

```
match jobs.try_send(sink job) {
    Result.Ok(_) => {}
    Result.Err(full) => ev.write_line(conn, "busy, try later") // the loop must decide: drop, buffer or refuse
}
```

### Locks under the event loop

A `Mutex` still exists for state shared with threads, but in loop code it is a hazard: a `lock` that waits blocks every
client while another thread holds it. Node faces the same problem and forbids `Atomics.wait` on its main thread. The
usual answers are to keep such state off the loop (send it messages instead) or to use `try_lock`. With several loops,
one per core, the same rule turns into F: each piece of state belongs to one loop, and the others send it messages.

### What this shows

| | D event loop | B tasks |
| :--- | :--- | :--- |
| State touched by many connections (chat room) | Owned by the loop, no lock | `Shared<Mutex<T>>` plus a writer task and channel per client |
| A sequence of waits (connect, ask, ask again, reply) | A chain of callbacks | Straight-line code |
| CPU work | Sent to the pool, result comes back as a callback | Call it; or `thread.join` for parallel parts |
| Channels | Messages arrive as callbacks; the loop only uses `try_send` | `send` and `recv` wait, `select` for several |
| Mutex | Avoided: it would block the loop | Ordinary |
| Cores | One per loop; several loops means F | All |

D is simpler when much state is shared between connections and each request waits at most once; B is simpler when a
request waits several times in a row, which is the common case for servers that call databases and other services.
