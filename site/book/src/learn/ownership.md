# Ownership

*Minutes 8–14*

Aster has no garbage collector, and you never free memory yourself. Instead, every value has one owner, and it is cleaned up when its owner is done with it. The compiler checks this, so a program cannot use a value that is gone.

This is the part of Aster that is new to most people, so take your time with it.

## Read, change or keep

A function can do three things with a value you pass to it: read it, change it, or keep it. The function says which, and so does the call.

| The call | The function | Afterwards, your variable |
| :--- | :--- | :--- |
| `show(ticket)` | reads it | is as it was |
| `move_back(inout ticket)` | may change it | may be different |
| `check_in(sink ticket)` | keeps it | is gone |

To make the end of a value visible, this program gives `Ticket` a `drop` method. Aster calls it when a ticket is cleaned up.

```rust
import "std/io"

struct Ticket {
    seat: i32,
}

impl Drop for Ticket {
    fn drop(inout self) {
        io.println("(ticket thrown away)")
    }
}

fn show(ticket: Ticket) {
    io.println(ticket.seat)
}

fn move_back(inout ticket: Ticket) {
    ticket.seat += 10
}

fn check_in(sink ticket: Ticket) {
    io.println("checked in")
}

fn main() {
    var ticket = Ticket { seat: 12 }
    show(ticket)
    move_back(inout ticket)
    show(ticket)
    check_in(sink ticket)
    io.println("enjoy the show")
}
```

```text
12
22
checked in
(ticket thrown away)
enjoy the show
```

`check_in` owns the ticket, so the ticket is dropped when `check_in` ends, before `main` goes on. If you delete the call to `check_in`, `main` stays the owner and the ticket is thrown away last, after "enjoy the show".

Most types need no `drop` method of their own. Memory and open files are released this way without you writing anything.

## Fixing "use of moved value"

Giving a value away is called *moving* it. After that, the old name can't be used:

```rust,error
import "std/io"

struct Ticket {
    seat: i32,
}

fn check_in(sink ticket: Ticket) {
    io.println("checked in")
}

fn main() {
    let ticket = Ticket { seat: 12 }
    check_in(sink ticket)
    io.println(ticket.seat)
}
```

```text
main.aster:14:16: error: use of moved value "ticket"
 14 |     io.println(ticket.seat)
    |                ^~~~~~
main.aster:13:19: note: value moved here
 13 |     check_in(sink ticket)
    |                   ------
```

Look for the `sink` above the line in the message: that is where the value went. There are three ways to fix it.

1. **Use it first.** Move the `println` line above `check_in(sink ticket)`.
2. **Don't take it.** If `check_in` only needs to read the ticket, remove `sink` from the function and from the call.
3. **Give away a copy.** Write `check_in(ticket.clone())`.

Here the function has no reason to keep the ticket, so the second fix is the best one:

```rust
import "std/io"

struct Ticket {
    seat: i32,
}

fn check_in(ticket: Ticket) {
    io.println("checked in")
}

fn main() {
    let ticket = Ticket { seat: 12 }
    check_in(ticket)
    io.println(ticket.seat)
}
```

```text
checked in
12
```

When you write a function, start without a word before the parameter. Add `inout` when the function has to change the value, and `sink` when it has to keep it, for instance to store it in a struct.

## Fixing `inout` errors

This program has two mistakes, and the compiler finds both in the same place:

```rust,error
import "std/io"

fn add_bonus(inout points: i32) {
    points += 5
}

fn main() {
    let points = 10
    add_bonus(points)
    io.println(points)
}
```

```text
main.aster:9:15: error: argument 1 to "add_bonus" requires 'inout' at call site
 9 |     add_bonus(points)
   |               ^~~~~~
main.aster:9:15: error: cannot assign to immutable variable "points" (declared with let)
 9 |     add_bonus(points)
   |               ^~~~~~
main.aster:8:5: note: declared as immutable here
 8 |     let points = 10
   |     ---------------
```

For the first one, write `add_bonus(inout points)`. Whoever reads the call then sees that `points` may change.

For the second one, declare it with `var points = 10`, because a `let` never changes. Now the program prints 15.

## What is copied and what moves

Assignment follows the same rules: `let b = a` moves `a`, unless its type is one that copies.

| Type | `let b = a` |
| :--- | :--- |
| Numbers and `bool` | copies |
| `str` | shares the text, and both can be used |
| A struct or enum marked `@copy` | copies |
| Everything else | moves, and `a` is gone |

`@copy` is for small types that hold only numbers and the like. For the others, `a.clone()` makes a copy where you ask for one, so you can see where a program does that work.

## One change at a time

While a function changes a value, nothing else in that call can use it. If `give` takes points from one player and adds them to another, `give(inout ada, inout ada)` is an error, because both names would mean the same player.

There is one more rule. If a value is of a type that moves, a function that only borrowed it, with no word or with `inout`, can't store it or return it. It has to give the value back when it ends. That is why nothing can point at a value that is gone, and why you never have to write down how long a reference lives. Only code marked `unsafe`, which some libraries need inside, can step outside these rules.

Numbers, texts and `@copy` types don't move, so a function can store or return one that it borrowed: that makes a copy, or shares the text.
