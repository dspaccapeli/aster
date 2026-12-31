# When things go wrong

*Minutes 14–18*

Aster has no exceptions and no null. A function that can fail says so in the type of its result, and the caller has to look before it gets the value.

## Something may be missing: `Option`

`Option<T>` is an enum with two variants: `Some(T)` holds a value, and `None` means that there is none.

```rust
import "std/io"

fn position(names: Slice<str>, wanted: str) -> Option<usize> {
    for i in 0..names.len() {
        if names[i] == wanted {
            return Option.Some(i)
        }
    }
    return Option.None
}

fn main() {
    match position(["Ada", "Grace", "Alan"], "Grace") {
        Option.Some(i) => io.println(i),
        Option.None => io.println("not here"),
    }
    io.println(position(["Ada"], "Linus"))
    io.println(position(["Ada"], "Linus").unwrap_or(0))
}
```

```text
1
None
0
```

`Slice<str>` is a borrowed list of texts: the function can read it but not keep it. `usize` is the type of lengths and positions. `unwrap_or(0)` gives the value, or 0 if there is none.

## Something may fail: `Result` and `?`

`Result<T, E>` is either `Ok(T)` or `Err(E)`, where `E` says what went wrong. An enum is a good type for that.

This program reads players from lines such as `Ada: 42`:

```rust
import "std/io"
import "std/text"

struct Player {
    name: str,
    points: i64,
}

enum ParseError {
    MissingColon,
    BadNumber(str),
}

fn parse_points(s: str) -> Result<i64, ParseError> {
    match text.parse_i64(text.trim(s)) {
        Option.Some(n) => return Result.Ok(n),
        Option.None => return Result.Err(ParseError.BadNumber(s)),
    }
}

fn parse_player(line: str) -> Result<Player, ParseError> {
    let parts = text.split(line, ":")
    if parts.len() != 2 {
        return Result.Err(ParseError.MissingColon)
    }
    let points = parse_points(parts[1])?
    return Result.Ok(Player { name: parts[0], points: points })
}

fn main() {
    for line in ["Ada: 42", "Grace 17", "Alan:lots"] {
        match parse_player(line) {
            Result.Ok(player) => io.println(player),
            Result.Err(error) => io.println(error),
        }
    }
}
```

```text
Player { name: Ada, points: 42 }
ParseError.MissingColon
ParseError.BadNumber(lots)
```

The `?` after `parse_points(parts[1])` is the short way to pass a failure on. If the result is `Ok`, the line goes on with the value inside. If it is `Err`, `parse_player` returns that error right there. `?` works on an `Option` too, in a function that returns an `Option`.

`?` needs both functions to have the same error type. `map_err` makes one error out of another, so a function can say in its own terms what went wrong:

```rust
import "std/fs"
import "std/io"
import "std/json"

enum ConfigError {
    Read(fs.Error),
    Parse(json.Error),
}

fn load(path: str) -> Result<json.Value, ConfigError> {
    let text = fs.read_file(path).map_err(|e| ConfigError.Read(e))?
    return json.parse(text).map_err(|e| ConfigError.Parse(e))
}

fn main() {
    match load("missing.json") {
        Result.Ok(_) => io.println("loaded"),
        Result.Err(error) => io.println(error),
    }
}
```

```text
ConfigError.Read(open: No such file or directory)
```

A function that has nothing to give when it works returns `Result<unit, E>`, and ends with `return Result.Ok(unit)`. `fs.remove` and `fs.mkdir` are such functions.

## A failure can't be overlooked

A call that gives a `Result` or an `Option` which nobody looks at is an error. Here nobody would notice that the file wasn't written:

```rust,error
import "std/fs"

fn main() {
    fs.write_file("notes.txt", "Buy milk")
}
```

```text
main.aster:4:5: error: this Result<usize, std/fs.Error> is not used, so a failure would go unnoticed: handle it, as with `?` or `match`, or write `_ = ...` to ignore it
 4 |     fs.write_file("notes.txt", "Buy milk")
   |     ^~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~
```

When you really don't care, say so with `_ = fs.write_file("notes.txt", "Buy milk")`.

## Leaving early: `let ... else`

Sometimes passing the failure on as it is isn't what you want: you need another error, or want to skip to the next item of a loop. `let ... else` takes the value out, and says what to do if there is none:

```rust
import "std/io"
import "std/text"

fn percent(s: str) -> Result<i64, str> {
    let Option.Some(n) = text.parse_i64(s) else {
        return Result.Err("not a number")
    }
    if n > 100 {
        return Result.Err("too large")
    }
    return Result.Ok(n)
}

fn main() {
    for s in ["40", "many", "400"] {
        io.println(percent(s))
    }
    var sum: i64 = 0
    for s in ["1", "two", "3"] {
        let Option.Some(n) = text.parse_i64(s) else { continue }
        sum += n
    }
    io.println(sum)
}
```

```text
Ok(40)
Err(not a number)
Err(too large)
4
```

After the `let`, `n` is there for the rest of the block. That is why the `else` block has to leave, with `return`, `break`, `continue` or a panic, and the compiler checks that it does. It works with the variants of any enum. When you need to know what the value was instead, such as the error in a `Result`, use a `match`.

You can see every place where a function may stop early, because each one has a `?`, a `return` or an `else` that leaves.

## Mistakes in the program: panics

A missing name in a file is something to expect. An index past the end of a list is a mistake in the program, and there the program stops with a *panic*:

```rust
import "std/io"
import "std/vec"

fn main() {
    let scores = vec.from([8, 3, 12])
    io.println(scores.get(7))
    io.println(scores[7])
}
```

```text
None
panic at main.aster:7: index out of bounds
```

Nothing catches a panic. Use the form that returns an `Option`, here `get`, wherever a value may be missing in normal use. Numbers follow the same idea: a sum that is too large for its type panics, and `a.checked_add(b)` returns an `Option`.

You can ask for a panic too, when you are sure that something can't happen:

| Write | What it does |
| :--- | :--- |
| `option.unwrap()` | gives the value inside, and panics if there is none |
| `option.expect("no players")` | the same, with a message of yours |
| `panic("no players")` | always panics |
| `todo("count the votes")` | stands for code you haven't written yet, and panics when the program gets there |

`unwrap` and `expect` work on a `Result` as well. They are handy in a first draft and in tests. In a finished program, each one is a place where it may stop.

`todo()` fits wherever a value is expected, so the rest of the program builds and can be tested. The compiler warns about each one and says which type goes there. A build with `--release` refuses it, so you can't ship one by accident.
