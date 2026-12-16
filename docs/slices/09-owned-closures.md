# Slice 09: Owned Closures

**Status: done.** It builds on [slice 08](08-closures.md), which delivered closures that borrow their captures for one call. "As built" at the end lists where the result differs from this design.

## Why

Borrowing closures cannot outlive the call they are passed to. Five things need a closure that does:

1. **Stored callbacks**: `struct Button { on_click: ... }`, event handler tables.
2. **Returned closures**: `fn make_adder(n: i32) -> ...`.
3. **Unscoped `thread.spawn`**: today it takes `fn(sink T) -> i32` plus a separate argument, and shared state travels as `rawptr`.
4. **Task queues and deferred work**: "run this later, on another thread".
5. **Lazy adapters**, once the language has iterators.

Everything else (comparators, iteration helpers, scoped locking) is already covered by slice 08.

## A correction to the earlier sketch

I first suggested the Rust-like route: a closure is an anonymous struct that implements a call trait, usable through generics, with a boxed form only for mixed collections. Looking at this compiler, that is the *harder* route:

- Traits are flat and non-generic (`TraitDecl = "trait" Ident "{" ... "}"`) with no associated types, so there is no way to write `Call<Args, Ret>`. The compiler would have to synthesize one trait and one witness type per closure signature.
- A bound is a single trait name (`T: Ord`). A Rust-style bound such as `F: Fn(i32) -> i32` needs new syntax and inference tying each closure to its expected signature.
- Generics are type-erased (witness tables, compiled once per package). Rust's "each closure is its own type" is cheap because of monomorphization; here every call would still go through a table.

That is more work than slice 08 was, and it still needs a boxed form to store closures of different shapes. The route below is smaller.

## The route: a closure that owns its environment

### Representation

```c
typedef struct { void (*fn)(void); void* env; void (*drop_env)(void*); } AsterOwnedClosure;
```

`env` is heap-allocated (`aster_alloc`) and holds the captured values **by value**. `drop_env` drops each captured value and frees `env`.

The type is registered like `Slice`/`Option` in `TypeOrder` with a built-in drop that calls `drop_env`. That means struct-field drop glue, `Drop` of locals and parameters, and the `AsterTypeInfo` used by generics (`T = owned fn(...)`) all work through paths that exist today.

### Surface syntax

| | |
| :--- | :--- |
| `scoped fn(A, B) -> R` | borrowed, non-escaping (slice 08, unchanged) |
| `fn(A, B) -> R` | plain function pointer, captures nothing (unchanged) |
| `owned fn(A, B) -> R` | owns its captures, callable any number of times |
| `once fn(A, B) -> R` | owns its captures, consumed by its (single) call |
| `[sink buf, n] \|x\| body` | creates an owned closure |

- The **capture list is mandatory and complete**. Every outer variable the body uses must be listed. `sink v` moves a non-`@copy` variable into the environment; a `@copy` variable is copied. There are no borrowed captures, which is what makes the closure safe to outlive the scope.
- Each word has one meaning: `scoped` borrows for one call, `owned` carries its captures, `once` can be called once (and also carries its captures). `owned` and `once` become keywords, like `scoped`; neither is reserved yet.
- A `[` starts a capture list only when the matching `]` is followed by `|` or `||`; otherwise it is a slice literal.
- A closure without a capture list is a slice 08 closure and keeps its restrictions.
- As in slice 08, the lambda is checked against an **expected type**. Slice 08 only has call arguments; here the expected type also comes from a struct field initializer, a `return`, or an annotated `let`. `let f = [sink x] |a| ...` without an annotation is an error.
- An `owned fn` can be passed where a `scoped fn` is expected: it is borrowed, not moved, and the callee just gets `{fn, env}`. A `once fn` cannot, because a `scoped fn` may be called any number of times. Nothing converts from `scoped fn` to an owned kind.

### Body rules: the key idea

- **`once fn`**: the lifted function first moves every capture out of `env` into ordinary local variables, frees the `env` box, and then runs the body. The existing ownership analysis already treats a function's `sink` parameters as owned locals dropped at the end or on early return, so this needs **no partial moves and no drop flags**. The body may do anything with its captures, including `process(sink job)`.
- **`owned fn`**: captures stay in `env` across calls, so the body may **read** them but not move them out, exactly like a captured variable in slice 08.

A body that moves a capture out cannot be given an `owned fn` type; the error says to use `once fn`. Any body can be given a `once fn` type.

### Using the values

- Owned closures are move-only and need drop. A struct containing one is move-only too; passing one needs `sink`.
- Calling an `owned fn` is `f(x)` through `let` access. Calling a `once fn` is a `sink` use: the variable is moved by the call, so it cannot be called twice.
- An owned closure that is never called is still dropped, which drops its captures.

### Threads

`std/thread` gains `spawn(f: once fn() -> i32)`. The runtime thread entry calls the closure and the closure's own prologue takes ownership of the captures. Values moved into the closure cannot be touched by the spawner afterwards; this is the same guarantee `sink` already gives `spawn`, with no `Send` marker.

This does **not** close the `rawptr` hole by itself: a closure may capture a `rawptr` (a `@copy` value) and share memory unsafely. That needs scoped threads, a generic `Mutex<T>` and the `unsafe` marker (see the ROADMAP).

