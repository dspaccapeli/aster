# Slice 24: Official `@aster/` Packages (`@aster/task`, `@aster/net`) & Minimal `std/`

**Status: planned.** Depends on [Slice 23](23-package-management.md) (or can start with in-repo `@aster/` resolution if staged ahead of remote fetching).

Now that `runtime/` is a minimal core with a 3-callback Parker hook (D13) and `std/thread` is completely separate from
`std/task` (D14), neither `std/task` nor `std/net` is imported by any other package in `std/`. This slice makes the
3-tier library boundary explicit — **minimal `std/` core**, **official `@aster/*` packages**, and **community
packages** — and dogfoods Slice 23 by moving `task` and `net` out of `std/` as the first two `@aster/` packages.

## The 3-tier library boundary

1. **`std/` — Minimal, portable core (shipped with the compiler, strict stability):**
   - Universal vocabulary: `std/core`, `std/vec`, `std/map`, `std/text`, `std/mem`.
   - Portable OS & thread basics: `std/io`, `std/os`, `std/fs`, `std/time`, `std/thread`, `std/sync`.
   - Contains **zero** per-architecture assembly and **zero** platform-specific event loops (`kqueue`/`epoll`/`IOCP`).

2. **`@aster/*` — Official first-party packages (independently versioned):**
   - **`@aster/task`**: M:N work-stealing stackful task scheduler + fork-join `task.join`, registering with `runtime/core.c`'s Parker hook (D13, D14).
   - **`@aster/net`**: Non-blocking `kqueue`/`epoll` TCP/UDP poller that parks tasks via the Parker hook.
   - Future official packages (`@aster/json`, `@aster/http`, `@aster/tls`, `@aster/sqlite`, etc.) follow the same model.
   - **Contract:** Maintained under the Aster umbrella (one canonical scheduler and socket stack, P5), independently semver-versioned outside `std/`'s stability freeze, and CI-verified under ASan/TSan/UBSan against every compiler release (P7).

3. **Community packages (`@<org>/<name>`):**
   - Pinned in `aster.pkg` / `aster.lock`; pure-Aster packages are compiler-guaranteed memory-safe, while C wrappers explicitly declare their trust boundary via `allow_unsafe`.

## Small composition traits in `std/io`

To let `@aster/*` and community packages compose cleanly without bloating `std/`, add two minimal traits in `std/io`
(following Go's `io.Reader`/`io.Writer`, P5):

```aster
pub trait Reader {
    fn read(inout self, max: usize) -> Result<str, io.Error>
}

pub trait Writer {
    fn write(inout self, data: str) -> Result<usize, io.Error>
}
```

*(Exact error type / buffer signature to be finalized against `std/fs.File`, `@aster/net.Conn`, and `std/core.Builder`
so all three implement them cleanly without extra copies.)*

Because traits compile once via witness tables (D3), generic helpers over `R: io.Reader` or `W: io.Writer` compile
fast and incur no GC heap-boxing.

## Extracting `@aster/task` and `@aster/net`

- Move `std/task/` (`task.aster`, `task.c`) → `@aster/task` and `std/net/` (`net.aster`, `net.c`) → `@aster/net`.
- Both packages are the first real dogfood test of Slice 23:
  - Declared in `aster.pkg` with `allow_unsafe = ["@aster/task", "@aster/net"]`.
  - Companion `.c` files (`task.c`, `net.c`) compile against `runtime/runtime.h` and link only when imported.
  - `std/sync` continues to work identically on OS threads without `@aster/task`, and automatically parks tasks once `@aster/task` is imported.
- Update `examples/tasks_net`, `bench/testdata/kernels/` (`echo`, `pipeline`, `psort`, `spawn`), `tests/`, `README.md`, `std/README.md`, and `docs/PRINCIPLES.md`.

## Done when

- `std/` contains only the 11 minimal core packages (`core`, `vec`, `map`, `text`, `mem`, `io`, `os`, `fs`, `time`, `thread`, `sync`) with zero assembly and zero network poller code.
- `io.Reader` and `io.Writer` are in `std/io` and implemented by `fs.File`, `core.Builder`, and `@aster/net.Conn`, with a generic streaming helper test.
- `@aster/task` and `@aster/net` build and pass all existing task, scheduler, fork-join, select, and net tests via `aster.pkg` + `allow_unsafe`.
- `go test ./...`, sanitizer runs (`ASan`, `TSan`, `UBSan`), and `go run ./bench/runtimebench` all pass (P7).
