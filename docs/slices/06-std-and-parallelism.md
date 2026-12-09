# Slice 06: Minimal Stdlib & OS-Thread Parallelism

## Goal
Implement the v0.1 standard library (`std/core`, `std/thread`) and the C11 runtime primitives for data-race-free multi-core parallelism: `thread.spawn`, a mutex, a bounded channel and an atomic counter.

> **As built:** `thread.spawn<T>` is generic, but the mutex, channel and atomic are monomorphic (`MutexI32`, `ChannelI32`, `AtomicI64`) and are shared between threads through `rawptr` handles. `JoinHandle` is not generic and thread functions return `i32`. `Option`, `Result` and `Drop` are compiler built-ins, so `std/core` only holds `Ord`, `max`, `max_i32` and `swap_i32`. `std/io` and `std/mem` were added afterwards. See SPEC.md section 10.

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
*(Plus producer/consumer `ChannelI32` and shared `AtomicI64` / `MutexI32` stress tests.)*

## Files Touched
- `runtime/runtime.h` (`aster_alloc`/`realloc`/`free`, `aster_thread_spawn_raw`/`join_raw`, `AsterMutexI32`, `AsterChanI32`, `AsterAtomicI64` via `pthread` + `<stdatomic.h>`)
- `std/core/core.aster` (`Ord`, `max`, `max_i32`, `swap_i32`)
- `std/thread/thread.aster` (`JoinHandle`, `spawn<T>`, `MutexI32`, `ChannelI32`, `AtomicI64`)
- `internal/driver/cc.go` (link with `-lpthread` where required)

## Scope
- `std/core` and `std/thread` compile through the **exact same package pipeline** as user packages (no compiler special-casing).
- `sink` ownership enforces that values moved into `thread.spawn` cannot be accessed by the spawner afterward. Shared primitives are not covered by that guarantee yet (SPEC.md section 10.1).

## Exit Criteria
- Multi-threaded `spawn`/`join`, `Channel` producer-consumer, and `Mutex`/`Atomic` tests pass cleanly under `-fsanitize=thread` (TSan) on `clang` with zero data races.
- Memory-leak check passes under `-fsanitize=address` (ASan).
