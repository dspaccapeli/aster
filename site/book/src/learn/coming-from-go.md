# Coming from Go

Packages, quick builds, a single binary and channels will feel familiar. What is new is that there is no garbage collector, so the compiler has to know who owns each value.

| In Go | In Aster |
| :--- | :--- |
| `x := 1` | `let x = 1`, or `var x = 1` if it changes |
| `func (p *Player) Win()` | `impl Player { fn win(inout self) }` |
| `Exported`, `unexported` | `pub fn`, `fn` |
| `(T, error)` and `if err != nil` | `Result<T, E>` and `?` |
| `nil` | `Option<T>` |
| `interface`, satisfied by having the methods | `trait`, satisfied by writing an `impl` |
| `[]T` that you keep | `vec.Vec<T>` |
| `[]T` that you pass to a function | `Slice<T>` |
| `map[K]V`, in random order | `map.Map<K, V>`, in the order you added the keys |
| `defer f.Close()` | nothing: a file closes when its owner is done |
| a struct of options, to say what each is for | `f(path, retries: 3)`: a call can name its arguments |
| `go f()` | `thread.spawn(\|\| f())` |
| `close(ch)` | nothing: a channel ends when its senders are gone |
| `go test`, `go vet` | `aster test`, `aster check` |

## What will surprise you

**Assigning a struct moves it.** After `let b = a`, `a` is gone, unless its type is marked `@copy`. Numbers are copied, and texts are shared, as in Go. [Ownership](ownership.md) explains this.

**There are no pointers in everyday code.** Where Go passes `&player` so that a function can change it, Aster passes `inout player`. A function can't keep what it was lent.

**A missing case is an error.** `match` has to cover every variant, and you can't use the value in a `Result` without saying what happens to the error. A call whose `Result` or `Option` nobody looks at is an error too, and `_ = f()` ignores it, as in Go.

**A closure lists what it uses.** Go closures share the variables around them. In Aster, `[total] |n| { total += n }` borrows `total` for one call, and a closure that is kept owns copies or values given to it with `[sink x]`.

**Integer overflow stops the program.** Go wraps around. Aster panics, and `a.wrapping_add(b)` wraps where you want that.

**Threads are threads.** `thread.spawn` starts an operating system thread. For many small tasks there is [`@aster/task`](https://github.com/dspaccapeli/aster-task), a separate package that works with the same channels.

**Data races don't compile.** Go finds them while a test runs, if you ask for it. Aster rejects a closure that takes something unsafe to another thread.

Here is Go's usual pattern of a worker that reads jobs from a channel:

```rust
import "std/core"
import "std/io"
import "std/sync"
import "std/thread"

fn main() {
    let jobs = sync.Receiver<i32>.new(4)
    let results = sync.Receiver<i32>.new(4)

    let sender = jobs.sender()
    let done = results.sender()
    let worker = thread.spawn([sink jobs, sink done] || {
        jobs.each([done] |n| { _ = done.send(n * n) })
    })

    for n in 1..4 {
        _ = sender.send(n)
    }
    core.drop(sink sender)
    results.each(|n| io.println(n))
    worker.join()
}
```

```text
1
4
9
```

`core.drop` ends the sender early, which does the work of `close(jobs)`.
