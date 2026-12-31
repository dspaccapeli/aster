# Numbers, constants and text

*Real programs*

## Kinds of numbers

| Type | Holds |
| :--- | :--- |
| `i8`, `i16`, `i32`, `i64` | whole numbers of 8 to 64 bits, also negative ones |
| `u8`, `u16`, `u32`, `u64` | the same without negative ones |
| `usize`, `isize` | whole numbers as large as an address. Lengths and positions are `usize` |
| `f32`, `f64` | numbers with a fraction |

A number that you write is an `i32`, or an `f64` if it has a fraction. Where another type is expected, it takes that one: `let total: i64 = 0`.

```rust
import "std/io"

fn main() {
    let million = 1_000_000
    io.println(million + 0xFF + 0b1010)
    io.println(7 / 2)
    io.println(-7 / 2)
    io.println(7.0 / 2.0)

    let small: u8 = 200
    io.println(small.checked_add(100))
    io.println(small.wrapping_add(100))
}
```

```text
1000265
3
-3
3.5
None
44
```

- `_` makes long numbers easier to read. `0x` starts a hexadecimal number, `0b` a binary one and `0o` an octal one.
- Dividing whole numbers drops the fraction. Dividing one by zero panics.
- A `u8` ends at 255, so `small + 100` would panic. `checked_add` returns an `Option` instead, and `wrapping_add` starts again from 0. There are `sub` and `mul` versions of both.
- For single bits there are `&`, `|`, `^`, `<<`, `>>`, and unary `^x` to invert every bit. Bitwise operators bind tighter than `==`, so `n & 1 == 0` needs no parentheses.

## Constants

`const` names a value that the compiler computes before the program runs. A constant can hold a number, a `bool`, a `str`, or a struct or enum made of those, built from literals, operators, casts, and other constants.

```rust
import "std/io"

const HEADER_BYTES: usize = 16
const MAX_ITEMS = 4
const BUFFER_SIZE: usize = HEADER_BYTES + (MAX_ITEMS as usize) * 8

enum Level {
    Low,
    Medium,
    High,
}

const HIGH_CODE = Level.High as i32

fn label(code: i32) -> str {
    const LOW_CODE = Level.Low as i32
    match code {
        LOW_CODE => return "low",
        HIGH_CODE => return "high",
        _ => return "other",
    }
}

fn main() {
    io.println(BUFFER_SIZE)
    io.println(label(0))
    io.println(label(2))
}
```

```text
48
low
high
```

- **Unlike a literal, a constant has a fixed type.** `const MAX_ITEMS = 4` is an `i32`, so write `const HEADER_BYTES: usize = 16` when you want a `usize`. A constant whose value doesn't fit its type is a compile error.
- **Top-level or local.** Outside functions, a constant can be `pub const` (other packages use it as `pkg.NAME`), and top-level constants can refer to each other in any order. Inside a function or block, `const` is local to that block (with no `pub`), can be used in `match` patterns, and can be used inside closures without listing it in `[...]`.
- **Compile-time only.** A `const` can't read a `let`, `var`, or function parameter. Default values on struct fields (`points: i32 = 0`) follow the same rules: `level: Level = Level.Low` and `name: Option<str> = Option.None` work, but a function call does not.

When constants have to fit together, `const assert` says so, and the program doesn't compile if they stop doing so:

```rust,error
const SLOTS = 48
const assert(SLOTS & (SLOTS - 1) == 0, "SLOTS must be a power of two")

fn main() {}
```

```text
main.aster:2:1: error: compile-time assertion failed: SLOTS must be a power of two
 2 | const assert(SLOTS & (SLOTS - 1) == 0, "SLOTS must be a power of two")
   | ^~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~
```

The condition and the message, which you can leave out, follow the rules of constants. An assertion can stand wherever a `const` can, also inside a function, and nothing of it is left in the program.

## From one type to another

`as` changes the type of a number. It never panics. If the number doesn't fit, only a part of it is left:

```rust
import "std/io"

enum Color {
    Red,
    Green,
    Blue,
}

fn main() {
    let large = 300
    let negative = -1
    io.println(3.99 as i32)
    io.println(large as u8)
    io.println(negative as u32)
    io.println(Color.Blue as i32)
}
```

```text
3
44
4294967295
2
```

So when a number comes from outside, compare it before you make it smaller: `if n >= 0 && n <= 255`.

An `enum` whose variants carry no values can also be cast to an integer with `as`, giving its position starting from `0`. You can't cast an integer back to an enum, because not every number is a valid variant; write a `match` instead.

## Text is bytes

A `str` holds text as UTF-8, and its length is in bytes. An English letter takes one byte, and other characters take two to four.

```rust
import "std/io"

fn count_vowels(s: str) -> i32 {
    var count = 0
    for i in 0..s.len() {
        match s[i] {
            'a' | 'e' | 'i' | 'o' | 'u' => count += 1,
            _ => {}
        }
    }
    return count
}

fn main() {
    let title = "The Analytical Engine"
    io.println(title.len())
    io.println(title[4..14])
    io.println(count_vowels(title))
    io.println("café".len())
    io.println("\"tea\"\tand\ncake")
}
```

```text
21
Analytical
6
5
"tea"	and
cake
```

- `title[4..14]` is the text from byte 4 up to byte 14, without byte 14. A position past the end panics.
- `s[i]` is one byte, a `u8`. In single quotes, `'a'` is the number of that byte. There is no separate type for a character.
- `\n` is a new line, `\t` a tab, `\"` a quote and `\\` a backslash.

A `str` never changes. Whatever seems to change one makes a new one.

## Working with text

`std/text` finds, cuts and converts:

```rust
import "std/io"
import "std/text"

fn value_of(setting: str) -> Option<i64> {
    let equals = text.find(setting, "=")?
    let value = setting[equals + 1..setting.len()]
    return text.parse_i64(text.trim(value))
}

fn main() {
    io.println(value_of("width = 80"))
    io.println(value_of("width"))
    io.println(value_of("width = wide"))
    io.println(text.replace("a-b-c", "-", "+"))
    io.println(text.starts_with("main.aster", "main"))
}
```

```text
Some(80)
None
None
a+b+c
true
```

The `?` returns `None` from `value_of` if there is no `=`. The [standard library](../reference/std.md#stdtext) lists the other functions.

## Putting text together

There is no `+` for text. For a line with a few values in it, use `text.format`, as you did in the Primer. For text that you make piece by piece, use a `Builder`:

```rust
import "std/core"
import "std/io"

fn bars(numbers: Slice<i32>) -> str {
    var b = core.Builder.new()
    for n in numbers {
        for i in 0..n {
            b.push("#")
        }
        b.push(" ")
        b.push(n)
        b.push("\n")
    }
    return b.into_str()
}

fn main() {
    io.print(bars([3, 1, 5]))
}
```

```text
### 3
# 1
##### 5
```

`push` takes everything that `println` can print, and `into_str` gives you the text. `io.print` is `println` without the new line at the end.

**Try it:** write a function that turns a text around, and see what it does to `café`.
