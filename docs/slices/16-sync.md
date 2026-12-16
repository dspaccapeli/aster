# Slice 16: Sharing between threads (concurrency, option A, part 1)

**Status: done.** See "As built" at the end for where it differs from this plan. First step of D12 ([concurrency-options.md](../concurrency-options.md)): generic, safe types for
sharing state and passing values between threads, replacing `MutexI32`, `ChannelI32`, `AtomicI64` and their `rawptr`
handles. Fork-join (`thread.join`, `thread.each`) is the next slice.

## What a program writes

```
import "std/sync"
import "std/thread"

let hits = sync.Mutex.new(map.Map<str, i64>.new())
let h = hits.clone()                                  // one more handle to the same mutex
let t = thread.spawn([sink h] || {
    h.lock(|m| { m["a"] += 1 })
    return 0
})
let n = hits.lock(|m| m.len())                        // the closure's result is lock's result
```

```
let jobs = sync.Channel<Job>.new(64)                  // bounded: send waits while 64 are queued
let tx = jobs.sender()
let rx = jobs.receiver()
thread.spawn([sink rx] || {
    for job in rx { run(sink job) }                   // ends when every sender is gone
    return 0
})
tx.send(sink job)                                     // Result: Err gives the value back if no receiver is left
```

## Design

Handles, not `Shared<Mutex<T>>`. `Mutex<T>`, `Sender<T>`, `Receiver<T>` and `Atomic` are each a handle to one shared
block with an atomic count; `clone()` adds a handle, dropping the last one frees the block. This is the Go shape (a
mutex or channel is shared by passing it), checked by ownership, and it avoids the access question of a
`Shared<Mutex<T>>`, whose inner value could only be reached through another closure (D4). `Shared<T>` remains for
read-only data, read with `s.read(|v| ...)`.

| Type | Operations |
| :--- | :--- |
| `Mutex<T>` | `new(sink v)`, `lock<R>(self, f: scoped fn(inout T) -> R) -> R`, `clone` |
| `Shared<T>` | `new(sink v)`, `read<R>(self, f: scoped fn(T) -> R) -> R`, `clone` |
| `Channel<T>` | `new(capacity)`, `sender()`, `receiver()` |
| `Sender<T>` | `send(sink v) -> Result<(), T>`, `clone`; the stream ends when the last one is dropped |
| `Receiver<T>` | `recv() -> Option<T>`, `for v in rx`, `clone` (several workers) |
| `Atomic` (i64) | `new`, `load`, `store`, `add`, `compare_exchange`, `clone` |

Rules (from the research in concurrency-options.md):

- `lock` runs the closure with the lock held; nothing can keep the value after it returns (D4). Locking the same mutex
  again on the same thread panics instead of deadlocking.
- No poisoning: a panic aborts (D2).
- Channels are bounded (capacity 0 is a rendezvous) and have no `close`: dropping the last `Sender` ends the stream,
  and `send` with no `Receiver` left returns `Err(value)` (P4).
- Values cross threads only by `sink`, so no value is reachable from two threads except through these types.

## Language pieces this needs

1. **A method with type parameters of its own on a generic type** (`lock<R>` on `Mutex<T>`). Done: its parameters come
   after the type's, and each call infers them.
2. **A closure whose return type is a type parameter** (`scoped fn(inout T) -> R`). The closure's C function gets a
   pointer to the result's storage, as generic functions already do, and the call infers `R` from the closure's body.
3. A `for` loop over a `Receiver<T>`, if the loop protocol does not already allow it.

## Runtime

One block per mutex (`pthread_mutex_t`, owner thread id, atomic count, the value), one per channel (ring buffer of
`T` through its type descriptor, two condition variables, sender and receiver counts). The value is stored inline, its
size and drop taken from `T`'s `AsterTypeInfo`.

## Done when

- The types above in `std/sync`, `MutexI32`/`ChannelI32`/`AtomicI64` and the `raw_handle` functions gone, their users
  migrated.
- Tests: counting from many threads, a worker pool over one channel, a channel ending when senders drop, `Err` from
  `send`, re-locking panics, drop of queued values when a channel is freed, all under the sanitizers (TSan included if
  it runs here).
- `go test ./...` and the sanitizer run pass (P7).

## As built

- `std/sync` has `Mutex<T>`, `Shared<T>`, `Atomic`, `Receiver<T>` and `Sender<T>` (SPEC §10.1, std/README). `std/thread`
  keeps only `spawn` and `JoinHandle`; `examples/parallel_workers` and the slice 6 test use the new types, with no
  `unsafe` left.
- **No `Channel<T>` type.** `Receiver<T>.new(capacity)` makes the channel and `rx.sender()` adds senders, so there are two
  handle types instead of three and no half-made channel to hold.
- **`send` returns `Option<T>`**, `Some(v)` giving the value back, instead of `Result<(), T>`: Aster has no unit value to
  write `Ok(())` with yet.
- **`rx.each(|v| ...)` instead of `for v in rx`.** A `for` loop goes over a `Slice<T>` or an `as_slice` accessor (SPEC
  §5.0.1); making it take a stream is a loop protocol of its own, left for when there is a second stream type.
- **Capacity 0 panics** rather than being a rendezvous: a rendezvous needs the sender to wait for its value to be taken,
  a second wait the channel does not have yet.
- **The values live in Aster, not in the C blocks.** A block holds the count, lock and queue positions; the value, or a
  channel's buffer, is a `Ptr<T>` the Aster code allocates and drops, so one compiled body serves every `T` (D3) and the
  runtime never needs `T`'s type descriptor.
- `lock` reaches the value through a private `Slot<T>` with a `borrow [i]` accessor, which makes `*p` a place that can be
  passed `inout`.
- **Also added:** `core.drop(sink x)`, to end a stream by dropping its sender early. And a fix: a `match` on a call's
  result now owns it when its type is move-only but has no `Drop` (`match handles.pop() { Option.Some(h) => h.join() }`),
  as SPEC §5.1 already said.
- A generic type's constructor still needs its type arguments (`sync.Mutex<i64>.new(0)`): a static call on a generic
  type does not infer them from its arguments.
