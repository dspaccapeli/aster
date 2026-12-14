# Slice 08: Non-escaping Closures

## Goal
Let a function take a piece of caller-supplied code that uses the caller's local variables (sort comparators, iteration helpers, "run this while holding that"), without adding lifetimes, stored references, or a heap-allocated environment.

The design choice is that a closure **borrows its captures for exactly one call and cannot outlive it**. The existing call-site exclusivity rule already says who may touch what during a call, so it only needs to learn that a closure argument also touches the variables it captures.

## Syntax and typing
- Closure expression: `|a, b| expr`, `|a| { statements }`, `|| expr`. Parameter annotations are optional (`|x: i32| ...`).
- Closure type: `scoped fn(A, inout B, sink C) -> R`. Parameter modes live in the type, not on the closure; the closure's parameter types and modes are taken from the expected `scoped fn` type. `-> R` may be omitted for `void`.
- A closure can only be written as a direct call argument whose parameter has a `scoped fn` type. Its type is that expected type; no inference beyond that.
- A `scoped fn` type is only allowed as a `let` parameter of a function or inherent method. It is rejected in fields, payloads, return types, `let` annotations, `extern` functions, trait methods, and for type parameters (`id(f)` with `fn id<T>(sink x: T)` is an error).
- A closure-typed parameter can be called, `f(x)`, or forwarded as an argument. Anything else (`var g = f`, `return f`) is an error.
- Closure types are interned per package by their canonical name (`scoped fn(i32, inout Buf) -> bool`) and written that way in `.iface` files, so pub functions with `scoped fn` parameters work across packages.

## Captures, exclusivity and ownership
- The checker records, per closure, each outer variable the body names (whole variable, in order of first use) and whether the body writes to it (assignment target, `inout` argument, `inout` receiver). Nested closures capture through their parent.
- `internal/borrow` adds one access path per capture to the call that receives the closure: written captures count as `inout`, read captures as `let`. `apply(inout v, |x| x + v)` is therefore an aliasing error, and `apply(inout v, |x| x + w)` is fine.
- The closure body is analysed as its own function body in which the enclosing scopes are visible but not owned: captured variables may be read and assigned, never moved (`cannot move captured variable`), and must be alive at creation. `return` and `?` drop only the closure's own locals (`fnBase`); `break`/`continue` cannot leave the closure.
- The drop plan gains `LambdaDrops` for the closure's own `sink` parameters and locals.

## C11 lowering
- Each closure becomes a `static` C function `aster_lam_<pkg>_<n>(void* _envp, params...)` plus, if it captures anything, `struct aster_lam_<pkg>_<n>_env { T* x; ... }` holding one pointer per capture.
- The creator declares the environment on its own stack just before the statement that contains the call, and passes `(AsterClosure){ fn, &env }`. `AsterClosure` is `{ void (*fn)(void); void* env; }` in `runtime.h`; a call casts `fn` back to `R (*)(void*, params...)`.
- The environment is valid because the closure value cannot outlive the call it was passed to. Lifted functions are written ahead of the function bodies in the package's `.c` file.
- `scoped fn` parameters are plain by-value `AsterClosure` parameters, so ordinary prototypes and the generics machinery are unchanged.

## Follow-ups landed after the slice
- **Generic code.** `scoped fn` parameter types may mention type parameters (`fn for_each<T>(xs: Slice<T>, f: scoped fn(T))`) and closures may be written inside generic functions. `Slice<T>` parameters work in generic functions too (they were not possible before). A closure passed to a generic function uses the callee's *declared* `scoped fn` type as its C calling convention (`T` values travel as `void*`) and converts on entry; a closure written inside a generic function also carries the function's type-information pointers in its environment. `scoped fn` return types may not mention a type parameter, and neither may a generic function's return type except as bare `T`.
- **Per-field captures.** Each capture records the field paths the body uses, and the call's exclusivity check compares those paths, so `f(inout s.a, |x| s.b + x)` is accepted. The environment still holds a pointer to the whole variable.
- **Named functions** can be passed where a `scoped fn` is expected, through a lifted forwarding thunk.
- A `scoped fn` generic parameter cannot be given a named function, and a concrete `scoped fn` parameter cannot be forwarded to a generic one (the calling conventions differ); write a closure expression.

## Known limits (deliberate for this slice)
- A closure cannot be bound to a local.
- The `tcc` dev backend is exercised by `TestClosureProgramsBuildWithTCC`, which skips when `tcc` is not on `PATH`; it has not been run in the environment these slices were written in.
- Escaping closures (stored callbacks, returned closures, unscoped `thread.spawn`) need an owned environment and drop glue. A design is in [09-owned-closures.md](09-owned-closures.md).
- `sort_by<T>` is still blocked on a way to swap two elements of a `Slice<T>` in generic code (no moves out of an index).

## Files touched
- `internal/lexer`: `Pipe` token (`|`).
- `internal/ast`, `internal/parser`: `ExprLambda`, `TypeClosure`, `parseLambda`.
- `internal/types`: `KindClosure`, interning, `checker_closure.go` (lambda checking, capture tracking), closure calls, `.iface` decoding.
- `internal/borrow`: capture paths in call exclusivity, `checkLambda`, `fnBase`, `LambdaDrops`.
- `internal/codegen/closure.go`, `runtime/runtime.h`.
- `examples/closures`.

## Exit criteria
- `go test ./...` passes, and `ASTER_TEST_SANITIZERS=1 go test ./internal/driver` is clean under AddressSanitizer and ThreadSanitizer (including a closure that owns `Drop` locals and `sink` parameters, and one that returns early while capturing a `Drop` value).
- Every rejection above has a test in `internal/driver/closure_test.go`; the ownership and exclusivity rules were mutation-checked (removing each rule makes a test fail).
- A closure-taking function in one package can be called with closures from another.
