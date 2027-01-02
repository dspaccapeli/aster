# Testing and building

*Real programs*

## Tests that make up their own input

A test with `test.eq` checks the cases that you thought of. `test.check` looks for the ones you didn't. You give it a rule that should always hold, and it tries the rule on many values.

This function returns the first word of a line:

```rust
fn first_word(line: str) -> str {
    var end: usize = 0
    while line[end] != ' ' {
        end += 1
    }
    return line[0..end]
}

fn main() {}
```

The first test passes. The second one says: whatever the line is, its first word is not longer than the line.

```rust,test
import "std/test"

@test
fn finds_the_first_word() {
    test.eq(first_word("the cat"), "the")
}

@test
fn is_never_longer_than_the_line() {
    test.check(1000, |g| {
        let line = g.text("ab ")
        return first_word(line).len() <= line.len()
    })
}
```

```text
PASS  hello :: finds_the_first_word
FAIL  hello :: is_never_longer_than_the_line
    test.check failed on run 1. The smallest values found:
      text ""
    panic at main.aster:3: index 0 out of bounds (len 0)
FAIL  1 passed, 1 failed
```

It found a line that `first_word` can't handle: the empty one. A line without a space goes wrong in the same way. The loop has to stop at the end of the line too: `while end < line.len() && line[end] != ' '`.

- `g.text("ab ")` makes a text out of these three characters. `g.between(1, 6)` makes a number from 1 to 6, and there are [some more](../reference/std.md#property-tests).
- When a value fails, `check` looks for a smaller one that fails too, because that is easier to understand.
- The values are the same on every run, so a test doesn't fail only now and then.

A good rule often has two sides: what you save and load again is the same as before, or a fast function gives the same result as a simple one.

## Running some of the tests

Results appear in package and test name order, even when tests finish out of order.

```sh
aster test ./...                  # every package
aster test ./... --filter=word    # only tests with "word" in their name
aster test -v                     # with what the tests print
aster test --timings              # show per-test and total durations
aster test --timeout=5s           # stop a test after 5 seconds, not 30
aster test --shrink-time=1m       # look longer for the smallest values that make a test.check fail
```

## Two kinds of builds

`aster build` puts the program in your project's folder, and you can run it from there or copy it somewhere else.

```sh
aster build                       # for you, while you work
aster build --release             # for the people who use it
aster build --release -o greet    # the same, with another name
```

| | `aster build` | `aster build --release` |
| :--- | :--- | :--- |
| The build | is as quick as possible | takes longer |
| The program | is slower, and easy to debug | is as fast as possible |

Both check the same things. An index out of bounds or a number that is too large panics in a release build as well.

Aster turns your program into C and has `clang` or `gcc` compile that, so one of them has to be on your computer. The people who use your program need neither. `--cc=gcc` chooses one.

## Useful while you work

| Command | What it does |
| :--- | :--- |
| `aster check` | finds errors without building, which is the fastest |
| `aster check ./... --tests` | the same for every package, with its tests |
| `aster build --timings` | shows where the time of a build goes |
| `aster run --sanitizer=address` | finds mistakes with memory in `unsafe` code and in C |
| `aster run --sanitizer=thread` | the same for threads |
| `aster check --json` | prints [JSON](../reference/json.md) for editors and other programs. `build`, `test`, `list` and `query` can do that too |
| `aster list` | shows the packages of a project, what they import, and what its [dependencies](dependencies.md#what-a-dependency-may-use) use |
| `aster doc std/vec` | shows what a package offers. `aster doc std/vec.Vec.push` shows one function. It works for your packages and dependencies too |
| `aster query references Vec.push` | shows where something is used. [More questions](../reference/json.md#aster-query): `symbol`, `exports` and `capabilities` |

Aster's own rules already prevent these mistakes, so you need the last two only if your program calls C or has `unsafe` code.

That was the second stage. The third one, [Advanced](closures-in-depth.md), is for when you write libraries or need C.
