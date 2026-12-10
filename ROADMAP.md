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
| **09** | Owned Closures *(proposed, not started)* | Closures that own their environment: stored callbacks, returned closures, `thread.spawn` taking a closure | [09-owned-closures.md](docs/slices/09-owned-closures.md) |

## Working Rules
- **Always green:** Every slice ends with automated Go tests (`go test ./...`) covering both positive (compile + run + assert output/exit code) and negative (expected compile error) cases.
- **No speculative code:** Only add AST nodes, type rules, and C11 emission needed by the current slice.
- **Spec alignment:** All language semantics follow [SPEC.md](SPEC.md).

## Next steps

Ordered by what unblocks the most. Items 1-3 are small and remove sharp edges in what already exists; 4-7 are the v0.2 direction.

1. **Fix `Slice<T>` across packages (bug).** Each package emits its own C struct for `Slice<i32>`, so passing a slice to a function in another package does not compile. This blocks any library helper that takes a slice, including the stdlib helpers below. Likely fix: emit one canonical slice type per element type in a shared header, or a single runtime `AsterSlice` plus per-package casts.
2. **Closures in generic functions, and `Fn(T)` types.** Slice 08 rejects both, which is why `for_each`, `sort_by` and `map` over `Slice<T>` cannot be written yet. The lifted closure body needs the enclosing function's type-info and witness parameters (capture them into the environment), and closure parameter types need to substitute type arguments at generic call sites.
3. **Small slice 08 follow-ups.** Pass a named function where a `Fn` is expected; per-field captures so `f(inout s.a, |x| s.b + x)` is accepted; check the generated C against the `tcc` dev backend.
4. **`unsafe` marker on `extern "C"` calls.** Today every `extern "C"` function is callable from safe code, and `std/thread` exposes `rawptr`-taking wrappers. This is the largest hole in the "memory safe" claim.
5. **Statement-scoped projections, then `Vec<T>` / `Map<K, V>`.** The reserved `borrow` accessor (SPEC section 4.6). `Mutex::lock` can be written as a projection. Needs a typed-pointer primitive inside `unsafe`, because `rawptr` has no operations.
6. **Owned closures (slice 09).** Design written, see [09-owned-closures.md](docs/slices/09-owned-closures.md). Do it after 2, so closures work with the generic stdlib.
7. **Scoped threads and a generic `Mutex<T>`**, then remove the `rawptr` handle-sharing APIs from `std/thread`.

Smaller known gaps: match-arm binding modes (`Variant(sink v)`) are specified but not parsed; `borrow` is not reserved by the lexer; a `JoinHandle` that is never joined leaks its thread record; one syntax error can produce many follow-on diagnostics; parallel compilation of independent packages (the benchmarks show process spawning dominates build time).
