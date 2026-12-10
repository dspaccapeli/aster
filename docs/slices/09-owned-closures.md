# Slice 09 (proposed): Owned Closures

**Status: design only. Nothing in this document is implemented.** It builds on [slice 08](08-closures.md), which delivered closures that borrow their captures for one call.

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
- A bound is a single trait name (`T: Ord`). `F: Fn(i32) -> i32` needs new bound syntax and inference tying each closure to its expected signature.
- Generics are type-erased (witness tables, compiled once per package). Rust's "each closure is its own type" is cheap because of monomorphization; here every call would still go through a table.

That is more work than slice 08 was, and it still needs a boxed form to store closures of different shapes. The route below is smaller.

## The route: a closure that owns its environment

### Representation

```c
typedef struct { void (*fn)(void); void* env; void (*drop_env)(void*); } AsterOwnedClosure;
```

`env` is heap-allocated (`aster_alloc`) and holds the captured values **by value**. `drop_env` drops each captured value and frees `env`.

The type is registered like `Slice`/`Option` in `TypeOrder` with a built-in drop that calls `drop_env`. That means struct-field drop glue, `Drop` of locals and parameters, and the `AsterTypeInfo` used by generics (`T = Closure(...)`) all work through paths that exist today.

### Surface syntax (names provisional)

| | |
| :--- | :--- |
| `Fn(A, B) -> R` | borrowed, non-escaping (slice 08, unchanged) |
| `Closure(A, B) -> R` | owned, callable any number of times |
| `ClosureOnce(A, B) -> R` | owned, consumed by its (single) call |
| `[sink buf, n] \|x\| body` | creates an owned closure |

- The **capture list is mandatory and complete**. Every outer variable the body uses must be listed. `sink v` moves a non-`@copy` variable into the environment; a `@copy` variable is copied. There are no borrowed captures, which is what makes the closure safe to outlive the scope.
- A closure without a capture list is a slice 08 closure and keeps its restrictions.
- As in slice 08, the lambda is checked against an **expected type**. Slice 08 only has call arguments; here the expected type also comes from a struct field initializer, a `return`, or an annotated `let`. `let f = [sink x] |a| ...` without an annotation is an error.
- An owned closure can be passed where a borrowed `Fn` is expected (the callee just gets `{fn, env}`). The reverse is impossible.

### Body rules: the key idea

- **`ClosureOnce`**: the lifted function first moves every capture out of `env` into ordinary local variables, frees the `env` box, and then runs the body. The existing ownership analysis already treats a function's `sink` parameters as owned locals dropped at the end or on early return, so this needs **no partial moves and no drop flags**. The body may do anything with its captures, including `process(sink job)`.
- **`Closure`**: captures stay in `env` across calls, so the body may **read** them but not move them out, exactly like a captured variable in slice 08.

A body that moves a capture out cannot be given a `Closure` type; the error says to use `ClosureOnce`. Any body can be given a `ClosureOnce` type.

### Using the values

- Owned closures are move-only and need drop. A struct containing one is move-only too; passing one needs `sink`.
- Calling a `Closure` is `f(x)` through `let` access. Calling a `ClosureOnce` is a `sink` use: the variable is moved by the call, so it cannot be called twice.
- An owned closure that is never called is still dropped, which drops its captures.

### Threads

`std/thread` gains `spawn(f: ClosureOnce() -> i32)`. The runtime thread entry calls the closure and the closure's own prologue takes ownership of the captures. Values moved into the closure cannot be touched by the spawner afterwards; this is the same guarantee `sink` already gives `spawn`, with no `Send` marker.

This does **not** close the `rawptr` hole by itself: a closure may capture a `rawptr` (a `@copy` value) and share memory unsafely. That needs scoped threads, a generic `Mutex<T>` and the `unsafe` marker (see the ROADMAP).

### Mutation in repeatedly-callable closures (open decision)

A counter closure (`make_counter`) mutates captured state across calls. Version 1 leaves it out: a `Closure` body can read its captures but not assign them; state shared between calls goes through a `Mutex` or atomic handle that is captured. Rust needs `FnMut` for this. The choice for a later version:

- **Option A:** add `ClosureMut`, called through `inout` access. Most consistent with how the language marks mutation.
- **Option B:** let `Closure` mutate its own captured state through `let`. This is sound here because the environment is owned by exactly one value and calls cannot overlap, but it hides mutation behind a `let` call.

Leaning A, but it can wait until a real program needs it.

## Work breakdown

Calibrated against slice 08, where the estimate was about 1,000 compiler lines and the result was about 610 (plus about 500 lines of tests and examples).

| Area | Work | Estimate |
| :--- | :--- | :--- |
| Parser | capture list `[sink a, b]`, `Closure(...)` / `ClosureOnce(...)` types | ~60 lines |
| Types | two new type kinds interned like closures; expected types for struct-field init, `return`, annotated `let`; allow these types in fields, returns and annotations | ~150 |
| Checker | capture list must be complete; `Closure` vs `ClosureOnce` body check; error messages | ~80 |
| Ownership | creation moves listed variables; once-body treats captures as owned locals; closure values are move-only and need drop; calling a `ClosureOnce` moves it | ~150 |
| Codegen | env struct and `drop_env`; two lifted-function shapes; register the type for drop glue and type info; call sites | ~250 |
| Runtime and stdlib | `AsterOwnedClosure`, thread entry for a closure, `std/thread` `spawn` | ~70 |
| Tests | see below | ~600 |

Roughly 500-800 compiler lines plus tests. The riskiest parts are the ownership rules for closure values stored in structs, and drop order when an owned closure holds a `Drop` capture.

## Limits inherited from slice 08

No closures inside the body of a generic function, no closure types that mention type parameters, whole-variable captures only. Do slice 08 follow-up 2 (closures in generics, see ROADMAP) first, so owned closures work with the generic stdlib from the start.

## Test plan

- Run under AddressSanitizer and ThreadSanitizer: a closure created and dropped without being called; called once; stored in a struct and dropped with it; moved through a function; returned from a function; moved into a thread; one that captures a `Drop` value.
- `ClosureOnce` that moves a capture out; `Closure` whose body tries the same (rejected with a pointed message).
- Rejections: capture missing from the list; moving a non-`@copy` variable without `sink`; calling a `ClosureOnce` twice; copying a closure; capturing a borrowed (`let` / `inout`) parameter by `sink`.
- Mutation checks as in slice 08: remove each ownership rule and confirm a test fails.

## Exit criteria

- `go test ./...` and `ASTER_TEST_SANITIZERS=1 go test ./internal/driver` pass with the new cases.
- `examples/parallel_workers` is rewritten to use `thread.spawn` with a closure and runs clean under both sanitizers.
- The thread-sharing note in `std/README.md` and SPEC section 10.1 is updated to say what the closure form does and does not fix.
