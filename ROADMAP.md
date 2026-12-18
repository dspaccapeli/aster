# Aster v0.1 Vertical Slice Roadmap

**Status: the seven v0.1 slices and slices 08–22 have landed; [docs/DEVLOG.md](docs/DEVLOG.md) tells how.** Remaining gaps against the design are listed as implementation notes in [SPEC.md](SPEC.md), and the next steps below. Aster was built as end-to-end vertical slices: every slice produces a working, testable compiler that compiles real `.aster` programs to native binaries via C11.

| Slice | Name | Core Capability | Spec File |
| :--- | :--- | :--- | :--- |
| **01** | Walking Skeleton | `fn main`, primitives, `let`/`var`, `if`/`while`, calls, `extern "C"`, C11 + `cc` | [01-walking-skeleton.md](docs/slices/01-walking-skeleton.md) |
| **02** | Structs, Enums & `match` | `struct`, tagged-union `enum`, shallow `match`, `?`, `Slice`/`str`, `for`, `panic` | [02-structs-and-enums.md](docs/slices/02-structs-and-enums.md) |
| **03** | Ownership, Exclusivity & `Drop` | `@copy` vs move, `let`/`inout`/`sink`, call-site aliasing, deterministic `Drop` | [03-ownership-and-drop.md](docs/slices/03-ownership-and-drop.md) |
| **04** | Flat Traits & Witness Generics | `trait`/`impl`, `AsterTypeInfo`, witness tables, destination-passing generics, `@derive` | [04-traits-and-generics.md](docs/slices/04-traits-and-generics.md) |
| **05** | Packages & Incremental Builds | Acyclic package DAG, `pub`/`import`, `.iface` + `.h` + `.o` caching, coherence | [05-packages-and-incremental.md](docs/slices/05-packages-and-incremental.md) |
| **06** | Stdlib & OS-Thread Parallelism | `std/core`, `std/thread`, `thread.spawn`, function pointers, pthread parallelism | [06-std-and-parallelism.md](docs/slices/06-std-and-parallelism.md) |
| **07** | Release Mode & Polish | `--release` (`-O2 -flto`), `tcc` dev mode, `aster check`, diagnostics, benchmarks | [07-release-and-polish.md](docs/slices/07-release-and-polish.md) |
| **08** | Non-escaping Closures | `scoped fn(...)` parameters, `\|x\| ...` closures borrowing their captures for one call, capture-aware exclusivity | [08-closures.md](docs/slices/08-closures.md) |
| **09** | Owned Closures | Closures that own their environment: stored callbacks, returned closures, `thread.spawn` taking a closure | [09-owned-closures.md](docs/slices/09-owned-closures.md) |
| **10** | Generic Structs & Containers | `struct Vec<T>`, `impl<T>`, `borrow` accessors, `Vec<T>`, `Map<K, V>` *(landed via slices 12 & 14)* | [10-generic-structs-and-containers.md](docs/slices/10-generic-structs-and-containers.md) |
| **11** | `aster check` on Packages | `check` on directories and imports; single files with imports for `check`, `build` and `run` | [11-check-packages.md](docs/slices/11-check-packages.md) |
| **12** | `Vec<T>` and `String` | Generic structs across packages, named accessors, `std/vec` (text unified in slice 13) | [12-vec-and-string.md](docs/slices/12-vec-and-string.md) |
| **13** | One text type | `str` stored anywhere, shared with a count; `core.Builder` (originally `string.Builder`) | [13-one-text-type.md](docs/slices/13-one-text-type.md) |
| **14** | Loops over containers and `Map` | `for x in v`, `Hash`, `Map<K, V>` | [14-loops-and-map.md](docs/slices/14-loops-and-map.md) |
| **15** | Compile generic code once | One generics model: functions and generic struct methods checked and compiled once | [15-compile-generics-once.md](docs/slices/15-compile-generics-once.md) |
| **16** | `std/sync` | `Mutex<T>`, `Shared<T>`, `Atomic`, bounded channels (D12, option A) | [16-sync.md](docs/slices/16-sync.md) |
| **17** | Fork-join | `task.join` (originally `thread.join`), `core.split_at`, writable views | [17-fork-join.md](docs/slices/17-fork-join.md) |
| **18** | `select` | `sync.select` over channels (recv & send cases), with timeouts | [18-select.md](docs/slices/18-select.md) |
| **19** | Tasks | `std/task`: stackful tasks on one worker per CPU, parkers for every wait (D12, option B) | [19-tasks.md](docs/slices/19-tasks.md) |
| **20** | `std/net` | TCP over a kqueue/epoll poller that parks tasks, with read/write/connect/accept timeouts | [20-net.md](docs/slices/20-net.md) |
| **21** | Run queue per worker | Go's run queues and work stealing | [21-scheduler.md](docs/slices/21-scheduler.md) |
| **22** | Lock-free channels | Rust's bounded channel; Go's wait before stealing a woken task | [22-channels.md](docs/slices/22-channels.md) |
| **23** | Package management *(planned)* | `aster.pkg`/`aster.lock`, scoped `@org/pkg` imports, `allow_unsafe` auditing, global `.o` cache | [23-package-management.md](docs/slices/23-package-management.md) |
| **24** | Official `@aster/` packages *(planned)* | Freeze minimal `std/`, `io.Reader`/`Writer`, extract `@aster/task` and `@aster/net` | [24-official-packages.md](docs/slices/24-official-packages.md) |

## Working Rules
- **Always green:** Every slice ends with automated Go tests (`go test ./...`) covering both positive (compile + run + assert output/exit code) and negative (expected compile error) cases.
- **No speculative code:** Only add AST nodes, type rules, and C11 emission needed by the current slice.
- **Spec alignment:** All language semantics follow [SPEC.md](SPEC.md).

## Next steps

Slices 01–22, the hardening & stdlib plan ([docs/HARDENING_PLAN.md](docs/HARDENING_PLAN.md): UBSan, borrow/type soundness, cache soundness, `std/fs`, `std/os`, `std/time`, `std/text`, `swap<T>`, generic `JoinHandle<T>`/`Task<T>`, `select` send cases, socket timeouts, Linux CI), the minimal `runtime/` + package-owned C layout (**D13**, **D14**), parallel C compilation, `==`/`!=` via `Eq`, and `Slice<T>` sub-slicing (`s[a..b]`) have all landed.

### Planned major slices
1. **Slice 23 — Package management, scoped imports & `allow_unsafe`** ([23-package-management.md](docs/slices/23-package-management.md)): `aster.pkg`/`aster.lock`, `@org/pkg` imports, `aster fetch`/`aster vendor`, compiler-enforced `allow_unsafe`, and a shared machine-wide build cache (`~/.cache/aster/`).
2. **Slice 24 — Official `@aster/` packages & minimal `std/`** ([24-official-packages.md](docs/slices/24-official-packages.md)): freeze `std/` to 11 portable core packages, add `io.Reader`/`io.Writer`, and extract `@aster/task` and `@aster/net`.
