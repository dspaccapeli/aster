# Benchmarks

These back the two performance claims in [SPEC.md](../SPEC.md): fast, incremental builds, and
release-mode run time close to C. Treat the numbers as indicative, since they depend heavily on the machine.

## Build time

### Dev versus release, phase by phase

```sh
go run ./bench/buildbench                      # synthetic project: 10 library packages of 100 functions + an app
go run ./bench/buildbench -pkgs 20 -fns 150     # bigger (about 57k lines)
go run ./bench/buildbench -chain                # each function called once, by the next one: the worst case for release builds
go run ./bench/buildbench -closures             # functions that take, make and call closures of every kind
go run ./bench/buildbench -types 60             # 10 packages of 60 structs and enums that only hold data
go run ./bench/buildbench -types 60 -encode     # the same, each with an `impl core.Encode` for the compiler to write
go run ./bench/buildbench -types 60 -decode     # the same with `core.Decode`
go run ./bench/buildbench -types 60 -traits     # the same, each compared, hashed, cloned and printed
go run ./bench/buildbench -project examples/parallel_workers -entry app
```

`buildbench` builds the same code base in both profiles and splits each build into its phases, the same split
`aster build --timings` prints:

- **Aster -> C**: finding packages, lexing, parsing, type- and borrow-checking them and emitting C. Packages run one
  after another; a cached package is only read.
- **C -> obj**: the C compiler runs, one per package to compile, in parallel. *(summed)* adds their times up.
- **link**: with `--release --lto` this includes link-time optimization and code generation.

| Build | What changed |
| :--- | :--- |
| `cold` | Nothing cached: std, dependencies and the project are all compiled |
| `cold-std` | std and dependencies cached (as after the first build on a machine), the project not |
| `no-op` | Nothing |
| `edit-entry` | A comment added in the entry package: that package recompiles |
| `edit-leaf` | A function body in the package everything depends on: only it recompiles (synthetic project only) |
| `edit-iface` | A `pub fn` added to that package: what imports it recompiles too (synthetic project only) |
| `check` | Not a build: the time `aster check` takes for the whole program |

It uses private caches, so the machine-wide cache is left alone. Besides the median of `-reps` builds it prints the
fastest and the slowest, the size of the program, of the generated C and of the objects, and the peak memory of both
compilers.

In the synthetic project most functions that are called have two callers. Until 2026-12-25 it was what `-chain` still makes,
and the numbers below from before then are of that.

### Against Go and Rust

```sh
go run ./bench/buildbench -pkgs 20 -fns 150 -against -reps 5
```

This writes the synthetic project in Go and in Rust as well, function by function, and times `aster build`, `go build` and
`cargo build`, and the two that have one with `--release`. A full build finds the standard library built, but nothing of the
project. The edit is to the body of a function in the package that all others depend on. Every time is new work: no two
edits are the same. Without `cargo` on the PATH, Rust is left out. The
caches are private here too.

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
| `IncrementalInterfaceEdit` | A new `pub fn` in the bottom package: the package that imports it recompiles as well, and those above do not (asserted) |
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
| `sort` | A generic quicksort of 1M `i64`, `i32` and 16-byte structs: a generic function that calls itself, and comparisons through a trait |
| `intmap` | 6M operations on a `Map<i64, i64>`: hashing and comparing numbers in generic code |
| `sharedtext` | 4 threads that each copy one shared `str` 2M times: they contend for its count (Rust: `Arc<str>`; Go does not count) |
| `json` | An order with 10 items written as 808 bytes of JSON, 1M times: `core.Encode` and `core.Builder` (Go: `encoding/json`) |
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

`go run ./bench/buildbench -chain`, a synthetic project of 11 packages and 19k lines; medians of 3:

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

### Structural traits (Apple M-series, 8 cores, Apple clang)

Every struct and enum has `Eq`, `Hash`, `Clone` and `Display` when what it holds does ([SPEC.md](../SPEC.md) §6.1). This
compares builds with the last compiler that asked for them with `@derive`, b599657. Each time is the mean of the medians
of two rounds of 5 to 7 dev builds, alternating between the compilers. The C and objects are the project's own:

