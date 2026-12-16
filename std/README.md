# Standard library (v0.1)

The standard library is ordinary Aster code. It compiles through the same package pipeline as user
packages, with no compiler special-casing for the `std/*` import paths. It is deliberately small.

Some names you might expect to find here are built into the compiler instead:

| Name | Where it lives |
| :--- | :--- |
| `Slice<T>`, `str`, `rawptr`, `Ptr<T>`, primitives | Built-in types. `Ptr<T>` and its operations (`ptr_alloc`, `.add`, `.take`, ...) need `unsafe`, see SPEC §3.6 |
| `panic(msg)` | Compiler intrinsic, lowers to `aster_panic` |
| `Drop` | Special-cased trait; `impl Drop for T` schedules `drop` at scope exit |
| `Eq`, `Clone`, `Debug`, `Hash` | Built-in traits. `@derive(...)` synthesizes the methods, or a type implements them itself. `Hash` is seeded per run (SPEC §6.1) |

## `std/core`

`Option` and `Result` are std/core's prelude: every package sees them by name without importing it. Its other names need
`import "std/core"`.

| Item | Description |
| :--- | :--- |
| `enum Option<T> { Some(T), None }` | A value that may be missing; `@copy` when `T` is, and derives `Eq`, `Clone`, `Hash`, `Debug` |
| `enum Result<T, E> { Ok(T), Err(E) }` | A value or an error; likewise | 
| `trait Ord { fn cmp(self, other: Self) -> i32 }` | Three-way comparison |
| `max<T: Ord>(sink a: T, sink b: T) -> T` | Larger of two values |
| `max_i32(a, b)` | Monomorphic convenience |
| `swap_i32(inout a, inout b)` | Swap two `i32` places |
| `trait Display { fn write(self, inout b: Builder) }` | Text for people to read. Implemented here for the number types, `bool`, `str`, `Option` (`Some(3)`, `None`) and `Result` (`Ok(3)`, `Err(e)`); your own type implements `core.Display` |
| `Builder` | Puts text together, like Go's `strings.Builder` (below) |

A generic `swap<T>` is not provided yet.

### `Builder`

Text is `str`, which can be stored and shared. A `Builder` puts it together:

```
impl core.Display for Point {
    fn write(self, inout b: core.Builder) {
        b.push("(")
        b.push(self.x)
        b.push(", ")
        b.push(self.y)
        b.push(")")
    }
}
```

| Item | Description |
| :--- | :--- |
| `Builder.new()`, `Builder.with_capacity(n)` | An empty builder. `new` does not allocate |
| `push<T: Display>(v)`, `clear` | Building the text |
| `len`, `is_empty` | The length is in bytes, as for `str` |
| `to_str()` | A copy of the text so far, as a `str`. The builder can go on |
| `push_byte(b)`, `as_ptr()` | `unsafe`: the caller keeps the text valid UTF-8; the pointer lasts until the builder changes |

## `std/io`

Length-aware output on top of the runtime, so it is correct for any `str`, not only NUL-terminated
literals. Each `println` is a single write, so lines from different threads do not interleave.

`print`, `println`, `eprint` and `eprintln` take any `T: core.Display`: text, numbers, `bool`, `Option`, `Result`, or a type
of your own that implements it. `flush` flushes both streams. Floats print as the shortest decimal that reads back as the
same number. There is no formatting.

`read_line() -> Option<str>` reads one line of standard input without its line ending, and returns `None` at the end of the input.

## `std/vec`

`Vec<T>` is a growable array that owns its elements and drops them.

| Item | Description |
| :--- | :--- |
| `Vec<T>.new()`, `Vec<T>.with_capacity(n)` | An empty vector. `new` does not allocate |
| `len`, `is_empty`, `capacity`, `reserve(n)`, `truncate(n)`, `clear` | Size. `reserve` makes room for `n` more elements |
| `push(sink x)`, `pop() -> Option<T>`, `insert(i, sink x)`, `remove(i) -> T`, `swap(i, j)` | Changing it |
| `v[i]`, `as_slice()` | Access. The slice is a view to pass to a function |
| `contains(x)`, `index_of(x) -> Option<usize>`, `eq` | If `T` has `Eq` |
| `extend(xs: Slice<T>)`, `clone`, `get(i) -> Option<T>` | If `T` has `Clone`. `get` gives a copy, or `None` out of bounds |
| `as_ptr`, `set_len` | `unsafe`, for code that fills the memory itself |

An index out of bounds panics. The argument of `push` may not come straight from the same vector, so `v.push(v[0])` needs a
variable for the element first.

## `std/map`

`Map<K, V>` maps keys to values. Keys need `Eq` and `Hash`. Entries are kept in the order they were added, so a loop sees
them in that order on every run.

| Item | Description |
| :--- | :--- |
| `Map<K, V>.new()`, `len`, `is_empty`, `clear` | An empty map does not allocate |
| `insert(sink k, sink v)` | Adds `k`, or gives it the value `v` if it is there already |
| `m[k]` | The value, to read or change (`m[k] += 1`). Panics if `k` is missing; `m[k] = v` does not add a key |
| `contains(k)`, `remove(k) -> bool` | `remove` says whether `k` was there. The last entry takes the removed one's place |
| `get(k) -> Option<V>` | A copy of the value, or `None`. Needs `V: Clone` |
| `for e in m` | `e.key` and `e.value`, read-only |
| `eq`, `clone` | The same keys with equal values, in any order; a copy |

## `std/mem`

- Layer 1, unchecked and C-like: `alloc`, `alloc_zeroed`, `realloc`, `free`, `copy`, `fill` over `rawptr`. These are
  `unsafe fn`s: calling one needs an `unsafe` block.
- Layer 2, safe: `Buffer`, an owned, zero-initialized, bounds-checked byte buffer that frees itself in
  `Drop`. Create it with `new_buffer(size)`. Methods: `len`, `get`, `set`, `fill`, `resize`, `copy_from`.

## `std/thread`

OS-thread parallelism on top of `pthread` and `<stdatomic.h>`.

| Item | Description |
| :--- | :--- |
| `spawn(sink f: once fn() -> i32) -> JoinHandle` | Runs `f` on a new thread: `thread.spawn([sink job] \|\| work(sink job))`. What `f` captures with `sink` moves to that thread, so the spawner cannot touch it afterwards. |
| `JoinHandle.join(sink self) -> i32` | Waits and returns the thread function's result |
| `MutexI32`, `new_mutex_i32` | A mutex-protected `i32`: `add`, `get` |
| `ChannelI32`, `new_channel_i32(cap)` | Bounded blocking channel of `i32`: `send`, `recv` |
| `AtomicI64`, `new_atomic_i64` | `fetch_add`, `load` |

### Differences from the spec

[SPEC.md](../SPEC.md) describes generic `Mutex<T>`, `Channel<T>` and `JoinHandle<T>`. The shipped
library is narrower:

- **Monomorphic primitives.** Only `i32` mutexes and channels and `i64` atomics exist. Generic versions
  need a way to pass a type's layout to the runtime, through its `AsterTypeInfo`.
- **`JoinHandle` is not generic.** Thread functions return `i32`.
- **Shared handles are `rawptr`.** To share a primitive with another thread, you pass `raw_handle()`
  inside the moved argument and call the `mutex_i32_add`, `chan_i32_send` and similar free functions, which are
  `unsafe fn`s.
  The owner must outlive the threads. The compiler does not check this, so it is the one place where
  threads can break the memory-safety story. Fixing it properly needs shared ownership (an `Arc`-like type)
  or scoped threads, both of which are v0.2 design questions.
