# Slice 04: Flat Traits, Witness-Table Generics & `@derive`

## Goal
Implement flat traits, separately-compiled polymorphic generic functions using `AsterTypeInfo` + `TraitWitness` tables (destination-passing style), generic struct/enum layouts, and built-in `@derive(Debug, Eq, Clone)`.

## Target Program
```rust
trait Ord {
    fn cmp(self, other: Self) -> i32
}

@copy
@derive(Eq)
struct Score {
    val: i32,
}

impl Ord for Score {
    fn cmp(self, other: Score) -> i32 {
        return self.val - other.val
    }
}

// Compiled ONCE as a single polymorphic C function via Ord_Witness
fn max<T: Ord>(a: T, b: T) -> T {
    if a.cmp(b) >= 0 {
        return a
    }
    return b
}

fn main() -> i32 {
    let best = max(Score { val: 10 }, Score { val: 42 })
    return best.val
}
```

## Negative Tests (Must Fail to Compile)
- Calling `max(x, y)` where `T` does not implement `Ord`.
- Trait `impl` missing a required method or mismatching signature.
- `@derive(Eq)` on a struct containing a field that does not implement `Eq`.

## Files Touched
- `internal/ast/ast.go`, `internal/parser/parser.go` (`trait`, `TypeParams`, `@derive(...)`)
- `internal/types/types.go`, `internal/types/checker.go` (flat trait registry, generic signature checking, call-site bound verification)
- `internal/types/derive.go` (synthesize `Debug`, `Eq`, `Clone` impls)
- `internal/codegen/witness.go` (`AsterTypeInfo`, `<Trait>_Witness` structs, static witness instances, destination-passing `out_ret` lowering)
- `internal/codegen/c11.go`, `internal/codegen/mangle.go`

## Scope by Stage
- **`types`**: Flat traits (no associated types, no default bodies, no blanket impls); generic struct/enum instantiation table; forward-only generic type argument inference at call sites.
- **`codegen/witness.go`**:
  - Emit `static const AsterTypeInfo <type>_typeinfo = { sizeof(T), _Alignof(T), <drop_fn_or_NULL> };`.
  - Emit `static const <Trait>_Witness <type>_<Trait>_witness = { &<type>_typeinfo, ... };`.
  - Lower polymorphic `fn f<T: Trait>(...) -> T` to `void f(const Trait_Witness* w, void* out_ret, ...)`, using `alloca` / stack buffers for generic locals and `memcpy` for moves.

## Exit Criteria
- Calling `max` with two different types (`i32` and `Score`) produces **only one** C function definition for `max` in the generated `.c` file (verified by test).
- Generic functions returning move-only types with `Drop` run `w->type->drop` cleanly without leaks or double-drops.
- `@derive(Debug, Eq, Clone)` works on structs and enums.