| Project | Cold | Cold, std cached | No-op | Edit in `app` | Edit in the bottom package | C | Objects |
| :--- | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| 10 packages of 100 functions | 450 → 425 ms | 350 → 350 ms | 14 → 15 ms | 96 → 98 ms | 150 → 148 ms | 2,806 → 2,534 KB | 1,198 → 1,199 KB |
| 20 packages of 150 functions | 937 → 910 ms | 806 → 826 ms | 42 → 45 ms | 134 → 138 ms | 216 → 208 ms | 8,150 → 7,592 KB | 3,521 → 3,522 KB |
| `examples/parallel_workers` | 237 → 237 ms | 91 → 92 ms | 4 → 4 ms | 89 → 90 ms | – | 67 → 19 KB | 24 → 31 KB |
| `-types 60 -traits`: every trait used | 698 → 680 ms | 669 → 656 ms | 14 → 12 ms | 108 → 102 ms | 258 → 262 ms | 5,077 → 5,175 KB | 4,744 → 5,161 KB |
| `-types 60`: no trait asked for or used | 360 → 436 ms | 274 → 396 ms | 9 → 10 ms | 97 → 102 ms | 124 → 165 ms | 1,240 → 1,805 KB | 881 → 2,000 KB |

In release builds (rounds of 3), 10 packages of 100 functions took 4,365 → 4,298 ms from cold and 3,922 → 3,958 ms after an
edit in the bottom package, and `-types 60` without traits 417 → 634 ms and 154 → 262 ms.

- The methods of a type that is not `pub`, those of numbers and `str`, and all witness tables are emitted only when the package
  uses them. Ordinary projects build as fast as before, from less C, since a package no longer has its own copy of the
  methods of every number type.
- The methods of a `pub` type are always compiled, in its package, since another package may call them. The `-types 60` row
  is the worst case: 600 types, half of them `pub`, and little other code, with none of them ever compared, hashed, cloned
  or printed. Each `pub` type costs about 0.4 ms of a build from cached std (0.7 ms in release).
- The methods of a generic type are compiled once, however many instances there are (`TestInferredGenericImplsAreCompiledOnce`).

To repeat it, copy this version of `bench/buildbench/main.go` into a checkout of b599657 and run there

```sh
go run ./bench/buildbench -types 60 -profiles dev -reps 5
go run ./bench/buildbench -types 60 -traits -derive -profiles dev -reps 5     # with @derive and debug_print()
```

### Overflow checks and versions per type (Apple M1 Pro, Apple clang 17, 2026-12-23)

Release builds first wrapped on overflow and called one compiled body of each generic function for all types. Then came the
checks (D19), and then a version per type (D3, [SPEC.md](../SPEC.md) §8.2). Best of 7 runs, alternating between the three:

| Kernel | Before | With overflow checks | And versions per type | Go | Rust |
| :--- | ---: | ---: | ---: | ---: | ---: |
| `fib` | 301 ms | 391 ms | 392 ms | 344 ms | 313 ms |
| `lcg` | 579 ms | 576 ms | 576 ms | 718 ms | 441 ms |
| `sieve` | 206 ms | 206 ms | 206 ms | 202 ms | 208 ms |
| `sort` | 1,431 ms | 1,426 ms | 253 ms | 348 ms | 205 ms |
| `intmap` | 279 ms | 283 ms | 200 ms | 247 ms | 189 ms |
| `stackpop` | 636 ms | 636 ms | 436 ms | 523 ms | 490 ms |
| `unwrap` | 211 ms | 202 ms | 86 ms | 206 ms | 87 ms |
| `wordcount` | 177 ms | 172 ms | 148 ms | 138 ms | 126 ms |
| `pipeline` | 331 ms | 326 ms | 300 ms | 263 ms | 344 ms |
| `sharedtext` | 558 ms | 545 ms | 536 ms | 5 ms | 436 ms |

- Overflow checks cost something where a loop does little but add and multiply integers: 30% in `fib`. In loops that the C
  compiler would otherwise vectorize it is more: a matrix product of integers took 1.6 times as long, and a sum of a product
  per step 2.5 times. `wrapping_add` and the like bring that back where it matters.
- No program grew by more than 1 KB. A cold release build of `buildbench`'s project took as long as before (4.2 s and 3.9 s).
  With `-types 60 -traits`, where every package uses every trait of 60 types, it went from 2.5 s to 3.4 s, and an edit in the
  entry package from 116 to 132 ms.
- Dev builds have no versions, but they do check for overflow: from cold with std cached, `buildbench`'s project went from 320
  to 340 ms, an edit in the bottom package from 130 to 139 ms, and its objects from 1.2 to 1.4 MB.
