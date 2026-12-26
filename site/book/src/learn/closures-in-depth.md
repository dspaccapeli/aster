# Closures in depth

*Advanced*

In the Primer you passed closures to functions such as `sort_by`. This page is about writing functions that take closures, and about keeping a closure for later.

## Three kinds

The type of a closure says what a call does to the variables that the closure holds. The words are the ones you know from ownership:

| Type | A call | You can call it |
| :--- | :--- | :--- |
| `fn(i32) -> bool` | reads what the closure holds | any number of times, also from several threads |
| `inout fn(i32)` | may change it | any number of times, one call after another |
| `sink fn() -> str` | may give it away | once |

When you write a function that takes a closure, use `inout fn` unless you have a reason not to. It accepts the most closures: also one that only reads. With a plain `fn`, a caller can't add up a total:

```rust,error
fn each(numbers: Slice<i32>, action: fn(i32)) {
    for n in numbers {
        action(n)
    }
}

fn main() {
    var total = 0
    each([1, 2, 3], [total] |n| { total += n })
}
```

```text
main.aster:9:35: error: this closure is called as a `fn`, which only reads what it captured, but here it changes "total"; only an `inout fn` can
 9 |     each([1, 2, 3], [total] |n| { total += n })
   |                                   ^~~~~
```

With `action: inout fn(i32)` it compiles.

## A closure that you keep

A closure with `[total]` borrows, so it can't outlive the call it is written in. To return a closure or to store one, give it what it needs with `sink`:

```rust
import "std/io"

fn counter() -> inout fn() -> i32 {
    let n = 0
    return [sink n] || {
        n += 1
        return n
    }
}

fn repeat(times: i32, action: inout fn() -> i32) {
    for i in 0..times {
        action()
    }
}

fn main() {
    var next = counter()
    io.println(next())
    io.println(next())
    repeat(10, inout next)
    io.println(next())
}
```

```text
1
2
13
```

- The closure has an `n` of its own, which lives as long as the closure.
- `next` is a `var`, because each call changes that `n`.
- `repeat(10, inout next)` says `inout` for the same reason.

A parameter such as `action` is only lent to the function, so `repeat` can call it but not store it. A function that stores a closure takes it with `sink`: `fn on_click(inout self, sink action: inout fn())`.

## Functions are callables too

You can use the name of a function wherever a closure fits. Here three different things are in one `Vec`, because they all have the type `fn(i32) -> i32`:

```rust
import "std/io"
import "std/vec"

fn double(n: i32) -> i32 {
    return n * 2
}

fn adder(amount: i32) -> fn(i32) -> i32 {
    return [sink amount] |n| n + amount
}

fn main() {
    var steps = vec.Vec<fn(i32) -> i32>.new()
    steps.push(double)
    steps.push(adder(10))
    steps.push(|n| n * n)

    var value = 1
    for i in 0..steps.len() {
        value = steps[i](value)
        io.println(value)
    }
}
```

```text
2
12
144
```

## A closure that runs once

A `sink fn` can give away what it holds, so calling it uses it up. That fits a job that must not run twice. In a struct, keep it in an `Option`, and take it out before you call it:

```rust
import "std/io"

struct Ticket {
    seat: i32,
}

struct Refund {
    run: Option<sink fn() -> Ticket>,
}

impl Refund {
    fn finish(inout self) {
        match self.run.take() {
            Option.Some(run) => io.println(run()),
            Option.None => io.println("done already"),
        }
    }
}

fn refund(sink ticket: Ticket) -> Refund {
    return Refund { run: Option.Some([sink ticket] || ticket) }
}

fn main() {
    var job = refund(Ticket { seat: 12 })
    job.finish()
    job.finish()
}
```

```text
Ticket { seat: 12 }
done already
```

`take()` moves the value out of an `Option` and leaves `None` there. The [next page](ownership-in-depth.md) has more on it.

If the job never runs, nothing is lost: the closure is dropped with everything it holds, the ticket too.

The [specification](../reference/spec.md#35-callables-and-closures) has all the rules, also for closures in generic code.
