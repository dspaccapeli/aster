# Slice 21: A run queue per worker (concurrency, option B, part 3)

**Status: done.** See "As built" at the end.

Slice 19's scheduler has one run queue under one mutex. Every spawn, every wakeup from outside a worker and every
worker looking for work takes that lock, so the `spawn` benchmark (100k tasks in batches) runs 9x slower than Go and
spends its time waiting for the lock in the kernel. This slice gives each worker its own queue,
with work stealing, following Go's scheduler (`runtime/proc.go`, BSD licence) closely. Programs and the language do
not change. Channel handoff (`pipeline`) is a later slice.

## What is taken from Go

- **A local queue per worker:** a ring of 256 slots with `head` and `tail` counters. Only the owner puts (at `tail`);
  the owner and thieves take (at `head`, by compare-and-swap). Plus a `runnext` slot that the next task to run on this
  worker goes into: a task spawned or woken by the running task. (`runqput`, `runqget`, `runqgrab`, `runqsteal`.)
- **The global queue** stays, for tasks spawned or woken by plain threads (`main`, the poller, the timer thread) and
  for the overflow of a full local queue, which moves half of it there at once (`runqputslow`). Workers take from it in
  batches, `min(len / workers + 1, 128)`, into their local queue (`globrunqgetbatch`), and once every 61 tasks take one
  first, so that two tasks waking each other cannot starve it.
- **Finding work** (`findRunnable`): the 61st-tick global check, then `runnext` and the local queue, then a global
  batch, then stealing: four passes over the other workers in a random order, taking half of a queue, and on the last
  pass a `runnext`.
- **Spinning and parking** ("Worker thread parking/unparking" in `proc.go`): a worker out of work becomes *spinning*
  while it looks, if fewer than half the busy workers already are. Whoever makes a task runnable wakes a sleeping
  worker only if no worker is spinning (`wakep`); a spinning worker that finds work stops spinning and, if it was the
  last, wakes another (`resetspinning`). A spinning worker going to sleep first stops counting as spinning, then checks
  every queue again, so that work submitted in between is never left with everyone asleep.

## What differs

- **Yield** puts the task on the global queue, as `Gosched` does.
- **A worker stuck in a blocking C call** keeps its local queue. Go's `sysmon` takes the queue away from a thread in a
  system call; here the timer thread, which already wakes every 10 ms while tasks exist, notices a worker that has run
  the same task for 10 ms with work still queued and wakes a spinning worker, which steals it (its `runnext` too).
  This replaces slice 19's runnext rescue.
- No processor (`P`) separate from the thread (`M`): a worker is both, since its thread never leaves it.

## Done when

- `spawn` and `pipeline` benchmarked before and after.
- A stress test: tasks spawning tasks, wakeups from tasks and threads, yields, and a task blocking a worker in C, with
  the results checked.
- The tests pass under ASan and TSan on macOS (clang) and Linux (gcc), and `go test ./...` passes (P7).

## As built

- `runtime/task.c` as designed: `local_put`, `local_get`, `local_grab`, `steal_work`, `glob_get_batch`, `find_work`,
  `wake_idle_worker` and `ready` are Go's `runqput`, `runqget`, `runqgrab`, `runqsteal`/`stealWork`,
  `globrunqgetbatch`, `findRunnable`, `wakep` and `ready`, with the copyright notice of the Go Authors. The ring's slots
  are C11 atomics (read and written relaxed, ordered by `head` and `tail`), so ThreadSanitizer sees every access; Go
  reads them plainly. Workers are allocated rather than on their own thread's stack, since others steal from them.
- **Spinning:** a worker out of work makes one round of four stealing passes before it sleeps, as Go does. Slice 19's
  longer spin (and 32 rounds, tried here) cost CPU and time: `pipeline` used 2.9 s of CPU with 32 rounds and 2.0 s
  with one, and ran faster.
- **Sleeping:** each idle worker sleeps on its own condition variable, on an idle list under the global queue's lock;
  `wake_idle_worker` takes one off the list and counts it as spinning before waking it, as `wakep` does.
- **Measured** (best of 5, M-series, 8 cores):

  | | Before | After | Go |
  | :--- | :--- | :--- | :--- |
  | `spawn`: 100k tasks in batches of 1,000 | 422 ms | 79 ms | 48 ms |
  | `pipeline`: 2M values through channels | 621 ms | 503 ms | 333 ms |
  | `echo`: 500 TCP connections | 1,289 ms | 1,263 ms | 1,349 ms |

  The rest of `pipeline`'s gap is in the channels (slice 22 material); the rest of `spawn`'s is that `main` is a
  thread, so all it spawns goes through the global queue and each join wakes an OS thread.
- **Checked:** a new stress test (`scheduler_test.go`: a tree of 8,190 tasks, 100 tasks yielding 1,000 times each, 8
  threads feeding 50 tasks, and a task blocking its worker in `thread.join` while the task it needs waits in that
  worker's queue), passing repeatedly, under ASan and TSan on macOS, and on Linux (gcc 12) plain, under ASan with
  UBSan, and under TSan (with a tree of depth 7, for gcc's TSan limit), also with all 8 workers on 1 or 2 cores. The
  stuck-worker rescue is a backstop that these tests do not force: with a sleeping worker available, `ready` wakes it
  at once.
- **Later (slice 22):** the wait before stealing `runnext` became Go's 3 µs sleep instead of 200 pauses, which let
  thieves take most freshly woken tasks; see slice 22's "As built".
