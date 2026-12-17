# Benchmarks

These back the two performance claims in [SPEC.md](../SPEC.md): fast, incremental builds, and
release-mode run time close to C. Treat the numbers as indicative, since they depend heavily on the machine.

## Build time

```sh
go test ./internal/driver -run '^$' -bench . -benchtime 5x
```

The benchmarks generate a synthetic project (a chain of 8 library packages with 40 small functions each,
plus an app) in a temp directory and time `driver.BuildProject`:

| Benchmark | What it measures |
| :--- | :--- |
| `ColdBuildDev` / `ColdBuildRelease` | From-scratch build, `-O0 -g` versus `-O2 -flto` |
| `NoopRebuild` | Nothing changed: all packages cached, link only |
| `IncrementalBodyEdit` | One-line body edit in the bottom package: only that package recompiles (asserted) |
| `IncrementalInterfaceEdit` | A new `pub fn` in the bottom package: dependents must recompile as well (asserted) |
| `CheckOnly` | Front end only (`aster check`), on a 200-function package |

The recompile sets are asserted, so a regression in the caching logic fails the benchmark instead of
just making it slower.

## Run time

```sh
go run ./bench/runtimebench            # all kernels
go run ./bench/runtimebench fib -runs 10
```

Each kernel in `bench/testdata/kernels/<name>/` has equivalent `main.aster`, `main.c`, `main.go` and
`main.rs` sources. Aster is built with `--release`, C with `clang -O2 -flto`, Go with `go build`, and
Rust with `rustc -O`. Missing toolchains are skipped. All implementations must print identical output,
otherwise the run fails. The best of N runs is reported.

| Kernel | Stresses |
| :--- | :--- |
| `fib` | Recursive calls (`fib(40)`) |
| `lcg` | A tight 64-bit arithmetic loop (400M iterations) |
| `sieve` | `Vec<bool>` of 50M: growth, a `borrow [i]` accessor, bounds checks |
| `wordcount` | 2M words built with `core.Builder` into a `Map<str, i64>`: hashing, counted text, drops |
| `psort` | Parallel quicksort of 5M `i64` in place: `thread.join` over `core.split_at` halves (Go: goroutines) |
| `pipeline` | 2M jobs through bounded channels to 4 worker tasks and back to a collecting task (`std/sync`, `std/task`; Go: goroutines; Rust: threads) |
| `spawn` | 100k tasks spawned and joined in batches of 1,000 (`std/task`; Go: goroutines; Rust: OS threads, having no tasks) |
| `echo` | 500 TCP connections over loopback at once, 200 echo round trips each (`std/net` on tasks; Go: goroutines; Rust: OS threads) |

Besides the best wall time, the runner prints the build time, the CPU time and the peak memory (RSS) of the best run.
A kernel without a `main.c` or `main.rs` skips that language.

All are micro-benchmarks: each stresses one thing, so read them as a map of where Aster is fast and where it is not, not
as a single score.

## Reference numbers

Measured on a shared 2-core Xeon VM (clang, Go 1.24, rustc stable), so absolute values will differ on yours.

| Benchmark | Result |
| :--- | :--- |
| Cold build, dev | ~410 ms (9 packages) |
| Cold build, release | ~450 ms |
| No-op rebuild | ~34 ms |
| One-line body edit | ~79 ms |
| Interface edit | ~119 ms |
| `check` of a 200-function package | ~2 ms |

| Kernel | Aster | C | Go | Rust |
| :--- | :--- | :--- | :--- | :--- |
| `fib` | 415 ms | 345 ms | 616 ms | 425 ms |
| `lcg` | 802 ms | 793 ms | 791 ms | 577 ms |

### Apple M-series, 8 cores (December 2026)

clang (Apple), Go 1.25, rustc 1.100 (Homebrew). Best of 5 runs: wall time, then peak RSS. Aster builds from an empty
cache, compiling its std packages too; Go builds with its warm build cache (runtime and `fmt` already compiled).

| Kernel | Aster | C | Go | Rust |
| :--- | :--- | :--- | :--- | :--- |
| `fib` | 408 ms, 1.3 MB | 408 ms, 1.3 MB | 449 ms, 3.5 MB | 410 ms, 1.5 MB |
| `lcg` | 764 ms, 1.3 MB | 764 ms, 1.3 MB | 942 ms, 3.7 MB | 577 ms, 1.5 MB |
| `sieve` | 254 ms, 49 MB | 220 ms, 49 MB | 229 ms, 52 MB | 244 ms, 49 MB |
| `wordcount` | 349 ms, 12.6 MB | — | 183 ms, 15.5 MB | 180 ms, 11.5 MB |
| `psort` | 156 ms, 40 MB | 139 ms, 40 MB | 133 ms, 44 MB | 159 ms, 40 MB |
| `pipeline` | 471 ms, 1.6 MB | — | 323 ms, 3.9 MB | 470 ms, 1.7 MB |
| `spawn` | 79 ms, 4.7 MB | — | 48 ms, 10.3 MB | 1,865 ms, 17.7 MB |
| `echo` | 1,263 ms, 19.8 MB | — | 1,349 ms, 16.4 MB | 1,487 ms, 18.2 MB |

CPU time: `pipeline` Aster 2.4 s, Rust 1.7 s, Go 1.0 s; `spawn` Aster 0.26 s, Go 0.16 s; `echo` Aster 5.3 s, Go 6.7 s,
Rust 4.2 s. Wall times move by up to 10–30% between runs on a laptop.

- Scalar code (`fib`, `lcg`) matches C. Rust is 25% faster on `lcg`, as it was on the VM; the cause has not been looked into.
- `echo` is level with Go: the network poller of slice 20 parks tasks the way Go parks goroutines.
- `spawn` and `pipeline` are where Aster's scheduler trailed Go's most. Slice 21 gave each worker its own run queue
  with work stealing, as Go has: `spawn` went from 422 to 79 ms and `pipeline` from 621 to 503 ms. Slice 22 made
  channels lock-free, as Rust's are: `pipeline` now runs level with Rust. It moves by 15% between builds of the same
  code (400–470 ms; the old channels held at 480–490 ms), apparently with memory layout; the table has the harness's
  run. Go stays ahead: where both sides of a channel are busy, its goroutines hand values over with less waking.
- `wordcount` trails Go and Rust by about 2x: building each word with a `Builder` and hashing it.

| Build | Aster | C | Go | Rust |
| :--- | :--- | :--- | :--- | :--- |
| From an empty cache | 240–620 ms | 100–480 ms | ~3,000 ms | 150–400 ms (no cache) |
| Program edited, std cached | 130–170 ms | (no cache) | 140–180 ms | (no cache) |
