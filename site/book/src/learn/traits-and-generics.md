# Traits and generics

*Minutes 18–22*

## A trait, and a function that needs it

A trait names something that a type can do. Types say that they can do it with an `impl`.

```rust
import "std/io"

trait Scoreable {
    fn score(self) -> i32
}

struct Player {
    name: str,
    points: i32,
}

impl Scoreable for Player {
    fn score(self) -> i32 {
        return self.points
    }
}

fn pick_higher<T: Scoreable>(sink a: T, sink b: T) -> T {
    if a.score() >= b.score() {
        return a
    }
    return b
}

fn main() {
    let ada = Player { name: "Ada", points: 42 }
    let grace = Player { name: "Grace", points: 30 }
    io.println(pick_higher(sink ada, sink grace))
}
```

```text
Player { name: Ada, points: 42 }
```

`pick_higher` works for any type `T` that is `Scoreable`. That condition is called a *bound*. The function returns one of the two values, so it has to own both of them, and that is why its parameters say `sink`. The one it doesn't return is dropped.

The parameters of a method have the same names in an `impl` as in the trait, so a call that [names its arguments](first-program.md#saying-what-an-argument-is-for) means the same for every type.

The compiler checks the bound where you call the function. `pick_higher(1, 2)` gives this error:

```rust,error
import "std/io"

trait Scoreable {
    fn score(self) -> i32
}

fn pick_higher<T: Scoreable>(sink a: T, sink b: T) -> T {
    if a.score() >= b.score() {
        return a
    }
    return b
}

fn main() {
    io.println(pick_higher(1, 2))
}
```

```text
main.aster:15:16: error: type i32 does not implement trait "Scoreable" required by "pick_higher"
 15 |     io.println(pick_higher(1, 2))
    |                ^~~~~~~~~~~~~~~~~
```

To fix it, write `impl Scoreable for i32` in the package that has the trait.

## A generic struct

A type can have type parameters too. This `Stack<T>` is built on `Vec<T>`, the growable list of the standard library:

```rust
import "std/io"
import "std/vec"

struct Stack<T> {
    items: vec.Vec<T>,
}

impl<T> Stack<T> {
    fn new() -> Stack<T> {
        return Stack { items: vec.Vec<T>.new() }
    }

    fn push(inout self, sink item: T) {
        self.items.push(sink item)
    }

    fn pop(inout self) -> Option<T> {
        return self.items.pop()
    }
}

fn main() {
    var undo = Stack<str>.new()
    undo.push("type hello")
    undo.push("delete line")
    io.println(undo.pop())
    io.println(undo.pop())
    io.println(undo.pop())
}
```

```text
Some(delete line)
Some(type hello)
None
```

The words from the last pages say what each method does: `push` changes the stack and keeps the item, and `pop` changes the stack and gives an item back, if there is one.

## Four traits that come by themselves

A struct or enum has these four traits when everything inside it has them:

| Trait | What it gives you |
| :--- | :--- |
| `Eq` | `a == b` |
| `Hash` | use as a key of a `Map` |
| `Clone` | `a.clone()` |
| `core.Display` | `io.println(a)` |

You write one yourself when the usual behavior is wrong. `Login` holds a password, so it decides how it is printed:

```rust
import "std/core"
import "std/io"

enum Team {
    Red,
    Blue,
    Guest(str),
}

struct Player {
    name: str,
    team: Team,
}

struct Login {
    user: str,
    password: str,
}

impl core.Display for Login {
    fn write(self, inout b: core.Builder) {
        b.push(self.user)
        b.push(" (password hidden)")
    }
}

fn main() {
    let player = Player { name: "Ada", team: Team.Guest("Analysts") }
    let twin = player.clone()
    io.println(player)
    io.println(twin == player)

    let login = Login { user: "ada", password: "difference-engine" }
    io.println(login)
}
```

```text
Player { name: Ada, team: Team.Guest(Analysts) }
true
ada (password hidden)
```

- **Copying stays your choice.** `Clone` copies when you call `clone()`. Only a type that you mark `@copy` is copied by assignment.
- **One part without a trait is enough to lose it.** `f64` has no `Hash`, so a struct with an `f64` field has none either and can't be a key. The error names the field. A generic type has a trait only for the type arguments that have it.
- **Your own `Drop` turns all four off.** Such a type owns something that its fields don't show, so you say what a copy or a comparison means.
- **Two traits can have a method with the same name.** Calling it on a value of a type that has both is an error that names the two traits. In a function with a bound, such as `T: Scoreable`, the bound says which one is meant.

## Why builds stay fast

While you develop, the compiler builds a generic function once and uses that code for every type. Many compilers make a copy for each type, which is a large part of why they are slow. `aster build --release` does make versions for each type, because then the speed of the program matters more.
