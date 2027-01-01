# Your first program

*Minutes 0–3*

[Install Aster](../install.md) if you haven't yet. Then create a project and run it:

```sh
aster init hello
cd hello
aster run
```

It prints a greeting and a number. The program is in `main.aster`:

```rust
import "std/io"

fn add(a: i32, b: i32) -> i32 {
    return a + b
}

fn main() {
    io.println("Hello from Aster!")
    io.println(add(2, 3))
}
```

```text
Hello from Aster!
5
```

- A program starts at `main`.
- `import "std/io"` makes the standard package for input and output available as `io`.
- A function says the type of each parameter, and after `->` the type of its result. Without `->`, it returns `unit` (nothing). An `i32` is a whole number of 32 bits.
- A line ends a statement, so there are no semicolons.
- `//` starts a line comment, and `/* ... */` is a block comment (which can be nested).

`aster run` compiled the program to native code before running it. When you only want to know whether a program is correct, `aster check` is faster.

For the rest of this tutorial, replace what is in `main.aster` with each new program and run it again.

**Try it:** change `add(2, 3)` to `add(2, "3")` and read what the compiler says.

## Saying what an argument is for

`add(2, 3)` gives the same result whichever number comes first. Often the order matters, and then a call can write the name of a parameter before its argument:

```rust
import "std/io"

fn price(tickets: i32, each: i32, discount: i32) -> i32 {
    return tickets * each - discount
}

fn main() {
    io.println(price(tickets: 2, each: 30, discount: 5))
    io.println(price(2, 30, discount: 5))
}
```

```text
55
55
```

You choose which arguments get a name. The compiler checks each one, so it finds two that are swapped:

```rust,error
import "std/io"

fn price(tickets: i32, each: i32, discount: i32) -> i32 {
    return tickets * each - discount
}

fn main() {
    io.println(price(2, discount: 5, each: 30))
}
```

```text
main.aster:8:25: error: argument 2 to "price" is for "each", not "discount": arguments are in the order of the parameters, also with names
 8 |     io.println(price(2, discount: 5, each: 30))
   |                         ^~~~~~~~
```

Without the names, this program would compile and print the wrong price. Arguments always stay in the order of the parameters, also when they have names.
