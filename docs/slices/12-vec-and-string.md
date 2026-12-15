# Slice 12: `Vec<T>` and `String`

**Status: built.** [Slice 13](13-one-text-type.md) later replaced `String` with `string.Builder` and borrowed text with shared text. What differs from the design below:

- A named accessor returns only views (`str`, `Slice<T>`), not places.
- `str` still satisfies a `Clone` bound. Instead, borrowed text cannot be passed for a type parameter with that bound, so `Vec<str>` can
  be cloned.
- `p.as_str(n)` and `p.as_slice(n)` can also be passed to a call, not only returned from an accessor.
- `p.as_str(n)` requires a zero byte after the text, since C functions take a `str` as a C string. `String` keeps one.
- `String` and `Vec` implement `Eq` and `Clone`, so structs that hold them can derive both. `String` also has `push_u64`, `Debug` and an unsafe `push_byte`.

The rest is the design as written before the work. It replaces sections 1-3 of [slice 10](10-generic-structs-and-containers.md), whose generic structs and
`borrow [i]` accessors have since been built, as one compiled copy per type argument rather than one shared copy. `Map` stays
in slice 10.

## Goal

This program should work, without leaks and without `unsafe`:

```rust
import "std/io"
import "std/vec"
import "std/string"

struct Person { name: string.String, scores: vec.Vec<i32> }

fn main() -> i32 {
    var people = vec.Vec<Person>.new()
    var name = string.String.from("Ada")
    name.push(" Lovelace")
    people.push(Person { name: name, scores: vec.Vec<i32>.new() })
    people[0].scores.push(42)
    io.println(people[0].name.as_str())
    return people[0].scores[0]
}
```

`Vec` and `String` are ordinary library types. The compiler knows nothing about either name.

## What worked before

Tried with a `Vec<T>` of about 35 lines, in one package:

| | Result |
| :--- | :--- |
| `push`, `pop`, `v[i]`, `v[i] = x`, `v[i].field += 1`, `f(inout v[i])` | works |
| Elements with `Drop`, `Vec<Vec<R>>`, `Option<Vec<R>>` | works, each element dropped once |
| Methods taking closures, such as `v.each(\|x\| ...)` | works |
| Changing `v` while `v[0]` is being passed | rejected, as it should be |
| A struct with a `Vec<i32>` field | **fails**: `unknown type "T"`, `duplicate method "new"` |
| `impl<T: Eq> Vec<T>` | the bound is ignored, so using `Vec<R>` at all fails if `R` has no `eq` |
| Using `Vec` from another package | **fails**: generic structs are not exported, and `lib.Vec<i32>.new()` does not parse |
| Passing a `Vec<i32>` as a `Slice<i32>` | not possible |
| A generic function taking `Vec<T>` | not possible |

## The main problem: text

`str` is a pointer and a length, and it can be copied, stored and returned freely. That is safe today only because every `str` points
at text in the program itself, which lives forever. A `String` frees its text, so a `str` made from one can dangle:

```rust
fn keep(n: str) -> Label { return Label { text: n } }   // accepted today
let l = keep(name.as_str())
name.push("...")                                        // may move the text; l.text now points at freed memory
```

**Proposal: give `str` parameters the meaning their mode already has.** For every type that is not `@copy`, a plain parameter is borrowed for the
call and a `sink` parameter is yours to keep. Do the same for `str`:

| | `n: str` | `sink n: str` |
| :--- | :--- | :--- |
| Read it, compare it, pass it on as a plain argument | yes | yes |
| Store it, return it, put it in a variable, pass it as `sink` | no | yes |
| What a caller may pass | any text, including `name.as_str()` | text that lives forever: literals, constants, `str` fields |

So `keep` above must say `sink n: str`, and then `keep("Ada")` works and `keep(name.as_str())` is rejected. A `str` in a variable, field, `Vec<str>` or
return value always lives forever, so no lifetimes are needed. To keep text of any origin, use `String`.

One consequence: `clone()` on a borrowed `str` would turn it into one that lives forever. `str` therefore stops satisfying a `Clone`
bound; `@derive(Clone)` on a struct with a `str` field keeps working.

Alternatives considered:

- **Treat `str` like `Slice<T>`:** never stored or returned. Simpler to state, but then `struct P { name: str }` and `fn name() -> str` stop working and
  every literal kept in a struct needs an allocation.
- **Reference-counted text, as in Swift:** `str` could be stored anywhere. But copying would no longer be a plain memory copy, which the language and the code generator
  rely on, and every copy would cost an atomic operation.
