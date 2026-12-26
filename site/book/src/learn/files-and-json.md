# Files, JSON and other programs

*Real programs*

## Arguments

`os.args()` gives the words after the program's name. The first element is the program itself.

```rust
import "std/io"
import "std/os"
import "std/text"

fn main() -> i32 {
    let args = os.args()
    if args.len() < 2 {
        io.eprintln("usage: hello <name>...")
        return 1
    }
    for i in 1..args.len() {
        io.println(text.format("Hello, {}!", [args[i]]))
    }
    return 0
}
```

With `aster run`, your program's arguments go after `--`:

```sh
aster run -- Ada Grace
```

```text
Hello, Ada!
Hello, Grace!
```

`main` can return a number, which is the program's exit code: 0 means that all went well. `eprintln` writes to the standard error, so a message doesn't end up in a file that the output goes to. `os.env("HOME")` reads an environment variable and returns an `Option`.

## Reading and writing files

Everything in `std/fs` that can fail returns a `Result`, so you can pass the error on with `?`:

```rust
import "std/fs"
import "std/io"
import "std/text"

fn count_lines(path: str) -> Result<usize, fs.Error> {
    let content = fs.read_file(path)?
    return Result.Ok(text.lines(content).len())
}

fn save_and_count() -> Result<usize, fs.Error> {
    fs.write_file("notes.txt", "buy milk\ncall Ada\n")?
    fs.append_file("notes.txt", "feed the cat\n")?
    return count_lines("notes.txt")
}

fn main() {
    io.println(save_and_count())
    io.println(count_lines("missing.txt"))
}
```

```text
Ok(3)
Err(open: No such file or directory)
```

These functions hold a whole file in memory. For a large one, `fs.open` gives a `File` that you read in pieces, and it closes when it is dropped. `std/fs` also has folders and paths, such as `fs.read_dir("src")` and `fs.join(["src", name])`.

## JSON

This program keeps a list of players in `players.json`:

```rust
import "std/core"
import "std/io"
import "std/json"
import "std/vec"

struct Player {
    name: str,
    points: i64,
    team: Option<str>,
}

impl core.Encode for Player {}

fn read_players(saved: str) -> Result<vec.Vec<Player>, json.Error> {
    let doc = json.parse(saved)?
    var players = vec.Vec<Player>.new()
    match doc {
        json.Value.Array(items) => {
            for item in items {
                players.push(Player {
                    name: item["name"].as_str().unwrap_or("nobody"),
                    points: item["points"].as_i64().unwrap_or(0),
                    team: item["team"].as_str(),
                })
            }
        }
        _ => {}
    }
    return Result.Ok(players)
}

fn main() {
    var players = vec.Vec<Player>.new()
    players.push(Player { name: "Ada", points: 42, team: Option.Some("Analysts") })
    players.push(Player { name: "Grace", points: 17, team: Option.None })

    let saved = json.encode(players)
    io.println(saved)

    match read_players(saved) {
        Result.Ok(again) => io.println(again[1]),
        Result.Err(error) => io.println(error),
    }
    match read_players("[{\"name\": }]") {
        Result.Ok(again) => io.println(again.len()),
        Result.Err(error) => io.println(error),
    }
}
```

```text
[{"name":"Ada","points":42,"team":"Analysts"},{"name":"Grace","points":17,"team":null}]
Player { name: Grace, points: 17, team: None }
line 1, column 11: expected a value
```

- **Writing** needs `impl core.Encode for Player {}`. It has no methods, because the compiler writes them. You have to ask for it, since it shows all the fields, private ones too.
- **Reading** gives a `json.Value`, an enum with a variant for each kind of JSON. `as_str()` and `as_i64()` return an `Option`, which is `None` if the value is of another kind.
- `item["name"]` panics if there is no such member. When it may be missing, use `item.get("name")`, which returns an `Option`.

## Running another program

`os.Command` starts a program and collects what it prints:

```rust
import "std/io"
import "std/os"
import "std/text"

fn first_line(program: str, args: Slice<str>) -> Result<str, os.Error> {
    var command = os.Command.new(program)
    command.args(args)
    let output = command.output()?
    return Result.Ok(text.lines(output.stdout)[0])
}

fn main() {
    io.println(first_line("echo", ["hello", "from echo"]))
    io.println(first_line("no-such-program", []))
}
```

```text
Ok(hello from echo)
Err(run: No such file or directory)
```

The program gets its arguments exactly as you give them. No shell reads them, so spaces and quotes need no care. `output.exit.is_ok()` says whether the program ended well, and `command.timeout_ms(5000)` stops it after five seconds.

**Try it:** make the first program of this page read a file name from its arguments and print how many lines the file has.
