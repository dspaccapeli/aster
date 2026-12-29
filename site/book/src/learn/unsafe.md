# Unsafe code

*Advanced*

Most programs never need this page. You need it to call C, or to write a type that manages memory in a way that `Vec`, `Map` and `Option` can't.

## What `unsafe` means

Some operations are right only if you use them right, and the compiler can't check that. You can use them only inside `unsafe { }`:

- reading, writing and freeing memory through a `Ptr<T>`
- calling a C function
- calling a function that is marked `unsafe fn`

`unsafe` turns nothing else off. Types, ownership and moves are checked inside the block like everywhere else. So it doesn't mean "wrong". It means that here, you are the one who checks.

## A safe type with unsafe code inside

The aim is to keep `unsafe` in a small place, behind functions that can't be used wrongly. `Numbers` holds a fixed number of `i32`s in memory that it allocates itself:

```rust
import "std/io"

struct Numbers {
    start: Ptr<i32>,
    len: usize,
}

impl Numbers {
    fn new(len: usize) -> Numbers {
        unsafe {
            let start = Ptr<i32>.alloc(len)
            for i in 0..len {
                start.add(i).write(0)
            }
            return Numbers { start: start, len: len }
        }
    }

    borrow [i: usize](self) -> i32 {
        if i >= self.len {
            panic("no such number")
        }
        unsafe {
            return self.start.add(i)
        }
    }
}

impl Drop for Numbers {
    fn drop(inout self) {
        unsafe {
            self.start.free()
        }
    }
}

fn main() {
    var numbers = Numbers.new(3)
    numbers[1] = 5
    numbers[1] += 2
    io.println(numbers[0])
    io.println(numbers[1])
    io.println(numbers[3])
}
```

```text
0
7
panic at main.aster:43: no such number
```

Each part keeps one promise:

- `new` fills the memory, because `alloc` gives you memory with anything in it.
- The accessor checks `i`, because a pointer doesn't know how much memory there is.
- `drop` frees the memory, because nobody else does. A `Numbers` moves and can't be copied by accident, so this happens once.

`main` can't break any of this, and it needs no `unsafe`. The fields are private to the package, so if something is wrong with the memory, the mistake is in this package.

`Ptr<T>` has a few more operations, such as `realloc`, and `take` for values that move. They are in the [specification](../reference/spec.md#36-typed-pointers-ptrt).

## An easier start

When a type owns one block of memory, build it on `core.Own<T>` instead of a `Ptr<T>`. It frees the memory by itself, and your type can go to other threads if its elements can. `Vec` is made that way. Your type still has to drop the elements, and to check positions.

## Finding mistakes

A mistake in `unsafe` code often shows up somewhere else, or not at all. Run your tests with the checks of the C compiler:

```sh
aster test --sanitizer=address      # memory that is freed, or past the end
aster test --sanitizer=undefined    # things that C leaves open
aster test --sanitizer=thread       # two threads in the same memory
```

A package with `unsafe` code has to be allowed to use it by [everyone who depends on it](dependencies.md#what-a-dependency-may-use). So if you can do without, your package is easier to trust.
