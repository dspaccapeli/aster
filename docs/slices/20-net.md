# Slice 20: TCP and the network poller (concurrency, option B, part 2)

**Status: done.** See "As built" at the end. After [slice 19](19-tasks.md): sockets whose waits park the task instead of blocking its
worker, so one program can hold many thousands of connections on a few threads, as a Go server does (D12).

## What a program writes

```
import "std/net"
import "std/task"

fn serve(sink conn: net.Conn) -> Result<i32, net.Error> {
    var c = conn
    while true {
        let data = c.read(4096)?
        if data.len() == 0 {
            return Result.Ok(0)                   // the peer closed
        }
        c.write(data)?
    }
    return Result.Ok(0)
}

let l = net.listen("127.0.0.1", 8080)?
while true {
    let c = l.accept()?
    task.spawn([sink c] || {
        match serve(sink c) {
            Result.Ok(n) => return n
            Result.Err(e) => return 1
        }
    })
}
```

## Design

- **`std/net`:** `listen(host, port) -> Result<Listener, Error>`, `Listener.accept(self) -> Result<Conn, Error>`,
  `Listener.port()`, `connect(host, port) -> Result<Conn, Error>`, `Conn.read(max) -> Result<str, Error>` (`""` once
  the peer has closed), `Conn.write(data: str) -> Result<usize, Error>` (all of it). Dropping a `Listener` or `Conn`
  closes it. `Error` holds the call (an `Op`, so that `Error` stays `@copy`) and the system's error number and
  implements `core.Display`, so it prints as `connect: Connection refused` (P4).
- `read` and `write` take `inout self`: one task at a time uses a connection, so each direction of a socket has at
  most one waiter. A `Conn` moves between tasks with `sink`.
- A `str` holds the bytes read, as `io.read_line` already does: they need not be UTF-8.
- **The poller:** sockets are non-blocking and registered once, edge-triggered, for reading and writing with kqueue
  (macOS, BSD) or epoll (Linux), as Go does. Each fd has a descriptor whose read and write slots hold *idle*, *ready*,
  or the parker of the task waiting. A call that would block puts its parker in the slot and parks (slice 19's parker);
  the poller thread swaps in *ready*, or takes the parker and wakes it. A plain thread waits in `poll` on that one
  socket instead, which is quicker for it than being woken by the poller.
- **One runtime object again:** the poller's state lives in `runtime/net.c`, built once per program like `task.c`.

## Limits

- IPv4 and IPv6 through `getaddrinfo`, which blocks its worker while it resolves a name (a numeric address does not).
- No read or write timeouts yet, and no UDP or Unix sockets.

## Done when

- `std/net` as above, on kqueue and epoll.
- Tests: an echo server with many client tasks at once, connect refused as an `Err`, end of stream, a large write
  that fills the socket's buffer, and a thread client against a task server; all under ASan and TSan.
- A benchmark: many concurrent connections on tasks against threads.
- `go test ./...` and the sanitizer run pass (P7).

## As built

- `std/net` and `runtime/net.c` as designed. A first version registered the socket for one event (`EV_ONESHOT`,
  `EPOLLONESHOT`) on every wait; registering once at creation cut the system time of the benchmark below by a quarter.
- **Descriptors** live in a two-level table indexed by fd (1,024 chunks of 1,024, allocated as needed and never freed).
  A late event for a closed fd lands on whatever socket now has that number, which can only cause a spurious retry:
  every wait tries its call again. Two tasks accepting on one `Listener` lent to both (`thread.join`) is the one way a
  slot can already be taken; the second waits in `poll`.
- **Found on the way:** a compiler bug, now fixed, where `let x = x + 1` in a nested block (or `var c = c` for a
  parameter, or `for i in 0..i`) read the new, uninitialized variable, since in C a name is in scope in its own
  initializer. Codegen evaluates such an initializer, and every range's bounds, before declaring the name.
  ThreadSanitizer also found that the worker table of slice 19 could be read before a worker had stored itself.
- **Measured** (release builds, M-series, 8 cores): 500 connections at once over loopback, each 200 echo round trips
  of 64 bytes:

  | | Wall | System CPU |
  | :--- | :--- | :--- |
  | Aster tasks | 1.2 s | 5.0 s |
  | Go 1.25 goroutines | 1.24 s | 5.1 s |
  | Aster threads (one per connection end) | 1.9–2.0 s | 11 s |

  With 5,000 connections at once, Aster and Go both see some connects time out: macOS caps the listen backlog at
  `kern.ipc.somaxconn` (128). Threads stop at the system's limit of 4,096 per process.
- **Checked:** the tests under ASan and TSan (repeated), the x86-64 build under Rosetta, and the fallback where every
  task is a thread.
- **On Linux** (arm64, Debian 12, gcc 12, in a container): the C that `aster build` generates for the net, task, sync,
  select and fork-join test programs, built with the driver's flags, runs correctly plain, under ASan with UBSan, and
  under TSan (repeated). That found four problems, all fixed:
  - Nothing had built on Linux since slice 18: under a strict `-std=c11`, glibc hides `clock_gettime` and
    `getaddrinfo`. `runtime.h` now defines `_DEFAULT_SOURCE` before its includes.
  - `task.c` detected the sanitizers only through clang's `__has_feature`, so under gcc they were never told of stack
    switches. It now also reads gcc's `__SANITIZE_ADDRESS__` and `__SANITIZE_THREAD__`.
  - Dropping the last handle of a `std/sync` value used a release decrement plus an acquire fence. That is correct,
    but ThreadSanitizer does not model fences and reported a race; the decrement is now `acq_rel`.
  - gcc 12's TSan on arm64 Linux stops at a few hundred threads plus fibers (an internal check, `TraceMemEnd`), so
    the task test ran there with 200 tasks instead of 10,000. clang's TSan on macOS runs all 10,000.
- The Go test suite itself has not run on Linux; that still wants CI.