- With gcc 12 on Linux, a program that sorts five types and fills two maps went from 1,311 to 618 ms.
- `sharedtext` is what `str` costs at worst, when several threads copy one text of more than 15 bytes at the same time.
  Threads with texts of their own do not contend.

### Short text in the `str`, and what a change rebuilds (Apple M1 Pro, Apple clang 17, 2026-12-24)

Text of up to 15 bytes is kept in the `str` itself (D1), against v0.0.8, where all text made at run time was in a counted
block. Release builds, best of 5 or 7 runs, alternating between the two:

| Program | v0.0.8 | Short text in the `str` |
| :--- | ---: | ---: |
| `wordcount` | 183 ms, 14.1 MB | 90 ms, 11.0 MB |
| 10M lookups of 100k words in a `Map<str, i64>` | 497 ms | 307 ms |
| 10M texts of up to 6 bytes put together with `core.Builder` | 311 ms | 132 ms |
| `sharedtext`, with a text of 10 bytes | 620 ms | 3 ms |
| `sharedtext`, with its text of 27 bytes | 625 ms | 622 ms |
| A loop over the bytes of 1.3 MB of text, 220 times | 137 ms | 138 ms |

- With up to 22 bytes in the `str`, the last row took 162 ms, and lookups were no faster: the C compiler no longer saw that
  the loop's own condition makes the bounds check unnecessary.
- The other kernels did not change. In a dev build, that loop went from 940 to 1,114 ms, and `wordcount` from 357 to 316 ms.

A package is rebuilt when something changes that it can see (SPEC §7), where it was rebuilt when any package below it
changed its interface or header. A project of 20 packages and 51k lines, each package importing the one before; the
bottom one is edited:

| Edit | Dev, v0.0.8 | Dev | Release, v0.0.8 | Release |
| :--- | ---: | ---: | ---: | ---: |
| A function body | 227 ms | 227 ms | 1.1 s | 1.1 s |
| A new `pub fn` | 954 ms | 244 ms | 2.2 s | 1.2 s |
| A field of a private type | 956 ms | 225 ms | 1.4 s | 0.4 s |
| Everything, std cached | 944 ms | 933 ms | 4.6 s | 4.5 s |

### `core.Encode` (Apple M-series, Apple clang 17, 2026-12-24)

What it costs to build when each of 600 types, half of them `pub`, asks for it and nothing uses it: medians of 3, twice.

| `buildbench -types 60` | Without | `-encode` |
| :--- | ---: | ---: |
| dev, std cached | 369–377 ms | 416–481 ms |
| dev, edit in the bottom package | 160–162 ms | 179 ms |
| release, std cached | 601–610 ms | 670–677 ms |
| release, edit in the bottom package | 261–262 ms | 293–297 ms |

A type that does not ask costs nothing. A `pub` type that does costs about 0.6 ms of the C compiler, 1.1 ms in release.

The `json` kernel, which writes 808 bytes of JSON 1M times, took 1,254 ms with `json.encode` and 1,353 ms with Go's `encoding/json`. About a
fifth of that is the walk over the value, 111 calls of a closure.

### `core.Decode` (Linux x86-64 in a virtual machine, clang, 2026-12-31)

The same with `core.Decode`: medians of 3 in dev, one run in release.

| `buildbench -types 60` | Without | `-encode` | `-decode` |
| :--- | ---: | ---: | ---: |
| dev, std cached | 904 ms | 1,016 ms | 2,010 ms |
| dev, edit in the bottom package | 246 ms | 307 ms | 532 ms |
| release, std cached | 2,569 ms | 2,806 ms | 7,577 ms |
| release, edit in the bottom package | 775 ms | 864 ms | 2,047 ms |

A type that asks costs about 5 ms in dev and 21 ms in release, several times what `Encode` costs: a value that is read in part has to
be kept, checked and dropped. The C compiler's time follows the size of the method, so what does not depend on the type is in
`core.Fields`, and a struct's method has one exit for errors, not one per field. That took it from 37 ms to 21 ms in release.

Reading an order of 803 bytes of JSON 200k times took 1,657 ms with `json.Decoder` and 951 ms with `json.parse`; Go's `encoding/json` took
1,548 ms to read it into a struct.

### Fixed-size temporaries and `Map` lookups (Apple M1 Pro, Apple clang 21, 2026-12-25)

