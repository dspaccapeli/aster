# Aster devlog

How Aster got to where it is, from the first commit (8 December 2026) to slice 22 and the concurrency review (17
December 2026): what was decided, why, what the numbers said, and what turned out wrong. Commits are named by their
short hash; decisions by their ID in [PRINCIPLES.md](PRINCIPLES.md), which is the authority where the two differ.

## The bet

Aster is a memory-safe systems language that builds as fast as Go (P1), is safe without lifetimes (P2), has no garbage
collector (P3), treats expected failures as values and bugs as aborts (P4), and has one way to do each thing (P5). The
compiler is small (P6): Go, emitting C11, compiled by clang or gcc, with tcc as a fast development backend. Every
slice ends with its tests passing, also under the sanitizers (P7).

The bet underneath: most ordinary programs need neither lifetimes nor a garbage collector if references cannot be
stored or returned (D4), ownership is checked per function with three parameter modes (`let`, `inout`, `sink`), and
values that are naturally shared are counted.

## Phase 1: the v0.1 skeleton (8–9 December)

Seven vertical slices in one day, each a compiler that builds real programs end to end:

| Commit | Slice | What it gave |
| :--- | :--- | :--- |
| 82911c5 | 01 | Lexer → parser → types → C11 → `cc`; `fn main`, `let`/`var`, `if`/`while`, `extern "C"`; the spec |
| ac813ee | 02 | Structs, tagged-union enums, shallow `match`, `?`, slices, `for`, `panic` |
| 788e1d6 | 03 | Ownership: `let`/`inout`/`sink`, call-site exclusivity, `@copy`, deterministic `Drop` |
| 29d8a89 | 04 | Flat traits and generics through witness tables (Swift's model), `@derive` |
| 5747339 | 05 | Acyclic packages, deterministic `.iface` summaries, incremental `.o` caching |
| 01ae63b | 06 | `std/core`, `std/thread`, function pointers, pthread parallelism |
| eb873e7 | 07 | `--release` (`-O2 -flto`), the tcc backend, `#line` mapping, diagnostics with snippets |

The next day went to hardening rather than features: unit tests for the lexer, parser and checker (eea7d6a), and the
first opt-in sanitizer runs (645b201). Those found that drop glue for a field of a type from another package called
the wrong package's function. A loop that re-assigned a variable moved before it leaked every value but the first
(6828ad2): the fix was the merge rule, so that every variable declared outside a loop must leave each iteration in
the state it entered. Parser and checker were split by concern, with byte-identical output as the check
(ebea295, 7519cc5).

## Phase 2: closures without lifetimes (10–16 December)

Closures were the first place where P2 could have forced lifetimes in. The answer came in two parts:

- **Scoped closures** (slice 08, e6faeca): `|x| ...` may only be passed straight to a parameter, and borrows what it
  uses for that one call. Each capture counts as one more argument in the exclusivity check, so two closures cannot
  both change a variable. Later renamed `scoped fn` (3e7944a), so the three kinds read alike.
- **Owned closures** (slice 09, 795fa00, **D10**): a closure that outlives its call owns its captures. `owned fn` can
  be called many times; `once fn` is used up by its call and may move what it holds. A capture list says what moves
  (`[sink buf, n] |x| ...`). There are no borrowed captures, so there are still no lifetimes. `thread.spawn` became
  `spawn([sink job] || work(sink job))`.

Alongside, a run of memory-safety holes was closed (1728098): `?` and `match` aliasing, slices that could outlive their
elements, an index evaluated twice around its bounds check, and division by zero. The rule that settled slices:
**a `Slice<T>` can only be used or passed to a call**, never stored, returned or reassigned. That avoids lifetimes
by making the question impossible to ask.

## Phase 3: one text type, containers and one generics model (14–16 December)

- **Containers:** `Vec<T>` and a builder (f48949e), `for x in v`, `Hash` and `Map<K, V>` (d8ed0f2). **D5**: no partial
  moves, so `Map.insert` returns nothing. **D6**: a missing key or index panics at the caller's line, and `get` returns
  an `Option`. **D7**: only `Slice<T>` and `str` have built-in indexing; library types use `borrow` accessors.
- **One text type** (c19864c, **D1**): `str` became the only text type, immutable and shared with an atomic count,
  storable anywhere and sendable to threads. The borrowed-text rules that came before it were deleted: P5 over
  cleverness.
- **Compile generic code once** (slice 15, **D3**). Generic functions were compiled once but generic structs were
  copied per type, and the two did not fit together. Before deciding, a hand-written prototype measured the Swift
  model: 1.1–1.3x slower in debug, 1.0–1.4x in release, and under 1 ms of build time per extra `Map` type instead of
  10–25 ms (d949d7a). That was P1 against run time, settled with numbers (P7). It was built in four steps:
  - descriptors and one witness table per bound (45d93a0);
  - struct and enum layouts computed at run time, checked against `offsetof` for 300 random types (90fe591);
  - `Option`/`Result` in generic code (da13768);
  - generic methods compiled once (c1702fc), and generic enums (b35575b).
- **`Option` and `Result` became ordinary enums** of `std/core`'s prelude (9cc9028, **D8**). The compiler knows them
  only for `?`, which removed a whole family of special cases from the checker and code generator.
- **Owning `match`** (192c8ae, **D9**): `match sink x` gives the value to the match, and each arm owns its payload, so
  there are no per-arm moves and no drop flags.
- **No method magic** (3103a50, **D11**): every method lives in its type's package (or its trait's), with no promotion,
  inheritance, default methods or blanket impls. Coherence is Rust's rule. `core.Display` and `Builder` then
  replaced twelve typed print functions with one `print` for every type (3b19f04).
