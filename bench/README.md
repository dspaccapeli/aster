# Benchmarks

These back the two performance claims in [SPEC.md](../SPEC.md): fast, incremental builds, and
release-mode run time close to C. Treat the numbers as indicative, since they depend heavily on the machine.

## Build time

### Dev versus release, phase by phase

```sh
go run ./bench/buildbench                      # synthetic project: 10 library packages of 100 functions + an app
go run ./bench/buildbench -pkgs 20 -fns 150     # bigger (about 57k lines)
go run ./bench/buildbench -closures            # functions that take, make and call closures of every kind
go run ./bench/buildbench -project examples/parallel_workers -entry app
```

`buildbench` builds the same code base in both profiles and splits each build into its phases, the same split
`aster build --timings` prints:

- **Aster -> C**: finding packages, lexing, parsing, type- and borrow-checking them and emitting C. Packages run one
  after another; a cached package is only read.
- **C -> obj**: the C compiler runs, one per package to compile, in parallel. *(summed)* adds their times up.
- **link**: in release builds this is also where link-time optimization optimizes and generates code.

| Build | What changed |
| :--- | :--- |
| `cold` | Nothing cached: std, dependencies and the project are all compiled |
| `cold-std` | std and dependencies cached (as after the first build on a machine), the project not |
| `no-op` | Nothing |
| `edit-entry` | A comment added in the entry package: that package recompiles |
| `edit-leaf` | A function body in the package everything depends on: only it recompiles (synthetic project only) |
| `edit-iface` | A `pub fn` added to that package: what imports it recompiles too (synthetic project only) |
| `check` | Not a build: the time `aster check` takes for the whole program |

The last line of each profile gives the size of the C and the objects made from the project's own packages.

It uses private caches, so the machine-wide cache is left alone.

### Driver benchmarks

```sh
go test ./internal/driver -run '^$' -bench . -benchtime 5x
```

The benchmarks generate a synthetic project (a chain of 8 library packages with 40 small functions each,
plus an app) in a temp directory and time `driver.BuildProject`:

| Benchmark | What it measures |
| :--- | :--- |
| `ColdBuildDev` / `ColdBuildRelease` | From-scratch build, dev versus `--release` |
| `NoopRebuild` | Nothing changed: all packages cached, nothing linked |
| `IncrementalBodyEdit` | One-line body edit in the bottom package: only that package recompiles (asserted) |
| `IncrementalInterfaceEdit` | A new `pub fn` in the bottom package: dependents must recompile as well (asserted) |
| `CheckOnly` | Front end only (`aster check`), on a 200-function package |

The recompile sets are asserted, so a regression in the caching logic fails the benchmark instead of
just making it slower.

## Run time

```sh
go run ./bench/runtimebench            # all kernels
go run ./bench/runtimebench -runs 10 fib
go run ./bench/runtimebench -dev       # also Aster's dev build ("a-dev"), to see what the dev profile costs at run time
```

Each kernel in `bench/testdata/kernels/<name>/` has equivalent `main.aster`, `main.c`, `main.go` and
`main.rs` sources. Aster is built with `--release`, C with `clang -O2 -flto`, Go with `go build`, and
Rust with `rustc -O` (opt-level 2; `cargo build --release` uses 3, which measured the same on these kernels). Missing toolchains are skipped. All implementations must print identical output,
otherwise the run fails. The best of N runs is reported.

| Kernel | Stresses |
| :--- | :--- |
| `fib` | Recursive calls (`fib(40)`) |
| `lcg` | A tight 64-bit arithmetic loop (400M iterations) |
| `sieve` | `Vec<bool>` of 50M: growth, a `borrow [i]` accessor, bounds checks |
| `wordcount` | 2M words built with `core.Builder` into a `Map<str, i64>`: hashing, counted text, drops |
| `stackpop` | A `Vec<i64>` of 5M filled, summed and drained with `pop`, 10 times: `Option<T>` returned from generic code |
| `unwrap` | 30M rounds of `Result.unwrap_or` on a function's result and `Vec.get(i).unwrap_or(0)`: generic methods that take and return an enum |
| `pipeline` | 2M jobs through bounded channels to 4 worker threads and back to a collecting thread (`std/thread`, `std/sync`; Go: goroutines; Rust: threads) |

