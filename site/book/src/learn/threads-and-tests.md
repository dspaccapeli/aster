# Threads and tests

*Minutes 26–30*

## Two things at once

`thread.spawn` runs a closure on another thread, and `join` waits for its result:

```rust
import "std/io"
import "std/thread"

fn sum(from: i64, to: i64) -> i64 {
    var total: i64 = 0
    for n in from..to {
        total += n
    }
    return total
}

fn main() {
    let first = thread.spawn(|| sum(0, 500_000))
    let second = thread.spawn(|| sum(500_000, 1_000_000))
    io.println(first.join() + second.join())
}
```

```text
499999500000
```

Two threads that change the same variable at the same time are a common source of bugs in other languages. In Aster this doesn't compile:

```rust,error
import "std/io"
import "std/thread"

fn main() {
    var total = 0
    let worker = thread.spawn([total] || { total += 1 })
    worker.join()
    io.println(total)
}
```

```text
main.aster:6:32: error: `[total]` only borrows "total", but this closure is kept as @sendable @linear sink fn() -> _ and must own what it captures: write `[sink total]`
 6 |     let worker = thread.spawn([total] || { total += 1 })
   |                                ^~~~~
```

A thread may outlive the function that started it, so it has to own what it uses. With `[sink total]` it gets a `total` of its own, and the one in `main` stays 0.

## Channels

To bring results together, let the threads send them through a channel:

```rust
import "std/io"
import "std/sync"
import "std/text"
import "std/thread"

fn count_words(line: str) -> i32 {
    var words = 0
    for word in text.split(line, " ") {
        if word != "" {
            words += 1
        }
    }
    return words
}

fn main() {
    let results = sync.Receiver<i32>.new(8)
    for line in ["the cat and the dog", "and the bird"] {
        let sender = results.sender()
        thread.spawn([sink line, sink sender] || {
            _ = sender.send(count_words(line))
        })
    }

    var total = 0
    results.each([total] |n| { total += n })
    io.println(total)
}
```

```text
8
```

Each thread owns one line and one sender. `each` runs its closure for every number that arrives, and it ends when all senders are gone. `send` gives the value back if nobody is left to receive it, and `_ =` says that this doesn't matter here. You don't close the channel: a sender is dropped when its thread ends, by the ownership rules you already know.

For a value that several threads change, there is `sync.Mutex`. You reach the value only inside a closure that you pass to `lock`, so nobody can forget to lock or unlock it.

## Testing

Tests are in files that end in `_test.aster`, and each test is a function marked `@test`. Keep the last program in `main.aster` and replace what is in `main_test.aster`:

```rust,test
import "std/test"

@test
fn counts_words() {
    test.eq(count_words("the cat and the dog"), 5)
}

@test
fn ignores_extra_spaces() {
    test.eq(count_words("  one   two "), 2)
    test.eq(count_words(""), 0)
}
```

`aster test` runs each test in a process of its own, so one that panics doesn't stop the others:

```text
PASS  hello :: counts_words
PASS  hello :: ignores_extra_spaces
ok    2 passed
```

When two structs, lists or maps are not equal, `test.eq` also says where: `.items[3].name: got tea, want coffee`.

## Where to go next

That was the Primer. You can now read most Aster code and write small programs. From here:

- Go on with the second stage, [Real programs](packages.md): several files, text, JSON, dependencies and builds. Each page stands on its own, so you can pick what you need.
- Set up [your editor](../install.md#editor-setup), so that you see errors as you type.
- Read the [examples](https://github.com/dspaccapeli/aster/tree/master/examples). `pipeline` and `closures` use what you just learned.

If you got stuck somewhere, that is a mistake in this tutorial. Please [open an issue](https://github.com/dspaccapeli/aster/issues/new) that says where.
