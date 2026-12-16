# Slice 15 (proposed): Compile Generic Code Once

**Status: done.** Step 0's measurements are within the agreed limits (see "Step 0: results"). Work items 2 to 7 are
built and every limit listed below is gone. Item 6 also made `Option` and `Result` ordinary enums of `std/core` (D8).

## Decision

Aster compiles generic code in two ways today:

- **Generic functions** (slice 04) are compiled once. A `T` value is an untyped pointer, and the caller passes an
  `AsterTypeInfo` (size, alignment, drop) or a trait witness table.
- **Generic structs** (slices 10 and 12) are copied per type argument. Each `impl<T>` block is checked and compiled again
  for every `Vec<i32>`, `Vec<str>` and so on, in every package that uses it.

We keep one model, the one Swift uses: **every generic function and method is checked once against its bounds and compiled
once, in the package that declares it.** Release builds may later add copies specialized per type as an optimization; they
don't change what a program means.

We chose it over a copy per type (Rust, C++, Zig) because fast compilation is a goal of the language:

| | Copy per type | Compile once (chosen) |
| :--- | :--- | :--- |
| Debug build time | grows with each type used (about 12 ms and 12 KB per extra `Map` type today) | one copy, whatever the types |
| Editing a generic body rebuilds | every package that uses it | only the package that declares it |
| Debug programs | fastest | slower: element size known at run time, drops through a pointer |
| Release programs | fastest | as fast, once release specializes (phase 2) |

## Why change now

The two models don't fit together, and each limit below comes from that:

1. `fn first<T>(v: Vec<T>)` is rejected: a function compiled once cannot use a struct that only exists as per-type copies.
2. Values whose layout depends on `T` don't work in generic functions. `fn f<T>(xs: Slice<T>) -> Option<T>` passes the
   checker and then fails in the C compiler (`aster_Option_void` has no `Some` field).
3. `enum E<T>` doesn't parse.
4. A generic function takes one bound per type parameter (`T: Eq`, not `T: Eq + Hash`), because it receives one witness table.
5. The body of a generic struct's method is checked only when some program uses it, like a C++ template. `aster check`
   accepted a method that calls an undefined name.
6. `@derive` is rejected on generic structs.
7. A `pub` generic struct puts its method bodies in its package's `.iface`, so editing `Vec.push` rebuilds every package
   that uses `Vec` (SPEC section 7 lists this as an exception).
8. `Mutex<T>` and `Channel<T>` can't be written, which is why `std/thread` still shares data through `rawptr` handles.

## The model

### 1. Type descriptors

Every type has a descriptor, the `AsterTypeInfo` that generic functions already receive, extended:

```c
typedef struct AsterTypeInfo AsterTypeInfo;
struct AsterTypeInfo {
    size_t size;
    size_t align;
    void (*drop)(const AsterTypeInfo* self, void* value);  // NULL: nothing to drop
    const AsterLayout* layout;                              // NULL unless a generic struct or enum instance
};
```

`drop` now receives its own descriptor, so a type built at run time (`Option<T>` inside generic code) can drop its
payload through `T`'s descriptor. Descriptors of concrete types are `static const` as today.

### 2. One witness table per bound

A type parameter carries its descriptor (`ti_T`) and one witness table per bound (`w_T_Eq`, `w_T_Hash`). The witness
tables no longer hold the descriptor. Each witness method also receives the descriptor of its `Self`, so the `Hash` of
`Pair<A, B>` can reach `A`'s and `B`'s through the layout. This removes limit 4: `fn f<K: Eq + Hash>` takes three hidden arguments.

### 3. Generic structs and enums

**Concrete code keeps C structs.** `Vec<i32>`, `Option<str>` and `Pair<i32, str>` still get a `typedef struct` in every
package that names them, so concrete code reads fields directly, with no cost.

**Generic code sees bytes plus a layout.** Inside a function where `T` is unknown, a `Pair<T, i32>` is `size` bytes at a
known alignment, and a field is at an offset found in its layout:

