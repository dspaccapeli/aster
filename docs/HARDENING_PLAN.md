# Aster Hardening & Next-Steps Plan

Working checklist derived from the codebase status audit at `0673380`, ordered by [PRINCIPLES.md](PRINCIPLES.md): safety first (**P2**, **P3**), then build soundness and speed (**P1**, **P7**), then documentation alignment and stdlib usability (**P5**). Every slice ends with `go test ./...` and sanitizer runs passing (**P7**).

---

## Slice A — Runtime, `std/`, and UBSan

Goal: add UndefinedBehaviorSanitizer to the test harness (**P7**) and fix verified safe-code memory-safety, concurrency, and C11 UB bugs in `runtime/`, `std/`, and minimal codegen UB sites.

### UBSan & Codegen UB Sites
- [x] Add `"undefined"` (with `-fno-sanitize-recover=undefined`) to sanitizer runs in `internal/driver/cc.go` and `internal/driver/sanitizers_test.go` (and make sanitizer failure checks catch UBSan `runtime error:` reports).
- [x] Align opaque enum stack buffers with `_Alignas(max_align_t)` in `internal/codegen/c11.go` (`emitMatch`) and `internal/codegen/generic.go` (`renderOpaqueVariant`).
- [x] Guard `NULL + 0` and `memmove(NULL, NULL, 0)` UB in `Ptr<T>.add` / `Ptr<T>.copy_from` (`internal/codegen/ptr.go` + helpers in `runtime/runtime.h`), and use `memmove` for generic `Ptr<T>.write` (covers `core.split_at` on empty `Vec<T>`).

### C Runtime & Concurrency (`runtime/`)
- [x] `runtime/runtime.h`: guard `aster_chan_new(cap)` against integer overflow / infinite loop (`cap == 0`, `mark` shift, `one_lap`, `cap * sizeof(_Atomic size_t)`) and add block refcounting (`aster_chan_retain_block` / `aster_chan_release_block`) for `select`.
- [x] `runtime/runtime.h`: fix signed-overflow UB in `aster_atomic_add` and make `aster_f2i_isize`/`aster_f2i_usize` pointer-width safe.
- [x] `runtime/runtime.h` + `runtime/task.c`: move per-TU `static` globals (`aster_join_threads`, `aster_cpu_count`, `aster_select_seed`) out of `runtime.h` into `runtime/task.c` so they exist once per program.
- [x] `runtime/net.c`: fix `aster_net_connect` by registering with the poller *after* `connect()` returns `EINPROGRESS` and looping cleanly on `EALREADY`/`EINPROGRESS` after `wait_fd`.
- [x] `runtime/net.c`: fix concurrent waiter clobber in `wait_fd` (use CAS instead of unconditional `atomic_store(g, NET_IDLE)` when `v == NET_READY`).
- [x] `runtime/net.c`: wake parked tasks on `poller_unregister`/`aster_net_close` (with Dekker re-check of `d->polled` in `wait_fd`), set `FD_CLOEXEC` on `kqueue()`, check `fcntl(F_GETFL)`, zero `epoll_event` on `EPOLL_CTL_DEL`, guard `send() == 0`, and use `strerror_r`.
- [x] `runtime/net.c`: copy/NUL-terminate `host` and reject embedded `\0` bytes in `resolve()`, preserving `errno` on `EAI_SYSTEM`.
- [x] `runtime/task.c`: unpoison recycled stacks in `stack_put()` under ASan (`__asan_unpoison_memory_region`).
- [x] `runtime/task.c`: mark `aster_task_main` with `__attribute__((used))` so `-O2 -flto` cannot strip/internalize it.
- [x] `runtime/task.c`: use monotonic timed waits (`pthread_cond_timedwait_relative_np` on macOS, `CLOCK_MONOTONIC` condattr on Linux), saturate deadline arithmetic in `aster_task_sleep_ms` and `cond_timedwait_ms`, restrict `wake()` state transitions, and stop 100 Hz idle wakeups in `timer_main` when all workers are idle.

### Standard Library (`std/`)
- [x] `std/sync/sync.aster`: retain channel blocks in `Select.recv` and release them between wait rounds and in `impl Drop for Select` (closes safe-code UAF on temporary `Receiver<T>`).
- [x] `std/sync/sync.aster`: saturate `Select.timeout` deadline arithmetic against `i64` overflow.
- [x] `std/core/text.aster`: NUL-terminate `Builder.with_capacity(n)` when `n > 0` so `as_ptr()` upholds its documented invariant.
- [x] `std/net/net.aster`: check for negative error return in `Listener.port()` instead of silently casting `-errno as u16`.

### Verification
- [x] Add regression tests covering every Slice A fix (temporary `Receiver` in `select`, `Select.timeout` / `task.sleep` overflow, `aster_chan_new` huge capacity, `net.connect` async handshake & close-while-parked & embedded-NUL host, concurrent `accept`, task stack reuse under ASan, `Builder.with_capacity`, `core.split_at` on empty `Vec`).
- [x] Verify `go vet ./...`, `go test ./...`, and `ASTER_TEST_SANITIZERS=1 go test ./internal/driver` (ASan + TSan + UBSan) all pass.

---

## Slice B — Borrow Checker, Type Checker & Codegen Soundness

Goal: close verified safe-code compiler soundness holes (**P2**, **P3**) and start building direct unit tests for `internal/types` and `internal/codegen`.

