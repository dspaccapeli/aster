# Slice 23: Package Management, Scoped Imports & `allow_unsafe`

**Status: planned.**

Aster compiles packages separately to `.iface` + `.h` + `.o` (slice 05, P1), compiles generics once per package (D3),
and supports companion `*.c`/`*.h` files in any package directory (D13). Together, those make a package manager that
needs **no central registry**, **no build scripts**, and **no per-project recompilation of dependencies**, while
enforcing **package-level `unsafe` auditing** across the dependency graph (P2, P5, P6).

## What a project writes

A project root has an `aster.pkg` manifest (declarative, no executable code):

```toml
name = "myapp"

[deps]
"@aster/task" = { git = "https://github.com/aster-lang/task", tag = "v0.1.0" }
"@aster/net"  = { git = "https://github.com/aster-lang/net",  tag = "v0.1.0" }
"@alice/json" = { url = "https://example.com/json-1.2.0.tar.gz" }
"@local/util" = { path = "../util" }

# Only dependencies listed here may contain `unsafe`, `extern "C"`, or companion `.c` files.
allow_unsafe = ["@aster/task", "@aster/net"]
```

Source files import packages by their scoped name; the local alias stays the last path segment (`task`, `net`, `json`):

```aster
import "std/io"
import "@aster/task"
import "@aster/net"
import "@alice/json"
import "geometry"       // local package in this project
```

## Design

- **Four-way import resolution (`internal/pkg/graph.go`):**
  1. `std/<name>` — compiler-shipped standard library.
  2. `@<org>/<name>` (or `@<org>/<name>/<subpkg>`) — external package resolved through `aster.pkg` + `aster.lock` (or `vendor/` when present).
  3. Bare path (`geometry`, `a/b`) — local package relative to the project root, as today.
  - Because imports use `@org/name` rather than raw URLs, moving a repository or vendoring it only touches `aster.pkg`, never `.aster` files.

- **Zero-registry fetching & `aster.lock`:**
  - Dependencies are fetched directly from Git refs or tarball URLs (no central registry server to operate) and pinned by their **SHA-256 content hash** in `aster.lock`.
  - `aster fetch` resolves and verifies hashes into the local cache; `aster vendor` copies locked sources into `vendor/` for offline, hermetic builds.
  - No semver SAT solver: explicit pinned versions in `aster.pkg` + `aster.lock` (or Minimal Version Selection if transitive deps are added).

- **Zero build scripts (P1, P6, D13):**
  - External packages use the exact same compilation model as local packages and `std/*`: `*.aster` plus optional companion `*.c`/`*.h` files.
  - `aster build` and `aster check` never execute arbitrary code from dependencies.

- **Compiler-enforced `allow_unsafe` capability auditing (P2):**
  - During `check` and `build`, the compiler records whether each package uses `unsafe` blocks/`unsafe fn`, `extern "C"`, or companion `*.c` files.
  - If any external package uses any of those and is **not** listed in the root `aster.pkg`'s `allow_unsafe` list, the build fails with an error naming the package and the offending file/line (or `.c` file).
  - Pure-Aster dependencies (parsers, routers, algorithms, data structures) are therefore compiler-guaranteed memory-safe with zero external auditing tools.

- **Machine-wide shared build cache (`~/.cache/aster/`, P1, D3):**
  - Because generic packages compile once per toolchain (D3) and cache keys already hash `(compiler, runtime, sources, depIfaces)`, immutable locked dependencies and `std/*` can be cached once under `~/.cache/aster/` (overridable via `$ASTER_CACHE_DIR`) and reused across every project on the machine.
  - Local project packages continue caching per-project under `.aster-cache/`.

## Non-goals

- No central package registry or user accounts.
- No build scripts (`build.rs` / `build.zig`), proc-macros, or conditional Cargo-style feature flags.
- No dynamic linking or ABI stability across different compiler versions (cache is keyed by compiler hash).

## Done when

- `aster.pkg` and `aster.lock` parser/writer; `aster fetch` and `aster vendor` CLI subcommands.
- Scoped `@org/pkg` imports work in `aster check`, `aster build`, and `aster run` (including local `path = "..."` deps and `vendor/`).
- `allow_unsafe` tests:
  - Pure-Aster external dependency builds without being in `allow_unsafe`.
  - External dependency with `unsafe`, `extern "C"`, or a companion `.c` file fails unless listed in `allow_unsafe`, and passes once listed.
  - Transitive dependency smuggling `unsafe` is rejected.
- Global cache test: two separate projects importing the same locked dependency + `std/*` compile the dependency once and reuse its `.o`/`.iface` on the second project.
- `go test ./...` and sanitizer runs pass (P7).
