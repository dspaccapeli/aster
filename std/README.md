# Standard library (v0.1)

The standard library is ordinary Aster code. It compiles through the same package pipeline as user
packages, with no compiler special-casing for the `std/*` import paths. It is deliberately small.

Some names you might expect to find here are built into the compiler instead:

| Name | Where it lives |
| :--- | :--- |
| `Option<T>`, `Result<T, E>` | Built into the type checker; usable without an import |
| `Slice<T>`, `str`, `rawptr`, `Ptr<T>`, primitives | Built-in types. `Ptr<T>` and its operations (`ptr_alloc`, `.add`, `.take`, ...) need `unsafe`, see SPEC §3.6 |
| `panic(msg)` | Compiler intrinsic, lowers to `aster_panic` |
| `Drop` | Special-cased trait; `impl Drop for T` schedules `drop` at scope exit |
| `Eq`, `Clone`, `Debug` | Provided only through `@derive(...)`, which synthesizes the methods |

## `std/core`

| Item | Description |
| :--- | :--- |
| `trait Ord { fn cmp(self, other: Self) -> i32 }` | Three-way comparison |
| `max<T: Ord>(sink a: T, sink b: T) -> T` | Larger of two values |
| `max_i32(a, b)` | Monomorphic convenience |
| `swap_i32(inout a, inout b)` | Swap two `i32` places |

A generic `swap<T>` is not provided yet.

## `std/io`

Length-aware output on top of the runtime, so it is correct for any `str`, not only NUL-terminated
literals. Each `println` is a single write, so lines from different threads do not interleave.

`print`, `println`, `eprint`, `eprintln`, `flush`, plus `print_*` / `println_*` for `i32`, `i64`, `usize`
and `bool`. There is no formatting and no input.

## `std/mem`

- Layer 1, unchecked and C-like: `alloc`, `alloc_zeroed`, `realloc`, `free`, `copy`, `fill` over `rawptr`. These are
  `unsafe fn`s: calling one needs an `unsafe` block.
- Layer 2, safe: `Buffer`, an owned, zero-initialized, bounds-checked byte buffer that frees itself in
  `Drop`. Create it with `new_buffer(size)`. Methods: `len`, `get`, `set`, `fill`, `resize`, `copy_from`.

## `std/thread`

OS-thread parallelism on top of `pthread` and `<stdatomic.h>`.

| Item | Description |
| :--- | :--- |
| `spawn<T>(f: fn(sink T) -> i32, sink arg: T) -> JoinHandle` | Runs `f` on a new thread. The argument is moved in, so the spawner cannot touch it afterwards. |
| `JoinHandle.join(sink self) -> i32` | Waits and returns the thread function's result |
| `MutexI32`, `new_mutex_i32` | A mutex-protected `i32`: `add`, `get` |
| `ChannelI32`, `new_channel_i32(cap)` | Bounded blocking channel of `i32`: `send`, `recv` |
| `AtomicI64`, `new_atomic_i64` | `fetch_add`, `load` |

### Differences from the spec

[SPEC.md](../SPEC.md) describes generic `Mutex<T>`, `Channel<T>` and `JoinHandle<T>`. The shipped
library is narrower:

- **Monomorphic primitives.** Only `i32` mutexes and channels and `i64` atomics exist. Generic versions
  need a way to pass a type's layout to the runtime, which is the same machinery `spawn<T>` already uses.
- **`JoinHandle` is not generic.** Thread functions return `i32`.
- **Shared handles are `rawptr`.** To share a primitive with another thread, you pass `raw_handle()`
  inside the moved argument and call the `mutex_i32_add`, `chan_i32_send` and similar free functions, which are
  `unsafe fn`s.
  The owner must outlive the threads. The compiler does not check this, so it is the one place where
  threads can break the memory-safety story. Fixing it properly needs shared ownership (an `Arc`-like type)
  or scoped threads, both of which are v0.2 design questions.