- **The principles were written down** (98045c3) once enough had been decided that later designs needed something to
  be checked against.

## Phase 4: concurrency (16–17 December)

### Deciding (e570c90, D12)

Six models were compared with what their users report: threads with fork-join, stackful tasks, async/await, an event
loop, actors, and thread-per-core. The same three programs (a cache server, a chat server, a parallel sort) were
written in each ([concurrency-options.md](concurrency-options.md), [concurrency-examples.md](concurrency-examples.md)).
The decision: **OS threads first, then Go-style stackful tasks, with the same types and rules**. No async/await, which
splits every library in two (P5), and no `Send`/`Sync`. Shared counts are atomic, and a type built on `Ptr` answers for
its own thread safety.

### Option A: threads (slices 16–18)

- `std/sync` (9e648ec): `Mutex<T>`, whose lock runs a closure so no guard can outlive it; `Shared<T>`; `Atomic`; and
  bounded channels that end when their senders drop.
- Fork-join (bceca41): `thread.join(f, g)` runs two scoped closures at once, so they may borrow the caller's
  variables, and the existing two-closure exclusivity rule keeps them apart. `core.split_at` hands out the two halves.
- `select` (34477b3) as a library call. Its body is run rather than stored, so the cases are ordinary borrowing
  closures: no new syntax, and nothing stored (D4).

### Option B: tasks (slices 19–20)

- **Tasks** (e91297c): stackful, 512 KB reserved stacks with a guard page, switched in a few dozen lines of assembly
  for arm64 and x86-64. Elsewhere, and under tcc, a task is a thread. The key design was the **parker**: one wait
  primitive that parks a task or blocks a thread, so channels, `Mutex`, `select` and `join` serve both without being
  written twice. ASan and TSan are told about every stack switch.
- **`std/net`** (9799d61): TCP over kqueue/epoll, edge-triggered, with each fd's waiting parker swapped in by a poller
  thread, as in Go. 500 connections echoing over loopback ran as fast as Go's goroutines. Writing it surfaced a codegen
  bug: `let x = x + 1` in a nested block read the new, uninitialized `x`, because a name is in scope in its own
  initializer in C.
- **Linux** (1db2635): run for the first time in a Debian/gcc container. Nothing had built there since slice 18
  (strict C11 hides `clock_gettime`), gcc's sanitizers were not detected, and TSan objected to a release-plus-fence
  pattern it does not model.

### Making tasks fast (slices 21–22)

Benchmarks first (159bfab): Rust versions of every kernel, plus `spawn` (100k tasks) and `echo` (TCP). Two kernels
showed the scheduler losing to Go: `spawn` was 9x slower, `pipeline` 2x. The user's direction was to take from what
already works rather than invent, so both fixes are ports:

- **Slice 21** (7c30997): Go's run queues from `proc.go`. A ring per worker plus `runnext`, a global queue taken in fair
  batches, stealing half of another worker's queue, and the spinning-worker protocol. `spawn` went from 422 to 79 ms
  (Go 48).
- **Slice 22** (288c5c8): Rust's bounded channel from `mpmc/array.rs`. A ring of stamped slots claimed with one
  compare-and-swap, with a mark bit for the end of the stream. The first sketch had been Go's direct handoff to a
  waiting receiver, but that needed C to hold a pointer to an Aster value, which the language could not express
  without a new cast. Looking at Rust showed its bounded channel needs no handoff at all, so the language stayed
  unchanged.
- **The 3 µs wait** (8bb4b31). Investigating why Go stayed ahead found that Aster was not slower at passing values: on
  one core it ran `pipeline` in 90 ms to Go's 100. The gap was how far the work spread. Counters showed 23,500 tasks
  per run stolen from another worker's `runnext` slot, before the worker that had just woken each one could run it.
  Go sleeps 3 µs before such a steal, and Aster's 200 pauses were too short. With Go's wait, `pipeline` went to
  320–340 ms (Go 270, Rust 410–470).

### Review (ed8928f)

A review of the concurrency runtime found that a dropped `JoinHandle` leaked its thread, a bug since slice 06; it is
now detached and freed by count, as a `Task` is. It also found that a failed `mprotect` would have left a task stack
with no guard page, which now panics.

## Things that went wrong, and what they taught

- **A bug that looked like a speedup.** The first lock-free channel ran `pipeline` in 320 ms. TSan then showed that a
  waiter which found work on its last check stayed on the wait list, so a sender could "wake" a task that was already
  running. The stale wakeup cut short the task's next wait, which made it spin instead of sleep: fast, but wrong, and
  a later `Mutex` wait could have been cut short too. With the fix, the time went back to 440 ms. `select` had the same
  hole since slice 18.
- **Tuning against noise.** A spin before parking looked 20% faster in one build. Over six builds it made no
  difference, and a layout change that looked like the culprit (530 ms) was also misread: the same code ran at 0.37 or
  0.47 s depending on the build. The slice 22 notes first blamed memory layout. The real cause was the scheduling
  effect above, and the spread disappeared with the 3 µs fix. The rule this taught: measure old against new over
  several builds before believing a single number.
- **"Measured" numbers drift with the machine.** One benchmark run found the laptop about 20% faster across the board,
  C included. The bench README now says to compare within a row.
- **Semantics checked by an old test.** Rust's channel never reopens once its senders are gone. A port that copied
  that broke a task test, which makes a sender per task in a loop and so drops to zero senders between spawns. Aster
  keeps reopening, since a receiver can make new senders, which Rust's cannot.
- **Sanitizers earn their cost.** Across these ten days they found the cross-package drop glue, a race in the worker
  table, the release-fence pattern, the stale wakeups, unjoined threads and more. Every concurrency change went
  through ASan and TSan on macOS (clang) and Linux (gcc).

## Reflections

- **Porting beats inventing for runtime code.** The scheduler and the channel are close ports of Go's and Rust's, with
  their licences noted. Each took a fraction of the time a new design would have, and where Aster's version differed
  (the 200-pause spin), the original's choice was the better one.
- **The principles did the deciding.** Slice-sized questions were settled by pointing at an ID: no lifetimes (D4) gave
  scoped and owned closures and slices that cannot be stored; one model for generics (D3) was chosen on build time
  (P1) with a prototype (P7); `select` as a library (P5). Adding the `Ptr`↔`rawptr` cast was weighed and turned down
  because a design without it existed.
- **Restrictions are cheaper than annotations.** Several hard problems disappeared by forbidding the hard case: slices
  that cannot be stored, no partial moves, no borrowed captures, methods only in their type's package. The cost is
  some ordinary code that does not compile yet (a match binding that changes its payload in place, or `sort_by<T>`,
  which needs a swap).
- **Where Aster stands.** It builds in under half a second cold. Scalar code matches C. Concurrency is level with or
  ahead of Rust and close to Go, except `spawn` (1.6x Go) and `wordcount`, which is about 2x slower than both because of
  building and hashing each word's text.