Besides the best wall time, the runner prints the build time, the CPU time and the peak memory (RSS) of the best run.
A kernel without a `main.c` or `main.rs` skips that language.

All are micro-benchmarks: each stresses one thing, so read them as a map of where Aster is fast and where it is not, not
as a single score.

The kernels here use only `std`, so a change to the language never has to wait for another repository. `go test ./...`
builds every one of them, without timing it, so they cannot go stale. Kernels that measure another package, such as
`@aster/task`, belong in that package's repository.

## Reference numbers

### Linux, 4 cores (clang 18, gcc 13, Go 1.24, Rust 1.97)

`go run ./bench/buildbench`, a synthetic project of 11 packages and 19k lines; medians of 3:

| Profile | Build | Total | Aster -> C | C -> obj (summed) | Link |
| :--- | :--- | ---: | ---: | ---: | ---: |
| dev | cold | 906 ms | 213 ms | 652 ms (2,308 ms) | 41 ms |
| dev | cold-std | 667 ms | 196 ms | 429 ms (1,471 ms) | 41 ms |
| dev | no-op | 23 ms | 23 ms | – | skipped |
| dev | edit-entry | 123 ms | 30 ms | 52 ms | 40 ms |
| dev | edit-leaf | 230 ms | 49 ms | 140 ms | 41 ms |
| release | cold | 9,482 ms | 211 ms | 1,036 ms (3,677 ms) | 8,234 ms |
| release | cold-std | 9,464 ms | 193 ms | 959 ms (3,239 ms) | 8,312 ms |
| release | no-op | 26 ms | 25 ms | – | skipped |
| release | edit-entry | 129 ms | 31 ms | 53 ms | 45 ms |
| release | edit-leaf | 8,743 ms | 42 ms | 317 ms | 8,384 ms |

- Turning Aster into C is a small part of a build: about a quarter of a cold dev build's wall time and a tenth of its
  CPU time, and under a third of an edit's. The rest is the C compiler and the linker.
- A cold release build spends its time in link-time optimization, and most of that is an effect of this project's
  shape. Each function is called once, by the next one in its package, and LTO sees the whole program, so it knows
  nothing else calls them: it inlines each package's 100-function chain into a few huge functions, and the optimizer's
  cost grows faster than the size of what it optimizes. Keeping every function exported (`-Wl,--export-dynamic`) cuts
  the link of the 57k-line version from 94 s of CPU to 24 s. Code whose functions have several callers does not
  collapse like this.
- ThinLTO's cache makes up for it whenever the change is local: `edit-entry` costs the same in both profiles. A body
  edit in the package everything calls into is the worst case, since every package that inlined from it is optimized
  again.
- Before ThinLTO, release builds used full LTO, which optimized the whole program on one core at every link: on a
  57k-line version of this project every release build, a no-op included, took about 28 s. With ThinLTO and its cache, an edit in the entry
  package took 0.26 s and a no-op 0.19 s, which no longer links at all.

The 8 kernels with the `aster` CLI (geometric means; build: from nothing cached / std cached / no-op / one-line edit
in the kernel), before and after the current profiles:

| Profile | Cold | Cold, std cached | No-op | Edit | Run |
| :--- | ---: | ---: | ---: | ---: | ---: |
| dev, before (`-O0 -g` everywhere, always linked) | 256 ms | 120 ms | 55 ms | 120 ms | 708 ms |
| dev, now (std and deps `-O2`, link skipped) | 439 ms | 112 ms | 17 ms | 111 ms | 551 ms |
| release, before (full LTO) | 420 ms | 244 ms | 172 ms | 244 ms | 354 ms |
| release, now (ThinLTO, cached) | 348 ms | 122 ms | 17 ms | 123 ms | 334 ms |

A dev build's first compile of std costs about 180 ms more, once per machine; in exchange dev binaries spend less time
in unoptimized std code (`sieve` 2.5 s to 1.1 s, `wordcount` 0.67 s to 0.44 s).

### Callable types: before and after

How builds and programs changed when `fn`, `inout fn` and `sink fn` replaced `borrow fn`, `owned fn` and `once fn`
([D10](../docs/PRINCIPLES.md)): the parent revision `b6f4292` → now, with the same Go and clang 18, on the 4-core machine above
and each with caches of its own. Differences of up to about 10% come and go between runs, most of all in linking.

