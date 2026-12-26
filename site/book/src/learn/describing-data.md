# Describing data

*Minutes 3–7*

## Variables and control flow

`let` gives a value a name that stays as it is. `var` makes a variable that can change.

```rust
import "std/io"

fn average(a: f64, b: f64) -> f64 {
    return (a + b) / 2.0
}

fn main() {
    let name = "Ada"
    var points = 10
    points += 5

    if points > 12 {
        io.println(name)
    }
    for round in 1..4 {
        io.println(round)
    }
    io.println(average(3.0, 4.0))
}
```

```text
Ada
1
2
3
3.5
```

The compiler works out the types of `name` and `points` from their values. `1..4` counts from 1 up to 4, without the 4. There is a `while` loop too.

Types never change by themselves: to add an `i32` to an `f64`, write `points as f64`.

## Structs and enums

A `struct` holds several values together. An `enum` is one of several things, and each of them can carry a value.

```rust
import "std/io"

struct Player {
    name: str,
    points: i32 = 0,
}

enum Outcome {
    Win(i32),
    Draw,
    Loss,
}

fn points_for(outcome: Outcome) -> i32 {
    match outcome {
        Outcome.Win(margin) => {
            if margin >= 10 {
                return 4
            }
            return 3
        }
        Outcome.Draw => return 1,
        Outcome.Loss => return 0,
    }
}

impl Player {
    fn is_beginner(self) -> bool {
        return self.points < 10
    }
}

fn main() {
    var ada = Player { name: "Ada" }
    for outcome in [Outcome.Win(12), Outcome.Draw, Outcome.Loss] {
        ada.points += points_for(outcome)
    }
    io.println(ada)
    io.println(ada.is_beginner())
}
```

```text
Player { name: Ada, points: 5 }
true
```

- `points: i32 = 0` gives the field a default, so `Player { name: "Ada" }` can leave it out.
- `match` looks at which variant it got. `Outcome.Win(margin)` also takes out the number inside.
- `impl Player` adds methods to the type. `self` is the value the method is called on.
- `println` can print a struct without any help from you.

A `match` has to cover every variant. This one forgets `Amber`:

```rust,error
enum Light {
    Red,
    Amber,
    Green,
}

fn may_go(light: Light) -> bool {
    match light {
        Light.Red => return false,
        Light.Green => return true,
    }
}

fn main() {
    may_go(Light.Red)
}
```

```text
main.aster:8:5: error: non-exhaustive match on Light: missing variant "Amber"
 8 |     match light {
   |     ^~~~~~~~~~~~~
```

So when you add a variant to an enum later, the compiler lists every `match` that has to deal with it.
