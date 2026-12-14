# Aster v0.1 Vertical Slice Roadmap

**Status: all seven v0.1 slices have landed, slice 08 (non-escaping closures) has been added on top, and its follow-ups (generic closures, named functions, per-field captures), `unsafe`, `Ptr<T>` and the cross-package `Slice<T>` fix have landed after it.** Remaining gaps against the design are listed as implementation notes in [SPEC.md](SPEC.md). Aster v0.1 was built as **7 end-to-end vertical slices** on top of the current Go compiler scaffold. Every slice produces a working, testable compiler that compiles real `.aster` programs to native binaries via C11.

| Slice | Name | Core Capability | Spec File |
| :--- | :--- | :--- | :--- |
| **01** | Walking Skeleton | `fn main`, primitives, `let`/`var`, `if`/`while`, calls, `extern "C"`, C11 + `cc` | [01-walking-skeleton.md](docs/slices/01-walking-skeleton.md) |
| **02** | Structs, Enums & `match` | `struct`, tagged-union `enum`, shallow `match`, `?`, `Slice`/`str`, `for`, `panic` | [02-structs-and-enums.md](docs/slices/02-structs-and-enums.md) |
| **03** | Ownership, Exclusivity & `Drop` | `@copy` vs move, `let`/`inout`/`sink`, call-site aliasing, deterministic `Drop` | [03-ownership-and-drop.md](docs/slices/03-ownership-and-drop.md) |
| **04** | Flat Traits & Witness Generics | `trait`/`impl`, `AsterTypeInfo`, witness tables, destination-passing generics, `@derive` | [04-traits-and-generics.md](docs/slices/04-traits-and-generics.md) |
| **05** | Packages & Incremental Builds | Acyclic package DAG, `pub`/`import`, `.iface` + `.h` + `.o` caching, coherence | [05-packages-and-incremental.md](docs/slices/05-packages-and-incremental.md) |
| **06** | Stdlib & OS-Thread Parallelism | `std/core`, `std/thread`, `thread.spawn`, `Mutex`, `Channel`, `Atomic` | [06-std-and-parallelism.md](docs/slices/06-std-and-parallelism.md) |
| **07** | Release Mode & Polish | `--release` (`-O2 -flto`), `tcc` dev mode, `aster check`, diagnostics, benchmarks | [07-release-and-polish.md](docs/slices/07-release-and-polish.md) |
| **08** | Non-escaping Closures *(post-v0.1)* | `scoped fn(...)` parameters, `\|x\| ...` closures borrowing their captures for one call, capture-aware exclusivity | [08-closures.md](docs/slices/08-closures.md) |
| **09** | Owned Closures *(proposed, not started)* | Closures that own their environment: stored callbacks, returned closures, `thread.spawn` taking a closure | [09-owned-closures.md](docs/slices/09-owned-closures.md) |
| **10** | Generic Structs & Containers *(proposed, not started)* | `struct Vec<T>`, `impl<T>`, `borrow` accessors, `Vec<T>`, `Map<K, V>` | [10-generic-structs-and-containers.md](docs/slices/10-generic-structs-and-containers.md) |
| **11** | `aster check` on Packages *(investigation, not started)* | Why `check` cannot handle imports, and how it should | [11-check-packages.md](docs/slices/11-check-packages.md) |

## Working Rules
- **Always green:** Every slice ends with automated Go tests (`go test ./...`) covering both positive (compile + run + assert output/exit code) and negative (expected compile error) cases.
- **No speculative code:** Only add AST nodes, type rules, and C11 emission needed by the current slice.
- **Spec alignment:** All language semantics follow [SPEC.md](SPEC.md).

## Next steps

Items 1-4 of the previous list are done: `Slice<T>`, `Option<T>` and `Result<T, E>` now have one C type shared by every package; `scoped fn(T)` types, `Slice<T>` parameters and closures work in generic functions; named functions can be passed as closures and captures are tracked per field; `extern "C"` calls and the new typed pointer `Ptr<T>` require `unsafe`. The typed-pointer part of the old item 5 is done too. What is left:

1. **Generic structs, `borrow` accessors, `Vec<T>`, `Map<K, V>`.** Designed in [10-generic-structs-and-containers.md](docs/slices/10-generic-structs-and-containers.md). Generic structs come first: nothing else can be written as a library type without them.
2. **Slice literals that outlive their block.** A slice literal is a block-scoped C compound literal, so `fn f() -> Slice<i32> { let s: Slice<i32> = [1, 2]; return s }` returns a dangling pointer and the checker accepts it. Reject returning or storing a slice that does not come from a parameter, or move literals to static storage.
3. **Swapping elements in generic code.** Moving an element out of a `Slice<T>` index is rejected, so `sort_by<T>` cannot be written. A `swap(inout a, inout b)` intrinsic or `Ptr<T>`-based helper in `std/core` would unblock it (and a generic `swap<T>`).
4. **Owned closures (slice 09).** Design written, see [09-owned-closures.md](docs/slices/09-owned-closures.md). Now unblocked by the generic-closure work.
5. **Scoped threads and a generic `Mutex<T>`**, then remove the `rawptr` handle-sharing APIs from `std/thread` (they are `unsafe fn` now, which makes the hole visible but does not close it).
6. **Run the `tcc` dev backend over the closure and pointer programs.** `TestClosureProgramsBuildWithTCC` exists and skips when `tcc` is not on `PATH`.

Smaller known gaps: static methods (`Type.new()`) do not exist, so constructors are free functions; `for x in slice` is not supported (only `for i in a..b`); match-arm binding modes (`Variant(sink v)`) are specified but not parsed; `borrow` is not reserved by the lexer; a `JoinHandle` that is never joined leaks its thread record; one syntax error can produce many follow-on diagnostics; parallel compilation of independent packages (the benchmarks show process spawning dominates build time).
