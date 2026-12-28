# Describing data

*Minutes 3–8*

## Variables and control flow

`let` gives a value a name that stays as it is. `var` makes a variable that can change. `const` is for a value that is the same in the whole program.

```rust
import "std/io"

const PASS_MARK = 50

fn grade(points: i32) -> str {
    if points >= 90 {
        return "excellent"
    } else if points >= PASS_MARK {
        return "passed"
    } else {
        return "failed"
    }
}

fn average(a: i32, b: i32) -> f64 {
    return (a + b) as f64 / 2.0
}

fn main() {
    let name = "Ada"
    var points = 45
    points += 10
    io.println(name)
    io.println(grade(points))

    for round in 1..7 {
        if round % 2 == 0 || round == 5 {
            continue // even rounds and the fifth don't count
        }
        io.println(round)
    }
    io.println(average(3, 4))
}
```

```text
Ada
passed
1
3
3.5
```

- The compiler works out the types of `name` and `points` from their values.
- `1..7` counts from 1 up to 7, without the 7. `continue` goes on with the next round, and `break` leaves the loop. There is a `while` loop too.
- Every path through a function that returns a value has to end in `return`; there is no implicit return of the last line.
- `%` is the remainder of a division. `&&` means and, `||` means or, and `!` means not.
- Types never change by themselves. `(a + b) as f64` turns the sum into an `f64`, a number with a fraction, so that it can be divided by `2.0`.
- `const` is computed at compile time; [Numbers, constants and text](numbers-and-text.md#constants) covers its rules in full.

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

`match` works on numbers and texts as well. There you can't list every value, so `_` stands for all the others:

```rust
import "std/io"

fn is_yes(answer: str) -> bool {
    match answer {
        "y" | "yes" => return true,
        _ => return false,
    }
}

fn main() {
    io.println(is_yes("yes"))
    io.println(is_yes("maybe"))
}
```

```text
true
false
```
