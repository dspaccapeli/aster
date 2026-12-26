# Collections and closures

*Minutes 22–26*

## `Vec` and closures

`Vec<T>` is a list that can grow. A literal such as `[8, 3, 12]` only lends its elements to the line it is in, and `vec.from` makes a `Vec` that you can keep.

A *closure* is a function without a name, written where it is used: `|n| n > 6`. If it uses a variable from around it, it lists that variable in square brackets first.

```rust
import "std/io"
import "std/vec"

fn keep(numbers: Slice<i32>, wanted: fn(i32) -> bool) -> vec.Vec<i32> {
    var kept = vec.Vec<i32>.new()
    for n in numbers {
        if wanted(n) {
            kept.push(n)
        }
    }
    return kept
}

fn main() {
    var numbers = vec.from([8, 3, 12])
    numbers.push(5)
    numbers.sort()

    let limit = 6
    let large = keep(numbers.as_slice(), [limit] |n| n > limit)
    for n in large {
        io.println(n)
    }
}
```

```text
8
12
```

- `wanted: fn(i32) -> bool` is a parameter that takes a function.
- `[limit]` borrows `limit` while `keep` runs. To give a closure a variable to keep, write `[sink limit]`. You need that when the closure outlives the call, as on the next page.
- `as_slice()` lends the elements of a `Vec` to a function that takes a `Slice`.

## `Map`

`Map<K, V>` finds a value by its key:

```rust
import "std/io"
import "std/map"

fn main() {
    var ages = map.Map<str, i32>.new()
    ages.insert("Ada", 36)
    ages.insert("Grace", 85)

    ages["Ada"] += 1
    io.println(ages["Ada"])
    io.println(ages.get("Linus"))
    io.println(ages.remove("Grace"))
    io.println(ages.contains("Grace"))
}
```

```text
37
None
true
false
```

`ages["Linus"]` would panic, because there is no such key. Only `insert` and `update` add one. `remove` says whether the key was there.

## A word counter

With a `Map`, a `Vec` and a few closures you can count the words of a text:

```rust
import "std/core"
import "std/io"
import "std/map"
import "std/text"
import "std/vec"

struct Count {
    word: str,
    times: i32,
}

fn count_words(lines: Slice<str>) -> vec.Vec<Count> {
    var times = map.Map<str, i32>.new()
    for line in lines {
        for word in text.split(line, " ") {
            if word != "" {
                times.update(word, || 1, |n| { n += 1 })
            }
        }
    }

    var counts = vec.Vec<Count>.new()
    for entry in times {
        counts.push(Count { word: entry.key, times: entry.value })
    }
    counts.sort_by(|a, b| b.times.cmp(a.times))
    return counts
}

fn main() {
    var lines = vec.Vec<str>.new()
    while true {
        match io.read_line() {
            Option.Some(line) => lines.push(line),
            Option.None => break,
        }
    }
    for count in count_words(lines.as_slice()) {
        io.println(text.format("{} {}", [core.to_str(count.times), count.word]))
    }
}
```

Save some text as `pets.txt`:

```text,input
the cat and the dog
and the bird
```

Then run `aster run < pets.txt`:

```text
3 the
2 and
1 cat
1 dog
1 bird
```

- `times.update(word, || 1, |n| { n += 1 })` puts in 1 for a new word, and otherwise adds 1 to the number that is there.
- `sort_by` takes a closure that compares two elements. Comparing `b` with `a` puts the largest count first. Words with the same count stay in the order in which they were found.
- `text.format` replaces each `{}` with the next text from the list, and `core.to_str` turns a number into text.

**Try it:** count `The` and `the` as one word, or print only the words that occur more than once.