```c
typedef struct {
    size_t nfields;
    const size_t* offsets;   // struct fields; for an enum: tag, then payload
    const AsterTypeInfo* const* args;  // the type arguments, for drop and for nested layouts
} AsterLayout;
```

The layout is computed from the type arguments' descriptors with C's own rules (each field at the next multiple of its
alignment; size rounded up to the largest alignment). It therefore matches the `typedef struct` that concrete code uses,
so a `Vec<i32>` built by concrete code can be passed to generic code and back. A field whose offset doesn't depend on a
type parameter (all three fields of `Vec`, which holds `Ptr<T>`, `usize`, `usize`) is read at a constant offset, with no
lookup.

**Where layouts come from.** Concrete callers pass `static const` descriptors emitted next to the `typedef`. Generic code
that needs `Option<T>` computes its descriptor on the stack at the start of the function, from `ti_T`. Computing a layout
takes a few additions per field; the prototype measures whether a cache is needed.

`Option<T>`, `Result<T, E>` and user enums use the same layouts, which fixes limit 2 and allows generic enums (limit 3).

### 4. Methods of generic structs

A method in `impl<T> Vec<T>` is an ordinary generic function whose first hidden arguments are the descriptors of the
struct's type parameters and the witnesses of the impl's bounds. It is compiled once, in `std/vec`. `impl<T: Eq> Vec<T>`
methods exist for `Vec<K>` when `K: Eq`; the call site checks the bound, never the body.

`@derive(Eq)` on `struct Pair<A, B>` produces `impl<A: Eq, B: Eq> Eq for Pair<A, B>`, removing limit 6.

### 5. Checking

A generic body is checked once, with `T` as an opaque type that has only its bounds' methods (as generic functions already
are). Ownership and drop plans are computed once too: `T` is move-only and may need a drop, so the plans hold for every
type argument. This fixes limit 5. The per-instance checking machinery (`instantiate`, `instantiateImpls`,
`addBoundedImpl`, `instanceEnv`, template bodies in `.iface`) is removed.

### 6. Interfaces and rebuilds

A `.iface` holds signatures only, as for non-generic code. Editing a generic body recompiles one package, which removes
the exception in SPEC section 7 (limit 7). A change to a generic struct's *fields* still changes its layout, and so its
interface, like any struct today.

### 7. Release builds

- **Phase 1 (this slice):** release uses the same compiled-once code, with `-O2`. Calls through descriptors stay indirect.
- **Phase 2 (a later slice; Step 0 shows it isn't needed now):** in `--release`, a package that calls a generic with concrete
  types gets a specialized copy, made by substituting the types into the already-checked body. Unlike today, it doesn't
  re-check anything, so it cannot fail and cannot change behaviour. Today's per-type code emission is the starting point.

## What the language gains

- `fn f<T>(v: Vec<T>)`, `fn f<K: Eq + Hash, V>(m: Map<K, V>)`, generic enums, `@derive` on generic structs.
- `Mutex<T>` and `Channel<T>` in `std/thread` (a following slice), which lets the `rawptr` handle APIs go.
- `sort_by<T>`, once a generic `swap` exists.
- Errors in a generic library appear when the library is checked, not when someone uses it.

## Step 0: results

The prototype is in [15-prototype/](15-prototype): `std_once.c` is `std/vec` and `std/map` written by hand as this design
would compile them (descriptors, a witness per bound, `Entry<K, V>`'s layout computed on the stack in every `Map` method),
and `app_once.c` is [bench.aster](15-prototype/bench.aster) compiled the same way. "Today" is what the current compiler
emits for `bench.aster`. Both link the same compiled `std/string` and `std/io`, use the driver's flags (`-O0 -g` for debug,
`-O2 -flto` for release), print the same results, and the prototype passes ASan, UBSan and `leaks`. Apple M1 Pro, Apple
clang 21; best of 7 runs, minus the time to build the 1 million keys, which both share.

**Run time**

| Loop | Debug today | Debug compiled once | Release today | Release compiled once |
| :--- | ---: | ---: | ---: | ---: |
| `Vec<i32>`: push 10 M, sum 100 M | 0.31 s | 0.34 s (1.10×) | 0.015 s | 0.016 s (1.0×) |
| `Map<i32, i32>`: insert 1 M, look up 5 M | 0.72 s | 0.93 s (1.29×) | 0.16 s | 0.22 s (1.38×) |
| `Map<str, i64>`: insert 1 M, look up 5 M | 1.21 s | 1.38 s (1.14×) | 0.48 s | 0.50 s (1.05×) |

The cost is far below the 3× limit in debug and below the 1.5× limit in release, so **release specialization (phase 2) is
not part of this slice.** In release, link-time optimization already sees the constant descriptors and inlines `Vec`
completely; what remains in `Map<i32, i32>` is the call through the `Eq` and `Hash` witnesses, which phase 2 would remove.
The debug numbers slightly favour the prototype, whose hand-written C has fewer temporaries than generated code.

**Build time** of the program's own package, with 1, 8 and 32 `Map` types (`struct S { a: i32 }` with
`@derive(Eq, Hash, Clone)`, one insert and one lookup each):

