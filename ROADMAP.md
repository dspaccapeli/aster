# Aster v0.1 Vertical Slice Roadmap

**Status: all seven v0.1 slices have landed, and slice 08 (non-escaping closures) has been added on top.** Remaining gaps against the design are listed as implementation notes in [SPEC.md](SPEC.md). Aster v0.1 was built as **7 end-to-end vertical slices** on top of the current Go compiler scaffold. Every slice produces a working, testable compiler that compiles real `.aster` programs to native binaries via C11.

| Slice | Name | Core Capability | Spec File |
| :--- | :--- | :--- | :--- |
| **01** | Walking Skeleton | `fn main`, primitives, `let`/`var`, `if`/`while`, calls, `extern "C"`, C11 + `cc` | [01-walking-skeleton.md](docs/slices/01-walking-skeleton.md) |
| **02** | Structs, Enums & `match` | `struct`, tagged-union `enum`, shallow `match`, `?`, `Slice`/`str`, `for`, `panic` | [02-structs-and-enums.md](docs/slices/02-structs-and-enums.md) |
| **03** | Ownership, Exclusivity & `Drop` | `@copy` vs move, `let`/`inout`/`sink`, call-site aliasing, deterministic `Drop` | [03-ownership-and-drop.md](docs/slices/03-ownership-and-drop.md) |
| **04** | Flat Traits & Witness Generics | `trait`/`impl`, `AsterTypeInfo`, witness tables, destination-passing generics, `@derive` | [04-traits-and-generics.md](docs/slices/04-traits-and-generics.md) |
| **05** | Packages & Incremental Builds | Acyclic package DAG, `pub`/`import`, `.iface` + `.h` + `.o` caching, coherence | [05-packages-and-incremental.md](docs/slices/05-packages-and-incremental.md) |
| **06** | Stdlib & OS-Thread Parallelism | `std/core`, `std/thread`, `thread.spawn`, `Mutex`, `Channel`, `Atomic` | [06-std-and-parallelism.md](docs/slices/06-std-and-parallelism.md) |
| **07** | Release Mode & Polish | `--release` (`-O2 -flto`), `tcc` dev mode, `aster check`, diagnostics, benchmarks | [07-release-and-polish.md](docs/slices/07-release-and-polish.md) |
| **08** | Non-escaping Closures *(post-v0.1)* | `Fn(...)` parameters, `\|x\| ...` closures borrowing their captures for one call, capture-aware exclusivity | [08-closures.md](docs/slices/08-closures.md) |

## Working Rules
- **Always green:** Every slice ends with automated Go tests (`go test ./...`) covering both positive (compile + run + assert output/exit code) and negative (expected compile error) cases.
- **No speculative code:** Only add AST nodes, type rules, and C11 emission needed by the current slice.
- **Spec alignment:** All language semantics follow [SPEC.md](SPEC.md).
