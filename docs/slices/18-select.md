# Slice 18: Waiting on several channels (`select`)

**Status: done.** See "As built" at the end. Part of D12's option A, after [slice 16](16-sync.md) and [slice 17](17-fork-join.md): a thread
waits for whichever of several channels has a value first, or for a timeout.

## What a program writes

```
var stop = false
while sync.select(|s| {
    s.recv(jobs, |job| run(sink job))
    s.recv(quit, |q| { stop = true })
    s.timeout(5000, || io.eprintln("idle"))
}) {
    if stop { break }
}
```

`select` returns `true` after one case has run, and `false` once every channel it waits on has ended (all their senders
gone) and it has no timeout, like `recv` returning `None`. `s.timeout(0, f)` is Go's `default`: `f` runs if no value is
ready right now.

## Design

The sketch in concurrency-options.md stored the cases in a builder (`.recv(a, f).recv(b, g).wait()`), but a
`scoped fn` cannot be stored (D4), and making those closures `owned fn` would stop them from changing the caller's
variables (`stop = true`). Instead `select` *runs* its body, possibly several times:

1. A first run only counts the cases; a random one of them goes first in this call, so no channel is starved (Go
   picks at random for the same reason).
2. Then the body runs with each `s.recv` trying its channel without waiting: the first case with a value takes it and
   runs its closure, and the rest do nothing. A case whose channel is empty registers it.
3. If no case ran, `select` sleeps until a registered channel gets a value or ends, or the earliest timeout passes, and
   goes back to 2. Another receiver may have taken the value meanwhile; then it simply waits again.

So any number of cases of any types, and closures that borrow as every scoped closure does, with no new syntax (P5)
and no storage (D4). The body must do nothing but call `s`'s methods, since it may run more than once; a closure
given to a case runs at most once per `select`.

| Method of `Select` | Case |
| :--- | :--- |
| `recv<T>(inout self, rx: Receiver<T>, f: scoped fn(sink T))` | a value from `rx` |
| `timeout(inout self, ms: u64, f: scoped fn())` | nothing for `ms` milliseconds; the earliest timeout wins |

No send cases: `s.send(tx, sink v)` would move `v` on every run of the body. They can come later with a closure that
makes the value.

## Runtime

A select waiter is a mutex, a condition variable and a flag. It is put on each registered channel's list of waiters,
under that channel's lock, after checking that the channel is still empty, so no wakeup is lost. A `send`, or the last
sender going, sets the flag of every waiter on the list. Locks are always taken channel first, then waiter.

## Done when

- `sync.select` and `Select` in std/sync, with `Receiver.try_recv` as the piece under them.
- Tests: values from two channels of different types, fairness (neither of two busy channels is starved), a timeout,
  `timeout(0)` as default, `false` once every channel ended, several threads selecting on one channel, all under the
  sanitizers.
- `go test ./...` and the sanitizer run pass (P7).

## As built

- `sync.select`, `Select.recv` and `Select.timeout` as planned. The non-waiting poll under them is a private function,
  not a public `try_recv` yet: a private method of a public generic type cannot mention a private type such as the
  three-way result it returns.
- Each channel keeps a list of the select waiters on it; `send` and the last sender leaving wake them. A select waiting
  on `n` channels allocates `n` list nodes per sleep.
- Timeouts use the runtime's monotonic clock in milliseconds (`aster_now_ms`); there is still no `std/time` for programs.
- Not done: send cases, and a public `try_recv`.
