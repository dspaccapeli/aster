# Slice 19: Tasks (concurrency, option B, part 1)

**Status: done.** See "As built" at the end. First step of option B in D12 ([concurrency-options.md](../concurrency-options.md)):
Go-style tasks, many of them on a few OS threads, with the same types and rules as threads. Waiting on a channel, a
`Mutex` or a `select` parks the task, not its thread. The network poller (sockets that park tasks) is part 2.

## What a program writes

```
import "std/sync"
import "std/task"

let results = sync.Receiver<i64>.new(100)
for i in 0..10000 {
    let tx = results.sender()
    task.spawn([sink tx] || {
        tx.send(work(i))
        return 0
    })
}
```

`task.spawn` is `thread.spawn` with a cheaper thread: same `once fn() -> i32`, same `sink` captures, and a `Task` handle
whose `join` waits for the result. A program can mix both; the `std/sync` types work across them. No new syntax, no
function colors, no compiler change (P5, P6).

## Design

- **Stacks:** each task gets 512 KB of reserved address space with a guard page below, the size macOS gives a secondary
  thread. Only the pages it touches use memory. Stacks are reused through a pool. An overflow hits the guard page and
  crashes, as a thread's does; turning that into a clean panic is later work.
- **Switching:** about 30 lines of assembly per CPU family save the callee-saved registers and swap stack pointers:
  arm64 (macOS, Linux) and x86-64 (System V). With any other CPU, or with tcc, `task.spawn` starts an OS thread (D12).
- **Scheduler:** one worker thread per CPU, started with the first task, takes tasks from one shared run queue. A task
  runs until it finishes or waits. There is no preemption: a task that computes for a long time keeps its worker
  (as in Go before 1.14).
- **Parking:** everything that waits goes through one primitive, a *parker*, that blocks a task by switching away
  from it and a plain thread by a condition variable. Channels, `Mutex`, `select` and `Task.join` keep wait lists of
  parkers instead of `pthread_cond_t`, so the same code serves threads and tasks. A wakeup is decided by a
  compare-and-swap on the parker, so a channel and a timeout can race for it safely.
- **Timers:** a timer thread wakes parkers whose deadline passed, for `select` timeouts in tasks and `task.sleep(ms)`.
- **Sanitizers:** each switch tells AddressSanitizer and ThreadSanitizer about it (their fiber APIs), so both keep
  working (P7).
- **One runtime object:** the scheduler's state must exist once per program, but each package is its own C file
  including `runtime.h`. So `runtime/task.c` is compiled once per build, cached like a package, and linked in.

## Limits in part 1

- A C call that blocks (reading a file, `io.read_line`) blocks its worker; part 2 adds the network poller.
- `thread.join` called from a task blocks its worker while it waits.
- Deep recursion in a task is limited by its 512 KB stack.

## Done when

- `std/task` with `spawn`, `Task.join`, `sleep`, `yield`; channels, `Mutex`, `select` park tasks.
- Tests: 10,000 tasks over channels; a `Mutex` contended by tasks; `select` and timeouts in tasks; tasks and threads
  on one channel; all under ASan and TSan.
- A benchmark: spawning and switching cost, against threads.
- `go test ./...` and the sanitizer run pass (P7).

## As built

- `std/task` (`spawn`, `Task.join`, `sleep`, `yield`) and `runtime/task.c` as planned. The driver compiles each
  `runtime/*.c` once into the build cache, keyed like the packages, and links it in; `aster build file.aster` passes
  them to its single compiler call.
- **The scheduler** is a shared run queue plus, per worker, a *runnext* slot: a task woken by the task running on a
  worker runs there next, without the shared queue. That turned task-to-task messaging from slower than threads into
  about five times faster. An idle worker spins up to about 50 µs (at most two at once) before it sleeps, and one that
  finds work while more is queued wakes another.
- **Parking:** a task unlocks the lock it waits under itself, just before switching out, and a wakeup during the
  switch leaves it `WAKE_PENDING` for its worker to queue. (Unlocking from the worker after the switch was the first
  version; ThreadSanitizer, which sees each stack as a thread, reported it as a race.)
- **Measured** (release builds, M-series, 8 cores, whole program):

  | | Tasks | Threads |
  | :--- | :--- | :--- |
  | 200,000 round trips between two tasks or threads over channels | 0.44 s | 2.13 s |
  | 100,000 spawns and joins, one at a time | 1.62 s | 2.70 s |
  | 200,000 round trips between the main thread and a task | 2.67 s | 2.41 s |

  The last row wakes an OS thread on every message either way, since the main program is not a task.
- **Checked:** the tests under ASan and TSan; ten repeated runs; the x86-64 switch under Rosetta; the fallback (forced
  with `-DASTER_NO_TASK_SWITCH`), where every task is a thread. With the fallback, as many tasks can wait at once as
  the system allows threads (about 2,000 on macOS); beyond that `spawn` panics saying so.
- **Limits:** a task stuck behind a worker that is in a blocking C call waits in its runnext slot until the timer
  thread moves it to the shared queue, after 10 ms. The timer thread wakes every 10 ms while tasks exist. There is no
  work stealing between workers' queues yet, and `main` is a thread, not a task.
