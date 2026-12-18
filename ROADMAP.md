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
| **08** | Non-escaping Closures *(post-v0.1)* | `scoped fn(...)` parameters, `\|x\| ...` closures borrowing their captures for one call, capture-aware exclusivity | [08-closures.md](docs/slices/08-closures.md) |
| **09** | Owned Closures *(done)* | Closures that own their environment: stored callbacks, returned closures, `thread.spawn` taking a closure | [09-owned-closures.md](docs/slices/09-owned-closures.md) |
| **10** | Generic Structs & Containers *(done via slices 12 & 14)* | `struct Vec<T>`, `impl<T>`, `borrow` accessors, `Vec<T>`, `Map<K, V>` | [10-generic-structs-and-containers.md](docs/slices/10-generic-structs-and-containers.md) |
| **11** | `aster check` on Packages | `check` on directories and imports; single files with imports for `check`, `build` and `run` | [11-check-packages.md](docs/slices/11-check-packages.md) |
| **12** | `Vec<T>` and `String` | Generic structs across packages, named accessors, `std/vec` (text unified in slice 13) | [12-vec-and-string.md](docs/slices/12-vec-and-string.md) |
| **13** | One text type | `str` stored anywhere, shared with a count; `core.Builder` (originally `string.Builder`) | [13-one-text-type.md](docs/slices/13-one-text-type.md) |
| **14** | Loops over containers and `Map` | `for x in v`, `Hash`, `Map<K, V>` | [14-loops-and-map.md](docs/slices/14-loops-and-map.md) |
| **15** | Compile generic code once (done) | One generics model: functions and generic struct methods checked and compiled once | [15-compile-generics-once.md](docs/slices/15-compile-generics-once.md) |
| **16** | `std/sync` | `Mutex<T>`, `Shared<T>`, `Atomic`, bounded channels (D12, option A) | [16-sync.md](docs/slices/16-sync.md) |
| **17** | Fork-join | `thread.join`, `core.split_at`, writable views | [17-fork-join.md](docs/slices/17-fork-join.md) |
| **18** | `select` | `sync.select` over channels, with timeouts | [18-select.md](docs/slices/18-select.md) |
| **19** | Tasks | `std/task`: stackful tasks on one worker per CPU, parkers for every wait (D12, option B) | [19-tasks.md](docs/slices/19-tasks.md) |
| **20** | `std/net` | TCP over a kqueue/epoll poller that parks tasks | [20-net.md](docs/slices/20-net.md) |
| **21** | Run queue per worker | Go's run queues and work stealing | [21-scheduler.md](docs/slices/21-scheduler.md) |
| **22** | Lock-free channels | Rust's bounded channel; Go's wait before stealing a woken task | [22-channels.md](docs/slices/22-channels.md) |
| **23** | Package management *(planned)* | `aster.pkg`/`aster.lock`, scoped `@org/pkg` imports, `allow_unsafe` auditing, global `.o` cache | [23-package-management.md](docs/slices/23-package-management.md) |
| **24** | Official `@aster/` packages *(planned)* | Freeze minimal `std/`, `io.Reader`/`Writer`, extract `@aster/task` and `@aster/net` | [24-official-packages.md](docs/slices/24-official-packages.md) |

## Working Rules
- **Always green:** Every slice ends with automated Go tests (`go test ./...`) covering both positive (compile + run + assert output/exit code) and negative (expected compile error) cases.
- **No speculative code:** Only add AST nodes, type rules, and C11 emission needed by the current slice.
- **Spec alignment:** All language semantics follow [SPEC.md](SPEC.md).

## Next steps

Items 1-4 of the previous list are done: `Slice<T>`, `Option<T>` and `Result<T, E>` now have one C type shared by every package; `scoped fn(T)` types, `Slice<T>` parameters and closures work in generic functions; named functions can be passed as closures and captures are tracked per field; `extern "C"` calls and the new typed pointer `Ptr<T>` require `unsafe`. The typed-pointer part of the old item 5 is done too. What is left:

1. **Containers are done:** `Vec<T>`, one text type, `for x in v` and `Map<K, V>` ([slices 12](docs/slices/12-vec-and-string.md) to [14](docs/slices/14-loops-and-map.md)). **One generics model** ([slice 15](docs/slices/15-compile-generics-once.md)) is done: generic functions, structs and enums are compiled once, with several bounds, `@derive` on generic types, and `Option`/`Result` as ordinary enums of `std/core`. `Display` gives one `print` for every type. Then `==` through `Eq`, and text operations (`s[a..b]`, `split`, `find`, parsing numbers).
2. ~~Slice literals that outlive their block.~~ Done: slices can only be used or passed to a call (SPEC section 3.2). Returning a slice derived from a parameter, and `s[a..b]`, could be allowed later.
3. **Swapping elements in generic code.** Moving an element out of a `Slice<T>` index is rejected, so `sort_by<T>` cannot be written. A `swap(inout a, inout b)` intrinsic or `Ptr<T>`-based helper in `std/core` would unblock it (and a generic `swap<T>`).
4. ~~Owned closures (slice 09).~~ Done: `owned fn` and `once fn`, and `thread.spawn` takes a closure ([09-owned-closures.md](docs/slices/09-owned-closures.md)).
5. **Concurrency, option A (D12)**: `std/sync` (`Mutex<T>`, `Shared<T>`, `Atomic`, bounded channels) is done
   ([slice 16](docs/slices/16-sync.md)), and so is fork-join with `thread.join` and `core.split_at`
   ([slice 17](docs/slices/17-fork-join.md)). `select` over channels is done too ([slice 18](docs/slices/18-select.md)). Next: a work-stealing pool under `join`, send
   cases in `select`, and a `std/time` ([concurrency-options.md](docs/concurrency-options.md)).
6. **Concurrency, option B (D12)**: tasks, a scheduler and timers are done ([slice 19](docs/slices/19-tasks.md)), with a
   run queue per worker and work stealing since [slice 21](docs/slices/21-scheduler.md): `task.spawn`
   over the same `std/sync` types. TCP with a network poller is done too ([slice 20](docs/slices/20-net.md)): `std/net`,
   whose sockets park tasks. Channels are lock-free since [slice 22](docs/slices/22-channels.md). Next: read and write timeouts, and the test
   suite on Linux in CI (the generated C has been checked there by hand).
7. **Run the `tcc` dev backend over the closure and pointer programs.** `TestClosureProgramsBuildWithTCC` exists and skips when `tcc` is not on `PATH`.

Smaller known gaps: a match binding cannot change its payload in place (`Variant(inout v)`), though `match sink` moves it out; one syntax error can produce many follow-on diagnostics; parallel compilation of independent packages (the benchmarks show process spawning dominates build time).
