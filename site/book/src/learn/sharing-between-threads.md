# Sharing between threads

*Advanced*

A thread owns what it uses, so two threads can't simply use the same variable. A channel moves values from one to the other. When threads really have to use the same thing, `std/sync` has a type for it:

| Type | For |
| :--- | :--- |
| `Mutex<T>` | a value that threads change, one at a time |
| `Shared<T>` | a value that threads read and nobody changes |
| `Atomic` | a number that threads count with |

Each of these is a *handle*. `clone()` makes another handle to the same value, and every thread gets one of its own. The value is freed when the last handle is gone.

## `Mutex`: one at a time

```rust
import "std/io"
import "std/sync"
import "std/thread"
import "std/vec"

fn main() {
    let total = sync.Mutex<i64>.new(0)
    var workers = vec.Vec<thread.JoinHandle<unit>>.new()

    for start in [0, 1000, 2000] {
        let mine = total.clone()
        workers.push(thread.spawn([sink start, sink mine] || {
            for n in start..start + 1000 {
                mine.lock([n] |sum| { sum += n as i64 })
            }
        }))
    }
    while !workers.is_empty() {
        workers.pop().unwrap().join()
    }
    io.println(total.lock(|sum| sum))
}
```

```text
4498500
```

`lock` waits until no other thread has the lock, runs the closure, and lets go again. You can only reach the value inside the closure, so you can't forget either step. `lock` returns what the closure returns, which is how the last line reads the total.

Keep that closure short, because the other threads wait for it. `unit` is the result of a function that returns nothing.

## `Shared` and `Atomic`

A `Shared` needs no lock, because nobody can change what is in it. An `Atomic` is a single `i64` that threads can add to safely:

```rust
import "std/io"
import "std/map"
import "std/sync"
import "std/thread"

fn main() {
    var prices = map.Map<str, i32>.new()
    prices.insert("tea", 3)
    prices.insert("cake", 5)

    let menu = sync.Shared<map.Map<str, i32>>.new(sink prices)
    let orders = sync.Atomic.new(0)

    let waiter_menu = menu.clone()
    let waiter_orders = orders.clone()
    let waiter = thread.spawn([sink waiter_menu, sink waiter_orders] || {
        waiter_orders.add(1)
        return waiter_menu.read(|prices| prices["cake"])
    })

    orders.add(1)
    let tea = menu.read(|prices| prices["tea"])
    io.println(tea + waiter.join())
    io.println(orders.load())
}
```

```text
8
2
```

## Waiting for several things

`sync.select` waits until one of several things can happen, and does that one. Here it is a value from a channel, or too much time:

```rust
import "std/io"
import "std/sync"
import "std/thread"

fn wait_for(results: sync.Receiver<str>, ms: u64) {
    sync.select([results, ms] |s| {
        s.recv(results, |result| { io.println(result) })
        s.timeout(ms, || { io.println("nothing yet") })
    })
}

fn main() {
    let results = sync.Receiver<str>.new(1)
    let sender = results.sender()
    wait_for(results, 10)

    thread.spawn([sink sender] || {
        _ = sender.send("found it")
    })
    wait_for(results, 5000)
}
```

```text
nothing yet
found it
```

You can name several channels, for sending too. The outer closure only lists the cases and may run more than once, so put your work in the inner ones.

## What can go to another thread

The compiler checks each value that a thread gets, and calls a type that is safe there `Sendable`. Numbers, texts, and structs and enums made of them are `Sendable` without you doing anything. A raw pointer is not, because nobody knows who else uses it:

```rust,error
import "std/thread"

struct Buffer {
    start: Ptr<u8>,
}

fn main() {
    let buffer = Buffer { start: Ptr<u8>.null() }
    let worker = thread.spawn([sink buffer] || buffer.start.is_null())
    worker.join()
}
```

```text
main.aster:9:37: error: this closure may run on another thread, so it cannot capture "buffer": Buffer is not Sendable: its part "start" is a Ptr<u8>
 9 |     let worker = thread.spawn([sink buffer] || buffer.start.is_null())
   |                                     ^~~~~~
```

A generic function that hands a value to a thread asks for it: `fn send_all<T: Sendable>(...)`. If a function keeps a closure for another thread, the closure's type says `@sendable`, as in `sink job: @sendable sink fn()`.

So two threads can't change the same memory at the same time without a lock, unless `unsafe` code gets it wrong. They can still wait for each other forever, for example when each holds a lock that the other one needs. No compiler checks that for you.

## Thousands of tasks

A thread costs memory and time to start. For thousands of small jobs, or many network connections, the package [`@aster/task`](https://github.com/dspaccapeli/aster-task) runs tasks on a few threads. They work with the same channels, `Mutex` and `select` as on this page, and there is no `async` or `await` to write. [Using other people's packages](dependencies.md) shows how to add it.
