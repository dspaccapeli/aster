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
- A call can say which argument is for which parameter: `add(a: 2, b: 3)`. The names are optional. They help where the types don't tell two arguments apart, and the compiler checks them.
- A line ends a statement, so there are no semicolons.
- `//` starts a line comment, and `/* ... */` is a block comment (which can be nested).

`aster run` compiled the program to native code before running it. When you only want to know whether a program is correct, `aster check` is faster.

For the rest of this tutorial, replace what is in `main.aster` with each new program and run it again.

**Try it:** change `add(2, 3)` to `add(2, "3")` and read what the compiler says.
