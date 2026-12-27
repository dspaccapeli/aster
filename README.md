<p align="center">
  <img src="docs/aster-mascot.png" alt="Aster mascot" width="160" />
</p>

<h1 align="center">Aster</h1>

<p align="center">
  <strong>Memory-safe systems programming without a garbage collector or lifetime annotations — built to compile like Go and run like Rust.</strong>
</p>

<p align="center">
  <a href="https://dspaccapeli.github.io/aster/">Website</a> ·
  <a href="https://dspaccapeli.github.io/aster/book/install.html">Install</a> ·
  <a href="https://dspaccapeli.github.io/aster/book/learn/index.html">Learn Aster in 30 minutes</a>
</p>

```sh
curl -fsSL https://dspaccapeli.github.io/aster/install.sh | sh    # macOS and Linux, with clang or gcc
aster init hello && cd hello
aster run
```

> **Status:** `v0.0.9` (pre-alpha). The compiler (written in Go, targeting C11), minimal portable `std/`, package manager with `allow_unsafe` auditing, `aster test`, `aster lsp`, and official `@aster/task` + `@aster/net` packages are all working. Expect rough edges on the road to `v0.1.0`.

---

## Why Aster?

Systems languages usually force a painful trade-off: manual memory safety (C/Zig), a garbage collector (Go), or lifetime annotations and slow builds (Rust). Aster explores a different point in the design space:

