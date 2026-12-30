# Ownership in depth

*Advanced*

These are the cases you meet when your own types own things: taking a value apart, moving something out of a struct, and lending a part of it.

## Taking a value apart

A `match` normally only looks at a value, so what it finds inside is borrowed. To own the parts, give the value to the `match` with `sink`:

```rust
import "std/io"

struct Ticket {
    seat: i32,
}

enum Order {
    Paid(Ticket),
    Waiting(str),
}

fn ticket_of(sink order: Order) -> Option<Ticket> {
    match sink order {
        Order.Paid(ticket) => return Option.Some(ticket),
        Order.Waiting(name) => {
            io.println(name)
            return Option.None
        }
    }
}

fn main() {
    io.println(ticket_of(Order.Paid(Ticket { seat: 12 })))
    io.println(ticket_of(Order.Waiting("Ada")))
}
```

```text
Some(Ticket { seat: 12 })
Ada
None
```

Without that `sink`, the compiler says that `ticket` "borrows from the value being matched", and tells you to write `match sink`. A `let ... else` works the same way: `let Order.Paid(ticket) = sink order else { ... }` owns the ticket.

## Taking something out of a struct

A struct always keeps all its fields. You can't move one out and leave a hole:

```rust,error
struct Ticket {
    seat: i32,
}

struct Guest {
    name: str,
    ticket: Ticket,
}

fn main() {
    let ada = Guest { name: "Ada", ticket: Ticket { seat: 12 } }
    let ticket = ada.ticket
}
```

```text
main.aster:12:18: error: partial move out of struct field "ticket" is not allowed
 12 |     let ticket = ada.ticket
    |                  ^~~~~~~~~~
```

If a field can be empty, say so with an `Option`. Then `take()` moves the value out and leaves `None`. If there is always something in it, `core.swap` exchanges two values:

```rust
import "std/core"
import "std/io"

struct Ticket {
    seat: i32,
}

struct Guest {
    name: str,
    ticket: Option<Ticket>,
}

fn main() {
    var ada = Guest { name: "Ada", ticket: Option.Some(Ticket { seat: 12 }) }
    var grace = Guest { name: "Grace", ticket: Option.Some(Ticket { seat: 30 }) }

    core.swap(inout ada.ticket, inout grace.ticket)
    let ticket = ada.ticket.take()

    io.println(ticket)
    io.println(ada)
    io.println(grace)
}
```

```text
Some(Ticket { seat: 30 })
Guest { name: Ada, ticket: None }
Guest { name: Grace, ticket: Some(Ticket { seat: 12 }) }
```

## Every way has to agree

After an `if`, a variable is either still there or gone. It can't depend on which way the program went:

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
    if ticket.seat < 20 {
        check_in(sink ticket)
    }
    io.println("done")
}
```

```text
main.aster:13:5: error: conditional move: variable "ticket" is moved in only one branch of if/else
 13 |     if ticket.seat < 20 {
    |     ^~~~~~~~~~~~~~~~~~~~~
main.aster:14:23: note: value moved here
 14 |         check_in(sink ticket)
    |                       ------
```

Say what happens to the ticket otherwise. `core.drop` ends a value early, so this is one way:

```rust
import "std/core"
import "std/io"

struct Ticket {
    seat: i32,
}

fn check_in(sink ticket: Ticket) {
    io.println("checked in")
}

fn main() {
    let ticket = Ticket { seat: 12 }
    if ticket.seat < 20 {
        check_in(sink ticket)
    } else {
        core.drop(sink ticket)
    }
    io.println("done")
}
```

```text
checked in
done
```

A branch that ends in `return` doesn't have to agree, since nothing comes after it.

## When values are dropped

At the end of a function or block, variables are dropped in the opposite order of their `let`s, so a value can rely on the ones before it. The fields of a struct are dropped from the last to the first too, after the struct's own `drop`.

```rust
import "std/core"
import "std/io"

struct Step {
    name: str,
}

impl Drop for Step {
    fn drop(inout self) {
        io.println(self.name)
    }
}

fn main() {
    let first = Step { name: "first" }
    let second = Step { name: "second" }
    let third = Step { name: "third" }
    core.drop(sink second)
    io.println("end of main")
}
```

```text
second
end of main
third
first
```

Write a `drop` for what the fields don't show, such as a connection to say goodbye on. A text, a `Vec` or a `File` in a field takes care of itself.

## Lending a part

A function can't return something it only borrowed. But a type such as `Vec` does give you `scores[2]`, to read and to change. It does that with a `borrow` accessor, and your types can have them too:

```rust
import "std/io"
import "std/vec"

struct Player {
    name: str,
    points: i32,
}

struct Team {
    players: vec.Vec<Player>,
    captain: usize,
}

impl Team {
    borrow [i: usize](self) -> Player {
        return self.players[i]
    }

    borrow leader(inout self) -> Player {
        return self.players[self.captain]
    }
}

fn main() {
    var players = vec.Vec<Player>.new()
    players.push(Player { name: "Ada", points: 42 })
    players.push(Player { name: "Grace", points: 30 })
    var team = Team { players: players, captain: 1 }

    team[0].points += 1
    team.leader().points += 10
    io.println(team[0])
    io.println(team.leader())
}
```

```text
Player { name: Ada, points: 43 }
Player { name: Grace, points: 40 }
```

- `borrow [i: usize]` gives your type square brackets.
- `borrow leader` has a name. With `inout self`, the caller may change what it gets, as long as `team` is a `var`. With plain `self` the caller can only read it.
- What an accessor gives is only lent. `let boss = team.leader()` is an error, because `team` still owns the player.
