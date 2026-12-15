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
| `Eq`, `Clone`, `Debug` | Built-in traits. `@derive(...)` synthesizes the methods, or a type implements them itself |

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

`print`, `println`, `eprint`, `eprintln`, `flush`, plus `print_*` / `println_*` for `i32`, `i64`, `usize`,
`f32`, `f64` and `bool`. Floats print as the shortest decimal that reads back as the same number. There is no formatting.

`read_line() -> Option<String>` reads one line of standard input without its line ending, and returns `None` at the end of the input.

## `std/vec`

`Vec<T>` is a growable array that owns its elements and drops them.

| Item | Description |
| :--- | :--- |
| `Vec<T>.new()`, `Vec<T>.with_capacity(n)` | An empty vector. `new` does not allocate |
| `len`, `is_empty`, `capacity`, `reserve(n)`, `truncate(n)`, `clear` | Size. `reserve` makes room for `n` more elements |
| `push(sink x)`, `pop() -> Option<T>`, `insert(i, sink x)`, `remove(i) -> T`, `swap(i, j)` | Changing it |
| `v[i]`, `as_slice()` | Access. The slice is a view to pass to a function |
| `contains(x)`, `index_of(x) -> Option<usize>`, `eq` | If `T` has `Eq` |
| `extend(xs: Slice<T>)`, `clone` | If `T` has `Clone` |
| `as_ptr`, `set_len` | `unsafe`, for code that fills the memory itself |

An index out of bounds panics. The argument of `push` may not come straight from the same vector, so `v.push(v[0])` needs a
variable for the element first.

## `std/string`

`String` is UTF-8 text that the program builds and owns.

| Item | Description |
| :--- | :--- |
| `String.new()`, `String.from(s)` | Empty, or a copy of a `str` |
| `push(s)`, `push_i64(n)`, `push_u64(n)`, `push_f64(x)`, `push_bool(b)`, `clear` | Building it |
| `len`, `is_empty` | The length is in bytes, as for `str` |
| `as_str()` | The text, as a view to read, compare or pass to a function |
| `eq`, `clone`, `debug_print` | So structs with a `String` can derive `Eq`, `Clone` and `Debug` |
| `push_byte(b)` | `unsafe`: the caller keeps the text valid UTF-8 |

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