`buildbench -closures`, 10 packages of 100 functions, dev, medians of 5:

| Build | Total | Aster -> C | C -> obj (summed) | Link |
| :--- | ---: | ---: | ---: | ---: |
| cold | 1,773 → 1,652 ms | 412 → 392 ms | 1,296 → 1,203 ms (4,895 → 4,468 ms) | 63 → 54 ms |
| cold-std | 1,627 → 1,514 ms | 421 → 378 ms | 1,139 → 1,061 ms (3,833 → 3,704 ms) | 67 → 75 ms |
| no-op | 55 → 7 ms | 55 → 7 ms | – | skipped |
| edit-entry | 180 → 119 ms | 60 → 11 ms | 54 → 46 ms (54 → 46 ms) | 66 → 62 ms |
| edit-leaf | 499 → 487 ms | 105 → 51 ms | 337 → 374 ms (337 → 374 ms) | 57 → 62 ms |
| edit-iface | 1,649 → 1,571 ms | 446 → 400 ms | 1,129 → 1,113 ms (4,051 → 4,186 ms) | 72 → 57 ms |
| check | 262 → 259 ms | | | |

The same with 40 functions per package, release, medians of 3:

| Build | Total | Aster -> C | C -> obj (summed) | Link |
| :--- | ---: | ---: | ---: | ---: |
| cold | 3,703 → 3,843 ms | 197 → 175 ms | 829 → 711 ms (3,045 → 2,773 ms) | 2,675 → 2,955 ms |
| cold-std | 3,534 → 3,913 ms | 167 → 154 ms | 615 → 666 ms (2,146 → 2,148 ms) | 2,752 → 3,093 ms |
| no-op | 18 → 4 ms | 17 → 4 ms | – | skipped |
| edit-entry | 130 → 125 ms | 24 → 9 ms | 52 → 46 ms (52 → 46 ms) | 54 → 70 ms |
| edit-leaf | 2,902 → 3,215 ms | 41 → 21 ms | 206 → 235 ms (206 → 235 ms) | 2,655 → 2,958 ms |
| edit-iface | 3,650 → 3,342 ms | 197 → 148 ms | 700 → 639 ms (2,496 → 2,237 ms) | 2,752 → 2,554 ms |
| check | 135 → 92 ms | | | |

The usual project, which has no closures, dev, medians of 5:

| Build | Total | Aster -> C | C -> obj (summed) | Link |
| :--- | ---: | ---: | ---: | ---: |
| cold | 876 → 940 ms | 237 → 220 ms | 597 → 676 ms (2,198 → 2,429 ms) | 39 → 43 ms |
| cold-std | 696 → 674 ms | 211 → 208 ms | 442 → 422 ms (1,654 → 1,487 ms) | 43 → 42 ms |
| no-op | 32 → 6 ms | 32 → 5 ms | – | skipped |
| edit-entry | 134 → 105 ms | 34 → 9 ms | 50 → 48 ms (50 → 48 ms) | 49 → 47 ms |
| edit-leaf | 229 → 199 ms | 56 → 30 ms | 128 → 124 ms (128 → 124 ms) | 46 → 44 ms |
| edit-iface | 741 → 640 ms | 266 → 218 ms | 432 → 378 ms (1,490 → 1,297 ms) | 42 → 44 ms |
| check | 174 → 121 ms | | | |

| Driver benchmark | |
| :--- | ---: |
| `ColdBuildDev` | 342 → 326 ms |
| `ColdBuildRelease` | 273 → 253 ms |
| `NoopRebuild` | 3.2 → 1.6 ms |
| `IncrementalBodyEdit` | 88 → 81 ms |
| `IncrementalInterfaceEdit` | 186 → 179 ms |
| `CheckOnly` | 4.0 → 3.9 ms |

- Checking and emitting closures costs what it did, and the C is as large: 5,154 → 5,113 KB of C and 5,264 → 5,208 KB of dev
  objects for the first project. The new types reuse the environments, drop helpers and calling convention of the old ones.
- Release links differ by noise only: 9 more of the second project, the two versions taking turns, took 2,347 → 2,403 ms (medians;
  each version ranged over 250 to 420 ms). The program is 336 → 319 KB.
