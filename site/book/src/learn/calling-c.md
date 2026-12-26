# Calling C

*Advanced*

Aster compiles to C, so it can call C functions directly. That also opens up libraries in Rust, Zig, C++ and Go, if they offer functions that C can call.

## A function that is there already

Say what the function looks like, and call it inside `unsafe`:

```rust
import "std/io"

extern "C" fn abs(n: i32) -> i32

fn distance(a: i32, b: i32) -> i32 {
    unsafe {
        return abs(a - b)
    }
}

fn main() {
    io.println(distance(3, 10))
}
```

```text
7
```

When you build, the C compiler compares your `extern "C"` line with the C header, so a wrong number of parameters is an error. What the C function does with them is your responsibility, and that is why the call is `unsafe`. A small safe function around it, like `distance`, means that the rest of your program doesn't have to think about it.

## Your own C files

Put `.c` and `.h` files beside your `.aster` files, and Aster compiles them too. This is `scan.h`:

```c,file=scan.h
#include <stdbool.h>
#include <stdint.h>

typedef struct {
    int32_t lowest;
    int32_t highest;
} Range;

Range widen(Range range, int32_t n);
int32_t count_wanted(int32_t from, int32_t to, bool (*wanted)(int32_t));
```

And this is `scan.c`:

```c,file=scan.c
#include "scan.h"

Range widen(Range range, int32_t n) {
    if (n < range.lowest) range.lowest = n;
    if (n > range.highest) range.highest = n;
    return range;
}

int32_t count_wanted(int32_t from, int32_t to, bool (*wanted)(int32_t)) {
    int32_t count = 0;
    for (int32_t n = from; n < to; n++) {
        if (wanted(n)) count++;
    }
    return count;
}
```

```rust
import "std/io"

@copy
struct Range {
    lowest: i32,
    highest: i32,
}

extern "C" fn widen(range: Range, n: i32) -> Range
extern "C" fn count_wanted(from: i32, to: i32, wanted: extern "C" fn(i32) -> bool) -> i32

fn is_even(n: i32) -> bool {
    return n % 2 == 0
}

fn main() {
    unsafe {
        io.println(widen(Range { lowest: 3, highest: 8 }, 12))
        io.println(count_wanted(0, 9, is_even))
    }
}
```

```text
Range { lowest: 3, highest: 12 }
5
```

- A `@copy` struct of numbers can go to C and back. The C side needs a type with the same name and the same fields.
- `extern "C" fn(i32) -> bool` is a C function pointer. The name of an Aster function fits there. A closure doesn't, because C has no place for the variables that it holds.

## What the types are called

| Aster | C |
| :--- | :--- |
| `i32`, `u8`, `f64`, … | `int32_t`, `uint8_t`, `double`, … |
| `usize` | `size_t` |
| `bool` | `bool` |
| `str` | `const char *` |
| `Ptr<T>` | `T *` |
| `Ptr<unit>` | `void *` |

C may read a `str` during the call. If it wants to keep the text, it has to copy it. For something that a C library gives you and takes back, such as an open database, keep the pointer in a struct of your own and call the library's closing function in its `drop`.

## Using a library

A library can come from three places:

| The library | What you do |
| :--- | :--- |
| Is C source | put the files beside your `.aster` files |
| Is installed on the computer | write `link = ["sqlite3"]` in `aster.pkg`. Aster finds the header and the library |
| Is ready-built, from Rust or another language | write `link = [{ name = "rx", path = "native" }]`, put a file such as `native/linux-amd64/librx.a` there for each platform, and the header beside your `.aster` files |

With the first and the third, the people who use your package don't have to install anything. The [specification](../reference/spec.md#72-calling-c) has the details, such as versions and choosing headers.

`link` goes above `[deps]`. A package that calls C has to be named in `allow_unsafe` by [everyone who uses it](dependencies.md#allow_unsafe).

That was the last page of the tutorial. The [specification](../reference/spec.md) has every rule, and [Principles and decisions](../reference/principles.md) says why Aster is the way it is.

If you got stuck somewhere, that is a mistake in this tutorial. Please [open an issue](https://github.com/dspaccapeli/aster/issues/new) that says where.
