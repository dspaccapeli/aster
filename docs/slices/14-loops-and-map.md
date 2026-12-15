# Slice 14: `for x in v` and `Map<K, V>`

**Status: built.** What differs from the design below:

- `insert` returns nothing and `remove(k)` returns whether `k` was there, as in Go, instead of the old value. Giving back a
  value means moving it out of its entry, which is a partial move, and the language has none. `m[k]` or `get` read it first.
- Also fixed on the way: passing the same `@copy` value or `str` to two `sink` parameters (`m.insert(i, i)`) was rejected
  as aliasing, and a slice literal of text literals had to be put in a variable.
- `Vec<T>` gained `get(i) -> Option<T>` too, the counterpart of `Map.get` for an index that may be out of bounds.

It replaces section 4 of [slice 10](10-generic-structs-and-containers.md) and needs [slice 13](13-one-text-type.md), where `str` becomes the one text type.

## Goal

This program should count words, without leaks and without `unsafe`:

```rust
import "std/io"
import "std/map"
import "std/vec"

fn count(words: Slice<str>) -> map.Map<str, i32> {
    var counts = map.Map<str, i32>.new()
    for w in words {
        if !counts.contains(w) { counts.insert(w, 0) }
        counts[w] += 1
    }
    return counts
}

fn main() -> i32 {
    let counts = count(["the", "cat", "the", "dog"])
    for e in counts {
        io.print(e.key)
        io.println_i32(e.value)
    }
    return counts["the"]
}
```

## What works today

A trial `Map` of about 40 lines, with its own `Hash` trait, handles inserting, replacing, growing and looking up, from another package and with
text values. What is missing:

| | Result |
| :--- | :--- |
| `for x in v` | only ranges are accepted |
| `m[k]` with a key that is not `@copy` | **bug**: the generated C does not compile |
| `m[k]` giving the `value` field of an entry | an accessor can only return a `Ptr<T>`, and there is no way to point at a field |
| `impl<K: Eq + Hash, V>` | only one bound is allowed |
| A `Hash` trait for numbers, `str` and derived types | does not exist |

## `for x in v`

```rust
for x in v { ... }        // v is a Slice<T>, a Vec<T>, a Map<K, V>, ...
```

- **What can be looped over:** a `Slice<T>`, or any type with an accessor `borrow as_slice(self) -> Slice<T>`. `Vec` has one already. A type opts in by
  defining it, as it opts in to `v[i]`, and the compiler knows no library type by name.
- **What `x` is:** like a plain parameter. If `T` is `@copy` it is a copy. Otherwise it is borrowed: it can be read and passed on, but not moved or changed.
- **The container cannot be changed or moved inside the loop.** `for x in v { v.push(1) }` is an error, where C++ would read freed memory and Go would
  quietly loop over the old length. This is the check that `match` already makes for what it has matched.
- **The container is evaluated once.** A temporary, as in `for w in split(line)`, lives until the loop ends and is dropped on every way out, as for `match`.

To change elements, loop over the indexes: `for i in 0..v.len() { v[i] += 1 }`.

## `Map<K, V>`

`std/map`:

| | |
| :--- | :--- |
| `Map<K, V>.new()`, `len`, `is_empty`, `clear` | an empty map does not allocate |
| `insert(sink k, sink v)` | adds or replaces |
| `m[k]` | the value, to read or change. Panics if the key is missing |
| `contains(k)`, `remove(k) -> bool` | |
| `get(k) -> Option<V>` | a copy of the value; needs `V: Clone` |
| `for e in m` | `e.key` and `e.value`, read-only |
| `eq`, `clone` | if the keys and values have them |

- **`m[k] = v` does not add a key.** `m[k]` is a place that must already exist, as in Rust. Use `insert` to add one.
- **Order:** entries are stored one after another, with a separate table of positions. Looping is fast and follows insertion order, so a program prints the
  same thing on every run. `remove` is quick because the last entry takes the place of the removed one, which changes the order.

## Missing keys

Aster has no exceptions. A failure that a program expects is a value: `Option` or `Result`, handled with `match` or passed up with `?`. A panic is
for bugs: it prints where it happened and stops the program, like an index past the end of a `Vec`.

So a key that may be missing is looked up with `get(k) -> Option<V>` or `contains(k)`. `m[k]` is for keys the program knows are there, and is
what makes `m[k] += 1` possible. Python raises an error and Rust panics in the same case.

`get` copies the value, because an `Option` cannot hold a borrowed value. For a large value, use `contains` and then `m[k]`.

## Language changes

**1. An accessor can return a place of `self`,** without `unsafe`:

```rust
borrow [k: K](self) -> V { return self.entries[self.position(k)].value }
```

The returned expression must be a field or element reached from `self`. Returning a `Ptr<T>` keeps working.

**2. Several bounds on an `impl` block:** `impl<K: Eq + Hash, V>`. Generic functions still take one.

**3. A built-in trait `Hash`,** next to `Eq` and `Clone`:

```rust
trait Hash { fn hash(self) -> u64 }
```

- Integers, `bool` and `str` have it, and `@derive(Hash)` works if every field has it. Floats do not, because `NaN` is not equal to itself.
- Hashes depend on a random seed chosen when the program starts. Otherwise someone who picks a server's keys could make them all collide and slow it to a crawl.
  So a hash must not be saved or sent. The order of a map does not depend on it.
- A program that declares its own trait called `Hash` gets an error, as for `Eq`.

**4. Bug to fix first:** indexing with a key that is not `@copy`.

## Left out

- `for inout x in v`, and an index next to the element (`for i, x in v`).
- Looping over the characters of a `str`, and custom iterators that compute their elements.
- Sets: `Map<K, bool>` does for now.
- Sorting. It needs its own small design for how to pass the comparison.

## Order of work

Each step leaves every test passing.

1. The indexing bug, and accessors that return a place.
2. `for x in v`.
3. Several bounds, then `Hash` with `@derive`.
4. `Map`.

## Done when

- The program at the top runs, and prints and returns the right things.
- Loops over a slice, a `Vec`, a map and a temporary drop everything once, also with `break`, `continue`, `return` and `?` inside.
- These are compile errors: changing, moving or reassigning the container in its loop; moving `x` out of it; looping over a type without `as_slice`; an accessor returning
  a place that is not in `self`; `m[k]` with a key type that lacks `Hash`.
- `get` on a missing key gives `None`, and `m[k]` on one panics at the caller's line.
- A map is tested against a simple list with thousands of random inserts and removes, plain and under the address sanitizer, and with a key type whose hashes
  all collide.
