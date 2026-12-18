# Aster

Aster is an experimental systems language with no garbage collector, deterministic destruction, and
memory safety **without lifetime annotations**. The compiler is written in Go and compiles each package
to C11, then hands the result to `clang` (or `tcc` for fast dev builds).

> **Status:** v0.0.1 (pre-alpha). Slices 01–24 have landed (see [ROADMAP.md](ROADMAP.md) and [docs/DEVLOG.md](docs/DEVLOG.md)),
> including containers, compile-once generics, owned closures, minimal portable `std/` (with `io.Reader`/`Writer`), `aster.pkg`/`aster.lock` package management with `allow_unsafe` auditing, and official `@aster/task` and `@aster/net` packages. Expect rough edges.

## The idea

- **Values, not references.** References cannot be stored in structs or returned from functions, so the
  compiler never needs lifetimes. Borrowing is expressed with parameter modes: `let` (read-only),
  `inout` (exclusive mutable), and `sink` (ownership transfer).
- **Aliasing is local.** Because references cannot escape, aliasing can only occur inside one call
  expression, and the exclusivity check is a purely local rule.
- **Deterministic `Drop`.** Every variable's ownership state is known statically (no partial or
  conditional moves), so there are no runtime drop flags.
- **Separate compilation.** Packages form an acyclic DAG. Each compiles once to a `.iface` summary,
  a `.h` header and a cached `.o`. Generics are compiled once per package using witness tables.

The full design is in [SPEC.md](SPEC.md); each slice has a short design note under [docs/slices](docs/slices).
The principles every design is checked against, and the decisions already settled, are in
[docs/PRINCIPLES.md](docs/PRINCIPLES.md).

## A taste

```rust
import "std/io"

trait Scoreable {
    fn score(self) -> i32
}

@copy
@derive(Eq, Clone, Debug)
struct Player {
    id: i32,
    points: i32,
}

impl Scoreable for Player {
    fn score(self) -> i32 { return self.points }
}

// Compiled once, works for any T that implements Scoreable.
fn pick_higher<T: Scoreable>(sink a: T, sink b: T) -> T {
    if a.score() >= b.score() { return a }
    return b
}

fn main() -> i32 {
    let best = pick_higher(Player { id: 1, points: 30 }, Player { id: 2, points: 42 })
    best.debug_print()
    io.println("")
    return 0
}
```

More in [examples/](examples): `hello.aster`, `pipeline` (enums, `match`, `?`, `Drop`),
`generics_traits`, `closures` (scoped and owned closures), `parallel_workers` (multi-package, OS threads),
and `tasks_net` (`Vec`, `Map`, tasks, channels/`select`, and TCP `std/net`).

## Build and run

Requirements: Go (see `go.mod` for the version) and a C11 compiler on `PATH` (`clang` by default;
override with `--cc=` or `$CC`). Linux and macOS are the targets in use.

```sh
go build -o aster ./cmd/aster

./aster run   examples/hello.aster            # single file: build to a temp binary and run it
./aster run   examples/pipeline               # package directory
./aster build examples/hello.aster -o hello   # produce a binary
./aster build examples/hello.aster --release  # clang -O2 -flto
./aster build examples/hello.aster --cc=tcc   # tcc dev backend
./aster check  examples/pipeline              # report errors in a package and its imports, without building
./aster fetch  [project-dir]                  # fetch & SHA-256 pin deps from aster.pkg into aster.lock
./aster vendor [project-dir]                  # copy locked deps into vendor/ for offline builds
```

A program's exit code is the return value of `fn main() -> i32`. For package directories the
standard library in [std/](std) is discovered automatically by walking up from the entry package.
`build`, `run` and `check` take a package directory or a single file. Imports of a single file are resolved as if
its directory had been passed, but the other files in that directory are not read.

Build artifacts are cached per-project under `.aster-cache/` (for local packages) and machine-wide under `~/.cache/aster/` (`$ASTER_CACHE_DIR`, for `runtime/`, `std/*`, and locked external dependencies), both keyed by toolchain. `aster check` writes nothing. Cached packages are rebuilt when their sources (including any companion `.c`/`.h` files), the Aster compiler, the C compiler, the
flags, or `runtime/` (`runtime.h`, `core.c`) change.

Run the test suite with `go test ./...`. The tests compile and execute real programs, and include
negative cases that assert on compile errors.

### Sanitizer runs

The compiler promises memory safety, so its generated C, the core `runtime/` (`runtime.h`, `core.c`), and the stdlib C backends under `std/` are also
checked with AddressSanitizer (leaks, double frees, use after free), ThreadSanitizer (data races), and UndefinedBehaviorSanitizer. These
runs are opt-in because they need a C toolchain with the sanitizer runtimes and are slower:

```sh
ASTER_TEST_SANITIZERS=1 go test ./...          # uses $CC, default clang
CC=gcc ASTER_TEST_SANITIZERS=1 go test ./...   # if your clang lacks the sanitizer runtimes
```

