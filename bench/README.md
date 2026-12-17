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
| `fib` | 326 ms, 1.3 MB | 325 ms, 1.3 MB | 359 ms, 3.8 MB | 328 ms, 1.5 MB |
| `lcg` | 613 ms, 1.3 MB | 612 ms, 1.3 MB | 754 ms, 3.5 MB | 462 ms, 1.5 MB |
| `sieve` | 221 ms, 49 MB | 193 ms, 49 MB | 204 ms, 52 MB | 215 ms, 49 MB |
| `wordcount` | 273 ms, 14.1 MB | — | 149 ms, 16.1 MB | 149 ms, 11.5 MB |
| `psort` | 135 ms, 40 MB | 133 ms, 40 MB | 110 ms, 44 MB | 127 ms, 40 MB |
| `pipeline` | 362 ms, 1.6 MB | — | 274 ms, 3.8 MB | 413 ms, 1.7 MB |
| `spawn` | 67 ms, 5.7 MB | — | 42 ms, 10.6 MB | 1,682 ms, 17.7 MB |
| `echo` | 1,104 ms, 20.8 MB | — | 1,203 ms, 16.3 MB | 1,336 ms, 18.2 MB |

CPU time: `pipeline` Aster 1.7 s, Rust 1.4 s, Go 0.8 s; `spawn` Aster 0.22 s, Go 0.14 s; `echo` Aster 4.7 s, Go 5.7 s,
Rust 3.9 s. Wall times move by up to 10–30% between runs on a laptop, and this run found the machine about 20% faster
than earlier ones (C's `fib` took 408 ms then): compare within a row. 

- Scalar code (`fib`, `lcg`) matches C. Rust is 25% faster on `lcg`, as it was on the VM; the cause has not been looked into.
- `echo` is level with Go: the network poller of slice 20 parks tasks the way Go parks goroutines.
- `spawn` and `pipeline` are where Aster's scheduler trailed Go's most. Slice 21 gave each worker its own run queue
  with work stealing, as Go has: `spawn` went from 422 to 79 ms and `pipeline` from 621 to 503 ms. Slice 22 made
  channels lock-free, as Rust's are, and made idle workers wait 3 µs before taking a task another worker has just
  woken, as Go's do: `pipeline` went from 480 to 330 ms (in the earlier machine state), ahead of Rust. On one core
  Aster runs it in 90 ms and Go in 100: what is left of Go's lead is how much six tasks passing values to each other
  cost when they run on separate cores at once (contention on the channels' head and tail).
- `wordcount` trails Go and Rust by about 2x: building each word with a `Builder` and hashing it.

| Build | Aster | C | Go | Rust |
| :--- | :--- | :--- | :--- | :--- |
| From an empty cache | 240–620 ms | 100–480 ms | ~3,000 ms | 150–400 ms (no cache) |
| Program edited, std cached | 130–170 ms | (no cache) | 140–180 ms | (no cache) |