- **A no-op build and the front end of small edits got faster, for another reason.** At first they were slower: 54 → 65 ms for the
  first project. Capture lists make the source longer, and a no-op build scanned every file to its end only to find
  its imports. It now stops after them.
- In `cold`, the old project also compiles `std/sync`: a kept closure could have no state of its own, so its counter needs an
  `Atomic`.
- Generic code is still compiled once. With 2, 5 and 10 packages, which use the generic `map` and `later` with 3, 6 and 11 types,
  there are 2 generic bodies in the whole program each time, and `calls.c` stays at 31 KB (before: 32 KB).

At run time nothing changed beyond noise (release, medians of 11 runs). `psort` and `spawn` need `@aster/task`, so they are no longer
in this directory; they come from `9519a63^`, each version built with an `@aster/task` that fits it:

| Kernel | Time | Heap allocations |
| :--- | ---: | ---: |
| `psort` (`task.join` in `core.split_at`) | 220 → 222 ms | 5 → 5 |
| `spawn` (100k tasks) | 204 → 167 ms | 300,104 → 300,104 |
| `pipeline` | 1,857 → 1,899 ms | 29 → 29 |

`TestCallableAllocations` keeps the rest in place: a closure lent to a call, a function's name and a call of any callable
allocate nothing, and a kept closure that holds something allocates once, when it is made.

To repeat the build measurements, run today's `buildbench` in a checkout of the parent, with the closures written the old way:

```sh
git worktree add --detach ../before b6f4292
cp bench/buildbench/*.go ../before/bench/buildbench/
cd ../before && git apply before.patch           # the patch below, saved there
go run ./bench/buildbench -closures -profiles dev -reps 5
go run ./bench/buildbench -closures -profiles release -fns 40
go run ./bench/buildbench -profiles dev -reps 5
go test ./internal/driver -run '^$' -bench . -benchtime 7x
```

<details>
<summary>before.patch</summary>