With the variable set, an unsupported toolchain is a failure, not a skip. A control test confirms the
harness can detect a leak; on toolchains whose AddressSanitizer has no leak detector (Apple's clang) it
reports a skip, which means the "no leaks" assertions are weaker on that machine.

Benchmarks are described in [bench/README.md](bench/README.md).

## Repository layout

| Path | Contents |
| :--- | :--- |
| `cmd/aster` | CLI (`build`, `run`, `check`) |
| `internal/lexer`, `internal/parser`, `internal/ast` | Source text to flat AST |
| `internal/types` | Forward-only type inference, flat trait lookup, `@derive` |
| `internal/borrow` | Call-site exclusivity, move states, drop schedule |
| `internal/pkg` | Package graph discovery, `.iface` summaries |
| `internal/codegen` | C11 emission, witness tables, name mangling |
| `internal/driver` | Build orchestration, caching, C compiler invocation, driver tests & build benchmarks |
| `tests/` | End-to-end language, runtime, stdlib, and sanitizer integration tests |
| `runtime/` | Minimal C language core: `runtime.h` + `core.c` (ABI types, safety checks, Parker hook, monotonic clock, C-string/errno helpers) |
| `std/` | Minimal portable core (`core`, `text`, `time`, `io`, `mem`, `vec`, `map`, `sync`, `thread`, `os`, `fs`) with package-owned `.c` backends |
| `packages/` | Official `@aster/*` packages (`@aster/task`, `@aster/net`) wired via root `aster.pkg` + `allow_unsafe` |

## What works today

- Integer, float and bitwise arithmetic, `0xFF`-style literals, `const`, and `==`/`!=` on numbers, `str`, pointers, and any type implementing `Eq`.
- Primitives, `struct`, tagged-union `enum`, shallow exhaustive `match`, `?`, `Slice<T>`, `str`, `for`
  over ranges and over the elements of slices, vectors and maps, function pointers, `panic`.
- Non-escaping closures (`scoped fn(...)` parameters) and escaping owned closures (`owned fn`, `once fn` with explicit capture lists), including over generic element types (`for_each<T>(xs: Slice<T>, f: scoped fn(T))`), named functions passed as closures, and per-field captures.
- One compile-once generics model for generic functions, structs, enums, methods, and `@derive`, with `Option`/`Result` as ordinary prelude enums in `std/core`, `borrow` accessors (read-only `self` and writable `inout self`), `vec.Vec<T>`, and `map.Map<K, V>`.
- Concurrency and networking: `std/sync` (`Mutex<T>`, `Shared<T>`, `Atomic`, lock-free bounded `Receiver<T>`/`Sender<T>`, `select` with timeouts), `std/thread` (1:1 OS threads via `spawn`), and official packages `@aster/task` (work-stealing M:N stackful tasks and fork-join `task.join` + `core.split_at`) and `@aster/net` (non-blocking kqueue/epoll TCP).
- One text type, `str`, which can be stored anywhere and is shared with a count; `s[a..b]` sub-slices text, `std/text` provides splitting/trimming/searching/parsing, `core.Builder` puts text together, and anything implementing `core.Display` prints with `io.println`.
- `unsafe` blocks and `unsafe fn`, required for `extern "C"` calls and for `Ptr<T>`, the typed-pointer
  primitive that user-level containers are built from.
- `let`/`var`, `@copy` versus move, `let`/`inout`/`sink` parameters, deterministic `Drop`.
- Flat traits, generic functions via witness tables, `@derive(Eq, Clone, Debug, Hash)`.
- Packages with `pub`/`import`, incremental rebuilds, `--release`, `tcc` dev backend, `#line` mapping.
- Standard library: see [std/README.md](std/README.md) for what is and is not provided.

## Explicit non-goals (by design)

These are intentional trade-offs (see [SPEC.md §1](SPEC.md#1-design-goals--non-goals) and [docs/PRINCIPLES.md](docs/PRINCIPLES.md)) that keep Aster lifetime-free, GC-free, and fast to compile:

- **No stored or returned references, partial moves, unwinding panics, `async`/`await`, or macros** (**D2**, **D4**, **D5**, **D12**, **P6**).
- **`Slice<T>` is a non-escaping borrowed view** (**D4**): it can be used (`s[i]`, `s[a..b]`, `s.len()`) or passed to a call, but not stored, copied, or returned.
- **Simple iteration and matching** (**D9**): `for` loops read elements (loop over indexes to mutate), and `match` reads payloads or takes ownership via `match sink`.
- **Explicit `unsafe` boundary** (**P2**, **D15**): `rawptr`, `Ptr<T>`, and `extern "C"` require `unsafe`, and external packages using `unsafe` or companion `.c` files must be listed in `allow_unsafe` in the root `aster.pkg`.

### Current gaps

- Owned/once closures cannot yet be created inside generic functions.

## License

Dual-licensed under either of:

- Apache License, Version 2.0 ([LICENSE-APACHE](LICENSE-APACHE))
- MIT License ([LICENSE-MIT](LICENSE-MIT))

at your option.
