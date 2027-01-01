# Coming from Rust

You already know ownership, `Drop`, `match`, `Option`, `Result` and `?`. The main difference is that references are not values in Aster: you can't store one or return one, so there are no lifetimes.

| In Rust | In Aster |
| :--- | :--- |
| `fn f(x: &T)`, `f(&x)` | `fn f(x: T)`, `f(x)` |
| `fn f(x: &mut T)`, `f(&mut x)` | `fn f(inout x: T)`, `f(inout x)` |
| `fn f(x: T)`, `f(x)` | `fn f(sink x: T)`, `f(sink x)` |
| `let mut x` | `var x` |
| `&[T]` | `Slice<T>`, only as a parameter |
| `String`, `&str`, `Arc<str>` | `str`, which can't change and is shared with a count |
| `#[derive(PartialEq, Hash, Clone)]` | nothing: a type has them if its fields do |
| `#[derive(Clone, Copy)]` | `@copy` |
| `#[must_use]` on a type | `@linear`, which is an error on every path that forgets the value |
| `Fn`, `FnMut`, `FnOnce` | `fn()`, `inout fn()`, `sink fn()` |
| `move \|\| ...` | `[sink x] \|\| ...`, for each variable |
| `Send` and `Sync` | `Sendable` |
| `Arc<Mutex<T>>` | `sync.Mutex<T>`, where `clone()` gives another handle |
| `match x` that moves | `match sink x` |
| `x as usize` | the same |

## What will surprise you

**The plain form borrows.** `f(x)` lends `x`, and giving it away is what needs a word, in the call as well: `f(sink x)`.

**You restructure code that returns a reference.** Return a copy or an index, or take a closure that works on the value. `Mutex.lock` takes a closure for this reason, so there is no guard. A type can still offer `v[i]` as something to read and change, through a `borrow` accessor.

**Moves are all or nothing.** You can't move one field out of a struct, or move a variable in only one branch of an `if`. In return there are no hidden drop flags. `Option.take()` and `core.swap` help where you need a part.

**A block has no value.** A function returns with `return`, also on its last line, and `if` and `match` are statements.

**`match` looks one level deep.** There are no nested patterns, guards or `if let`. There is `let ... else`, for one variant of an enum. It borrows from a variable, unless you write `= sink x`.

**Generic code is compiled once.** A dev build passes a table of the trait's methods, much like `dyn Trait`, and makes no copy for each type. A release build adds a version for each type. There are no associated types, default methods, blanket impls or `dyn`.

**A call can name its arguments.** `copy(from: a, to: b)` is checked against the names of the parameters, and the order stays theirs. So an `impl` has to use the parameter names of its trait, or `_` for one that it ignores.

**There are no macros.** `println` is a function that takes one value, and `text.format` fills in a template.

**A panic aborts.** There is no unwinding, and overflow panics in release builds too.

This program changes an element in place and then takes it out, without a reference in sight:

```rust
import "std/io"
import "std/vec"

struct Ticket {
    seat: i32,
}

fn move_back(inout ticket: Ticket) {
    ticket.seat += 10
}

fn main() {
    var tickets = vec.Vec<Ticket>.new()
    tickets.push(Ticket { seat: 1 })
    tickets.push(Ticket { seat: 2 })

    move_back(inout tickets[1])
    let last = tickets.pop().unwrap()
    io.println(last)
    io.println(tickets.len())
}
```

```text
Ticket { seat: 12 }
1
```
