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

Both kernels are micro-benchmarks. They suggest scalar code lands close to hand-written C (about 20% slower on `fib`, level on `lcg`; the
`fib` gap has not been investigated), but say nothing yet about code that uses witness-table generics, `Drop`, or slices.
Adding kernels for those is the useful next step.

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
