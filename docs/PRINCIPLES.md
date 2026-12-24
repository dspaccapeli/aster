# Aster: Principles and Settled Decisions

This file holds what we've agreed Aster is for, so later designs can be checked against it. Each entry has an ID to cite
in designs, reviews and commit messages ("breaks P2", "follows D3"). Change an entry only on purpose, and say why in the
commit.

## Principles

**P1. Builds must be fast, like Go, not like Rust.** Build time is a feature that we measure, not a side effect.
- Generic code is checked once, and a dev build compiles it once, not per type ([D3](#decisions)).
- Packages compile separately. Editing a function body rebuilds only its own package, and a change of its interface only
  the packages that can see it (SPEC §7).
- A design that adds build cost gives a number for it. Debug programs may run somewhat slower to keep builds fast (slice
  15 accepted up to 3× in debug and 1.5× in release; it measured at most 1.4×).

**P2. Memory safety without lifetimes, but flexible enough for most programs.**
- No stored or returned references and no lifetime annotations. Ownership, parameter modes (read-only by default, `inout`, `sink`) and
  call-site exclusivity are checked locally.
- `inout` and `sink` are there because, without references to store, a function can do three things with a value that it
  is given: read it, change it or keep it. Reading is the common case and leaves the caller's variable as it was, so it
  has no word. The other two reach that variable, so each has one: after `f(inout x)`, `x` may hold something else, and
  after `f(sink x)`, `x` is gone.
- A call repeats the word, although the signature has it, because it is the caller's variable that changes or ends. Whoever
  reads the call sees this without looking up the function, and a function that starts or stops doing it makes these calls
  errors to look at again, not a program that quietly does something else ([D17](#decisions)).
- When the checker rejects ordinary correct code, that's a problem to fix in the rules (make them more precise), not
  something to work around with new annotations.
- Safe code has no data races: what may cross a thread is checked (D16).
- `unsafe` and `Ptr<T>` are the way out, kept inside libraries like `std/vec`, not in everyday code.

**P3. Deterministic memory management, no garbage collector.** Every value has one owner and is dropped at a known
point. Sharing by counting is used only where a value is naturally shared and immutable (`str`).

**P4. Expected failures are values; bugs stop the program.**
- `Option`, `Result`, `match` and `?` handle anything that can go wrong in normal use.
- A panic means a bug: it prints where it happened and aborts, with no unwinding or recovery (like Swift and Zig).
- Every operation that panics has a form that returns `Option` or `Result` instead (`m[k]` and `m.get(k)`).

**P5. No special cases. One way to do each thing.**
- Keep the language as small as possible while making it useful. Make common operations simple, make dangerous
  operations explicit, and provide an escape hatch for uncommon operations.
- One text type, one generics model, one way to index.
- Before adding a construct, compare with Go, Swift, Rust and Zig, and prefer what they share.
- Prefer a library over a language feature, and a general feature over a narrow one.
- Delegate C-specific complexity to companion C code and the C compiler where practical.

**P6. A small compiler.** Go host, C11 output, forward-only type inference, no macros, no LLVM dependency.

**P7. Measure, don't guess.** Risky designs start with a prototype and numbers (as slice 15 did). Every slice ends with
tests passing, including under the sanitizers.

**When principles conflict:** safety (P2, P3) is never traded away. Among safe designs, prefer the one that builds faster
(P1), then the one that's simpler to learn (P5).

## Decisions

Settled choices, with where they were made. Reopening one needs a reason that the original discussion didn't weigh.

| ID | Decision | Where |
| :--- | :--- | :--- |
| D1 | `str` is the one text type, immutable and shared with a count; `core.Builder` builds text. The C code of packages reads one through functions, not fields, so that what it holds can still change. Text of up to 15 bytes is kept in the `str` itself, as in Swift, which halved the time of a word count. A limit of 22 bytes also fits, but then the length is in a different place for short text, and loops over long text took 17% longer (`bench/README.md`). Threads that copy one longer text contend for its count. | SPEC §3.2, §7.2 |
| D2 | Panics abort; there is no `recover` or unwinding. | SPEC §1 non-goals |
| D3 | Generic code is checked and compiled once, with type descriptors and a witness table per bound (the Swift model). A release build then makes a version of the compiled body per type. It first had the shared body only, but a sort ran 7 times slower than in Rust (`bench/README.md`), and writing it by hand for one type hardly helped, since `Vec` is generic. A dev build keeps the shared body, which is what makes it fast to build (P1). There is no setting and no annotation (P5): a package makes the versions it uses, and falls back to the shared body where it cannot (SPEC §8.2). | SPEC §6.2, §8.2 |
| D4 | References can't be stored in structs or returned; no lifetimes. What borrows can be used or passed to a call, never kept, and that is one rule for slices and closures. A slice literal first made an exception: a variable initialized with one owned its elements, while every other `Slice<T>` borrowed. Now a literal only lends its elements to its statement, and `vec.from` and `Vec.with` make something to keep. What this loses is a small local array without an allocation. A fixed-size array type would bring that back; it waits until real code needs it. Swift likewise keeps `Array` and the borrowed `Span` apart, and Rust `[T; N]` and `&[T]`. Go's slice does both jobs, which a garbage collector allows. | SPEC §1, §3.2, §4.3 |
| D5 | No partial moves, so `Map.insert` returns nothing and `Map.remove` returns `bool`. | SPEC §4.3 |
| D6 | Indexing a missing key or index panics at the caller's line; `get` returns `Option`. | SPEC §4.6 |
| D7 | Only `Slice<T>` and `str` have built-in indexing; library types define theirs with `borrow` accessors. | SPEC §4.6 |
| D8 | `Option` and `Result` are ordinary generic enums in `std/core`, seen by every package without an import (its prelude). The compiler knows them only for `?`. | SPEC §3.2 |
| D9 | A `match` moves out of a value only by owning all of it: `match sink x` or a temporary. Each arm owns its payload, so there are no per-arm moves and no drop flags. | SPEC §5.1 |
| D10 | Callables use the three ownership modes that values and receivers have. The type says what a call does to what the closure holds: `fn` reads it, `inout fn` may change it, `sink fn` uses it up. A capture list says how it got in: `[x]` borrows, `[sink x]` takes. A plain parameter is lent a callable for the call, and everything else owns it, so a closure that outlives its call has no borrowed captures and there are no lifetimes. It first had types of its own, `borrow fn`, `owned fn` and `once fn`, next to a plain `fn` for C pointers. That was revised for four reasons: they were four new words for modes that Aster already had (P5), with `[x]` meaning a copy where a parameter `x` is a borrow; a closure could not say whether it changes what it captured, so `task.join` had to assume that it does (D16); a kept closure could have no state of its own without a lock; and captures without a list hid what a closure borrows. | SPEC §3.5 |
| D11 | Every method is declared in its type's package or, for a trait method, in its trait's package, and a call names the path it takes. No method promotion from fields (Go's embedding), no inheritance or overriding, no default trait methods, no blanket impls (`impl<T: A> B for T`). Coherence is Rust's rule: an impl lives in the type's package or the trait's, so a library can implement its own trait for `i64` or `str`; acyclic imports keep two impls of one trait for one type from both existing. A method name that two traits of a type share is an error to call on it, never a silent choice. The compiler infers impls only for the traits of D16 and D18. | SPEC §6.1 |
| D12 | Concurrency is OS threads first (`Shared<T>`, closure-locked `Mutex<T>`, bounded channels closed by dropping their senders), then Go-style stackful tasks and work-stealing fork-join (`task.join`) with the same types and rules. No async/await. Shared counts are atomic. What may cross a thread is checked (D16); D12 first had no `Send`/`Sync` and let a type built on `Ptr` answer for its own thread safety, which nothing verified. Task switching needs a few dozen lines of assembly per CPU; where it is missing, a task runs as a thread. | SPEC §10 |
| D13 | Minimal `runtime/` core + package-owned C backends: `runtime/` holds only the language ABI, safety checks, and tiny shared fundamentals (`runtime.h` + `core.c`, including a 3-callback Parker hook defaulting to OS-thread condvars). Library C implementations live as companion `*.c`/`*.h` files inside their own package directories (a general package mechanism, not special-cased to `std/`), compiled and linked only when that package is imported. | `runtime/core.c`, `internal/driver` |
| D14 | `std/thread` and `@aster/task` are completely separate: `std/thread` provides 1:1 OS threads (`thread.spawn`, `JoinHandle<T>`) with zero dependency on the M:N scheduler; `@aster/task` owns the work-stealing M:N scheduler (`task.spawn`, `Task<T>`, `task.join`, `task.yield`, `task.sleep`) and registers itself with the Parker hook only when imported. `std/sync` and `@aster/net` depend only on the Parker hook, not on `@aster/task`. | `std/thread`, `aster-task` |
| D15 | Zero-registry package management (`aster.pkg` + SHA-256 `aster.lock`), strictly offline `build`/`check` (`aster fetch` / `aster vendor`), root-only dependency-level `allow_unsafe` auditing across direct and transitive `@org/pkg` dependencies, machine-wide build cache (`~/.cache/aster/`) for `runtime/`, `std/*`, and locked deps, packages that may carry ready-built static libraries (from Rust or Zig, say), which the lock file pins like any other file and `allow_unsafe` must admit, because running `cargo` or `zig` in a build would need those toolchains and let a dependency run code, and a 3-tier library boundary: minimal portable `std/` (14 packages) + official external `@aster/*` repos (`aster-task`, `aster-net`) + community `@org/pkg` packages. | `internal/pkg` |
| D16 | `Sendable` says that a value may be used from another thread. The compiler works it out from what a type holds: only `Ptr`, closures not marked `@sendable`, and types holding one of these lack it. It is one marker, not Rust's two, because a type that isn't safe to read while it changes says so with `inout self`. It has no witness table, so it costs nothing at run time. A type can claim it only with `unsafe impl Sendable` and a written `@because("...")` reason, which the compiler requires, in a package the root allows to use `unsafe` (D15); a claim that isn't needed is an error. For a closure, `@sendable` says what it may hold and its call mode says how many threads may run it: any number for `fn`, one at a time for `inout fn`, one ever for `sink fn`. Before D10 was revised, every borrowed closure counted as one that changes something, so only an owned one could be run by two threads. A closure given to C must be `@sendable`, since C may run it on another thread, unless `@same_thread("...")` says why it won't. Libraries avoid the claim by building on `core.Own<T>`, a pointer that only `inout` can change, and keep a type on one thread with `thread.Bound`. | SPEC §6.3, §4.7 |
| D17 | A call says what it does to the caller's variables: `inout x` may change `x`, and `sink x` ends it. An argument without a word is borrowed, copied (`@copy`), shared (`str`) or a new value. So a parameter that takes a named, move-only value needs `sink` in the call, and anywhere else the word is an error, as `inout` is before a closure written in the call: it has no name, and its body shows what it changes. The word permits nothing: what cannot be moved without it cannot be moved with it. `sink` was first written only where ownership is declared, because assignment and `return` move without a word too. That was revised because those always move, while `read(ticket)` and `close(ticket)` looked alike and only one of them took the ticket. The compiler caught a later use, but not a last one: making a plain parameter `sink` quietly moved the closing of a file, the release of a lock or the end of a channel from the end of the caller's scope into the callee. Rust needs no word for a move because its borrow has one (`&x`); here the borrow is bare, so the move is not. What always moves stays bare: assignment, `return`, and the fields and payloads of new values. So does a consuming receiver (`handle.join()`), which is not an argument, so the method's name has to say it. A parameter's mode is part of a function's interface. | SPEC §4.3 |
| D18 | A struct or enum has `Eq`, `Hash`, `Clone` and `Display` when everything it holds does, with nothing to write. Go compares and prints structs this way; Rust and Swift write the same code but make each type ask for it, which says nothing that its fields do not. A written impl comes first. A type with an `impl Drop` of its own gets none, because its fields do not say what it owns, and one with its own `Eq` gets no `Hash`, because the two must agree. A generic type asks every type parameter for the trait, and a type whose answer would depend on itself lacks it, so the rule needs no solver. The type's package decides, and its interface records the impls and why others are missing. Copying stays a separate choice (`@copy`), since it changes what a move means. There is no `Debug`: one way to print (P5). | SPEC §6.1 |
| D19 | Integer overflow panics, in dev and release builds alike, and `wrapping_add`, `checked_add` and the like say where a program wants something else. It is a bug like an index out of bounds (P4). Swift does the same; Rust and Zig check in dev builds only by default, so that a program can behave differently once released. It first wrapped, as in Go. The change came early because it can be undone but not made later: a program that relies on wrapping breaks when it starts to panic. Release programs that do little but add and multiply integers pay for it (`bench/README.md`). | SPEC §3.1 |
| D20 | A struct field can have a default (`port: u16 = 80`), which a literal may leave out. Swift and Zig have this. Go gives every field left out its zero value, which is quiet when a new field needs one; here only a field that says so can be left out. Rust has it only through `..Default::default()`, a trait and a function that runs. The alternative in the language as it was, a function that makes the usual value, needs one more name per type and a `var` to change anything. Defaults are constants: they run nothing, cannot fail and need no order of evaluation, and importers use the value without the expression. A wider rule can come later without breaking programs, and so can literals of other packages that leave out a private field: for now that is an error, or giving a private field a default would let everyone make values that only the package made before. | SPEC §3.3 |