| | 1 type | 8 types | 32 types | Each extra type |
| :--- | ---: | ---: | ---: | ---: |
| Debug today (C lines) | 0.075 s (2,410) | 0.145 s (7,674) | 0.396 s (25,722) | 10 ms |
| Debug compiled once (C lines) | 0.043 s (23) | 0.048 s (114) | 0.061 s (426) | 0.6 ms |
| Release today | 0.104 s | 0.276 s | 0.890 s | 25 ms |
| Release compiled once | 0.044 s | 0.051 s | 0.069 s | 0.8 ms |

`std/vec` and `std/map` together compile in 0.05 s, once, and are then cached.

**Rebuild after editing a body in `std/vec`** (`Vec.reserve`, 8 map types): today all five packages are recompiled, in
0.36 s, because each one holds its own copy of the methods it uses. Compiled once, only `std/vec` would be: about 0.1 s
(checking 0.015 s, compiling 0.045 s, linking 0.043 s), and it doesn't grow with the number of packages.

**Found on the way:** every package's C starts with about 2,400 lines of synthesized `Eq`, `Clone`, `Debug` and `Hash`
methods for the built-in types, used or not, which costs about 30 ms per package in debug. They could move to the runtime
header as `static inline` functions, independently of this slice.

## Work, in order

1. ~~Step 0, and record the results here.~~ Done.
2. ~~Descriptor changes (`drop` with its descriptor, `layout`), one witness per bound, multiple bounds on functions.~~ Done.
3. ~~Layout computation in the runtime, with a test that compares computed offsets with `offsetof` for many field mixes.~~ Done.
4. ~~Values of `Option<T>`, `Result<T, E>` and generic enums in generic functions (fixes limit 2).~~ Done; user generic enums wait for item 6.
5. ~~Methods of generic structs compiled once; remove per-instance checking; `.iface` without bodies.~~ Done.
6. ~~`fn f<T>(v: Vec<T>)` and generic enums in the parser and checker; `@derive` on generic structs.~~ Done, see below.
7. ~~Port `std/vec` and `std/map`; all existing tests pass; SPEC sections 6.2 and 7 updated.~~ Done: both compile
   unchanged.

## How item 5 is built

- **Checking.** Each impl block of a generic struct is registered once, with its own type parameters and bounds, and
  its bodies are checked once against them. An instance (`Vec<i32>`, or `Vec<T>` inside a generic function) gets the
  methods whose impl applies to its arguments, with the arguments substituted into their signatures; each keeps the
  generic method and the arguments. `implements` decides a bound on an instance from the impl blocks' bounds.
- **Generic code.** An instance of type parameters is a pointer to its bytes. If its layout does not depend on them
  (`Vec<T>`, `Map<K, V>`), its fields are read through a C struct with the type parameters erased (`void*` for `Ptr<T>`),
  whose layout every concrete instance shares; otherwise through the offsets in its descriptor (`Entry<K, V>`).
- **Concrete code** calls a method of a concrete instance through a static wrapper with the instance's C types, which
  passes the descriptors and witness tables to the compiled body. One wrapper per method used, per package.
