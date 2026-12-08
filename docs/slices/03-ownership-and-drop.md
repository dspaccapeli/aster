# Slice 03: Ownership, Exclusivity & Deterministic `Drop`

## Goal
Implement Aster's entire memory-safety model without lifetimes: `@copy` vs. move-only types, `let`/`inout`/`sink` parameter modes, call-site exclusivity checking, whole-value moves, no-conditional-moves, and deterministic reverse-order `Drop`.

## Target Program
```rust
struct Resource {
    id: i32,
}

impl Drop for Resource {
    fn drop(inout self) {
        // records drop order (verified in test)
    }
}

fn inspect(r: Resource) -> i32 {
    return r.id
}

fn bump(inout r: Resource) {
    r.id += 1
}

fn consume(sink r: Resource) -> i32 {
    return r.id // `r` is dropped here at scope exit
}

fn main() -> i32 {
    var r = Resource { id: 41 }
    bump(inout r)
    let id = inspect(r)
    let final_id = consume(sink r)
    // `r` is Moved; NOT dropped again here
    return final_id
}
```

## Negative Tests (Must Fail to Compile)
- Use-after-move (`consume(sink r); inspect(r)`).
- Passing a `let` variable as `inout`.
- Call-site aliasing (`f(inout s, inout s)`, `f(s.x, inout s.x)`, `f(inout s, inout s.x)`).
- Disjoint fields (`f(inout s.x, inout s.y)`) — **must succeed**.
- Partial move out of a struct (`let a = wrapper.res` where `res` is move-only).
- Conditional move (`if cond { consume(sink r) }` without moving in `else`).
- Marking a struct `@copy` when it contains a non-`@copy` field or implements `Drop`.

## Files Touched
- `internal/lexer/token.go`, `internal/ast/ast.go`, `internal/parser/parser.go` (`@copy`, `inout`, `sink`, `impl`, `self`)
- `internal/types/types.go`, `internal/types/checker.go` (Copy/Move classification, inherent methods & `Drop` trait)
- `internal/borrow/ownership.go` (local variable state machine: `Alive` / `Moved`, branch-merge equality, no partial moves)
- `internal/borrow/exclusivity.go` (call-site root+field-path overlap checker)
- `internal/borrow/drop.go` (reverse-order drop schedule for block exit, `return`, `break`, `continue`, and reassignment)
- `internal/codegen/c11.go` (emit `const T*` / `T*` / by-value params and scheduled `drop` calls)

## Exit Criteria
- Verified at runtime (via drop log / counters) that every owned `Resource` is dropped **exactly once**, in **exact reverse declaration order**, including across early `return`, `break`, `continue`, and reassignment.
- All 7 negative ownership/exclusivity test cases fail with clear source-span errors.
