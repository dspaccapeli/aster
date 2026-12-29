# Packages and project layout

*Real programs*

A longer program is easier to follow in parts. In Aster, a part is a *package*: a folder with `.aster` files in it. Your `main.aster` is in a package already, the one in the project's own folder.

## Project layout

`aster init hello` creates a project folder with `aster.pkg` at its root. As a project grows, it usually looks like this:

    hello/
      aster.pkg          # project root: name, dependencies, what they may use, link
      aster.lock         # checksums of fetched dependencies (from aster fetch)
      main.aster         # root package (runnable because it has fn main)
      main_test.aster    # tests for the root package
      money/             # subpackage: import "money"
        money.aster
        format.aster     # another file in the same package
        money_test.aster
      shop/
        cart/            # nested package: import "shop/cart"
          cart.aster
      vendor/            # optional: local copy of dependencies (from aster vendor)
      .aster-cache/      # build cache (ignored by git; safe to delete)

- **`aster.pkg` marks the root of the project.** Local imports start from the folder that holds it. For a one-off script you don't need one: `aster run script.aster` builds and runs a single file on its own.
- **One folder is one package.** All `.aster` files in the same folder share one namespace: they see each other's functions, types, and constants without an import, including private ones. File names don't affect how anything is named or imported, except `*_test.aster`, which is only compiled by `aster test`.
- **Programs and libraries.** Any package with `fn main()` can be built and run as a program. A package without `main` is a library for other packages to import. A single project can hold several programs — for example `cmd/server/` and `cmd/cli/` sharing packages in the same project — and you build or run one by naming its folder: `aster run cmd/server`.

## A second package

Make a folder `money` in your project, with two files: `money/money.aster` and `money/format.aster`:

    hello/
      aster.pkg
      main.aster
      money/
        money.aster
        format.aster

Put this in `money/money.aster`:

```rust,file=money/money.aster
pub const CURRENCY = "EUR"

pub struct Price {
    cents: i64,
}

pub fn price(euros: i64, cents: i64) -> Price {
    return Price { cents: euros * 100 + cents }
}

impl Price {
    pub fn times(self, count: i64) -> Price {
        return Price { cents: self.cents * count }
    }
}
```

And put the formatting in `money/format.aster`. Because both files are in `money/`, `format.aster` can use `Price` and its private `cents` field directly:

```rust,file=money/format.aster
import "std/core"
import "std/text"

impl core.Display for Price {
    fn write(self, inout b: core.Builder) {
        b.push(self.cents / 100)
        b.push(".")
        b.push(two_digits(self.cents % 100))
    }
}

fn two_digits(n: i64) -> str {
    if n < 10 {
        return text.format("0{}", [core.to_str(n)])
    }
    return core.to_str(n)
}
```

`main.aster` imports the package by the path of its folder:

```rust
import "money"
import "std/io"

fn main() {
    let ticket = money.price(12, 5)
    io.println(ticket)
    io.println(ticket.times(3))
    io.println(money.CURRENCY)
}
```

```text
12.05
36.15
EUR
```

- `pub` lets other packages use a function, type, trait, method, field, or constant. Without it, a name is for its own package only, as `two_digits` is.
- Imports are per file: `format.aster` imports `std/core` and `std/text`, while `money.aster` doesn't need them.

## Three kinds of imports

Every `import` is one of three kinds, and the last part of the path is the name you use in code:

| Import | Where Aster looks | Name in code |
| :--- | :--- | :--- |
| `import "std/io"` | the standard library shipped with `aster` | `io` |
| `import "shop/cart"` | the folder `shop/cart` inside your project (from `aster.pkg`) | `cart` |
| `import "@aster/task"` | an external package listed in `aster.pkg` | `task` |

External packages can have subpackages too: `import "@org/name/sub"` uses the `sub/` folder of `@org/name` and is available as `sub`.

`Option` and `Result` from `std/core` are available in every package without an import. Everything else in `std/core` — such as `Display`, `Ord`, `Builder`, `swap`, and `drop` — needs `import "std/core"`.

Two packages can each have a type with the same name, such as `a.Point` and `b.Point`. They are distinct types even if their fields are identical.

## Fields are private too

`Price` is `pub`, but its field `cents` is not, so only the package `money` can touch it:

```rust,error
import "money"
import "std/io"

fn main() {
    let ticket = money.price(12, 5)
    io.println(ticket.cents)
}
```

```text
main.aster:6:16: error: field "cents" of struct money.Price is private
 6 |     io.println(ticket.cents)
   |                ^~~~~~~~~~~~
```

Other packages can't write `money.Price { cents: 1205 }` either. Every price comes from a function in `money`, so that is the only place to look when one is wrong. If other packages may use a field, mark it: `pub cents: i64`.

## Two packages can't import each other

If `money` imports `shop`, then `shop` can't import `money`, not even through a third package. When two packages need each other, move what both of them use to a package of its own.

This is also why builds are fast. When you change what is inside a function, only its package is compiled again. The packages that import it are compiled again only if something changed that they can see, such as the parameters of a `pub` function.

## Tests beside the code

A package's tests are in its own folder, for example in `money/money_test.aster`. They belong to the package, so they can test `two_digits` although it is private.

```sh
aster test            # the package in this folder
aster test money      # the one in money
aster test ./...      # this one and all below it
```

**Try it:** add a function `plus` to `Price` that adds two prices, and a test for it.