### Mutation in repeatedly-callable closures (open decision)

A counter closure (`make_counter`) mutates captured state across calls. Version 1 leaves it out: an `owned fn` body can read its captures but not assign them; state shared between calls goes through a `Mutex` or atomic handle that is captured. Rust needs `FnMut` for this. The choice for a later version:

- **Option A:** add a mutating kind (name to be chosen, not one already in use), called through `inout` access. Most consistent with how the language marks mutation.
- **Option B:** let `owned fn` mutate its own captured state through `let`. This is sound here because the environment is owned by exactly one value and calls cannot overlap, but it hides mutation behind a `let` call.

Note that a `scoped fn` body may already assign its captures, so the same body is accepted there and rejected as an `owned fn`.

Leaning A, but it can wait until a real program needs it.

## Work breakdown

Calibrated against slice 08, where the estimate was about 1,000 compiler lines and the result was about 610 (plus about 500 lines of tests and examples).

| Area | Work | Estimate |
| :--- | :--- | :--- |
| Parser | capture list `[sink a, b]`, `owned fn(...)` / `once fn(...)` types | ~60 lines |
| Types | two new type kinds interned like closures; expected types for struct-field init, `return`, annotated `let`; allow these types in fields, returns and annotations | ~150 |
| Checker | capture list must be complete; `owned fn` vs `once fn` body check; error messages | ~80 |
| Ownership | creation moves listed variables; once-body treats captures as owned locals; closure values are move-only and need drop; calling a `once fn` moves it | ~150 |
| Codegen | env struct and `drop_env`; two lifted-function shapes; register the type for drop glue and type info; call sites | ~250 |
| Runtime and stdlib | `AsterOwnedClosure`, thread entry for a closure, `std/thread` `spawn` | ~70 |
| Tests | see below | ~600 |

Roughly 500-800 compiler lines plus tests. The riskiest parts are the ownership rules for closure values stored in structs, and drop order when an owned closure holds a `Drop` capture.

## Open questions

- **Named functions.** Can a plain function be used where an `owned fn` or `once fn` is expected? It captures nothing, so it should be safe.
- **Calling a stored closure.** `button.on_click(x)` already works for `fn` fields (a method of the same name wins); owned kinds should follow, and calling a `once fn` field needs a rule for moving out of it.
- **Interface files.** Nested `fn` and `scoped fn` types are read back correctly; the new prefixes need adding to that reader.

## Limits inherited from slice 08

A `scoped fn` or generic return type has restrictions on type parameters (see [08-closures.md](08-closures.md)); decide which of them apply to `owned fn` and `once fn`.

## Test plan

- Run under AddressSanitizer and ThreadSanitizer: a closure created and dropped without being called; called once; stored in a struct and dropped with it; moved through a function; returned from a function; moved into a thread; one that captures a `Drop` value.
- A `once fn` that moves a capture out; an `owned fn` whose body tries the same (rejected with a pointed message).
- Rejections: capture missing from the list; moving a non-`@copy` variable without `sink`; calling a `once fn` twice; passing a `once fn` as a `scoped fn`; copying a closure; capturing a borrowed (`let` / `inout`) parameter by `sink`.
- Mutation checks as in slice 08: remove each ownership rule and confirm a test fails.

## Exit criteria

- `go test ./...` and `ASTER_TEST_SANITIZERS=1 go test ./internal/driver` pass with the new cases.
- `examples/parallel_workers` is rewritten to use `thread.spawn` with a closure and runs clean under both sanitizers.
- The thread-sharing note in `std/README.md` and SPEC section 10.1 is updated to say what the closure form does and does not fix.

## As built

About 540 compiler and runtime lines, close to the estimate, plus about 180 lines of tests. SPEC §3.5 and D10 hold
the rules; the differences from the design above:

- **The capture list may be left out** when the closure captures nothing: `thread.spawn(|| work())`. One that
  captures without a list is an error that shows the list to write.
- **`thread.spawn` takes only a `once fn() -> i32`.** The old `spawn<T>(f, arg)` is gone, so there is one way to
  start a thread; its callers became `thread.spawn([sink job] || work(sink job))`.
- **Named functions** can be used where an `owned fn` or `once fn` is expected (open question 1).
- **Calling a stored closure** works for an `owned fn` field (`button.on_click(x)`); a `once fn` in a field cannot
  be called, since that would move part of the struct; `swap` it out into a variable first.
- **Interface files** read `owned fn(...)` and `once fn(...)` back.
- **Generic code** (the inherited limits): an owned closure cannot be created inside a generic function, because its
  environment would have to keep the function's type descriptors, which live on its stack; and an `owned fn` type
  cannot mention a type parameter. A type parameter can stand for one (`Vec<owned fn(i32) -> i32>`): it has one
  descriptor, `aster_ti_owned_fn`, whatever its signature.
- **Mutation between calls** stays out, as planned (option A later if needed).
- **Exclusivity:** a closure argument that moves a variable counts as a `sink` use of it in that call, so
  `both(r, [sink r] || take(sink r))` is an error, as `f(r, sink r)` is.
- **Measured:** the test plan's programs run clean under AddressSanitizer, ThreadSanitizer and `leaks`, including a
  closure that is never called, one stored in a struct, in a `Vec`, returned, moved into a thread, and a `once fn`
  that moves one capture out and drops the other.
