# Slice 02: Structs, Enums, `match`, `?`, and `Slice`

## Goal
Add Aster's core algebraic data types, shallow exhaustive `match`, `?` error propagation, bounds-checked `Slice<T>`/`str` indexing, `for` loops, and `panic`.

## Target Program
```rust
struct Point {
    x: i32,
    y: i32,
}

enum ParseErr {
    Empty,
    TooLarge(i32),
}

enum IntResult {
    Ok(i32),
    Err(ParseErr),
}

fn check_point(p: Point) -> IntResult {
    if p.x == 0 {
        return IntResult.Err(ParseErr.Empty)
    }
    return IntResult.Ok(p.x + p.y)
}

fn main() -> i32 {
    let p = Point { x: 10, y: 32 }
    match check_point(p) {
        IntResult.Ok(v) => return v,
        IntResult.Err(_) => return 1,
    }
}
```
*(Plus tests for built-in `Option<i32>`, `Result<i32, ParseErr>` with `?`, `Slice<i32>[i]` bounds check, `for i in 0..n`, and `panic("boom")`.)*

## Negative Tests (Must Fail to Compile)
- Non-exhaustive `match` (missing an enum variant without `_`).
- Accessing an unknown struct field or mutating a field of a `let` struct.
- Using `?` in a function that does not return `Result` or `Option`.
- Storing a `Slice<T>` inside a `struct` (forbidden in v0.1).

## Files Touched
- `internal/lexer/token.go`, `internal/lexer/lexer.go` (`.`, `..`, `=>`, `?`, `[`, `]`, `struct`, `enum`, `match`, `for`, `in`, `break`, `continue`, `as`)
- `internal/ast/ast.go`, `internal/parser/parser.go`
- `internal/types/types.go`, `internal/types/checker.go`
- `internal/codegen/c11.go`
- `runtime/runtime.h` (`aster_panic`, `aster_bounds_check`, `AsterSlice`)

## Scope by Stage
- **`ast` & `parser`**: `StructDecl`, `EnumDecl`, struct literals, field access, `MatchExpr` (shallow patterns only), `?` postfix op, `IndexExpr`, `ForStmt`, `BreakStmt`/`ContinueStmt`, `CastExpr` (`as`).
- **`types`**: Struct & enum definitions, built-in `Slice<T>`/`Option<T>`/`Result<T, E>` instantiations, variant exhaustiveness check, `?` return-type check, forbid `Slice<T>` in struct fields.
- **`codegen`**: C11 `typedef struct` for structs, tagged union with C11 anonymous `union` for enums, `switch (val.tag)` for `match`, bounds-checked indexing via `aster_bounds_check`.

## Exit Criteria
- Structs, enums, `match`, `?`, `for`, and `Slice` indexing compile and run accurately.
- Out-of-bounds `Slice` index aborts with file:line diagnostic from `aster_bounds_check`.
- All negative tests report clean diagnostics.
