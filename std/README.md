# Standard library

The standard library (`std/`) is deliberately minimal and portable: 14 core packages with zero per-architecture assembly and zero platform event loops (`core`, `text`, `io`, `vec`, `map`, `mem`, `thread`, `sync`, `time`, `os`, `fs`, `json`, `sha256`, `test`). It compiles through the same package pipeline as user packages.

Tasks and TCP are in two official packages, [`@aster/task`](https://github.com/dspaccapeli/aster-task) and [`@aster/net`](https://github.com/dspaccapeli/aster-net). They have their own repositories, which describe them, and a project adds them through `aster.pkg` like any external package (SPEC §7.1).

`std/fs` and `std/os` are `restricted` in `std/aster.pkg`: an external package may import them only if the project allows it (SPEC §7.1).

Some names you might expect to find here are built into the compiler instead:

| Name | Where it lives |
| :--- | :--- |
| `Slice<T>`, `str`, `Ptr<T>`, primitives | Built-in types. `Slice<T>` has `.len()`, `.get(i) -> Option<T>` (for `T: Clone`), and unsafe `.as_ptr()`. `Ptr<T>` is an unchecked pointer: `Ptr<T>.alloc(n)`, `ptr_mut(inout x)`, `.add`, `.take` and the like need `unsafe`; `Ptr<T>.null()` and `.is_null()` do not. `Ptr<unit>` is an opaque one, C's `void*`. See SPEC §3.6 |
| `panic(msg)` | Compiler intrinsic. Prints `msg` with the line that called the function it is in, and its own line, and aborts (SPEC §5.3) |
| `Drop` | Special-cased trait; `impl Drop for T` schedules `drop` at scope exit |
| `Sendable` | Built-in trait that the compiler works out: whether a value may be used from another thread (SPEC §6.3) |
| `Eq`, `Clone`, `Hash` | Built-in traits. A struct or enum has them, and `core.Display`, when everything it holds does, or implements them itself. `Hash` is seeded per run (SPEC §6.1) |

## `std/core`

`Option` and `Result` are std/core's prelude: every package sees them by name without importing it. Its other names need
`import "std/core"`.

| Item | Description |
| :--- | :--- |
| `enum Option<T> { Some(T), None }` | A value that may be missing; `@copy` when `T` is, has `Eq`, `Clone`, `Hash` and `Display` when `T` does, and provides `is_some`, `is_none`, `unwrap`, `expect`, `unwrap_or`, `unwrap_or_else`, `map`, `take` |
| `enum Result<T, E> { Ok(T), Err(E) }` | A value or an error; likewise, with `is_ok`, `is_err`, `unwrap`, `expect`, `unwrap_or`, `unwrap_or_else`, `ok`, `err`, `map`, `map_err` |
| `trait Ord { fn cmp(self, other: Self) -> i32 }` | The order of a type's values, which `<`, `<=`, `>` and `>=` use: negative if `self` comes before `other`, 0 if neither does, positive if it comes after. It must be one order for all values and agree with `Eq` (SPEC §6.1). Implemented for all integer primitives, `bool`, and `str` |
| `min<T: Ord>(sink a: T, sink b: T) -> T`, `max<T: Ord>(sink a: T, sink b: T) -> T` | Smaller / larger of two values |
| `swap<T>(inout a: T, inout b: T)` | Swap two distinct mutable places of any type `T` without cloning or dropping |
| `drop<T>(sink x: T)` | Drops `x` now instead of at the end of its scope |
| `split_at<T>(inout s: Slice<T>, mid: usize, f: inout fn(inout Slice<T>, inout Slice<T>))` | Runs `f` with `s[0..mid]` and `s[mid..]`, which may be changed at the same time; panics if `mid > s.len()` |
| `trait Display { fn write(self, inout b: Builder) }` | Text for people to read. Implemented here for the number types, `bool`, `str`, `unit`, `Option` (`Some(3)`, `None`) and `Result` (`Ok(3)`, `Err(e)`). A struct or enum has it when everything it holds does (`Point { x: 1, y: 2 }`), or implements `core.Display` itself |
| `trait Encode { fn encode(self, out: inout fn(sink Event)) }` | What a value is made of, for libraries that write it in a format of their own (SPEC §6.1). `impl core.Encode for T {}` has the compiler write the method. Implemented for the number types, `bool`, `str`, `Option`, `Result`, `vec.Vec`, `map.Map` with `str` keys and `json.Value` |
| `enum Event { Begin(str), Field(str), End, List(usize), EndList, None, Bool(bool), Int(i64), Uint(u64), Float(f64), Text(str) }` | What `encode` tells, in order |
| `trait Decode { fn decode(sink first: Event, next: inout fn() -> Result<Event, DecodeError>) -> Result<Self, DecodeError> }` | Makes a value from what `encode` tells (SPEC §6.1). `impl core.Decode for T {}` has the compiler write the method. The types of `std` with `Encode` have it |
| `DecodeError` | `message`: why the value could not be read |
| `Fields` | For a `decode` written by hand: `Fields.begin(sink first, of)`, then `next(next)` for the name of each field, `read(inout place, next)` or `skip(next)` for its value, `need(found, name)` for each that cannot be left out, and `end()?`, which gives the first error |
| `read_variant(sink first, name, next)`, `read_payload(inout place, next)`, `unknown_variant(v, of)` | The same for an enum: which variant it is, its payload, and the error if there is no such variant |
| `read_into(inout place, next)`, `skip_value(next)`, `unexpected(want, found)` | Read any value into an `Option`, or skip it; the error for a value that begins with the wrong event |
| `to_str<T: Display>(v: T) -> str` | The text that `v` prints as |
| `I8_MIN`, `I8_MAX`, …, `U64_MAX`, `ISIZE_MIN`, `ISIZE_MAX`, `USIZE_MAX` | Integer type bounds (`I8_MIN`/`MAX`, `I16_MIN`/`MAX`, `I32_MIN`/`MAX`, `I64_MIN`/`MAX`, `U8_MAX`, `U16_MAX`, `U32_MAX`, `U64_MAX`, `ISIZE_MIN`/`MAX`, `USIZE_MAX`) |
| `Builder` | Puts text together, like Go's `strings.Builder` (below) |
| `Own<T>` | Memory that one value owns, for types that manage their own storage (below) |

### `Builder`

Text is `str`, which can be stored and shared. A `Builder` puts it together:

```sway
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
| `Builder.new()`, `Builder.with_capacity(n)` | An empty builder. `new` does not allocate, and neither does text of up to 15 bytes |
| `push<T: Display>(v)`, `clear` | Building the text |
| `len`, `is_empty` | The length is in bytes, as for `str` |
| `to_str()` | A copy of the text so far, as a `str`. The builder can go on |
| `into_str(sink self)` | The text as a `str`, which takes over the builder's buffer: no copy or second allocation |
| `core.push_syntax(inout b, s)` | For the `Display` of a type that holds others: adds `[`, `, `, `: `, `}` and the like, so that `test.eq` can tell them from the text of a part |
| `push_byte(b)` | `unsafe`: the caller keeps the text valid UTF-8 |

### `Own<T>`

A `Ptr<T>` that only `inout` can change. A type built on it, as `Vec` is, can be shared between threads without an
`unsafe impl Sendable`, because a method that takes plain `self` cannot write to it. It frees its memory when dropped; the
elements are its holder's to drop. Nothing is bounds-checked, so all but `empty` is `unsafe`.

| Item | Description |
| :--- | :--- |
| `Own<T>.empty()`, `resize(n)` | No memory; room for `n` elements, keeping those that fit |
| `free(sink self)` | Frees the memory now, which an `Own` of a `@linear` type needs |
| `write(i, sink v: T)`, `take(i) -> T`, `drop_at(i)`, `shift(from, to, n)` | Move an element in, out, drop it, or move `n` of them. They take `inout self` |
| `own[i]`, `view(n)` | Element `i`; the first `n` as a `Slice<T>` |
| `as_ptr()` | The `Ptr<T>`, for C. Writing through it without holding the value as `inout` is not safe |

## `std/text`

String slicing, searching, trimming, splitting, joining, replacement, and number parsing over `str` (byte-indexed).
`str` also supports built-in sub-slicing `s[a..b]` (bounds-checked, returning an owned `str`).

| Item | Description |
| :--- | :--- |
| `slice(s, start, end) -> Option<str>` | Byte sub-slice `s[start..end]`, or `None` out of bounds, where `s[start..end]` panics |
| `starts_with(s, prefix) -> bool`, `ends_with(s, suffix) -> bool` | Prefix and suffix checks |
| `find(s, needle) -> Option<usize>`, `rfind(s, needle) -> Option<usize>` | First or last byte offset of `needle` |
| `contains(s, needle) -> bool` | Whether `needle` occurs in `s` |
| `trim_start(s)`, `trim_end(s)`, `trim(s)` | Strip leading/trailing ASCII whitespace (` `, `\t`, `\r`, `\n`) |
| `split(s, sep) -> vec.Vec<str>` | Split `s` by `sep` (empty `sep` yields 1-byte chunks) |
| `lines(s) -> vec.Vec<str>` | Split on `\n`, stripping optional `\r` and a single trailing newline |
| `join(parts: Slice<str>, sep: str) -> str` | Concatenate `parts` with `sep` between them |
| `replace(s, old, new) -> str` | Replace all non-overlapping occurrences of `old` with `new` |
| `format(template, parts: Slice<str>) -> str` | `template` with each `{}` replaced by the next part: `text.format("{}:{}", [path, core.to_str(line)])`. Other braces stay as they are. Panics if the numbers of `{}` and parts differ |
| `checked_format(template, parts) -> Option<str>` | The same, with `None` where `format` panics |
| `parse_i64(s) -> Option<i64>`, `parse_u64(s) -> Option<u64>`, `parse_f64(s) -> Option<f64>` | Strict decimal parsing (rejects whitespace, trailing characters, overflow, hex floats, and NaN/Inf) |

## `std/io`

Length-aware output on top of the runtime, so it is correct for any `str`, not only NUL-terminated
literals. Each `println` is a single write, so lines from different threads do not interleave.

`print`, `println`, `eprint` and `eprintln` take any `T: core.Display`: text, numbers, `bool`, `Option`, `Result`, and
structs and enums that hold only such values (`Point { x: 1, y: 2 }`), or that implement it themselves. `flush` flushes both streams. Floats print as the shortest decimal that reads back as the
same number. `text.format` fills in a template.

`read_line() -> Option<str>` reads one line of standard input without its line ending, and returns `None` at the end of the input.

Streaming traits & helpers (zero-copy `Slice<u8>` buffers):
- `Error` (`new(code, message)`, `from_errno(code)`, `code()`, `message()`, implements `Eq` and `core.Display`)
- `trait Reader { fn read_buf(inout self, inout buf: Slice<u8>) -> Result<usize, Error> }` (implemented by `fs.File`)
- `trait Writer { fn write_buf(inout self, buf: Slice<u8>) -> Result<usize, Error> }` (implemented by `core.Builder` and `fs.File`)
- `write_all<W: Writer>(inout w: W, buf: Slice<u8>) -> Result<usize, Error>`
- `copy<R: Reader, W: Writer>(inout r: R, inout w: W) -> Result<usize, Error>`

## `std/vec`

`Vec<T>` is a growable array that owns its elements and drops them.

| Item | Description |
| :--- | :--- |
| `Vec<T>.new()`, `Vec<T>.with_capacity(n)` | An empty vector. `new` does not allocate |
| `from(xs: Slice<T>) -> Vec<T>` | A vector with a clone of each element, if `T` has `Clone`: `vec.from([3, 1, 2])` |
| `with(sink x: T) -> Vec<T>` | The vector with `x` moved in at the end, for elements that cannot be cloned or should not be: `Vec<File>.new().with(sink a).with(sink b)` |
| `len`, `is_empty`, `capacity`, `reserve(n)`, `truncate(n)`, `clear` | Size. `reserve` makes room for `n` more elements |
| `push(sink x: T)`, `pop() -> Option<T>`, `insert(i, sink x: T)`, `remove(i) -> T`, `swap(i, j)` | Changing it |
| `v[i]`, `as_slice()` | Access. The slice is a view to pass to a function |
| `drain_with(sink self, f: inout fn(sink T))` | Gives each element to `f`, from the first on, and frees the vector |
| `sort()` | If `T` has `Ord`: the least first |
| `sort_by(cmp: inout fn(T, T) -> i32)` | In the order that `cmp` gives, which works like `Ord.cmp`: `people.sort_by(\|a, b\| a.age.cmp(b.age))` |
| `contains(x)`, `index_of(x) -> Option<usize>`, `eq` | If `T` has `Eq` |
| `io.println(v)` | If `T` has `core.Display`: `[3, 1, 2]` |
| `extend(xs: Slice<T>)`, `clone`, `get(i) -> Option<T>` | If `T` has `Clone`. `get` gives a copy, or `None` out of bounds |
| `as_ptr`, `set_len` | `unsafe`, for code that fills the memory itself |

An index out of bounds panics. Sorting is stable, so elements that compare as equal keep their order. It takes about
`n log n` comparisons at most, fewer where parts are in order already, and room for up to as many more elements meanwhile.

A vector of a `@linear` type (SPEC §4.8) has everything but `truncate` and `clear`, which drop elements. It ends with `drain_with`.

## `std/map`

`Map<K, V>` maps keys to values. Keys need `Eq` and `Hash`. Entries are kept in the order they were added, so a loop sees
them in that order on every run.

| Item | Description |
| :--- | :--- |
| `Map<K, V>.new()`, `len`, `is_empty`, `clear` | An empty map does not allocate |
| `insert(sink k: K, sink v: V)` | Adds `k`, or gives it the value `v` if it is there already |
| `update(sink k: K, init: inout fn() -> V, f: inout fn(inout V))` | Single-lookup insert or update: runs `f(inout v)` if `k` is present, otherwise inserts `init()` |
| `m[k]` | The value, to read or change (`m[k] += 1`). Panics if `k` is missing; `m[k] = v` does not add a key |
| `contains(k)`, `remove(k) -> bool` | `remove` says whether `k` was there. The last entry takes the removed one's place |
| `replace(sink k: K, sink v: V) -> Option<V>`, `take(k) -> Option<V>` | As `insert` and `remove`, but they give back the value that was there |
| `drain_with(sink self, f: inout fn(sink K, sink V))` | Gives each key and value to `f`, in order, and frees the map |
| `get(k) -> Option<V>` | A copy of the value, or `None`. Needs `V: Clone` |
| `for e in m` | `e.key` and `e.value`, read-only (`as_slice()` returns a read-only `Slice<Entry<K, V>>`) |
| `eq`, `clone` | The same keys with equal values, in any order; a copy |
| `io.println(m)` | If `K` and `V` have `core.Display`: `{Ada: 36, Grace: 85}`, in the order of the entries |

The values may be of a `@linear` type (SPEC §4.8), the keys not. Such a map has no `insert`, `remove` and `clear`, which can drop a value.

## `std/mem`

- Layer 1, unchecked and C-like: `alloc`, `alloc_zeroed`, `realloc`, `free`, `copy`, `fill` over `Ptr<unit>`. These are
  `unsafe fn`s: calling one needs an `unsafe` block.
- Layer 2, safe: `Buffer`, an owned, zero-initialized, bounds-checked byte buffer that frees itself in
  `Drop`. Create it with `new_buffer(size)`. Methods: `len`, `get`, `set`, `fill`, `resize`, `copy_from`.

## `std/thread`

OS threads on top of `pthread`.

| Item | Description |
| :--- | :--- |
| `spawn<@linear T: Sendable>(sink f: @sendable @linear sink fn() -> T) -> JoinHandle<T>` | Runs `f` on a new thread: `thread.spawn([sink job] \|\| work(job))`. What `f` captures with `sink` moves to that thread, so the spawner cannot touch it afterwards. What it captures and returns must be `Sendable`. |
| `JoinHandle<T>.join(sink self) -> T` | Waits and returns the thread function's result; dropping a `JoinHandle<T>` without joining detaches the thread, which finishes on its own and drops its result. If `T` is `@linear`, it has to be joined |
| `Bound`, `Bound.new()` | A field for a type that must stay on the thread that made it, such as a window: `struct Window { id: i64, home: thread.Bound }` is not `Sendable`. `new` panics in a task, which can change threads |

## `std/sync`

What threads share. Every type is a handle: `clone()` gives another handle to the same mutex, value or channel, handles
move to threads with a `sink` capture, and what they share is freed with the last one. `T` must be `Sendable`. See SPEC §10.1.

| Item | Description |
| :--- | :--- |
| `Mutex<T>.new(sink v: T)` | A value threads change one at a time |
| `m.lock<R>(f: inout fn(inout T) -> R) -> R` | Runs `f` with the lock held and returns its result: `m.lock(\|n\| { n += 1 })`, `let v = m.lock(\|n\| n)`. Locking it again inside `f` panics. |
| `Shared<T>.new(sink v: T)`, `s.read<R>(f: inout fn(T) -> R) -> R` | A value threads read and nobody changes |
| `Atomic.new(v: i64)` | `load`, `store`, `add` (returns the new value), `compare_exchange(expected, desired) -> bool` |
| `Receiver<T>.new(capacity)` | A bounded channel, seen from its receiving end |
| `rx.sender() -> Sender<T>` | A sender for it; clone either end for more |
| `tx.send(sink v: T) -> Option<T>` | Queues `v`, waiting while the channel is full; `Some(v)` gives it back if no receiver is left |
| `rx.recv() -> Option<T>` | The next value, waiting for one; `None` once every sender is gone and the queue is empty |
| `rx.each(f: inout fn(sink T))` | Runs `f` on each value until the stream ends: `rx.each([sum] \|n\| { sum += n })` |
| `rx.drain_with(sink self, f: inout fn(sink T))` | As `each`, and then gives up the receiver |
| `tx.close(sink self)` | Gives up the sender. The stream ends with the last one |
| `select(body: inout fn(inout Select)) -> bool` | Waits until one case named in `body` can run, runs it and returns `true`; `false` once every channel ended and there is no timeout. `body` may run several times, so it should only name cases. |
| `s.recv<T>(rx: Receiver<T>, f: inout fn(sink T))` | A case: a value from `rx` |
| `s.send<T>(tx: Sender<T>, f: inout fn() -> T)` | A case: sends the value returned by `f` once `tx` has room (`f` only runs if this case is chosen; pair with `Option.take()` for non-`@copy` values) |
| `s.timeout(ms: u64, f: inout fn())` | A case: nothing for `ms` milliseconds; the earliest timeout counts, and `timeout(0, f)` is a default |

`core.drop(sink x: T)` drops any handle early. If `T` is `@linear`, the ends of a channel are too: a receiver ends with
`drain_with` and a sender with `close`. A `Mutex` and a `Shared` cannot hold such a `T` (SPEC §10.1).

## `std/time`

Monotonic clock (`Instant`), wall clock (`SystemTime`), and non-negative time spans (`Duration`).

| Item | Description |
| :--- | :--- |
| `Duration.zero()`, `from_nanos`, `from_micros`, `from_millis`, `from_secs` | Non-negative nanosecond span (constructors saturate on `u64` overflow) |
| `Duration.from_secs_f64(s) -> Option<Duration>` | `None` if negative, NaN, Inf, or out of range |
| `Duration.as_nanos/micros/millis/secs`, `subsec_nanos/millis`, `as_secs_f64`, `is_zero` | Conversions and accessors |
| `Duration.checked_add/sub`, `saturating_add/sub`, `Ord`, `Display` | Overflow-safe arithmetic; prints as `0ns`, `500ns`, `1.5us`, `150ms`, `1.25s` |
| `Instant.now()` / `time.now()` | Monotonic clock reading |
| `Instant.elapsed()`, `duration_since(earlier)`, `checked_duration_since(earlier)`, `checked_add/sub`, `Ord` | Elapsed time and monotonic arithmetic |
| `SystemTime.now()` / `time.system_now()`, `from_unix_secs`, `from_unix_millis` | Wall-clock UTC timestamp (not monotonic) |
| `SystemTime.unix_secs/millis/nanos`, `subsec_nanos`, `duration_since(earlier) -> Option<Duration>`, `checked_add/sub`, `Ord` | Wall-clock accessors and checked arithmetic |
| `sleep(d: Duration)` | Sleeps for `d`. A task lets other tasks run meanwhile (SPEC §10.3); an OS thread sleeps with `nanosleep` (retrying on `EINTR`) |

## `std/os`

Process arguments, environment variables, working directory, exit, and other programs.

| Item | Description |
| :--- | :--- |
| `args() -> vec.Vec<str>` | Command-line arguments (`args[0]` is the program name) |
| `env(name: str) -> Option<str>` | Value of environment variable `name`, or `None` if unset |
| `set_env(name, value) -> Result<unit, Error>` | Sets an environment variable |
| `unset_env(name) -> Result<unit, Error>` | Removes an environment variable |
| `cwd() -> Result<str, Error>` | Current working directory |
| `chdir(path: str) -> Result<unit, Error>` | Changes the current working directory |
| `executable() -> Result<str, Error>` | The path of the program that is running |
| `find_program(name: str) -> Option<str>` | The path of a program, looked up in `$PATH` unless `name` has a `/` |
| `exit(code: i32)` | Flushes stdio and terminates immediately with `code` |
| `Error` | `op()` (`Cwd`, `Chdir`, `SetEnv`, `UnsetEnv`, `Run`, `Wait`, `Kill`, `Read`, `Write`, `Executable`) and `code()`, implements `core.Display` |

### `Command`

Runs another program. It is started directly and not through a shell, so an argument can hold spaces, quotes or `*`.

```sway
var cc = os.Command.new("cc")
cc.args(["-O2", "-c", path])
let out = cc.output()?
if !out.exit.is_ok() { io.eprint(out.stderr) }
```

| Item | Description |
| :--- | :--- |
| `Command.new(program)` | A name to look up in `$PATH`, or a path |
| `arg(a)`, `args(more: Slice<str>)` | Adds arguments |
| `env(name, value)`, `dir(path)`, `input(data)` | Sets an environment variable on top of this process's own, the working directory, and what the program reads from its standard input |
| `timeout_ms(ms)` | Kills the program if it runs for longer. After `start`, it is `wait` or `output` that does so |
| `run() -> Result<Exit, Error>` | Runs it until it ends, with this process's own standard output and error |
| `output() -> Result<Output, Error>` | Runs it until it ends and returns its `exit`, `stdout` and `stderr` |
| `start(piped: Slice<Stream>) -> Result<Child, Error>` | Starts it and returns while it runs, with a pipe for each of the streams `Stdin`, `Stdout` and `Stderr` in `piped` |
| `enum Exit { Code(i32), Signal(i32), TimedOut }` | How it ended. `is_ok()` is true for `Code(0)` |

An `Error` from these means that the program could not start. A `Command` can run any number of times, also in several threads at once.

### `Child`

A program that runs in the background.

```sway
var server = os.Command.new("./server").start([os.Stream.Stdout])?
var log = server.stdout.take().unwrap()
io.print(log.read(4096)?) // waits until it writes something
server.terminate()?
let exit = server.wait()?
```

| Item | Description |
| :--- | :--- |
| `stdin`, `stdout`, `stderr` | An `Option<Pipe>` each. `take()` moves one out, for instance to read it in another thread |
| `wait() -> Result<Exit, Error>` | Waits until it ends. Closes `stdin` first |
| `wait_ms(ms) -> Result<Option<Exit>, Error>` | Waits for that long at most. `None` means that it still runs |
| `output() -> Result<Output, Error>` | Waits until it ends and returns what it wrote to its pipes. Closes `stdin` first |
| `terminate()`, `kill()` | Asks it to end (SIGTERM), or ends it at once (SIGKILL). Neither waits, or reaches programs that it started itself |
| `id() -> i32` | Its process id |
| `Pipe` | `read(max)` returns what is there, or `""` at the end; `read_all()`, `write(data)`. Implements `io.Reader` and `io.Writer`. Dropping it closes it |

Dropping a `Child` closes its pipes and lets the program go on, also after this process ends. A program cannot go on while a pipe that it writes to is full, so read `stdout` and `stderr` before `wait`, or use `output`, which reads both. To run several programs at once, `start` them all and then call `output` on each.

## `std/fs`

Files, directories, and metadata. Dropping a `File` closes it.

| Item | Description |
| :--- | :--- |
| `open`, `create`, `open_append`, `open_rw` | Open a `File` for reading, truncating write, append, or read-write |
| `File.read(inout self, max: usize) -> Result<str, Error>` | Up to `max` raw bytes; `""` at EOF |
| `File.read_all(inout self) -> Result<str, Error>` | Reads from current offset until EOF |
| `File.write(inout self, data: str) -> Result<usize, Error>` | Writes all of `data` |
| `File.seek(inout self, offset: i64, whence: i32) -> Result<u64, Error>` | Moves offset using `SEEK_START`, `SEEK_CURRENT`, or `SEEK_END` |
| `File.sync(inout self) -> Result<unit, Error>` | Flushes file data and metadata to disk (`fsync`) |
| `File.lock(inout self) -> Result<unit, Error>` | Waits for an exclusive advisory lock on an open file or directory (`flock`); released when the `File` is dropped or the process exits. Advisory: only holds back processes that also ask for the lock |
| `File.try_lock(inout self) -> Result<bool, Error>` | Like `lock`, without waiting: `Ok(true)` if acquired, `Ok(false)` if another process holds it |
| `File.metadata(self) -> Result<Metadata, Error>` | Metadata for an open file |
| `read_file`, `write_file`, `append_file` | Whole-file convenience functions |
| `metadata(path)`, `exists(path)` | Entry metadata (`size`, `mode`, `is_file`, `is_dir`, `is_symlink`, `mtime_ms`) |
| `symlink_metadata(path)` | The same of a symbolic link itself, where `metadata` follows it |
| `remove`, `remove_dir`, `rename`, `mkdir`, `mkdir_all`, `read_dir` | Directory and path operations (`read_dir` excludes `.` and `..`) |
| `remove_all(path)` | Removes a file, or a directory with all it holds. Links in it are removed, not followed |
| `walk(path, visit: inout fn(str, Metadata) -> bool)` | Visits `path` and all below it, in the order of their names. `visit` returns whether to go into a directory. Links are not followed |
| `symlink(target, path)`, `read_link(path)` | Makes a symbolic link; what one says |
| `temp_dir()`, `make_temp_dir(parent, prefix)`, `make_temp_file(parent, prefix)` | `$TMPDIR` or `/tmp`; a new directory or empty file with a name that nothing else has |
| `Error` | `op()`, `code()` and `is_not_found()`, implements `core.Display` |

### Paths

A path is a `str`. These work on the text alone and never look at the disk, except for the last two. They give the same as Go's `path/filepath`.

| Item | Description |
| :--- | :--- |
| `join(parts: Slice<str>) -> str` | `fs.join(["src", name])`: the parts with `/` between them, cleaned. Empty parts are left out |
| `clean(path)` | The shortest path that means the same: no `//`, `.` or `a/..` |
| `base(path)`, `dir(path)`, `ext(path)` | `"a/b.txt"` has the base `b.txt`, the directory `a` and the extension `.txt` |
| `is_abs(path)` | Whether it starts with `/` |
| `rel(from, to) -> Option<str>` | How to get to `to` from the directory `from`, or `None` if the texts do not say |
| `abs(path) -> Result<str, Error>` | The path from the root, using the working directory |
| `real_path(path) -> Result<str, Error>` | The same with every symbolic link followed; the file must exist |

## `std/json`

JSON (RFC 8259), as strict as Go's `encoding/json`.

```sway
var doc = json.parse(text)?
let name = doc["user"]["name"].as_str().unwrap_or("?")
doc["user"]["age"] = json.Value.Int(37)
io.println(doc)

struct Point { x: i32, y: i32 }
impl core.Encode for Point {}
impl core.Decode for Point {}
io.println(json.encode(Point { x: 1, y: 2 }))   // {"x":1,"y":2}
let p = json.Decoder<Point>.decode("{\"x\":1,\"y\":2}")?
```

| Item | Description |
| :--- | :--- |
| `enum Value { Null, Bool(bool), Int(i64), Float(f64), Str(str), Array(vec.Vec<Value>), Object(map.Map<str, Value>) }` | Any JSON value. A number is an `Int` if it has no fraction or exponent and fits, and a `Float` otherwise. An object keeps the order of its members |
| `parse(s) -> Result<Value, Error>` | Reads one value. If an object has a name twice, the last one counts. Arrays and objects can be 128 deep |
| `io.println(v)`, `core.to_str(v)` | The text for programs, without spaces. A `Float` that is infinite or NaN, which JSON does not have, becomes `null` |
| `encode<T: core.Encode>(v: T) -> str` | The JSON of a value of any type with `core.Encode`: a struct is an object, a `Vec` an array, `None` is `null`, and a variant is `"Dot"` or `{"Circle":3}` |
| `Decoder<T>.decode(s) -> Result<T, Error>` | Reads one value of a type with `core.Decode`, as strictly as `parse`. Members may be in any order, and those that `T` does not have are skipped |
| `pretty(v) -> str` | The text for people, with two spaces per level |
| `v[name]` | The member `name` of an object, to read or change. Panics if there is none; `v[name] = x` does not add one |
| `get(name) -> Option<Value>` | A copy of the member, or `None` |
| `as_str`, `as_i64`, `as_f64`, `as_bool`, `is_null` | The value as an `Option` of that type. `as_f64` takes an `Int` too |
| `Error` | `line`, `column` (from 1, in bytes) and `message`; prints as `line 2, column 5: expected , or ]` |

`match` reaches the elements of an array and lists the members of an object. `Value` has `Eq` and `Clone`.

## `std/sha256`

SHA-256 (FIPS 180-4), for checking files and naming things by their content. It is no way to store passwords, for which it is too fast.

| Item | Description |
| :--- | :--- |
| `hex(data: str) -> str` | The hash of `data` as 64 hexadecimal digits |
| `Hasher.new()`, `update(data)` | The hash of data that comes in parts |
| `digest() -> vec.Vec<u8>`, `hex() -> str` | The hash of the data so far, as 32 bytes or as digits. More can follow |

## `std/test`

Assertion helpers for `aster test` (`@test` functions inside `*_test.aster` files). Each failing assertion flushes output and panics; `aster test` compiles one test binary per package and runs each `@test` in an isolated subprocess in parallel.

| Item | Description |
| :--- | :--- |
| `assert(cond: bool, msg: str)` | Panics with `msg` if `cond` is `false` |
| `eq<T: Eq + core.Display>(got: T, want: T)` | Prints `got` and `want`, and where in them the differences are, and panics if `!got.eq(want)` |
| `ne<T: Eq + core.Display>(got: T, not_want: T)` | Prints `got` and `not_want` and panics if `got.eq(not_want)` |
| `fail(msg: str)` | Unconditionally fails the test with `msg` |
| `check(runs: usize, prop: fn(inout Gen) -> bool)` | Fails if `prop` returns `false` or panics for some of the values it makes (below) |

For a struct, an enum, a `Vec`, a `Map` or an array, `eq` lists the fields, elements and keys that differ:

```
assertion failed: got Cart { items: [Item { name: tea, n: 2 }], notes: {} }, want Cart { items: [Item { name: tea, n: 3 }], notes: {gift: yes} }
  .items[0].n: got 2, want 3
  .notes[gift]: missing, want yes
```

It lists ten at most, and says how many more there are. If one list is longer, the elements that are the same at both ends are left out first, so
one that was added or lost does not make all after it differ. Maps with string, integer or boolean keys are compared by
entry. Maps with other key types are shown as a whole because different keys can have the same display text. A type
that writes its own `core.Display` is compared as a whole.

### Property tests

A property is a rule that holds for all values. `check` runs it many times on values that it makes with a `Gen`:

```sway
@test
fn never_panics() {
    test.check(1000, |g| {
        let line = g.text("ab=")
        let s = parse(line)
        return s.name.len() <= line.len()
    })
}
```

When one fails, `aster test` looks for smaller values that fail the same way, and shows them in the order they were made
(the stack trace that follows is left out here):

```
FAIL  cart :: never_panics (20.2ms)
    test.check failed on run 1. The smallest values found:
      text ""
    panic at cart/cart.aster:6: string slice bounds 1..0 out of range for length 0
```

Rules that find mistakes: a value that is printed and parsed is the same again, a fast function gives what a simple one gives,
and nothing panics. `tests/testdata/std_properties` has the rules for `std`.

| Method of `Gen` | Makes |
| :--- | :--- |
| `any_i64()`, `any_u64()`, `any_bool()` | Any value. The largest, the smallest and small numbers are more likely |
| `between(lo: i64, hi: i64) -> i64` | A number from `lo` to `hi`, which can be both |
| `index(len: usize) -> usize` | An index below `len` |
| `text(letters: str) -> str` | Text made of the characters in `letters` |
| `more() -> bool` | Whether to add another element: `while g.more() { xs.push(g.any_i64()) }` |

- A function that takes the `Gen` makes values of other types: `fn point(inout g: test.Gen) -> Point`. They shrink too, since
  shrinking works on the choices that values are made from and not on the values.
- The first run makes the simplest values: 0, or the number closest to it, and empty texts. Later runs make longer texts and
  lists than earlier ones.
- The values are the same each time a test runs, so it does not fail now and then. More runs try more values.
- Shrinking takes at most 5 seconds, or 30 with a sanitizer. A run can make 65,536 choices; after that, every choice is the simplest one.
- `prop` has to depend on its values only. If it fails once and not again with the same values, the output says so.
