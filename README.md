<p align="center">
  <img src="docs/aster-mascot.png" alt="Aster mascot" width="140" />
</p>

<h1 align="center">Aster</h1>

<p align="center">
  <strong>Memory-safe systems programming without a garbage collector or lifetime annotations.</strong><br />
  Built to compile like Go and run like Rust.
</p>

<p align="center">
  <a href="https://dspaccapeli.github.io/aster/">Website</a> ·
  <a href="https://dspaccapeli.github.io/aster/book/install.html">Install</a> ·
  <a href="https://dspaccapeli.github.io/aster/book/learn/index.html">Learn in 30 minutes</a> ·
  <a href="SPEC.md">Spec</a> ·
  <a href="docs/PRINCIPLES.md">Principles</a>
</p>

```sh
curl -fsSL https://dspaccapeli.github.io/aster/install.sh | sh    # macOS & Linux (clang or gcc)
aster init hello && cd hello
aster run
```

> **Pre-alpha (`v0.0.11`).** The compiler, standard library, package manager (`[allow]` auditing), `aster test`, `aster lsp`, and [`@aster/task`](https://github.com/dspaccapeli/aster-task) / [`@aster/net`](https://github.com/dspaccapeli/aster-net) all work, but the language still changes between releases.

---

## The idea in 20 lines

References cannot be stored in structs or returned from functions, so there are no `'a` lifetime annotations. Instead, every parameter — and every call — says whether a value is **read**, **mutated** (`inout`), or **moved** (`sink`), and values are freed deterministically when their owner ends.

```sway
import "std/io"

struct Ticket {
    seat: i32,
    checked_in: bool = false,
}

fn upgrade(inout ticket: Ticket) {
    ticket.seat -= 10
}

fn admit(sink ticket: Ticket) {
    io.println(ticket) // Ticket { seat: 2, checked_in: false }
}

fn main() {
    var ticket = Ticket { seat: 12 }
    upgrade(inout ticket)   // mutates in place
    admit(sink ticket)      // moves ownership; using `ticket` after this is a compile error
}
```

| | Memory safety | Data races in safe code | GC | Lifetimes (`'a`) | Build speed | Concurrency |
| :--- | :--- | :--- | :--- | :--- | :--- | :--- |
| **C / Zig** | Manual | Possible | No | No | Fast | OS threads |
| **Go** | Safe | Possible (race detector) | Yes | No | Fast | Goroutines |
| **Rust** | Safe | Compile error | No | Yes | Slow (monomorphized) | `async`/`await` + threads |
| **Aster** | **Safe** | **Compile error** | **No** | **No** | **Fast (compile-once)** | **Threads + opt-in tasks** |

Generics compile once per package in dev builds (and specialize per type in `--release`), and packages compile separately in parallel to C11.

## Highlights

- **No derive boilerplate:** structs and enums get `Eq`, `Hash`, `Clone`, and `Display` automatically when their fields have them.
- **Uncolored, race-free concurrency:** no `async`/`await` — inferred `Sendable`, channels, `Mutex`, `select`, OS threads (`std/thread`), and opt-in Go-style tasks (`@aster/task`).
- **Auditable packages (`[allow]`):** declarative `aster.pkg` + SHA-256 `aster.lock` with zero build scripts; what a dependency uses of `unsafe`, C, files (`std/fs`) and other programs (`std/os`) must be approved in your root `aster.pkg`: `"@dave/runner" = ["std/fs", "std/os"]`.
- **Header-checked C / Rust / Zig interop:** companion `.c`/`.h` files, system libraries (`link = ["sqlite3"]`), or bundled static libraries — `extern "C"` signatures are checked against the C headers at build time.
- **Built-in property testing & LSP:** process-isolated `@test` runs with shrinking `test.check` in `std/test`, plus `aster lsp` and the full `std/` and runtime installed with the compiler.

---

## Learn & explore

- **[Learn Aster in 30 minutes](https://dspaccapeli.github.io/aster/book/learn/index.html)** — Primer, project layout, C interop, and guides for [Go](https://dspaccapeli.github.io/aster/book/learn/coming-from-go.html) and [Rust](https://dspaccapeli.github.io/aster/book/learn/coming-from-rust.html) developers.
- **[examples/](examples)** — Small runnable programs (`pipeline`, `closures`, `generics_traits`, `c_interop`, `parallel_workers`).
- **[docs/JSON.md](docs/JSON.md)** — The `--json` output of `aster check`, `build`, `test` and `query`, for editors, scripts and coding agents.
- **[SPEC.md](SPEC.md)** & **[docs/PRINCIPLES.md](docs/PRINCIPLES.md)** — Full language specification and design decisions (**P1–P7**, **D1–D24**).
- **[std/README.md](std/README.md)** & **[bench/README.md](bench/README.md)** — Portable standard library and benchmarks vs. C, Go, and Rust.

---

## Developing Aster

Requires Go (see [go.mod](go.mod)) and `clang` or `gcc` on macOS or Linux:

```sh
go build -o aster ./cmd/aster
go test ./...
ASTER_TEST_SANITIZERS=1 go test ./tests   # ASan / TSan / UBSan
ASTER_TEST_COMPILER=./aster go test -count=1 ./tests   # test this compiler, not one built from the checkout
```

Inside a checkout, `./aster` uses the local `std/` and `runtime/` automatically.

| Path | Contents |
| :--- | :--- |
| `cmd/aster` | CLI (`build`, `run`, `check`, `test`, `fmt`, `fetch`, `vendor`, `query`, `doc`, `lsp`, `init`, `env`) |
| `internal/` | Compiler passes (`lexer`, `parser`, `ast`, `types`, `borrow`, `pkg`, `codegen`, `driver`, `semantic`, `query`, `lsp`) |
| `runtime/`, `std/` | Minimal C11 runtime and portable standard library |
| `site/` | Website and tutorial book |
| `editors/tree-sitter/` | Tree-sitter grammar and highlight queries |
| `tests/`, `examples/`, `bench/` | End-to-end test suite, examples, and benchmarks |

## License

Dual-licensed under [Apache-2.0](LICENSE-APACHE) or [MIT](LICENSE-MIT), at your option.