Three changes to release builds. Generic code keeps values of up to 64 bytes in a buffer of a fixed size, where it had an array
whose size the C compiler only found out after inlining: swapping two structs of 16 bytes moved the stack pointer, on macOS with
a check of the stack each time. A version of a generic function is given its own versions of what the body calls in other
packages with a type of its own as well, as `Map` does with `Vec<u64>`: they were in `std/map`'s object, out of ThinLTO's
reach. And a `Map` lookup no longer reads the whole hash of an entry whose tag matches. Best of 9 runs, alternating:

| Kernel | v0.0.9 | After | Rust |
| :--- | ---: | ---: | ---: |
| `intmap` | 216 ms | 172 ms | 173 ms |
| `sort` | 254 ms | 235 ms | 205 ms |

`fib`, `lcg`, `sieve`, `stackpop`, `unwrap`, `json` and `wordcount` stayed as they were, within 3 ms or 1%, and so did builds.
`go run ./bench/buildbench` after the change, medians of 3; before it every row was the same within noise:

| Profile | Cold | Cold, std cached | No-op | Edit in `app` | Edit in the bottom package | Program |
| :--- | ---: | ---: | ---: | ---: | ---: | ---: |
| dev | 447 ms | 374 ms | 7 ms | 91 ms | 156 ms | 781 KB |
| release | 1,777 ms | 1,753 ms | 7 ms | 98 ms | 731 ms | 648 KB |

### Panics that name the call (Apple M1 Pro, Apple clang 21, 2026-12-26)

A function that says `panic(msg)` is passed the file and line of each call (SPEC §5.3). Before and after, alternating. The loops
call `unwrap` and `expect` 60M times each, and `Vec.swap` 100M times. The last three rows are a program with 3,000 calls of `unwrap`
and `expect` in 300 functions, far more than most have.

| | Before | After |
| :--- | ---: | ---: |
| Release, loop of `unwrap` and `expect` | 102 ms | 102 ms |
| Release, loop of `Vec.swap` | 98 ms | 98 ms |
| Dev, loop of `unwrap` and `expect` | 1,129 ms | 880 ms |
| Dev, loop of `Vec.swap` | 2,507 ms | 2,569 ms |
| Machine code, release | 39 KB | 114 KB |
| Rebuild after an edit, dev | 319 ms | 342 ms |
| Rebuild after an edit, release | 478 ms | 498 ms |

- The kernels `unwrap`, `stackpop`, `sort`, `intmap` and `fib` stayed within 1%, and `wordcount` within its noise.
- Each call that can fail takes about 25 bytes in a release build, for a line of its own. Before, the C compiler merged all of a
  function's failures into one, since they said the same.
- The dev loop of `unwrap` is faster because `unwrap` has its own `panic` now and does not go through `expect`.

### Stack traces of dev builds (Apple M1 Pro, Apple clang 21, 2026-12-26)

