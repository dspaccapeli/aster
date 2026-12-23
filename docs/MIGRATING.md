# Migrating

What to change in a program when the language changes in a way that breaks it.

## After v0.0.5: callables

Closures and function values now use the ownership modes that parameters have. The reasons are in D10 of
[PRINCIPLES.md](PRINCIPLES.md), and the rules in [SPEC §3.5](../SPEC.md#35-callables-and-closures).

**`[x]` has a new meaning.** In a capture list it used to copy `x`. It now borrows it, as a plain parameter does, and `[sink x]`
copies a `@copy` value, shares a `str` and moves anything else. So to keep an old copy, write `[sink x]`. The compiler finds
all of these: only closures that are kept had a list before, and one that is kept cannot borrow.

### Types

| Before | Now |
| :--- | :--- |
| `f: borrow fn(T)` that only reads what it captured | `f: fn(T)` |
| `f: borrow fn(T)` that may change it | `f: inout fn(T)` |
| `sink f: owned fn(T) -> R`, and in fields, results and variables | `fn(T) -> R`, or `inout fn(T) -> R` if it should have state |
| `sink f: once fn() -> T`, and in fields, results and variables | `sink fn() -> T` |
| `fn(T) -> R` as a callback for C | `extern "C" fn(T) -> R` |
| `fn(T) -> R` anywhere else | `fn(T) -> R`, which closures now fit too, and which is move-only |

`owned` and `once` are ordinary names again. `@sendable` stays in front: `@sendable once fn() -> T` is `@sendable sink fn() -> T`.

For a callback parameter, use `inout fn` unless the function needs more. It takes every closure that the old type took. An
`fn` can also be called from several threads, or while it is already running, so its closures may only read.

### Closures

| Before | Now |
| :--- | :--- |
| `for_each(xs, \|x\| { total += x })` | `for_each(xs, [total] \|x\| { total += x })` |
| `count(xs, \|x\| x > limit)` | `count(xs, [limit] \|x\| x > limit)` |
| `return [n] \|x\| x + n` | `return [sink n] \|x\| x + n` |
| `thread.spawn([sink job, id] \|\| ...)` | `thread.spawn([sink job, sink id] \|\| ...)` |
| `f(x)`, `each(xs, f)` with `f: borrow fn` | The same for an `fn`; `each(xs, inout f)` to pass on an `inout fn` |

- Every closure lists what it uses, also `self`, and those lent for a call too. The error names what is missing.
- Only a variable or field that holds an `inout fn` is passed with `inout`. A closure, a function's name and an `fn` are not.
- An `inout fn` has to be in a `var` to be called.
- A variable of type `fn` or `inout fn` does not fit a `sink fn` parameter. Wrap it: `run([sink f] || f())`. A `sink fn` frees
  what it holds when it is called, and the other two do not, so the wrapper is a closure of its own that owns `f`. Closures
  written in the call and functions used by name fit all three.

### Function values

- A function's name still works as a value, but the value moves instead of being copied. Use the name again, or lend it
  to a plain parameter.
- Function values can no longer be compared with `==`. An `extern "C" fn` can.
- Calling an `extern "C" fn` needs `unsafe`.
- A struct with a function value in it can no longer be `@copy`, unless the value is an `extern "C" fn`.

### The standard library

| | Callback |
| :--- | :--- |
| `Option.map`, `Result.map`, `unwrap_or_else`, `Map.update`, `Mutex.lock`, `Shared.read`, `core.split_at`, `Receiver.each`, `sync.select` and its cases | `inout fn` |
| `thread.spawn`, `task.spawn` | `@sendable sink fn() -> T` |
| `task.join` | `@sendable inout fn()` |

Closures passed to these may change what they captured, as before: `m.lock([seen] |n| { seen = n })`. They can still not
move it out, so a move-only value goes in through an `Option`:

```sway
var slot = Option.Some(job)
queue.lock([slot] |q| q.push(slot.take().unwrap()))
```