### Borrow Checker & Safety (`internal/borrow`, `internal/types`)
- [x] Track by-reference operand holds across call and index arguments so `f(r, take(sink r))`, `r.method(take(sink r))`, `a[take(sink a)]`, and `f(s[0], overwrite(inout s))` are rejected.
- [x] Stop appending field projections past `ExprIndex` and `borrow` views in `extractPath` (`internal/borrow/exclusivity.go`) and `noteFieldChain` (`internal/types/checker_closure.go`) so `f(bag[0].a, inout bag.items)` is rejected.
- [x] Enforce `@copy` + `impl<T> Drop` mutual exclusion on generic struct/enum templates (`internal/types/checker_decl.go`, `checker_generic.go`).
- [x] Fix resource leaks: include `ExprLambda` and `ExprField` in `isOwnedRvalue` (`internal/borrow/temps.go`), drop `let _ = <opaque>` in `internal/codegen/c11.go`, and fix `ClosureCalls` ordering/pending-temp tracking in `internal/borrow/ownership.go`.
- [x] Close `unsafe` boundary leaks: forbid `unsafe fn` in trait impls / `Drop.drop`, and decide/enforce whether escaping `owned fn`/`once fn` inherit `unsafeDepth` (`SPEC.md` §4.7).
- [x] Protect `Map.as_slice` / `Entry.key` from safe-code mutation (e.g., read-only `borrow` views or read-only `for` protocol without breaking `for e in m { e.key }`).

### Type Checker & Codegen Bugs
- [x] Enforce trait bounds declared on generic structs/enums (`struct S<T: Ord>`) or reject them explicitly if unsupported.
- [x] Resolve `Self` inside compound types (`Option<Self>`, `Slice<Self>`) and method bodies.
- [x] Align trait coherence and `impl<T> Trait for pkg.Box<T>` parsing with **D11**.
- [x] Fix local-variable shadowing by package aliases in method calls (`vec.push(x)` when `import "std/vec"` is in scope).
- [x] Fix `OwnedAsScoped` temporary double-eval / C compile error, `renderClosureCall` callee double-eval, and `ExprTry` (`?`) with `e.lamRetOut`.
- [x] Fix `opaque(t)` handling in generic scoped closures (`internal/codegen/closure.go`) and slice literals (`internal/types/checker_slice.go`, `internal/codegen/c11.go`).
- [x] Fix empty traits (`trait Marker {}`) and empty generic enums, private `@derive` / private generic drop forward prototypes, `ast.Cloner.Type` (`TypeOwned`/`TypeOnce`), and `extern "C"` `str` return / `inout` / `pub extern "C"`.
- [x] Add unit tests in `internal/types` and `internal/borrow` for all soundness regressions.

---

## Slice C — Build Cache Soundness (P1), CLI Hygiene & Documentation Sync

Goal: ensure incremental builds never link stale/corrupt objects (**P1**), tighten CLI behavior, and align all docs with slices 09–22.

### Build Driver & CLI (`internal/driver`, `cmd/aster`)
- [x] Propagate transitive `NeedsDrop` in `.iface` and hash emitted `.h` in dependency invalidation so private-field layout/drop edits inside `pub struct`s always recompile dependents cleanly.
- [x] Include `isMainPkg` in `pkgMeta` so switching a package between library and entry binary never reuses the wrong `.o`.
- [x] Prevent cache stem collisions across sibling standalone files (`BuildFile`) and `"a/b"` vs `"a_b"` package names; key cache by toolchain; use atomic temp+rename writes.
- [x] Replace line-prefix `import ` blanking in `internal/driver/check.go` with lexer-based import skipping.
- [x] Fix `aster run <pkg-dir>` `/tmp/aster-run-*` leak on error/non-zero exit (`cmd/aster/main.go`), allow flexible flag placement, reject invalid flags per subcommand, and add `--help`/`--version`/`--sanitizer`.
- [x] Add a Linux CI workflow running `go test ./...` + ASan/LSan + TSan + UBSan.

### Documentation & Examples Sync
- [x] Update `README.md` (slices 01–22, `std/` table, `runtime/` table, remove stale limitations on owned closures, generic functions over generic structs, and `select`).
- [x] Update `CLAUDE.md` (`D1–D12`), `ROADMAP.md` (accurate slice descriptions), `std/README.md`, and `SPEC.md` (`owned`/`once` keywords, EBNF, `std/map`, `net.c`, section 3.5/4 ordering, ABI note, remove non-existent `char`/`swap` claims or mark planned).
- [x] Refresh `examples/closures/main.aster` and add examples covering containers, tasks, channels/`select`, and `std/net`.

---

## Slice D+ — Real-Program Standard Library

Goal: fill the highest-leverage gaps needed to write everyday CLI and server programs in Aster.

- [x] `std/fs` and `std/os`: file reading/writing/metadata, CLI `args`, environment variables, process exit/status.
- [x] `str` operations: sub-slicing (`s[a..b]`), `split`, `trim`, `find`, `contains`, `starts_with`/`ends_with`, number parsing (`parse_i64`, `parse_f64`).
- [x] `std/time`: monotonic `Instant` / `Duration`, wall clock.
- [x] Core ergonomics: generic `swap<T>`, `Ord` impls for primitives and `str`, `Option`/`Result` helper methods, `Slice.get(i) -> Option<T>` (**P4**).
- [x] Generic `JoinHandle<T>` / `Task<T>` (`std/thread`, `std/task`).
- [x] `std/net` & concurrency polish: socket read/write/connect/accept timeouts, `shutdown`, `select` send cases, work-stealing pool under `thread.join` (note: DNS `getaddrinfo` remains synchronous).