What a dev build pays for printing a stack trace when it panics ([D23](../docs/PRINCIPLES.md#decisions)), against the commit
before. Linux is Debian on arm64 in a virtual machine with 2 cores, with gcc 12.

| | Before | After |
| :--- | ---: | ---: |
| A program that panics, macOS | 3.5 ms | 9.8 ms |
| A program that panics, Linux | 1.0 ms | 2.4 ms |
| The same in a file of 4,500 lines, macOS | 3.7 ms | 26 ms |
| The same in a file of 4,500 lines, Linux | 1.0 ms | 48 ms |
| Rebuild after an edit, 4,500 lines with 3,000 calls that can panic | 312 ms | 316 ms |
| Rebuild after an edit, a small program | 92 ms | 92 ms |
| `std` from nothing | 352 ms | 357 ms |

- In a large file, most of the time goes to parsing it for the names of the functions.
- A dev program without a panic runs as fast as before.
- A release program has the same code as before, with clang and with gcc, except for the line numbers in `runtime.h` of its
  own checks, which moved.

### On the homepage (Linux, 2 cores at 2.3 GHz, clang 18.1, Go 1.27.5, Rust 1.100.1, 2026-12-25)

The table on the website's homepage (`site/index.html`) comes from these. When you measure again, change both.

`go run ./bench/buildbench -pkgs 20 -fns 150 -against -reps 5`, medians of 5:

| | Full | One function changed | Optimized, full | Optimized, one function changed |
| :--- | ---: | ---: | ---: | ---: |
| Aster | 2,978 ms | 313 ms | 20,440 ms | 1,884 ms |
| Go | 2,803 ms | 429 ms | the same | the same |
| Rust | 4,809 ms | 1,094 ms | 14,214 ms | 14,213 ms |

`go run ./bench/runtimebench -runs 30`, with the name of each kernel, best of 30:

| Kernel | Aster | C | Go | Rust |
| :--- | ---: | ---: | ---: | ---: |
| `fib` | 397 ms | 254 ms | 393 ms | 268 ms |
| `sort` | 302 ms | 219 ms | 419 ms | 263 ms |
| `intmap` | 264 ms | – | 523 ms | 381 ms |

- `intmap` depends on what else the machine does to its memory: over the day Go took from 399 to 699 ms, Rust from 339 to
  476 ms and Aster from 237 to 311 ms, always in this order.
- `pipeline` is not on the homepage, since with 2 cores for 5 threads it says little: in seven rounds Aster took from 136 to
  378 ms and Rust from 305 to 450 ms, while Go stayed at 155 to 159 ms.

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

### Package-local `--release` (`-O2` without LTO, `--lto` opt-in) (Apple M-series, Apple clang 17, 2026-12-27)

To make `--release` builds fast like Go (P1), `--release` now compiles each package with `-O2` and per-type generic
specializations without LTO by default, and emits small `std/` helpers as `static inline` in `std/*.h` so hot
`std/` operations still inline into callers without cross-TU LTO. Full cross-package ThinLTO remains available via
`--release --lto`.

`go run ./bench/buildbench -pkgs 20 -fns 150 -against -reps 3` (57,127 lines of Aster, medians of 3):

| Build | ThinLTO (before) | Tuned ThinLTO (`-import-instr-limit=25`) | Plain `-O2` + `static inline` `std/` (now) | Go | Rust (`cargo build --release`) |
| :--- | ---: | ---: | ---: | ---: | ---: |
| `full` (std cached) | 4,753 ms | 4,812 ms | 2,396 ms | 1,232–1,310 ms | 4,305–4,473 ms |
| `one function` (leaf edit) | 1,218 ms | 1,201 ms | 630 ms | 245–260 ms | 4,269–4,371 ms |

`go run ./bench/runtimebench -runs 10` across all 11 kernels (best of 10):

| Kernel | ThinLTO (before) | Plain `-O2` (no `std/` inline) | Plain `-O2` + `static inline` `std/` (now) |
| :--- | ---: | ---: | ---: |
| `fib` | 404.0 ms | 399.5 ms | 393.3 ms |
| `lcg` | 582.5 ms | 582.9 ms | 581.6 ms |
| `sharedtext` | 618.3 ms | 624.2 ms | 616.7 ms |
| `wordcount` | 116.4 ms | 117.2 ms | 114.3 ms |
| `unwrap` | 86.0 ms | 492.4 ms | 86.2 ms |
| `stackpop` | 438.8 ms | 779.8 ms | 433.9 ms |
| `sieve` | 204.3 ms | 495.9 ms | 213.8 ms |
| `sort` | 239.4 ms | 1,647.1 ms | 277.6 ms |
| `pipeline` | 263.6 ms | 330.1 ms | 330.1 ms |
| `json` | 1,269.9 ms | 1,869.8 ms | 1,719.2 ms |
| `intmap` | 193.3 ms | 404.7 ms | 468.8 ms |

- Tuned ThinLTO (`-Wl,-mllvm,-import-instr-limit=25`) did not measurably speed up builds (4,812 ms full, 1,201 ms leaf edit).
- Plain `-O2` cuts `--release` build time in half (2.0× faster full, 1.9× faster leaf edit; 1.8× faster than `cargo build --release` full and 6.8× faster on leaf edits).
- Emitting small `std/` helpers as `static inline` in `std/*.h` eliminates the `unwrap` (492.4 → 86.2 ms) and `stackpop` (779.8 → 433.9 ms) regressions and cuts `sieve` (495.9 → 213.8 ms) and `sort` (1,647.1 → 277.6 ms) back close to ThinLTO, without emitting bodies in user package headers (preserving P1 separate compilation).
- Kernels bottlenecked on larger or C-backed `std/` methods (`intmap`, `json`, `pipeline`) can opt in to `--release --lto`.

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
- `wordcount` uses `core.Builder.into_str` (zero-copy) and `Map.update` (single-lookup upsert with packed hash-tag slots). Its row is from before short text was kept in the `str`, which halved its time.
- Build times against Go and Rust on a large code base are under "Against Go and Rust, 57k lines" above; the scaling numbers once quoted here (Aster 2.3× faster than Rust on cold release builds) did not hold up when remeasured.