- **No GC, no `'a` lifetimes.** References cannot be stored in structs or returned from functions. Ownership and aliasing are checked locally using three parameter modes (a plain parameter is a read-only borrow; `inout` and `sink` mark the other two, in the signature and in the call) with deterministic `Drop` — giving you native speed and memory safety without fighting a lifetime solver.
- **Fast builds that scale to large codebases.** Dev builds compile generics *once* per package (Swift-style witness tables, not per-type monomorphization; release builds add a version per type), packages compile separately in parallel to C11, and `std/` + locked dependencies are cached machine-wide (`~/.cache/aster/` on Linux, `~/Library/Caches/aster/` on macOS).
- **Ergonomic, uncolored concurrency.** No `async`/`await` function coloring. Use 1:1 OS threads (`std/thread`) or opt into Go-style tasks (`@aster/task`) and TCP (`@aster/net`) over the exact same `std/sync` channels, `Mutex`, and `select`.
- **No data races in safe code.** The compiler works out which types may cross a thread (`Sendable`) and rejects the rest, with no annotations on ordinary types. A library that vouches for a type itself has to write `unsafe` and say why.
- **Zero-registry, auditable packages (`allow_unsafe`).** Declarative `aster.pkg` + SHA-256 `aster.lock` with zero build scripts. Any external dependency using `unsafe`, `extern "C"`, companion `.c` files, or `link` fails to build unless explicitly listed in your root `aster.pkg`. Use `link = ["sqlite3"]` to link SQLite. The build checks [foreign C calls](SPEC.md#72-calling-c) against their headers.

| | Memory safety | Data races in safe code | GC | Lifetimes (`'a`) | Build speed | Concurrency |
| :--- | :--- | :--- | :--- | :--- | :--- | :--- |
| **C / Zig** | Manual | Possible | No | No | Fast | OS threads |
| **Go** | Safe | Possible (race detector) | Yes | No | Fast | Goroutines |
| **Rust** | Safe | Compile error | No | Yes | Slow (monomorphized) | `async`/`await` + threads |
| **Aster** | **Safe** | **Compile error** | **No** | **No** | **Fast (compile-once)** | **Threads + opt-in tasks** |

---

## A taste

```sway
import "std/io"

trait Scoreable {
    fn score(self) -> i32
}

@copy
struct Player {
    id: i32,
    points: i32,
}

impl Scoreable for Player {
    fn score(self) -> i32 { return self.points }
}

// Checked once, for any T: Scoreable.
fn pick_higher<T: Scoreable>(sink a: T, sink b: T) -> T {
    if a.score() >= b.score() { return a }
    return b
}

fn main() -> i32 {
    let best = pick_higher(Player { id: 1, points: 30 }, Player { id: 2, points: 42 })
    io.println(best) // Player { id: 2, points: 42 }
    return 0
}
```

More runnable programs in [examples/](examples): `hello.aster`, `c_interop` (calling C), `pipeline` (enums, `match`, `?`, `Drop`), `generics_traits`, `closures` (lent, kept, stateful and one-shot closures), and `parallel_workers` (multi-package, OS threads). Official external packages: [`@aster/task`](https://github.com/dspaccapeli/aster-task) and [`@aster/net`](https://github.com/dspaccapeli/aster-net).

---

## Building from source

To use Aster, [install a release](https://dspaccapeli.github.io/aster/book/install.html). To work on it, you need Go (see [go.mod](go.mod)) and a C11 compiler on `PATH` (`clang` by default; override with `--cc=` or `$CC`). Linux and macOS are supported.

```sh
go build -o aster ./cmd/aster

./aster init hello                             # create a project with an example test
(cd hello && ../aster run && ../aster test)    # run and test the project

./aster run    examples/hello.aster            # build (cached) and run
./aster run    examples/pipeline               # run a package directory
./aster build  examples/hello.aster --release  # -O2 per package, add --lto for link-time optimization
./aster check  examples/pipeline               # type- & borrow-check without building
./aster test   ./...                           # compile and run @test functions in *_test.aster
./aster fmt    ./...                           # format .aster files canonically (--check for CI)
./aster fetch                                  # fetch & SHA-256 pin deps from aster.pkg
./aster vendor                                 # vendor locked deps for offline builds
./aster lsp                                    # start the language server (JSON-RPC 2.0 over stdio)
./aster env                                    # print the version and where std, the runtime, the cache and the C compiler are
```

The binary carries `std/` and `runtime/`, so it also works copied anywhere on its own: when it finds no checkout around it, it unpacks them into the cache on first use (`$ASTER_CACHE_DIR`, or else `~/.cache/aster/` on Linux and `~/Library/Caches/aster/` on macOS). Inside a checkout, the checkout's `std/` and `runtime/` are used, so edits to them take effect without rebuilding the compiler. To debug `std/` itself, build with `--debug-std`: breakpoints then go in the checkout's files ([SPEC §8.5](SPEC.md#85-source-paths-in-panics-and-debug-information)).

### Calling C, Rust and Zig libraries

A package can call any library with a C interface, whatever it is written in. The library can come from three places:

| The library | In the package | Who installs it |
| :--- | :--- | :--- |
| As C source | `.c` and `.h` files beside the `.aster` files; Aster compiles them | Nobody |
| Ready-built, from Rust, Zig or another language | `link = [{ name = "rx", path = "native" }]`, with `native/<os>-<arch>/librx.a` for each platform and `rx.h` beside the `.aster` files | Nobody |
| Installed on the machine | `link = ["sqlite3"]` | Each user |

For installed libraries, list them in `aster.pkg` before `[deps]`. This example finds `sqlite3.h` automatically and uses the specified header for OpenSSL.

```toml
link = [
    "sqlite3",
    { name = "openssl", headers = ["openssl/crypto.h"] },
]
```

Aster finds installed libraries through `pkg-config` or, without it, by reading the `.pc` files that the libraries install. Each override applies only to its library. See [Calling C](SPEC.md#72-calling-c) for version bounds, header selection and checks.

### Dev and release builds

`build`, `run` and `test` build in one of two profiles, and `build` prints which one it used:

| | dev (default) | `--release` |
| :--- | :--- | :--- |
| For | the edit–build–run loop | shipping, benchmarks |
| Your packages | `-O0 -g` | `-O2` |
| Generic code | compiled once, shared by all types | a version per type |
| std & dependencies | `-O2`, compiled once per machine and cached | `-O2` |
| Linking | skipped when unchanged, except with installed C libraries | link-time optimization across packages with `--lto` only |

```console
$ ./aster build examples/parallel_workers/app --timings
built /home/me/aster/examples/parallel_workers/app/app in 115.3 ms (dev: -O0 -g; std and dependencies -O2, clang)
  Aster -> C        18.7 ms   1 of 7 packages checked and emitted as C, 6 cached
  C -> objects      61.2 ms   1 compiler run
  link              35.4 ms
  total            115.3 ms
```

Without `-o`, a package's program goes in the package's directory and is named after it, as above. A single file's goes in the
current directory.

`go run ./bench/buildbench` compares the two profiles on one code base, phase by phase; see [bench/](bench).

Run the test suite (including opt-in ASan/TSan/UBSan checks):

```sh
go test ./...
ASTER_TEST_SANITIZERS=1 go test ./tests        # or CC=gcc ASTER_TEST_SANITIZERS=1 go test ./tests
```

---

## Explicit non-goals (by design)

These are intentional trade-offs that keep Aster lifetime-free, GC-free, and fast to compile:

- **No stored or returned references, partial moves, unwinding panics, `async`/`await`, or macros.**
- **What is borrowed is not kept:** a `Slice<T>`, also a literal like `[1, 2, 3]`, can be used (`s[i]`, `s[a..b]`, `s.len()`) or passed to a call, but not put in a variable, stored or returned. `vec.from([1, 2, 3])` makes a `Vec` that can.
- **Simple iteration and matching:** `for` reads elements (loop over indexes to mutate); `match` reads payloads or moves them out with `match sink`.
- **Explicit `unsafe` boundary:** `Ptr<T>` and `extern "C"` require `unsafe`, and external packages using `unsafe`, `.c` files, or `link` must be approved via `allow_unsafe` in the root `aster.pkg`.

---

## Go deeper

- **[Learn Aster in 30 minutes](https://dspaccapeli.github.io/aster/book/learn/index.html)** — The tutorial, for people who can program but know neither Rust nor C. After the 30-minute Primer come real programs (packages, files, JSON, dependencies) and advanced topics (`unsafe`, calling C).
- **[docs/PRINCIPLES.md](docs/PRINCIPLES.md)** — The 7 core principles (**P1–P7**) and 21 settled design decisions (**D1–D21**).
- **[SPEC.md](SPEC.md)** — Full language specification (syntax, types, ownership, traits, generics, concurrency, ABI).
- **[std/README.md](std/README.md)** — Minimal portable `std/` (14 packages).
- **[bench/README.md](bench/README.md)** — Compiler and runtime benchmarks vs. C, Go, and Rust.

## Repository layout

| Path | Contents |
| :--- | :--- |
| `cmd/aster` | CLI (`build`, `run`, `check`, `test`, `fetch`, `vendor`, `lsp`) |
| `internal/` | Compiler passes & tooling (`lexer`, `parser`, `ast`, `types`, `borrow`, `pkg`, `codegen`, `driver`, `lsp`) |
| `runtime/` | Minimal C core (`runtime.h` + `core.c`: ABI types, safety checks, Parker hook, clock/errno helpers; `trace.c`: stack traces of dev builds) |
| `std/` | Minimal portable core (`core`, `text`, `time`, `io`, `mem`, `vec`, `map`, `sync`, `thread`, `os`, `fs`, `test`) |
| `site/` | The [website](https://dspaccapeli.github.io/aster/) and the tutorial. `go run ./site/build -serve :8000` builds it with [mdBook](https://rust-lang.github.io/mdBook/) and serves it |
| `editors/` | Tree-sitter grammar and highlight queries (`editors/tree-sitter/`) |
| `tests/` | End-to-end language, runtime, stdlib, package-management, and sanitizer tests |
| `examples/`, `bench/` | Runnable examples and C/Go/Rust benchmark suite |

## License

Dual-licensed under either of:

- Apache License, Version 2.0 ([LICENSE-APACHE](LICENSE-APACHE))
- MIT License ([LICENSE-MIT](LICENSE-MIT))

at your option.