```diff
--- a/bench/buildbench/closures.go
+++ b/bench/buildbench/closures.go
@@ -13,4 +13,5 @@
 
-const closureCalls = `
-pub fn each(n: i64, f: inout fn(i64)) {
+const closureCalls = `import "std/sync"
+
+pub fn each(n: i64, f: borrow fn(i64)) {
     for i in 0..n { f(i) }
@@ -18,5 +19,5 @@
 
-pub fn count(n: i64, pred: fn(i64) -> bool) -> i64 {
+pub fn count(n: i64, pred: borrow fn(i64) -> bool) -> i64 {
     var hits: i64 = 0
-    each(n, inout [pred, hits] |i| {
+    each(n, |i| {
         if pred(i) { hits += 1 }
@@ -26,14 +27,12 @@
 
-pub fn adder(n: i64) -> fn(i64) -> i64 {
-    return [sink n] |x| x + n
+pub fn adder(n: i64) -> owned fn(i64) -> i64 {
+    return [n] |x| x + n
 }
 
-pub fn counter(start: i64) -> inout fn() -> i64 {
-    return [sink start] || {
-        start += 1
-        return start
-    }
+pub fn counter(start: i64) -> owned fn() -> i64 {
+    let n = sync.Atomic.new(start)
+    return [sink n] || n.add(1)
 }
 
-pub fn finish(sink f: sink fn() -> i64) -> i64 {
+pub fn finish(sink f: once fn() -> i64) -> i64 {
     return f()
@@ -45,3 +44,3 @@
 
-pub fn map<T, U>(sink x: T, f: fn(sink T) -> U) -> U {
+pub fn map<T, U>(sink x: T, f: borrow fn(sink T) -> U) -> U {
     return f(x)
@@ -49,3 +48,3 @@
 
-pub fn later<T>(sink x: T) -> sink fn() -> T {
+pub fn later<T>(sink x: T) -> once fn() -> T {
     return [sink x] || x
@@ -57,8 +56,8 @@
     var acc: i64 = $PREV
-    calls.each($N, inout [acc] |jj| { acc = acc * $M + jj })
-    let hits = calls.count($N, [acc] |j| (acc + j) % 3 == 0)
+    calls.each($N, |jj| { acc = acc * $M + jj })
+    let hits = calls.count($N, |j| (acc + j) % 3 == 0)
     let add = calls.adder(hits)
-    var next = calls.counter(hits)
+    let next = calls.counter(hits)
     let name = "f$I"
-    let size = calls.finish([sink name, sink acc] || name.len() as i64 + acc % 7)
+    let size = calls.finish([name, acc] || name.len() as i64 + acc % 7)
     let doubled = calls.map(size, calls.twice)
```

</details>

### Against Go and Rust, 57k lines

The `buildbench` project at 20 packages of 150 functions, written the same way in Aster, Go (20 packages) and Rust (a
20-crate workspace), with identical results. Each is built with its own command; mean of 2:

| | Cold | Cold, std cached | No-op | Edit in `app` | Body edit in the bottom package |
| :--- | ---: | ---: | ---: | ---: | ---: |
| `aster build` | 2.3 s | 2.0 s | 123 ms | 257 ms | 422 ms |
| `go build` | 4.8 s | 2.0 s | 63 ms | 218 ms | 412 ms |
| `cargo build` | 4.8 s | 4.9 s | 57 ms | 172 ms | 1.2 s |
| `aster build --release` | 26.8 s | 26.7 s | 137 ms | 268 ms | 14.4 s |
| `cargo build --release` | 8.6 s | 9.4 s | 59 ms | 146 ms | 8.8 s |

Dev builds are level with Go and about twice as fast as Rust's from cold. Release builds are close to Rust's
incrementally but about 3× slower from cold, for the reason given above: `cargo build --release` does not optimize
across crates by default, so its functions keep their callers outside the crate and are not collapsed into one
(Rust's `lto = "fat"` does optimize across crates, at a cost of its own). Rust's std is prebuilt, so its two cold
columns are the same build.

### Apple M-series (before the current build profiles)

Measured on an Apple M-series laptop (8 cores, Apple clang, Go 1.25, rustc 1.100). Best of 5 runs: wall time and peak RSS. Aster builds from an empty cache (compiling `std/` too); Go builds with its warm build cache.

| Build benchmark (9 packages) | Result |
| :--- | :--- |
| `ColdBuildDev` (`-O0 -g`, parallel C) | ~163 ms |
| `ColdBuildRelease` (`-O2 -flto`, full LTO, parallel C) | ~182 ms |
| `NoopRebuild` (cached, link only) | ~24 ms |
| `IncrementalBodyEdit` (1-line edit) | ~55 ms |
| `IncrementalInterfaceEdit` (new `pub fn`) | ~152 ms |
| `CheckOnly` (200-function package) | ~2 ms |

| Kernel | Aster | C | Go | Rust |
| :--- | :--- | :--- | :--- | :--- |
| `fib` | 326 ms, 1.3 MB | 325 ms, 1.3 MB | 359 ms, 3.8 MB | 328 ms, 1.5 MB |
| `lcg` | 613 ms, 1.3 MB | 612 ms, 1.3 MB | 754 ms, 3.5 MB | 462 ms, 1.5 MB |
| `sieve` | 221 ms, 49 MB | 193 ms, 49 MB | 204 ms, 52 MB | 215 ms, 49 MB |
| `wordcount` | 241 ms, 14.1 MB | — | 149 ms, 16.1 MB | 149 ms, 11.5 MB |
| `pipeline` | 366 ms, 1.4 MB | — | 326 ms, 4.0 MB | 457 ms, 1.7 MB |

Notes:
- Scalar code (`fib`, `lcg`) matches C (`clang -O2`). Rust is ~25% faster on `lcg`, at opt-level 2 as at 3: its newer LLVM unrolls the loop and computes two steps of the recurrence independently, where clang keeps one serial multiply-add chain. A newer clang speeds up Aster and C alike.
- `pipeline` was measured later than the other rows (M1 Pro, current build profiles, a machine in normal use), so compare it across its own row only. It uses OS threads and lock-free bounded channels (Rust's model) with 128-byte cache-line padding. Aster runs ahead of Rust and about 12% behind Go, and takes about 1.75× Go's CPU time.
- `wordcount` uses `core.Builder.into_str` (zero-copy) and `Map.update` (single-lookup upsert with packed hash-tag slots), running ~240 ms on Apple M-series with lower RSS than Go.
- Build times against Go and Rust on a large code base are under "Against Go and Rust" above; the scaling numbers once quoted here (Aster 2.3× faster than Rust on cold release builds) did not hold up when remeasured.
