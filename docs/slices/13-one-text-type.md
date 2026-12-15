# Slice 13 (proposed): one text type

**Status: built.** It changes `str` and `std/string` from [slice 12](12-vec-and-string.md), and comes before [slice 14](14-loops-and-map.md),
whose maps use `str` keys.

## Goal

Aster has two text types today. `str` points at text that something else owns, so it comes with rules: a plain `str` parameter cannot be kept,
`sink s: str` accepts only text that lasts, and text from `name.as_str()` is borrowed. `String` owns its text.

After this slice there is one text type, as in Go, Java, C# and Swift:

- **`str` is text.** It can be stored in variables, structs and containers, returned, sent to threads and used as a map key. It never changes.
- **`string.Builder` puts text together,** like Go's `strings.Builder` and Java's `StringBuilder`, and `to_str()` gives the result.

```rust
import "std/io"
import "std/string"

struct Person { name: str, city: str }

fn greeting(p: Person) -> str {
    var b = string.Builder.new()
    b.push("Hello, ")
    b.push(p.name)
    b.push_i64(42)
    return b.to_str()
}

fn main() -> i32 {
    let line = io.read_line()?          // Option<str>
    let p = Person { name: line, city: "Turin" }
    io.println(greeting(p))
    return 0
}
```

## How `str` works without a garbage collector

Text never changes, so it is safe to share. Each piece of text made while the program runs keeps a count of the values that point at it, and is freed
when the count reaches zero. Swift's strings and Rust's `Rc<str>` work this way.

- **A `str` is a pointer, a length and the shared block,** three machine words instead of two. Literals and constants have no block and no count:
  they last as long as the program.
- **Copying is implicit,** as for numbers: `let b = a` and storing `a` in a struct add one to the count instead of copying text. Dropping a `str`
  takes one off.
- **A plain parameter changes no count.** The caller keeps its text alive for the call, so `fn print(s: str)` costs what it does today.
- **Counts are atomic,** so text can be shared between threads. An atomic add costs a few nanoseconds, and only when text made at run time is copied
  or dropped.
- **Text cannot form cycles,** since it contains no pointers, so nothing can leak.

Later, a slice of text (`s[a..b]`) can share the block too, without copying. As in Go, a small slice then keeps the whole block alive.

## `std/string`

| | |
| :--- | :--- |
| `Builder.new()`, `with_capacity(n)` | |
| `push(s: str)`, `push_i64`, `push_u64`, `push_f64`, `push_bool` | |
| `len`, `is_empty`, `clear` | |
| `to_str() -> str` | a copy of the text so far. The builder can go on |

`String` is removed. `std/io.read_line` returns `Option<str>`.

## What changes for programs

- **Removed rules:** borrowed text, and the errors that say to write `sink` or copy into a `String`. `sink s: str` is still allowed and means what it
  means for any type.
- **`@copy` structs cannot contain `str`,** because copying one now changes a count. Such a struct stops being `@copy`, and is then moved, not
  copied. No example in the repository had one.
- **View accessors return only `Slice<T>`.** A method that gives text returns a `str`, which is simply shared.
- **`p.as_str(n)` on a `Ptr<u8>` stays, inside `unsafe`.** It makes a `str` with no block, so the memory must last as long as the text is used.
- **Passing text to C:** C functions expect a zero byte after the text. Text from literals and from `to_str()` has one. Once slices of text exist, a
  slice is copied before it is passed to C.

## Alternatives considered

| | For | Against |
| :--- | :--- | :--- |
| Keep two types (today, and Rust, C++) | no counts | rules to learn; maps with text keys copy text to look it up |
| Copy the text whenever a `str` is stored | no counts, simple | storing a long text in a few places copies it each time |
| A garbage collector (Go, Java, C#) | no counts on copies | pauses, a runtime, and destruction is no longer predictable, which the language promises |
| Counted, unchanging text (Swift) | one type, cheap copies | a count to update; `str` grows by one word |

## Left out

- Slicing text (`s[a..b]`), splitting, searching and `a + b`. With shared blocks they are easy to add next.
- Counting for other types (`Rc<T>`). Only text is counted, because only text is unchanging.

## Order of work

1. Runtime: the block, counting, and a `str` of three words; literals unchanged in behaviour.
2. Compiler: copy and drop for `str` everywhere values are copied and dropped, also inside generic code (`T` may be `str`); keep plain parameters free.
3. Remove the borrowed-text rules and `String`; add `Builder`; switch `read_line`.
4. Update the examples, SPEC (sections 3.2, 4.6, 5), README and std/README.

## Results

- 100 million copies of a stored `str` cost nothing measurable for a literal. For text made at run time they take 1.7 s, about 17 ns
  per copy and drop, almost all of it the atomic count. Before this slice such text could not be stored at all.
- A program that copies, replaces and drops text 100 times has no leaks (`leaks`, debug and release). Eight threads copying the same
  text pass the address and thread sanitizers.

## Done when

- The program at the top runs and frees everything (address sanitizer and `leaks`), also when a `str` is stored in a `Vec`, a struct, an enum, an
  `Option`, sent to a thread, and dropped on `break`, `return`, `?` and a panic-free early exit.
- A program that copies text between threads passes the thread sanitizer.
- The removed errors are gone from the tests, and new tests cover `@copy` structs with a `str` field.
- A benchmark of printing and copying short text is no more than 10% slower than today.
