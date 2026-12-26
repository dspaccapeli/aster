# Types that sort, compare and look up

*Real programs*

In the Primer you saw four traits that a type gets by itself. This page has the one that you write, order, and the cases where you replace one of the four.

## An order for your type: `Ord`

Nothing tells the compiler which of two versions comes first, so you say it, in `cmp`. The result is negative if `self` comes first, positive if `other` does, and 0 if they are equal.

```rust
import "std/core"
import "std/io"
import "std/vec"

struct Version {
    major: i32,
    minor: i32,
}

impl core.Ord for Version {
    fn cmp(self, other: Self) -> i32 {
        if self.major != other.major {
            return self.major.cmp(other.major)
        }
        return self.minor.cmp(other.minor)
    }
}

fn main() {
    var versions = vec.Vec<Version>.new()
    versions.push(Version { major: 1, minor: 10 })
    versions.push(Version { major: 2, minor: 0 })
    versions.push(Version { major: 1, minor: 9 })

    io.println(versions[0] < versions[1])
    versions.sort()
    for version in versions {
        io.println(version)
    }
}
```

```text
true
Version { major: 1, minor: 9 }
Version { major: 1, minor: 10 }
Version { major: 2, minor: 0 }
```

`<`, `<=`, `>` and `>=` use `cmp`, and so does `sort`. `Self` is the type that the `impl` is for.

`cmp` has to agree with `==`: it returns 0 exactly when the two are equal. Whole numbers, `bool` and `str` have an order already. `f64` and `f32` don't have this trait, because one of their values, "not a number", has no place in any order. You can still compare them with `<`. To sort by a fraction, use `sort_by` and compare it yourself.

If you only need an order once, you don't need the trait: `versions.sort_by(|a, b| a.minor.cmp(b.minor))`.

## Asking for more than one trait

A function can ask for several traits with `+`. `largest` compares its items and copies the one it returns:

```rust
import "std/core"
import "std/io"

fn largest<T: core.Ord + Clone>(items: Slice<T>) -> Option<T> {
    if items.len() == 0 {
        return Option.None
    }
    var best = items[0].clone()
    for item in items {
        if item > best {
            best = item.clone()
        }
    }
    return Option.Some(best)
}

fn main() {
    io.println(largest([3, 8, 5]))
    io.println(largest(["pear", "apple"]))
}
```

```text
Some(8)
Some(pear)
```

## Your own key for a `Map`

A type can be a key if it has `Eq` and `Hash`. A struct of numbers and texts has both without you writing anything, and it is the same key when all its fields are equal.

Sometimes that is not what you mean. Here two books are the same if they have the same number, however the title is written:

```rust
import "std/io"
import "std/map"

struct Book {
    number: i64,
    title: str,
}

impl Eq for Book {
    fn eq(self, other: Self) -> bool {
        return self.number == other.number
    }
}

impl Hash for Book {
    fn hash(self) -> u64 {
        return self.number.hash()
    }
}

fn main() {
    var copies = map.Map<Book, i32>.new()
    copies.insert(Book { number: 7, title: "Sketch of the Engine" }, 2)
    copies.insert(Book { number: 9, title: "Notes" }, 1)

    let wanted = Book { number: 7, title: "SKETCH OF THE ENGINE" }
    io.println(copies.contains(wanted))
    io.println(copies[wanted])
}
```

```text
true
2
```

When you write `Eq`, you have to write `Hash` too, if you need it. Two equal values must have the same hash, and the compiler can't know that for an `Eq` of yours.

**Try it:** give `Book` a `core.Ord` that sorts by title. Which rule of this page does it break, and how can you use `sort_by` instead?
