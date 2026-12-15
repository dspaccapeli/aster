# Slice 10 (proposed): Generic Structs, `borrow` Accessors, `Vec<T>` and `Map<K, V>`

**Status: built, except `Map`.** Generic structs are compiled once per type argument instead of as section 1 proposes. [Slice 12](12-vec-and-string.md) replaces sections 1-3; [slice 14](14-loops-and-map.md) replaces section 4. What it builds on is: `unsafe` and `Ptr<T>` (SPEC section 3.6 and 4.7), generic functions over `Slice<T>` and `scoped fn(T)` (slice 08 follow-ups), and package-independent `Slice`/`Option`/`Result` C types.

## Why this is its own slice

SPEC section 4.6 rules out built-in indexing hacks for `Vec`/`Map`: they are meant to be ordinary library types whose `[i]` comes from a user-definable accessor. That needs three language features that do not exist yet, in this order:

1. **Generic structs and `impl<T>` blocks.** Today only the compiler's own `Slice`, `Option`, `Result` and `Ptr` take type arguments. `struct Vec<T>` cannot even be declared.
2. **`borrow` accessors.** A way for a type to say "indexing me yields a place that is valid for one statement".
3. **A `Hash` trait** (for `Map`), plus deriving it.

The typed-pointer primitive that `Vec` is built from is done; it was the part that did not depend on the rest.

## 1. Generic structs and `impl<T>`

```rust
pub struct Vec<T> {
    ptr: Ptr<T>,
    len: usize,
    cap: usize,
}

impl<T> Vec<T> {
    pub fn push(inout self, sink v: T) { ... }
}

impl<T> Drop for Vec<T> {
    fn drop(inout self) { ... }
}
```

**Layout rule for the first cut:** a generic struct's fields may mention a type parameter only behind a `Ptr<T>`. Then every instantiation has the same C layout (`{ void* ptr; size_t len; size_t cap; }`), so a method is compiled once, exactly like a generic function, and takes the type information of `T` as a hidden parameter. `struct Pair<T> { a: T, b: T }` needs layout by witness and is deferred.

Work items:
- AST/parser: `TypeParams` on struct and enum declarations and on `impl`; `Vec<i32>` in type position already parses (it is how `Option<i32>` parses).
- Checker: a generic struct is a template; `Vec<i32>` is an interned instance whose field types and method signatures are the template's with `T := i32` substituted (`Substitute` in `internal/types` already walks `Slice`, `Ptr` and `scoped fn` types and needs a case for instances). Inference at construction (`Vec { ptr: p, len: 0, cap: 0 }` with an expected type) and at method calls.
- Codegen: one C struct per layout (shared by all instances), methods take the witness parameter(s) like generic functions, the call site supplies `&TypeInfo` of the instance's argument. `Vec<T>`'s drop glue calls the user's `Drop` impl with the witness; `AsterTypeInfo` for `Vec<X>` is emitted where needed.
- Interface files: export the template and its methods; importers instantiate.
- Borrow checker: instances are ordinary non-`@copy` values.

## 2. `borrow` accessors

```rust
impl<T> Vec<T> {
    borrow [i: usize](inout self) -> T { ... }
}
```

An accessor returns a *place*, not a value. The caller may read it, assign to it, or pass it `inout`, only within the statement that contains the index expression, which is exactly how `Slice` indexing is treated today. Sketch:
- Lowering: the accessor body evaluates to a pointer (`Ptr<T>`); `v[i]` becomes `(*accessor(&v, i))`. Because the body is a function, bounds checks live in library code.
- Exclusivity: the receiver is borrowed for the statement (`inout self` makes `v[i] = v[j]` an aliasing error unless the two accesses are sequenced; a `let self` accessor allows it).
- Statement scope is enforced by allowing the accessor's result only in an expression position, never bound to a variable. This is the same device slice 08 uses for closure values.
- A projection of the same shape gives `Mutex<T>::lock` and `as_slice()` (a `Slice<T>` view that cannot outlive the statement, so `let s = v.as_slice(); v.push(1); s[0]` is rejected instead of dangling).

Reserve `borrow` in the lexer first (SPEC already says it is reserved).

## 3. `Vec<T>`

`std/vec`, written in Aster on `Ptr<T>`, in the style of `IntVec` and `TagVec` in `internal/driver/ptr_test.go`: `new`, `push`, `pop`, `len`, `clear`, `reserve`, `borrow [i]`, `Drop` (drop each element, then free). Exit criteria: exactly-once element drops under AddressSanitizer for `Vec<i32>` and `Vec<Owner>`, growth across a realloc keeping elements, out-of-bounds index panics.

## 4. `Map<K, V>`

Needs a flat `trait Hash { fn hash(self) -> u64 }`, `@derive(Hash)`, `Eq` on keys, and `Vec` for storage. An open-addressing table of `Vec<Slot<K, V>>`-like storage; `borrow [key]` for lookup, `get`/`insert`/`remove` returning `Option`. Needs `Pair<T>`-style layout by witness unless slots are stored behind `Ptr`.

## Order of work and tests

1. Generic struct declaration and instantiation with the `Ptr`-only layout rule; `struct Box<T> { p: Ptr<T> }` with `Drop` as the first program.
2. `impl<T>` methods and `Drop` for generic structs; leak and double-drop tests under sanitizers.
3. `borrow` accessors, then `Vec<T>`.
4. `Hash`, then `Map<K, V>`.

Negative tests to write with each step: a type argument that does not satisfy a bound; a generic struct field of type `T` outside `Ptr` (until layout by witness lands); binding an accessor result to a variable; using `v[i]` while `v` is borrowed `inout` in the same statement.
