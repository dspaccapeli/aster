# Slice 06: Minimal Stdlib & OS-Thread Parallelism

## Goal
Implement the v0.1 standard library (`std/core`, `std/thread`) and the C11 runtime primitives for data-race-free multi-core parallelism (`thread.spawn`, `Mutex<T>`, `Channel<T>`, `Atomic<i64>`).

## Target Program
```rust
import "std/core"
import "std/thread"

struct Job {
    value: i32,
}

fn worker(sink job: Job) -> i32 {
    return job.value * 2
}

fn main() -> i32 {
    let h1 = thread.spawn(worker, sink Job { value: 10 })
    let h2 = thread.spawn(worker, sink Job { value: 11 })
    return h1.join() + h2.join() // exits with 42
}
```
*(Plus producer/consumer `Channel<i32>` and shared `Atomic<i64>` / `Mutex<i32>` stress tests.)*

## Files Touched
- `runtime/runtime.h` (`aster_alloc`/`realloc`/`free`, `aster_thread_spawn`/`join`, `AsterMutex`, `AsterChannel`, `AsterAtomic` via `pthread` + `<stdatomic.h>`)
- `std/core/core.aster` (`Option`, `Result`, `Drop`, `Ord`, `Debug`, `Eq`, `Clone`, `swap`)
- `std/thread/thread.aster` (`JoinHandle<T>`, `spawn`, `Mutex<T>`, `Channel<T>`, `AtomicI64`)
- `internal/driver/cc.go` (link with `-lpthread` where required)

## Scope
- `std/core` and `std/thread` compile through the **exact same package pipeline** as user packages (no compiler special-casing).
- `sink` ownership enforces that values sent to `thread.spawn` or `Channel.send` cannot be accessed by the sender afterward.

## Exit Criteria
- Multi-threaded `spawn`/`join`, `Channel` producer-consumer, and `Mutex`/`Atomic` tests pass cleanly under `-fsanitize=thread` (TSan) on `clang` with zero data races.
- Memory-leak check passes under `-fsanitize=address` (ASan).