- **Dropping.** Each generic struct has a drop function, compiled with it, that reads the type arguments and offsets
  from the instance's descriptor; generic code puts it in the descriptors it computes.
- **Run-time witness tables.** When generic code passes a witness for an instance of its type parameters (`Clone` for
  `Entry<K, V>` in `Map.clone`, `Eq` for `Vec<T>` in `Vec<Vec<T>>.contains`), it builds the table on entry, followed by
  the descriptors and tables the impl needs. Every witness method therefore takes its table first; the impl's adapter
  reads them back and calls the generic method.
- **Interfaces** hold the struct's source and its impl blocks' signatures, without bodies or line numbers, so editing a
  body (even adding lines) rebuilds only the declaring package. Comments between methods are still in the interface.
- **Measured** on [bench.aster](15-prototype/bench.aster), whole program including building the keys, best of 3,
  against the compiler before item 5: cold build 1.06 s → 0.35 s; debug run 2.45 s → 3.72 s (1.5×, limit 3×); release
  run 0.82 s → 0.95 s (1.15×, limit 1.5×). Debug is slower than the prototype predicted (1.1× to 1.3× per loop): the
  generated code reads every field through a pointer and calls `Vec` methods through wrappers, which `-O0` keeps.

## Open questions

- **`@copy` generic structs.** `T` is always move-only in generic code. A `@copy struct P<T>` instance is `@copy` only when
  its arguments are; the proposal is to check that at the use site, as today.
- **Platforms.** The layout rules hold for the targets we support (64-bit macOS and Linux). The `offsetof` test guards them;
  32-bit targets would need it to run there too.
- **Cost of `str` in generic code.** A `str` element is dropped through its descriptor (an indirect call); copying one
  needs the `Clone` witness. Step 0 measured `Map<str, i64>` at 1.14× in debug and 1.05× in release.

## Test plan

- Every existing test passes unchanged, including the sanitizer suite.
- New: `fn f<T>(v: Vec<T>)`, `Option<T>` returned from generic code, generic enums, `@derive` on a generic struct, several
  bounds on a function, a generic method body with an error reported without any user, and a rebuild test showing that
  editing `std/vec` recompiles only `std/vec`.
- Negative: calling a method from a bounded impl when the argument lacks the bound.

## Exit criteria

Limits 1 to 7 above are gone, Step 0's numbers are recorded, and `go test ./...` passes with and without sanitizers.

## How item 6 is built

- **Generic enums** are templates like generic structs: an instance has the variants' payloads substituted, its methods
  are compiled once, and generic code builds and matches its values through the descriptor's layout (the tag, then the
  payload at `off[0]`), as it already did for `Option<T>`. A variant expression takes the enum's arguments from its type
  arguments, the expected type, or its payload (`Tree.Node(5)`). `lib.Tree.Node(5)` names an imported enum's variant; that
  was missing for plain imported enums too.
- **`@derive` on a generic type** registers the impl bounded by the derived trait (`impl<T: Eq> Eq for Tree<T>`), as Rust
  does; a field or payload that cannot have the trait is an error at the attribute. Its methods are written as C by code
  generation, compiled once, and call each part's method through its witness table. The interface keeps the attribute.
- **`@copy` on a generic type** makes an instance `@copy` when all its parts are, instead of rejecting `Pair<str>`.
- **`Option` and `Result`** are declared in `std/core/option.aster`. Every package depends on `std/core` and sees those two
  names without importing it; nothing else of `std/core` leaks in. The checker marks their instances so that `?` can
  find the early return; nothing else knows them. Single files and the borrow checker's tests check against the
  prelude's interface too.
- **Measured** on [bench.aster](15-prototype/bench.aster): cold build 0.33 s → 0.36 s, the cost of compiling `std/core`.
  Witness tables of concrete instances (`Option<i32>: Eq`) are now emitted only where generic code needs them, which
  keeps the generated C at 260 KB (250 KB before); emitting them all would have made it 335 KB. Run time is unchanged.
