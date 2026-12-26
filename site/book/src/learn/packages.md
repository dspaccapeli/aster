# Packages

*Real programs*

A longer program is easier to follow in parts. In Aster, a part is a *package*: a folder with `.aster` files in it. Your `main.aster` is in a package already, the one in the project's own folder.

## A second package

Make a folder `money` in your project, with the file `money/money.aster`:

    hello/
      aster.pkg
      main.aster
      money/
        money.aster

Put this in it:

```rust,file=money/money.aster
import "std/core"
import "std/text"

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

`main.aster` imports it by the name of its folder:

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

- `pub` lets other packages use something. Without it, a name is for its own package only, as `two_digits` is.
- An import is the path from the folder with `aster.pkg` in it, and the last part of the path is the name you use. A package in `shop/cart` is `import "shop/cart"`, and then `cart.total()`.
- All the files in one folder are one package. They see each other's names without an import, also the ones that are not `pub`.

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