- **A second view type next to `str`:** nothing breaks, but every function taking text must choose between two types.

## Language changes

**1. Named accessors.** Today `borrow` only defines `[i]`. Allow a name, with a result that is either a place or a view:

```rust
borrow as_str(self) -> str { ... }
borrow as_slice(self) -> Slice<T> { ... }
```

The result can be used or passed as a plain argument, never kept. Its container cannot be changed or moved until the end of
the statement, with the same check `?` and `v[i]` use. `make().as_str()` is fine: temporaries already live until the end of
their statement.

**2. Building a view in `unsafe` code.** `p.as_slice(n)` on a `Ptr<T>`, and `p.as_str(n)` on a `Ptr<u8>`, allowed only as the result of a `borrow` accessor.

**3. Bounds on `impl` blocks count.** `impl<T: Eq> Vec<T> { fn contains(...) }` applies only when `T` has `Eq`. Otherwise the method does not exist, and calling it says which
trait is missing.

**4. Generic structs across packages.**

- Export the source of a `pub` generic struct and its `impl` blocks in the `.iface` file. The format has a field for this; nothing fills it.
- Parse `pkg.Vec<i32>` in expressions.
- `Vec<i32>` must be the same type everywhere. Today an instance belongs to the package that mentions it, so a `Vec<i32>` returned by one package would not match another's.
  It should belong to the package that declares `Vec`, with each package compiling its own private copy of the methods.
- Names in a method body mean what they mean in the declaring package. First version: a body can use its own type, built-in names and `pub` items of its package and
  that package's imports. Anything else is an error where the struct is declared, not where it is used.

**5. Bugs to fix first.**

- The struct field failure above: implementations cloned for an instance are registered a second time, without their type arguments.
- `ptr_alloc(n)` and `realloc(n)` multiply without checking for overflow. A huge `n` allocates a tiny block and later writes land outside it. They should
  panic, or `Vec.with_capacity` would break memory safety from safe code.
- An out-of-bounds `v[i]` reports the line of the `panic` inside `Vec`. It should report the caller's.

## Library

`std/vec`:

| | |
| :--- | :--- |
| `Vec<T>.new()`, `Vec<T>.with_capacity(n)` | an empty vector does not allocate |
| `len`, `is_empty`, `capacity`, `reserve(n)`, `clear`, `truncate(n)` | |
| `push(sink x)`, `pop() -> Option<T>`, `insert(i, sink x)`, `remove(i) -> T`, `swap(i, j)` | |
| `v[i]`, `as_slice()` | `v[i]` panics if out of bounds |
| `contains(x)`, `index_of(x) -> Option<usize>` | need `T: Eq` |
| `extend(xs: Slice<T>)`, `clone()` | need `T: Clone` |

`std/string`, a struct around a `Vec<u8>`:

| | |
| :--- | :--- |
| `String.new()`, `String.from(s: str)` | `from` copies |
| `push(s: str)`, `push_i64(n)`, `push_f64(x)`, `push_bool(b)`, `clear` | only whole `str`s go in, so the content stays valid UTF-8 |
| `len`, `is_empty`, `as_str()`, `clone()`, `eq` | `len` counts bytes, like `str` |

`std/io` gains `read_line() -> Option<String>`, which returns `None` at the end of the input.

## Left out

- `a + b` on text and automatic conversion from `String` to `str`. Both can be added later without breaking programs.
- `for x in v`, slicing (`s[a..b]`), splitting and searching text, `Map`.
- Generic *functions* over `Vec<T>`, such as `fn first<T>(v: Vec<T>)`. Generic functions are compiled once and generic structs once per type, and connecting
  the two is a slice of its own. Methods and `Slice<T>` parameters cover most uses.

## Order of work

Each step leaves every test passing.

1. The three bugs, and bounds on `impl` blocks.
2. Generic structs across packages. This is the largest step.
3. Borrowed `str` parameters. Breaks programs that keep a plain `str` parameter; the error says to write `sink`.
4. Named accessors and views.
5. `std/vec`, then `std/string`, then `read_line`.

## Done when

- The program at the top runs, and prints and returns the right things.
- Every method is tested with `i32` and with a type that records its drops, plain and under the address sanitizer.
- `Vec<i32>` passes between three packages, and a changed `Vec` rebuilds its users.
- These are compile errors: keeping `as_str()` or `as_slice()` in a variable, field or return value; changing a container while a view of it is in use; storing a plain `str`
  parameter; calling `contains` on elements without `Eq`.
- An oversized `with_capacity` panics.
