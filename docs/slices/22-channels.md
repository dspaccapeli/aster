# Slice 22: Lock-free channels (concurrency, option B, part 4)

**Status: done.** See "As built" at the end.

A channel takes its mutex twice per value: once to queue it, once to take it, and each time it wakes a waiter if
there is one. With four worker tasks on one channel, as in the `pipeline` benchmark, the lock is where they meet, and
`pipeline` runs in 503 ms where Rust takes 459 and Go 333. This slice makes a channel's queue lock-free, following
Rust's bounded channel (`library/std/src/sync/mpmc/array.rs`, from crossbeam-channel, MIT/Apache-2.0) closely.
Programs and the language do not change (P5).

## What is taken from Rust

- **A ring of stamped slots:** each slot has an atomic stamp, which says whether the slot is free or full on the
  current lap of `head` (receivers) or `tail` (senders). Both counters hold an index and a lap number.
- **Sending:** read `tail`, and if the slot's stamp says free, claim it with one compare-and-swap on `tail`; then
  write the value and store `tail + 1` into the stamp (release). If the stamp is a lap behind and `head` is a whole
  lap behind `tail`, the channel is full.
- **Receiving:** the mirror on `head`; the stamp becomes `head + lap` once the value is taken.
- **The end of the stream:** a mark bit in `tail`, set once the last sender or the last receiver is gone. A sender
  that finds it gets its value back; a receiver that finds it and an empty queue gets `None`.
- **Waiting:** only a full or empty channel takes the lock, to put a parker on a list. A sender or receiver wakes one
  waiter only when the count of waiters is not zero, so a channel nobody waits on takes no lock at all.
- **Backoff:** a short spin when a compare-and-swap loses, or while another thread is between claiming a slot and
  publishing it.

## What differs

- The values stay in the Aster-side buffer (`Ptr<T>`), as now. C hands out the index of a claimed slot, Aster moves
  the value in or out, and a second call publishes the stamp. Nothing needs a pointer to an Aster value in C.
- Waiting uses parkers (slice 19), so tasks and threads wait the same way. Waking happens with the list's lock held.
- The waiter's check and the waker's count of waiters are sequentially consistent operations, so the two sides cannot
  miss each other (ThreadSanitizer checks the rest).
- `select` uses the same calls without waiting, and registers on the channels as it does now.
- A sender made after the last one went clears the mark again, so the stream reopens, as before (a loop that makes a
  sender per task, each of which may finish before the next is made, relies on it). Rust cannot make a sender from a
  receiver, so it never needs to.

## Done when

- `pipeline` benchmarked before and after.
- A stress test: several senders and receivers, tasks and threads, small capacities (1 and 2), ending streams while
  others wait, and `select` among them, with the results checked.
- The tests pass under ASan and TSan on macOS (clang) and Linux (gcc), and `go test ./...` passes (P7).

## As built

- `runtime.h` as designed: `aster_chan_try_send`, `aster_chan_sent`, `aster_chan_try_recv` and `aster_chan_received`
  are Rust's `start_send`, `write`, `start_recv` and `read`, with its backoff, and `aster_chan_wait` is its
  register-check-park. `std/sync`'s `send`, `recv`, the select poll and the final drain use them. Laps, the mark bit
  and the stamps follow Rust's arithmetic exactly. Locks on the wake path spin before sleeping, as the old channel
  lock did (a plain `pthread_mutex_lock` there cost 10%).
- **Two wakeup bugs fixed.** A waiter whose check finds the channel ready leaves the list before it lets go of the
  lock: left on it, a sender would wake a task that is not parked, and the stale wakeup would cut the task's next
  park short (a `Mutex` wait included). `select` had the same hole before this slice, for the channels it registered
  on before finding one ready; it now takes such a wakeup before it returns. TSan found the first.
- **Measured** (`pipeline`, 2M values through two channels of 256, 4 worker tasks): the old channels took 480–490 ms
  in every build; the new ones 400–470 ms, a different point in that range for each build and folder, steady within
  each (the same code, so not the channels' code itself). CPU moved from the kernel to user space (system time 1.35 s to
  0.45 s). A spin before parking, tried here, did not help over many builds.
- **Why Go was still ahead, and the scheduler fix.** On one core Aster runs `pipeline` in 90 ms and Go in 100 ms, on
  two cores 100 and 200 ms; Go's lead was in spreading over 8 cores (Aster slowed 4.4x, Go 2.7x). Counting showed
  why: idle workers took 23,500 tasks out of other workers' `runnext` slot per run, each woken task moving to another
  core and waking a sleeping worker (16,900 wakes). Slice 21 waited 200 pauses before such a steal; Go sleeps 3 µs
  (`usleep(3)` in `runqgrab`), long enough for the waker to switch to the task itself. With Go's wait: 2,300 parks and
  1,500 steals per run, and `pipeline` runs in 320–340 ms in every build and folder (Go 270, Rust 410–470), so the
  spread between builds came from this too. What is left: six tasks running at once on separate cores contend on
  the channels' `head` and `tail` (1.2M failed compare-and-swaps in 8M operations), where almost no work separates
  two operations. `spawn` and `echo` did not change.
- **Checked:** a new stress test (`channel_test.go`: 12 senders, tasks and threads, into a channel of 1 with 4
  receiving tasks; 8 sending tasks into a channel of 2 with 4 receiving threads; 5 receivers waiting when the stream
  ends; 3 senders waiting on a full channel when its last receiver goes, with a queued `Vec` dropped; `select` over two
  busy channels), passing repeatedly, under ASan and TSan on macOS, and on Linux (gcc 12) plain, under ASan with UBSan
  and under TSan, with the task, select and sync tests and the `pipeline` kernel.
