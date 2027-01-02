# Aster v0.1 Language Specification

> **Status:** Draft v0.1. Sections marked **Implementation note** record where the current compiler and standard library differ from the design below.  
> **Host Compiler:** Go  
> **Backend:** C11 (`clang -O0` for dev; `clang -O2 -flto` for release)  
> **File Extension:** `.aster`

---

## 1. Design Goals & Non-Goals

Aster is a memory-safe, garbage-collector-free systems language engineered for **Go-like compile times** and **Rust-like runtime safety and performance**.

The principles behind these goals, and the decisions already settled, are listed with IDs in
[docs/PRINCIPLES.md](docs/PRINCIPLES.md).

### Core Pillars
1. **No GC, deterministic destruction (`Drop`)** with predictable native performance.
2. **Memory safety without lifetimes (`'a`):** References cannot be stored in structs or returned from functions; borrowing is expressed through parameters, which are read-only borrows unless marked `inout` or `sink`, and checked locally.
3. **Algebraic data types & null safety:** Tagged-union `enum`s, `Option<T>`, `Result<T, E>`, shallow exhaustive `match`, and `?`.
4. **Separate, incremental compilation:** Acyclic packages with `.iface` summaries, `.h` headers, and polymorphic (witness-table) generics compiled once per package.
5. **Simple, minimal compiler:** Forward-only type inference, C11 backend, no macro engine, no LLVM API dependency.

### Explicit Non-Goals (v0.1)
- Stored or returned references (`&T`, `&mut T`, lifetimes `'a`).
- Partial moves or conditional moves (no runtime drop flags).
- Unwinding panics (`panic = abort` only).
- `async` / `await` (stackless coroutines).
- Macros / `comptime`. The code they are most often used for, comparing, hashing, copying and printing a type, comes by itself, and writing it as JSON comes for one line (§6.1).
- Associated types, default trait methods, blanket impls, or `Deref` coercions.
- Throwaway built-in indexing hacks for `Vec`/`Map` (only `Slice<T>` and `str` have built-in `[i]`; library types define theirs with `borrow`, §4.6).

---

## 2. Lexical Structure & Grammar

### 2.1 Comments & Semicolons
- Line comments: `// ...`
- Block comments: `/* ... */` (nestable)
- Statements are **newline-terminated** (Go/Swift style); `;` is accepted as an optional explicit separator.

### 2.2 Keywords
```
pub   import  struct  enum    trait   impl    fn      extern  unsafe
let   var     inout   sink    borrow  return
if    else    while   for     in      match   break   continue
true  false   self    Self    as      const
```
`borrow` declares an accessor (§4.6).

**Operators**, from the tightest binding to the loosest. Binary operators group to the left:

| Operators | |
| :--- | :--- |
| `f(x)` `a.b` `a[i]` `x?` | postfix |
| `-` `!` `^` | unary; `^x` inverts every bit |
| `as` | cast |
| `*` `/` `%` `<<` `>>` `&` | |
| `+` `-` `\|` `^` | |
| `<` `<=` `>` `>=` | |
| `==` `!=` | |
| `&&` | |
| `\|\|` | |
| `..` | range |

The bitwise operators bind like arithmetic, as in Go and unlike C: `x & 1 == 0` means `(x & 1) == 0`.
Every arithmetic and bitwise operator has an assignment form: `+=` `-=` `*=` `/=` `%=` `&=` `|=` `^=` `<<=` `>>=`.

**Number literals:** `42`, `1_000_000`, `0xFF`, `0o17`, `0b1010`, `1.5`, `2e-3`. A decimal number cannot start with `0`.

**Character literals:** `'a'`, `'\n'` and `'\''` are the number of one byte, for code that goes over a `str` byte by byte:
`s[i] == ','`, `s[i] - '0'`. They are number literals in every respect (§3.1), as in Go, so there is no character type. A
character that takes several bytes in a text, such as `'é'`, is an error; compare a part of the text with `"é"`.

### 2.3 Attributes
Compiler-recognized attributes use `@name` or `@name(...)`:
- `@copy` — marks a `struct` or `enum` as trivially copyable.
- `@linear` — on a `struct` or `enum`: its values have to be used up, and are never just dropped. Before a type parameter: such a type can stand for it. Before a `sink fn` type: the callable has to be called (§4.8).
- `@sendable` — before a callable type, says that the callable may be used from another thread (§3.5, §6.3).
- `@because("reason")` — the reason an `unsafe impl Sendable` must give (§6.3).
- `@same_thread("reason")` — on a function that gives a closure to C, says that C runs it on the calling thread (§4.7).
- `@test` — marks a top-level zero-parameter `unit` function in a `*_test.aster` file as a test case run by `aster test`.

### 2.4 Core Grammar (EBNF)

```ebnf
File        = { ImportDecl } { TopDecl } ;
ImportDecl  = "import" StringLit ;

TopDecl     = ConstAssert | [ Attributes ] [ "pub" ]
              ( StructDecl | EnumDecl | TraitDecl | ImplDecl | FnDecl | ExternFnDecl | ConstDecl ) ;

ConstDecl   = "const" Ident [ ":" Type ] "=" Expr ;       (* §3.1.1 *)
ConstAssert = "const" "assert" "(" Expr [ "," Expr ] [ "," ] ")" ;  (* §3.1.1 *)

Attributes  = { "@" Ident [ "(" ( StringLit | Ident { "," Ident } ) ")" ] } ;

StructDecl  = "struct" Ident [ TypeParams ] "{" { FieldDecl } "}" ;
FieldDecl   = [ "pub" ] Ident ":" Type [ "=" Expr ] [ "," ] ;   (* a default, §3.3 *)

EnumDecl    = "enum" Ident [ TypeParams ] "{" { VariantDecl } "}" ;
VariantDecl = Ident [ "(" Type ")" ] [ "," ] ;

TraitDecl   = "trait" Ident "{" { FnSig } "}" ;
ImplDecl    = [ "unsafe" ] "impl" [ TypeParams ] [ [ Ident "." ] Ident "for" ] Type "{" { FnDecl | BorrowDecl } "}" ;   (* unsafe: only for Sendable, §6.3 *)
BorrowDecl  = [ "pub" ] [ "unsafe" ] "borrow" ( "[" Ident ":" Type "]" "(" [ ParamMode ] "self" ")" | Ident "(" ParamList ")" ) "->" Type Block ;   (* §4.6 *)

FnDecl      = [ "unsafe" ] FnSig Block ;
ExternFnDecl= "extern" StringLit FnSig ;
FnSig       = "fn" Ident [ TypeParams ] "(" [ ParamList ] ")" [ "->" Type ] ;

TypeParams  = "<" TypeParam { "," TypeParam } ">" ;
TypeParam   = [ "@linear" ] Ident [ ":" [ Ident "." ] Ident { "+" [ Ident "." ] Ident } ] ;  (* bounds belong on functions and impl blocks *)

ParamList   = Param { "," Param } ;
Param       = [ ParamMode ] ( "self" | Ident ":" Type ) ;
ParamMode   = "inout" | "sink" ;                  (* none: a read-only borrow, §4.3 *)

Type        = [ Ident "." ] Ident [ "<" Type { "," Type } ">" ]
            | { "@sendable" | "@linear" } [ ParamMode ] "fn" "(" [ [ ParamMode ] Type { "," [ ParamMode ] Type } ] ")" [ "->" Type ]   (* §3.5 *)
            | "extern" StringLit "fn" "(" [ Type { "," Type } ] ")" [ "->" Type ]   (* a C function pointer, §7.2 *)
            | "(" Type ")" ;

CallArgs    = "(" [ Arg { "," Arg } [ "," ] ] ")" ;
Arg         = [ Ident ":" ] [ ParamMode ] Expr ;   (* an optional name, §4.3 *)

ClosureExpr = [ "[" [ Capture { "," Capture } ] "]" ]
              ( "|" [ ClosureParam { "," ClosureParam } ] "|" | "||" ) ( Expr | Block ) ;
Capture     = [ "sink" ] ( Ident | "self" ) ;
ClosureParam= Ident [ ":" Type ] ;

Block       = "{" { Stmt } "}" ;                    (* no implicit result: a function returns with `return`, §5.0 *)

Stmt        = LetStmt | LetElse | LetUnpack | VarStmt | ConstDecl | ConstAssert | LocalDecl | ReturnStmt | BreakStmt | ContinueStmt
            | IfStmt | MatchStmt | WhileStmt | ForStmt | UnsafeStmt | Block
            | AssignStmt | DiscardStmt | ExprStmt ;
LocalDecl   = [ Attributes ] ( StructDecl | EnumDecl | FnDecl ) ; (* §5.0.2 *)

LetStmt     = "let" Ident [ ":" Type ] "=" Expr ;
LetElse     = "let" VariantPat "=" [ "sink" ] Expr "else" Block ;   (* the block cannot fall through, §5.1.1 *)
LetUnpack   = "let" ( StructPat | ArrayPat ) "=" [ "sink" ] Expr ;   (* §5.1.2 *)
StructPat   = [ Ident "." ] Ident "{" [ FieldPat { "," FieldPat } [ "," ] ] "}" ;
FieldPat    = Ident [ ":" Ident ] ;
ArrayPat    = "[" [ Ident { "," Ident } [ "," ] ] "]" ;
VarStmt     = "var" Ident [ ":" Type ] "=" Expr ;
AssignStmt  = Place ( "=" | "+=" | "-=" | "*=" | "/=" | "%=" | "&=" | "|=" | "^=" | "<<=" | ">>=" ) Expr ;
DiscardStmt = "_" "=" Expr ;                       (* §5.5 *)
ReturnStmt  = "return" [ Expr ] ;
WhileStmt   = "while" Expr Block ;
ForStmt     = "for" Ident "in" Expr Block ;       (* a range a..b, a Slice<T>, or a value with as_slice() *)

MatchStmt   = "match" [ "sink" ] Expr "{" { MatchArm } "}" ;
MatchArm    = Pattern { "|" Pattern } "=>" Stmt [ "," ] ;
Pattern     = "_"
            | [ "-" ] IntLit | CharLit | BoolLit | StringLit
            | VariantPat ;
VariantPat  = [ [ Ident "." ] Ident "." ] Ident [ "(" Ident ")" ] ;   (* a variant or a constant; the match decides whether a binding owns or borrows, §5.1. After "let", a lone Ident is a LetStmt *)
```

---

## 3. Type System

### 3.1 Primitive Types (all `@copy`)
- `bool` (`true`, `false`)
- Signed integers: `i8`, `i16`, `i32`, `i64`, `isize`
- Unsigned integers: `u8`, `u16`, `u32`, `u64`, `usize`
- Floating point: `f32`, `f64`
- `unit`. It has one value, which a call that returns nothing gives, and it can be stored, passed and used as a type
  argument like any other: `let x = work()`, `Option<unit>`. The name `unit` is also that value, as in `return Result.Ok(unit)`
  from a function that returns `Result<unit, E>`; a variable, constant or function of that name hides the value, not the type. It takes 1 byte, so every
  type has size `>= 1`.
- `Ptr<T>`: an unchecked typed pointer, also `@copy`, the primitive that library types such as vectors are built from.
  Allocating, initialising, dropping and freeing what it points at is entirely the holder's job, so every
  operation except `null()` and `is_null()` needs an unsafe context (§4.7). `Ptr<unit>` is an opaque pointer, C's `void*`.
  See §3.6.

No implicit numeric coercions. Explicit casts use `expr as Type`. An enum whose variants have no payloads can be cast to an
integer type too, which gives the variant's place in the declaration, from 0. Nothing casts an integer to an enum, since not
every number is a variant; a `match` says what each one means.

A number literal, or an operation on literals only, has no type of its own. It takes the type of the other operand or of
the place it goes to, and is otherwise `i32`, or `f64` if it has a fraction or exponent. So `x / 2` works for a float `x`, and
`let m: u32 = 1 << 31` is a `u32`. A literal that does not fit its type is a compile error.

`==` and `!=` compare numbers, `bool`, `unit`, `str` (by content), pointers, C function pointers (`extern "C" fn`), and any struct, enum, or type parameter implementing `Eq` (via `Eq.eq`). A struct or enum has `Eq` by itself when all that it holds does (§6.1).

`<`, `<=`, `>` and `>=` compare numbers, and any other type or type parameter implementing `Ord` of `std/core` (via `Ord.cmp`,
§6.1): `bool`, `str` (by its bytes), library types such as `time.Duration`, and your own.

Both operands of a comparison have the same type. It only reads them, and evaluates each once, the left one first. Floats
compare as IEEE 754 says, so every comparison with a NaN is false except `!=`.

Integer arithmetic whose result does not fit its type panics, in dev and release builds alike. This covers `+`, `-`, `*`, their
`op=` forms, negation and `MIN / -1` (whose remainder is 0). Where a program wants something else, it says so with a method that
every integer type has:

| Methods | Result |
| :--- | :--- |
| `a.wrapping_add(b)`, `a.wrapping_sub(b)`, `a.wrapping_mul(b)` | the low bits of the result, for hashes, random numbers and counters that go round |
| `a.checked_add(b)`, `a.checked_sub(b)`, `a.checked_mul(b)` | an `Option`: `None` if the result does not fit |

Casts, shifts and bitwise operators do not check: they keep the bits that fit. Dividing by zero, or taking a remainder by zero,
panics; a literal or constant zero divisor is a compile error.

Shifting by the width of the type or more shifts every bit out: the result is 0, or -1 for a negative number shifted right.
The count may have any integer type. Shifting by a negative count panics. `>>` on a signed type keeps the sign.

Float arithmetic follows IEEE 754, so dividing by zero gives an infinity or NaN. Casting a float to an integer rounds toward zero;
a value out of range becomes the nearest limit, and NaN becomes 0.

#### 3.1.1 Constants
`const NAME = expr`, optionally with a type, declares a constant. Its value is a number, `bool`, `str`, `unit`, or a struct or enum without an `impl Drop` whose fields or payloads all have such types (`Option<str>`, but not `Option<Vec<i32>>`, whichever variant it is), computed at compile time from literals (including struct literals), variants (`Level.Info`, `Option.Some(3)`), field reads on constants, operators, casts (also `Color.Red as i32`), and other constants. Unlike a literal, a constant has a fixed type: `const N = 8` is an `i32`, so write
`const N: usize = 8` to use it as a `usize`. A constant whose value overflows its type is a compile error. Comparisons of constant structs and enums require structural `Eq` throughout the value, since custom `Eq` methods cannot run at compile time.

Outside functions, a constant may also be `pub` (other packages use it as `pkg.NAME`), and top-level constants may refer to one another in any order of declaration. A package may export a `pub const` of its own public struct even when that struct has private fields, letting callers use the constant without being able to construct arbitrary values of the struct.

Inside a function or block, `const NAME = expr` (with no `pub` or attributes) is in scope in that block from its declaration onward, shadows any outer name (constant, parameter, or variable) as `let` does, can be used in `match` patterns, and is used by closures without being captured (§3.5). Its initializer still follows the same compile-time rules and cannot refer to variables (`let`, `var`, or parameters).

As at run time, `&&` and `||` stop at the left side when it decides the result, so in `N > 0 && N - 1 < 8` the `usize` constant `N` may be 0. Only a constant zero divisor is an error wherever it stands (§3.1).

`const assert(condition)` stops compilation if `condition` is false, and `const assert(condition, message)` adds `message` to the error. Both are constant expressions, a `bool` and a `str`, that follow the rules above. An assertion may stand wherever a `const` may, in a package or in a function or block, and sees the same names there: at the top level also constants declared later and `pub` constants of imports. In a function it is checked whether or not the code around it ever runs. It has no `pub` or attributes, introduces no name, and leaves nothing in the program. `assert` is not a keyword: anywhere else, also in `const assert = 1`, it is an ordinary name.

```sway
const CAPACITY: usize = 64
const assert(
    CAPACITY > 0 && CAPACITY & (CAPACITY - 1) == 0,
    "ring buffer indexing requires a nonzero power-of-two capacity",
)
```

### 3.2 Built-in Compound Types
- **`[T; N]`**: Value-type fixed-size array of `N` inline elements of type `T`, where `N` is a compile-time constant `usize` expression (`N >= 0`, including `const` identifiers and constant arithmetic; there are no const generics).
  - Stored inline by value (lowers in C11 to `struct { T data[N]; }`, or `struct { uint8_t _empty; }` when `N == 0`). Can be stored in structs, enums, `Option`, `Result`, returned from functions, and passed to generic functions.
  - `@copy` when `T` is `@copy`; `Sendable` when `T` is `Sendable`; structural `Eq`, `Hash`, `Clone`, `core.Display` (formatted as `[e0, e1, ...]`), `core.Encode` (encoded as `Event.List(N)` ... `Event.EndList`) and `core.Decode` (from a list of exactly `N`) when `T` implements them.
  - When `!T.CopyOnUse()`, elements are dropped deterministically in reverse order when the array is dropped. Partial moves out of array elements (`arr[i]`) are forbidden.
  - Construction: repeat literal `[val; N]` (requires `T` to be `@copy` or `str` when `N > 1`; any `T` is allowed when `N <= 1`), or array literal `[e1, e2, ...]` when the expected type is `[T; N]` with matching length `N` (standalone `[e1, e2, ...]` without `[T; N]` expected type remains a borrowed `Slice<T>`).
  - Operations: `.len() -> usize`, `.as_slice() -> Slice<T>` (borrowed view, writable when the array is mutable), bounds-checked `arr[i]` indexing (read/write), `arr[a..b]` sub-slicing returning `Slice<T>`, and `for x in arr` iteration.
- **`Slice<T>`**: Non-owning contiguous view `{ ptr: *T, len: usize }`. Built-in bounds-checked indexing `slice[i]` and sub-slicing `slice[a..b]` (both panic on out-of-bounds or inverted ranges).
  - A `Slice<T>` is always a borrow, so the rule of §4.3 for borrowed values holds: it can be used (`s[i]`, `s[a..b]`, `s.len()`, `for x in s`) or passed to a call, never kept. It cannot be put in a variable, returned, taken with `sink`, or stored in a struct, enum, `Option`, `Result`, `Ptr` or another slice, and it cannot be bound to a type parameter (so it cannot be sent to a thread).
  - So a name for a slice is always a parameter, no slice outlives its elements, and only read-only parameters can share elements.
  - A literal, `[3, 1, 2]`, makes its elements and lends them to the statement it is written in: `is_sorted([3, 1, 2])`, `for x in [1, 2] { ... }`. The elements move in, as into any new value, and are dropped in order once the statement is done. A literal cannot be passed `inout`.
  - To keep the elements, put them in a `Vec` of `std/vec`. `vec.from([3, 1, 2])` clones them, and `Vec<File>.new().with(sink a).with(sink b)` moves each one in, also those that cannot be cloned.
  - Assigning to an element, or to a struct field, drops the old value.
  - `s.as_ptr()` is the pointer to its first element, a `Ptr<T>`; like every pointer operation it is unsafe (§3.6).
- **`str`**: Immutable byte-counted text (typically UTF-8, though raw byte APIs like `io.read_line` and `fs.File.read` may return arbitrary bytes). String literals have
  type `str`. A `str` can be stored, returned, put in containers and sent to threads, like a number:
  - Copying is implicit: `let b = a` and storing `a` in a struct make a copy and leave `a` usable. A copy does not copy the
    text: text made at run time keeps a count of the values that point at it, and is freed when the last one is dropped.
    Counts are atomic, so threads can share text. Literals and constants have no count and are never freed.
  - Short text made at run time, of up to 15 bytes, is kept in the `str` itself, which takes 24 bytes either way. It needs
    no allocation, and copying it changes no count.
  - A plain parameter `s: str` changes no count: the caller keeps the text for the call.
  - A `str` is not `@copy`, because copying one changes a count, so a `@copy` struct cannot contain one.
  - `s[a..b]` returns an owned sub-slice `str` over byte range `[a, b)`, panicking if out of bounds or inverted (`0 <= a <= b <= s.len()`).
  - `core.Builder` puts text together, and a type implementing `core.Display` writes itself into one (§6.1).
- **`Option<T>`**: `enum Option<T> { Some(T), None }`
- **`Result<T, E>`**: `enum Result<T, E> { Ok(T), Err(E) }`

Both are ordinary generic enums declared in `std/core`, with `@copy` and a written
`Display`. They are its **prelude**: every package sees `Option` and `Result` by name without importing `std/core`, and a package's own type of
the same name hides them. The compiler knows them only for `?` (§5.2). Other names of `std/core` need an import.

### 3.3 User-Defined Types
- **`struct`**: Named product type. Fields are private to the defining package unless marked `pub`.
- **`enum`**: Tagged union. Each variant has either no payload or a single payload type (use a struct for multiple fields).
- **Callables**: `fn(A, B) -> R`, `inout fn(A, B) -> R` and `sink fn(A, B) -> R` are closures and named functions (§3.5).
  `extern "C" fn(A, B) -> R` is a bare C function pointer (§7.2).
- A type cannot contain itself by value, directly or through other types (`struct N { next: Option<N> }`), because it would
  have no finite size. A recursive type holds the next value behind a `Ptr` (§3.6), which its owner allocates and frees.

#### Default field values

A field can have a default, and a struct literal may leave out the fields that have one:

```sway
pub struct Conf { pub host: str, pub port: u16 = 80, pub retries: i32 = 3 }

let c = Conf { host: "example.com", port: 8080 }     // retries is 3
```

- A default follows the rules of a constant (§3.1.1): it is made of literals, field reads on constants, operators, casts and constants, and its field is
  a number, `bool`, `str`, `unit`, or a struct or enum of constants (`level: Level = Level.Info`, `name: Option<str> = Option.None`). So leaving a field out runs no code. A default cannot use the other fields.
- A field without a default has to be written, so adding one without to a struct is still an error at every literal.
- A generic struct's fields can have defaults too, except those whose type mentions a type parameter.
- A literal in another package can leave out `pub` fields only. A struct with a private field has no literal outside its
  package, also if that field has a default, so a type can still rely on its package having made every value of it.
- The default of a `pub` field is part of the package's interface, by its value: changing the value rebuilds the packages that
  import it, as for a `pub const`. That of a private field is not.

#### Generic structs and enums

```sway
pub struct Vec<T> { ptr: Ptr<T>, count: usize, cap: usize }
impl<T> Vec<T> { pub fn new() -> Vec<T> { ... } }
impl<T: Eq> Vec<T> { pub fn contains(self, x: T) -> bool { ... } }
impl<T: Clone> Clone for Vec<T> { ... }

pub enum Tree<T> { Leaf, Node(T) }
```

Like a generic function, a generic struct or enum is checked once and compiled once (§6.2). `Vec<i32>.new()` names the
instance; the arguments can be left out where the type is known (`let v: Vec<i32> = Vec.new()`). A variant can also take
them from its payload: `Tree.Node(5)` is a `Tree<i32>`. Another package names them through its alias: `lib.Tree.Node(5)`.
- An `impl` with a bound applies only to instances whose arguments have the trait. Otherwise its methods do not exist, and calling
  one names the missing trait.
- An instance is the same type in every package.
- `Tree` gets `impl<T: Eq> Eq for Tree<T>` by itself, and the same for `Hash`, `Clone` and `Display` (§6.1): an instance has the
  trait when its arguments do. `@copy` likewise makes `Tree<i32>` `@copy` and leaves `Tree<str>` move-only.
- A `pub` generic type's fields, payloads and method signatures can use only `pub` names of its package, because other
  packages see them. Its method bodies may use anything. Its private fields and methods stay private. An array length in them
  is part of the interface by its value, so it can go through private fields, as in `[T; SIZE.inner.n]`.

### 3.4 Type Inference
Strictly **forward-only** (single pass, no unification or backtracking):
- All function signatures, struct fields, and enum payloads require explicit types.
- `let x = expr` and `var x = expr` synthesize the type from `expr`.
- The type arguments of a generic function are inferred from its arguments. Those of a generic type can be written: `Vec<i32>.new()` (§3.3).

### 3.6 Typed pointers (`Ptr<T>`)
A pointer is made by a function of its type, or from a place by `ptr_mut`:

```sway
unsafe {
    let p = Ptr<i32>.alloc(8)
    let q = Ptr<i32>.null()
}
```

As for a generic struct (§3.3), the element type can be left out where it is known: `let p: Ptr<i32> = Ptr.alloc(8)`.
For a value `p: Ptr<T>`:

| Operation | Meaning |
| :--- | :--- |
| `Ptr<T>.alloc(n)` | room for `n` elements, uninitialised |
| `Ptr<T>.null()` | safe; the null pointer |
| `ptr_mut(inout x)` | the pointer to the variable, field or element `x`, whose type is the `T` |
| `p.add(i)` | the pointer `i` elements further on (no bounds, no overflow check) |
| `p.read()` | copy the element out; only for `@copy` `T` |
| `p.take()` | move the element out, leaving the slot logically uninitialised; the caller owns the value |
| `p.write(sink v)` | move `v` into the slot without dropping what was there |
| `p.drop_in_place()` | run `T`'s drop glue on the slot |
| `p.realloc(n)`, `p.free()` | `realloc`/`free` of the whole block |
| `p.copy_from(src, n)` | `memmove` of `n` elements |
| `p.as_slice(n)` | the `n` elements at `p` as a `Slice<T>`, to pass to a call (also `inout`) or return from a `borrow` accessor |
| `p.as_str(n)` | for a `Ptr<u8>`: `n` bytes as a `str` with no count. They must be UTF-8, followed by a zero byte (C functions take a `str` as a C string), and last as long as the `str` and its copies |
| `p.as_raw()` | the same address as a `Ptr<unit>`. A `T` that is or could be a closure must be `Sendable` (§4.7) |
| `p.type_info()` | `T`'s descriptor (§8.2) as a `Ptr<unit>`, for native C code that moves or drops elements |
| `p.is_null()` | safe; compare with null |

`alloc` and `realloc` panic if the size in bytes does not fit. `==` and `!=` compare the addresses of two pointers of one type.

Inside a generic function, element offsets and drops go through `T`'s `AsterTypeInfo`, so one compiled function
serves every element type. `Ptr<T>` may be stored in structs (it is not a borrowed view like `Slice<T>`).
There is no ownership or lifetime tracking: a library type built on it must implement `Drop` itself (see the
`IntVec` and `TagVec` examples in `tests/ptr_test.go`), and is not `Sendable` (§6.3).

**`Ptr<unit>`** is an opaque pointer: C's `void*`, to something whose type is not known. It is for `extern "C"` code and
the runtime-backed parts of the standard library.
- It can be copied, stored, passed and returned. `Ptr<unit>.null()`, `is_null()`, `==` and `!=` work on it, all of them safe.
- It has none of the other operations, although a `unit` value takes a byte (§3.1): there is no element to allocate, reach,
  move, drop or view. Nor does `free()` work on it, since how the memory was allocated is not known either. Free it
  with the function that goes with it, such as `mem.free` for `mem.alloc`.
- `p.as_raw()` makes one from a typed pointer, and nothing in Aster turns it back into one. No conversion is implicit.
- Like every pointer, it is not `Sendable`.

These rules are for code that writes `Ptr<unit>` as a type. Generic code on a `Ptr<T>` that is used with `T = unit`, as in
`Vec<unit>`, stores `unit` values like any others.

**`core.Own<T>`** is the pointer to use for memory that one value owns, as `Vec` does. It is an ordinary type of `std/core`
over a `Ptr<T>`. Everything that changes what it points at takes `inout self`, so a method that takes plain `self` cannot
write through it, and a type built on it is `Sendable` if its elements are. It frees the memory when dropped, but not the
elements, which only its holder knows.

---

## 4. Ownership, Mutability & Borrowing

### 4.1 Bindings
- `let x = expr` — immutable binding (cannot be reassigned or passed as `inout`).
- `var x = expr` — mutable binding (can be reassigned and passed as `inout`).

### 4.2 Copy vs. Move
- Primitives, `extern "C" fn` pointers, and types explicitly annotated `@copy` (whose fields are all `@copy`) are **Copy**: assignment and passing to a `sink` parameter copy bytes without invalidating the source.
- All other types are **Move-only**: assignment (`let b = a`) or passing to a `sink` parameter transfers ownership and marks the source `Moved`.
- Because references cannot be stored in structs, **every move is a bitwise `memcpy`**.

### 4.3 Parameter Passing Modes
Every parameter (including `self`) has one of three modes:
1. **Read-only borrow (no keyword):** a plain parameter, as in `fn area(self)` or `fn len(s: str)`. Callee cannot mutate or consume it. Nothing is written at the call site either.
2. **`inout`:** Exclusive mutable borrow. Callee may mutate it in place and must leave it initialized upon return. Caller must pass a mutable place (`var` local or field of a `var`/`inout` place) with explicit `inout` at the call site:
   ```sway
   advance(inout buf, 4)
   ```
3. **`sink`:** Ownership transfer. The callee owns the argument and is responsible for dropping it. Where that ends a
   variable of the caller's, the call says so with `sink`:
   ```sway
   fn close(sink ticket: Ticket) { ... }

   let ticket = Ticket { id: 7 }
   close(sink ticket)           // moves ticket, which cannot be used from here on
   close(Ticket { id: 8 })      // a new value: no variable ends, so there is nothing to write
   ```

   | Argument of a `sink` parameter | |
   | :--- | :--- |
   | A variable that is move-only: `close(sink ticket)`, `f(sink self)` | Moves, and the variable becomes `Moved`. Without `sink` it is an error, also where nothing uses the variable afterwards |
   | `o?` where it moves the variable `o` (§5.2): `close(sink o?)` | The same, for `o` |
   | A new value: `close(make_ticket())`, a literal, a closure, a function's name | Moves into the call |
   | `@copy`: `numbers.push(n)` | Copied. The caller keeps its own |
   | `str`: `words.push(word)` | Shares the text. The caller keeps its own |

   `sink` is an error wherever no variable ends: in the last three rows, and before the argument of a plain or `inout`
   parameter. An argument whose type is a type parameter is move-only in the body that passes it on
   (`fn keep<T>(sink x: T) { store(sink x) }`), whatever the type turns out to be.

   Ordinary, method, generic, trait and callable calls all follow this rule, as does `Ptr<T>.write` (§3.6). What always
   moves has no marker: an assignment, a `return`, a field of a struct literal, an element of a slice literal, an enum's payload (`Option.Some(ticket)`)
   and the receiver of a `sink self` method (`handle.join()`).

   The marker does not permit anything. Every rule of §4.4 and §4.5 still applies: only whole values move, a borrowed
   (plain or `inout`) parameter cannot be passed on to a `sink` parameter, one call cannot move a variable it also uses in
   another argument, and a variable cannot be moved in only one branch, or in a loop that can go on after it (§4.5).

   A parameter's mode is part of a function's interface, since it decides when the caller's value is dropped: at the end of
   the caller's scope for a plain parameter, and by the callee, before the call returns, for a `sink` one. For a `Drop` with
   visible effects (closing a file, releasing a lock, ending a channel's stream) that is a different program. So changing
   the mode, in either direction, makes every call that names a move-only variable an error until it is written the other
   way.

**What is borrowed is not kept.** A borrowed value can be used or passed to a call, never kept: not put in a variable,
stored, returned, or given to a `sink` parameter. This is what makes lifetimes unnecessary, and it is one rule for everything
that borrows:

| | Borrows from | To keep it |
| :--- | :--- | :--- |
| A plain or `inout` parameter | the caller's value | take it with `sink`, or `clone()` it |
| A `Slice<T>`: a parameter, a view such as `v.as_slice()`, a literal | the elements | `vec.from(s)`, which clones them |
| A closure that captures `[x]`, and a callable that a function is lent (§3.5) | the variable, or the callable | capture `[sink x]`, take `sink f: fn()` |

A `@copy` value and a `str` are not an exception: a plain parameter of such a type can be stored or returned because that
makes a copy.

#### Argument names

A call can write the name of a parameter before its argument. That is for arguments that the types do not tell apart:

```sway
fn copy_file(from: str, to: str, overwrite: bool) -> bool { ... }

copy_file(from: a, to: b, overwrite: true)
copy_file(a, b, overwrite: true)      // any of them can have a name
copy_file(to: b, from: a, true)       // error: argument 1 to "copy_file" is for "from", not "to"
```

- A name says what an argument is for, and the compiler checks it. It changes nothing else: arguments stay in the order of
  the parameters, and every parameter still needs one.
- A mode goes after the name: `advance(buf: inout b, by: 4)`.
- An impl gives the parameters of a method the names that its trait does, so a name means the same in a call through a
  trait bound as in one on a value of a known type. It may write `_` for a parameter that it ignores, which then has no name
  in calls on that type.
- Only declared functions and methods have names to write. A callable or a C function pointer (§3.5, §7.2) has none, because
  its type does not mention any, and neither do an enum's payload and what is built in, such as `panic`, `wrapping_add` and
  the methods of `Ptr<T>`.
- The names of the parameters of a `pub` function are part of its package's interface: changing one makes the calls that
  write it an error.

### 3.5 Callables and Closures

A *callable* is a value that can be called: a closure, or a function used by name. A closure is written where it is used
and lists the variables it takes along, its *captures*. There are no lifetimes: a closure that borrows a variable cannot
outlive the call it is written in, and one that is kept owns everything it holds.

```sway
fn count_where(xs: Slice<i32>, pred: fn(i32) -> bool) -> i32 { ... }

let n = count_where(xs, [limit] |x| x > limit)            // reads `limit` during this call
for_each(xs, [total] |x| { total += x })                  // changes `total` during this call
fn adder(n: i32) -> fn(i32) -> i32 { return [sink n] |x| x + n }     // owns a copy of n
let h = thread.spawn([sink job] || work(job))             // owns job, on another thread
```

#### Callable types

The type says what a call does to what the closure holds, with the modes that `self` has in a method:

| Type | A call | Like |
| :--- | :--- | :--- |
| `fn(A) -> R` | reads what the closure holds | `self` |
| `inout fn(A) -> R` | may change it, and nothing else may use the callable meanwhile | `inout self` |
| `sink fn(A) -> R` | uses the callable up, and may move out what it holds | `sink self` |

For a callback, take an `inout fn` unless the function needs more: it fits every closure that does not use up what it
holds. Take an `fn` to call it from several threads, or while it is already running; its closures may then only read.
Take a `sink fn` to call it at most once, so that its closures may give away what they hold.

`-> R` may be left out for `unit`. Each parameter may have a mode of its own, which is about the argument:
`fn(sink File)` can be called often and takes a file each time, `sink fn(File)` can be called once and reads one.

`@sendable` before the type says that the callable may be used from another thread (see below). `@linear` before a
`sink fn` says that it has to be called, so that its closures may take values that have to be used up (§4.8). An
`extern "C" fn(A) -> R` is not one of these: it is a bare C function pointer (§7.2).

**Parentheses.** A mode at the start of a parameter in a callable type belongs to the parameter, so `fn(sink fn())`
takes ownership of an `fn()`. Parentheses say anything else:

| | |
| :--- | :--- |
| `fn(sink (fn()))`, or `fn(sink fn())` | is given an `fn` to keep |
| `fn(sink (sink fn()))` | is given a `sink fn` to keep |
| `fn((inout fn()))` | is lent an `inout fn` |
| `fn(inout (fn()))`, or `fn(inout fn())` | may replace an `fn` |

#### Lent or owned

Where a callable type stands says who owns the callable:

| | |
| :--- | :--- |
| `f: fn()` | lent for the call. May be called |
| `f: inout fn()` | lent for the call, exclusively. May be called |
| `sink f: fn()`, `sink f: inout fn()`, `sink f: sink fn()` | owned by the function |
| `inout f: fn()`, and the same for the other two | the caller's variable or field, which may be replaced; an `inout fn` may be called, a `sink fn` may not |
| `f: sink fn()` | the caller's, only to look at: a call would use it up. Take it with `sink f` instead |
| Fields, payloads, elements, results, variables, type arguments | owned |

A **lent** callable may be called and passed on to another parameter that is lent one. It may not be stored, returned,
replaced, given to a `sink` or `inout` parameter, or bound to a type parameter, and a closure that is kept cannot
capture it. This holds in every signature, also for a trait's methods and in callable types themselves.

An **owned** callable is an ordinary move-only value, even if it holds nothing. Dropping it drops what it holds, once.
It cannot be compared, copied or cloned.

Calling an `inout fn` needs a callable that can change: a `var`, an `inout` parameter, or a field or element of one. A
`sink fn` in a field cannot be called there, since that would move part of the struct; take it out first, for example
with `Option.take()`.

```sway
fn counter() -> inout fn() -> i32 {
    let n = 0
    return [sink n] || {
        n += 1                       // its own n, which lives as long as the closure
        return n
    }
}
var next = counter()                 // `let` could not be called
next()                               // 1
next()                               // 2

struct Job { run: Option<sink fn()> }
let run = job.run.take().unwrap()
run()                                // `run` is moved
```

A call writes `inout` before a variable or field that holds an `inout fn`, since lending it may change it, as for any
`inout` parameter: `repeat(10, inout next)`. Nothing else takes it there. A closure written in the call and a function's
name are not variables, and calling an `fn` changes nothing: `repeat(10, [n] || { n += 1 })`, `repeat(10, tick)`. A
variable that holds a callable is given away with `sink`, as any other: `thread.spawn(sink job)` (§4.3).

#### Writing a closure

`|a, b| expr`, `|a| { statements }`, `|| expr`, each with a capture list before it if it uses variables from around it.
A block returns with `return`; an expression is the result, or is discarded for `unit`, as if it were a statement (§5.5). `return` and `?` leave the
closure, and `break` and `continue` cannot cross it.

A closure is written where a callable type is expected: an argument, a field, a `return`, a variable with its type. The
expected type gives the parameters their modes, and their types if they are left out.

**Captures.** The list names every variable, parameter and `self` that the body uses. A closure that uses none has no
list. Functions, constants and types need no capture.

- `[x]` **borrows** `x`: the closure uses the variable itself, during the call it is written in. Only a closure that is
  lent can do this.
- `[sink x]` **takes** `x`, as a `sink` parameter does: a `@copy` value is copied, a `str` is shared, and anything else
  moves. Changing it in the closure does not change the variable.
- A lent closure may do both: `each(xs, [count, sink config] |x| ...)`. What it took is dropped right after the
  call, also if it never ran, or if a later argument returned early with `?`.
- A closure that is kept takes everything. It cannot take a slice or a lent callable, which only borrow.

There is no `[inout x]`. How a body may use its captures follows from the type it is written for:

| | Borrowed `[x]` | Taken `[sink x]` |
| :--- | :--- | :--- |
| `fn` | read | read |
| `inout fn` | read, and changed if the variable can change | read, changed or replaced; each call sees what the last one left |
| `sink fn` | | also moved out; what is left is dropped when the call ends |

#### Exclusivity

A lent closure is used together with the other arguments of its call, so each variable it borrowed counts as one more
argument for the rule in §4.4: as `inout x` if the body changes it, else as `x`. Only the fields that the body uses
count.

- `apply(inout v, [v] |x| x + v)` is an error: `v` is passed `inout` and captured. `apply(inout v, [w] |x| x + w)` is
  fine.
- `apply(inout s.a, [s] |x| x + s.b)` is fine, since the closure only uses `s.b`.
  `apply(inout s.a, [s] |x| x + read(s))`, which uses all of `s`, is an error.
- Calling an `inout fn`, or lending it, changes it. So two closures of one call cannot both call the same one, however
  deeply nested. Calling an `fn` only reads it, so they can.
- A later argument cannot move or change what an earlier closure borrowed.

This is the whole safety argument: while the call runs, nothing else can reach what the closure changes.

#### Functions as callables

The name of a function is a callable that holds nothing: `apply(v, double)`, `let f = pkg.double`. Its parameters, modes and
result must be exactly those of the type. It is move-only like any other, but the name can be used again. `extern`,
`unsafe` and generic functions and methods cannot be used this way; call them in a closure.

#### Conversions

| From | To | |
| :--- | :--- | :--- |
| `fn` | a lent `inout fn` | Yes, written `f`. It need not be a `var`, since nothing changes |
| `fn` | an owned `inout fn` | Yes, it moves |
| `fn`, `inout fn` | an owned `sink fn` | Yes, it moves. What can be called often can be called once |
| `@sendable fn` and so on | the same without `@sendable` | Yes, lent or moved |
| `sink fn` | `@linear sink fn` | Yes, it moves. What need not be called may be |
| `@linear sink fn` | `sink fn` | No: it could then be forgotten |
| `inout fn` | `fn` | No: its calls change what it holds |
| `sink fn` | `fn`, `inout fn` | No: they may be called again |
| lent | owned | No |

None applies through an `inout` parameter, inside another type (`Vec<@sendable fn()>` is not a `Vec<fn()>`), or to the
parameters and result of a callable type. There, types must be equal, or a callable of another kind could be put where
the first one is expected.

#### Other threads

A callable's type does not show what it holds, so it says whether another thread may use it: `@sendable fn()`.
What such a closure captures must be `Sendable` (§6.3): all of a variable that it takes, and of one that it borrows the
fields that it uses, as for exclusivity. So `[self] || { self.hits += 1 }` is fine even if `self` also holds a `Ptr`. A
closure written where an `@sendable` one is expected needs nothing extra.

What several threads may do at once follows from the type. They can all run one `@sendable fn`, which only reads. An
`@sendable inout fn` can be lent to one thread or moved to one, and exclusivity keeps the others out. A
`@sendable sink fn` moves to the thread that runs it.

Say that `tasks.both(f, g)` runs two `@sendable inout fn()` at the same time (§10.2):

```sway
fn parallel(f: @sendable fn()) { tasks.both([f] || f(), [f] || f()) }   // an error for `inout fn`
```

#### Generic code

Callable types may mention type parameters anywhere: `f: fn(T)`, `struct Lazy<T> { f: fn() -> T }`, `Vec<inout fn(T)>`,
and `Self` in a trait's methods. Closures may be written in generic functions and take values of their type parameters:
`fn later<T>(sink x: T) -> sink fn() -> T { return [sink x] || x }`. An owned callable may itself be bound to a type
parameter. A plain `x: T` then borrows the owned callable, which is not the same as being lent one. So the name of
`fn show(f: fn())` does not fit an `fn(T)` with `T = fn()`. Write `|f| show(f)` there.

At a call, a closure's parameter types come from the type parameters that the arguments before it have bound, so the
slice goes first: `count_if(xs, |x| ...)`. A type parameter that is only in the result
(`fn lock<R>(self, f: inout fn(inout T) -> R) -> R`) is given by the closure's expression or by its `return`s, which must
agree; a closure that returns nothing binds it to `unit`. A function's name and an existing callable fix the type
parameters that their types mention: `map_all(xs, double)`.

#### Lowering

The body becomes a `static` C function. Every callable is called by one C convention,
`void fn(void* env, void* out_ret, void* param...)`, with a pointer to each argument and to storage for the result
(`NULL` is allowed for `unit`). When supplied, the result storage is initialized even for `unit`. So generic code and
code that knows the types can call each other's closures.

- A lent callable is `AsterClosure { fn, env }` (`runtime.h`). `env` is a struct on the stack of the function that wrote
  the closure, with a pointer to each borrowed variable and the value of each one taken.
- An owned callable is `AsterOwnedClosure { fn, env, drop_env }`. `env` is one heap block with the values, and
  `drop_env` drops them and frees it. Calling it allocates nothing. A `sink fn` moves its captures out of `env`, and
  whoever called it then has `drop_env` free the block alone, in C with `aster_owned_fn_called`. So the call is never
  the last thing that its caller does, and a chain of `sink fn`s that call each other uses stack for each one, also in a
  release build. A closure that holds nothing, such as a function's name, has no `env`.
- In generic code, `env` also holds the function's descriptors and witness tables (§8.2). For an owned one, those that
  generic code built on its stack are copied first, once per type for the whole program, since the closure may outlive
  the call.

---

### 4.4 Exclusivity Rule (The Borrow Checker)
Because references cannot be stored in variables/structs or returned from functions, aliasing can only occur **within a single call expression**.

**Rule:** Given a call `f(arg_1, ..., arg_n)` (including method receiver `recv.m(...)` as `arg_0`):
- Extract the root variable and field path for each argument (e.g., `s.a.b`).
- If any argument is `inout`, no other argument in the same call may refer to the same root variable with an overlapping path prefix.
  - `f(inout s.x, inout s.y)` — **OK** (disjoint fields).
  - `f(s.x, inout s.x)` — **Compile error** (aliasing `let` + `inout`).
  - `f(inout s, inout s.x)` — **Compile error** (prefix overlap).
  - `f(s, s)` — **OK** (both `let`).
- An argument of a `@copy` type for a plain parameter is copied before the call, in the order of the arguments, so it is not an access that
  lasts: `f(s.n, inout s.n)` and `f(v[0], grow(inout v))` are fine for a number, and `f` gets the value from before. This is so in generic
  code as well, where the parameter's type is a `T`.
- A closure argument contributes one access per variable, or field of a variable, it captures (§3.5): `f(inout s, [s] |x| s.n + x)` is an error, `f(inout s.a, [s] |x| s.b + x)` is fine.
- The callable that is called counts too, as an `inout` argument if it is an `inout fn` and as a read-only one if not:
  `h.f(inout h)` is an error, and `h.f(inout h.n)` is fine.

### 4.5 Whole-Value Moves & Deterministic `Drop`
- **No partial moves:** Moving a non-`Copy` field out of a struct (`let x = s.field`) is a compile error. To get at all fields, take the whole value apart (§5.1.2). (Reassigning or mutating the field in place is allowed; `core.swap(inout a, inout b)` replaces a field while keeping the old value.)
- **No conditional moves:** At any control-flow merge (`if`/`else`, loop back-edge), every local variable must have the **same** ownership state (`Alive` or `Moved`) along all incoming paths. Moving a variable in only one branch is a compile error.
  - A path that leaves a block skips that block's fallthrough merge (§5.0). A path ending in `return`, a call to `panic` or `todo`, or a `while true` with no `break` of its own reaches neither the loop head nor the code after the loop. Such a path may move a variable from outside the loop: `for x in xs { if x == key { return Found { key: key, at: buf } } }`. A path ending in `break` must agree with the other paths after the loop. A path ending in `continue` must agree with the other paths at the loop head.
  - *Result:* Zero runtime drop flags. Every variable's liveness is known statically at every program point.
- **`impl Drop` adds to destruction:** A value is destroyed with everything it holds, and no type has to ask for that: a struct with a `str` or a `Vec` in it frees both. An `impl Drop` is for what the fields do not say, such as a file to close or memory behind a `Ptr`. It runs first, and the fields are destroyed after it. Such a type has no `Eq`, `Hash`, `Clone` or `Display` until it writes them (§6.1).
- **Drop order:** On block exit, `return`, `break`, or `continue`, the compiler emits `Drop.drop(inout x)` in **reverse declaration order** for every `Alive`, non-`Copy` local variable leaving scope.
- **Reassignment:** Assigning to a mutable `Alive` variable (`x = new_val`) drops the old value of `x` before writing `new_val`. Assigning to a `Moved` `var` variable re-initializes it to `Alive` without dropping.
- **Temporaries:** A value that is never stored in a variable (`make().len()`, the elements of `[a, b]`) is dropped at the end of its statement, after the values created later in it. A `match` owns the value it matches if that is a temporary (§5.1). On the right of `&&` or `||` it is as soon as that side has run. If a `?` returns early, values still waiting to move into a call or literal (`S { a: make(), b: other()? }`) are dropped too.
- **Evaluation order:** Operands, arguments, fields and elements are evaluated left to right. In an assignment the value comes before the target.
- **Elements in a call:** While an element, or another place that a `borrow` accessor gave, is being passed, later arguments may not change what it is in: `f(v[0], v.clear())` is an error.

### 4.6 `borrow` Accessors
A type can give access to what it holds with `borrow` accessors in an inherent `impl`:
```sway
pub borrow [i: usize](self) -> T { ... }          // v[i]
pub borrow as_slice(inout self) -> Slice<T> { ... } // v.as_slice() (writable when v is mutable)
pub borrow as_slice(self) -> Slice<T> { ... }       // m.as_slice() (read-only view)
pub borrow leader(inout self) -> Player { ... }     // team.leader() (writable when team is mutable)
```
- **`borrow [i: I]`** makes `value[i]` a place: it can be read, assigned, changed in part (`v[i].n += 1`) and passed as `inout`. Its body
  returns a `Ptr<T>` to the element, or the element itself as a field or element reached from `self`
  (`return self.entries[p].value`). In an enum it reaches a payload through a match: `match self { List(xs) => return xs[i], ... }`, unless
  the payload is `@copy`, whose binding is a copy. A panic in it is reported at the line that says `value[i]`.
- **`borrow name`** is called like a method, with any further arguments, and gives a part of what `self` holds. Its return type says
  which kind:
  - A **place**, if the type is anything but a slice. `team.leader()` is then what `value[i]` is: `team.leader().points += 10`,
    `team.leader() = p`, `promote(inout team.leader())`. It cannot be moved out or kept: `let p = team.leader()` is an error if `Player`
    is not `@copy`. The body returns the same as that of `borrow [i: I]`, and a panic in it is reported at the caller's line too.
  - A **view**, if the type is `Slice<T>`. The caller may use the view or pass it to a call, but not keep it (§3.2). The body returns
    a view of `self`: another accessor's result on `self` or a part of it, or `p.as_slice(n)`.
- What a named accessor gives is **read-only** if it is declared with `(self)` (as `Map.as_slice()` is, so keys cannot be mutated in
  place). One declared with `(inout self)` (as `Vec.as_slice()` is) may be called on any receiver to read, and what it gives can be
  changed where the receiver is mutable: `sort(inout v.as_slice())` and `v.as_slice()[0] = x` need a mutable `v`, and borrow it as
  `inout` for that call (§4.4). So one accessor serves both reading and writing. Its body cannot change `self`,
  and one with `(inout self)` cannot return what a read-only accessor gave it.
- A named accessor borrows the whole of what it is called on, since its signature does not say which part it gives:
  `f(inout team.leader(), team.name)` is an error.
- While a view is in use, until the end of the statement, the value it came from cannot be changed or moved:
  `f(v.as_slice(), grow(inout v))` is an error. In one call the exclusivity rule applies to it (`v.extend(v.as_slice())`). A place is
  held only as an element is (§4.5).
- A byte or a part of a `str` is a value, not a place, so no accessor can return one.

### 4.7 `unsafe`
The compiler cannot check what foreign code or a raw pointer operation does, so it makes the caller say that it
takes responsibility:
- Calling an `extern "C"` function, an `unsafe fn` or an `extern "C" fn` pointer, and every `Ptr<T>`
  operation except `Ptr<T>.null()` and `is_null()` are errors outside an *unsafe context*.
- An unsafe context is an `unsafe { ... }` block or the body of an `unsafe fn` (and closures lent to a call inside one; a closure that is kept needs an `unsafe` block of its own).
  An `unsafe fn` may be `pub`, may be an inherent method (not a trait or `Drop` method), and keeps its marker across packages; callers still need an
  unsafe context. Wrapping the call in `unsafe` in a *safe* `fn` is how a library offers a checked API over an unchecked one.
- A `borrow` accessor (§4.6) may be `unsafe` too, and then every use of it needs an unsafe context.
- **Closures given to C.** C code that includes `runtime.h` can be lent a callable or given one. It may run it on a thread of its own,
  and the compiler cannot see whether it does. So a closure that C gets, as an `extern "C"` parameter (also behind a `Ptr` or in a struct) or through `Ptr<T>.as_raw()`, must be
  `@sendable`, and a `T` that could be one needs a `Sendable` bound. This is what makes a function that starts threads say so
  in its own signature. If C only runs it on the calling thread, as `qsort` does, the function that gives it to C says why:
  `@same_thread("qsort calls cmp before it returns")`. For other data, C's use of it is the caller's responsibility.
- `unsafe impl Sendable` is a promise about a type (§6.3).
- `unsafe` does not switch off any other check: types, ownership, exclusivity and drops apply inside the block.

### 4.8 Values that must be used up (`@linear`)
Some values have to be ended in a certain way: a transaction is committed or rolled back, a response is sent. Dropping one
because a function returned early is a mistake. `@linear` on a `struct` or `enum` makes it an error (D29):
```sway
@linear
pub struct Tx { id: i64 }

impl Tx {
    pub fn commit(sink self) -> Result<unit, str> {
        let Tx { id } = sink self                  // uses the value up (§5.1.2)
        return send("COMMIT", id)
    }
    pub fn rollback(sink self) { ... }
}

fn transfer(amount: i64) -> Result<unit, str> {
    let tx = begin()
    if amount <= 0 {
        return Result.Err("not positive")          // error: "tx" is not used up when this returns
    }
    return tx.commit()
}
```
- **Using up** a value is to pass it to a `sink` parameter or a `sink self` method, to return it, to store it in something that is linear too,
  or to take it apart: a struct or an array with `let` (§5.1.2), an enum with a `match` or `let ... else` that owns it. Only the package that declares a `@linear` type can take
  its values apart, so for all others the type's methods are the only ways to end one.
- **An error** is every place where the value would be dropped instead: the end of its scope, a `return`, `break`, `continue` or `?`
  that leaves it behind, the end of a statement for a temporary, `_ = tx`, and an assignment over it. An assignment to a variable that was used up is
  fine, and `core.swap` exchanges two values. An assignment to a field or an element that is linear is always an error.
- **Enums.** An arm that owns a value and binds nothing leaves its payload to be dropped, so the payload cannot be linear. In a `match` on
  a `@linear` enum, `_` is an error: each variant is named. `None`, and an `Err` that is not linear, have nothing to use up, so after `let tx = open()?` only `tx` has.
- **What holds one** is linear itself. A struct or enum with a linear field or payload must be marked `@linear` too. An array is linear if its elements are.
- **No `@copy`, no `Drop`.** A `@linear` type cannot be either. It has no `Eq`, `Hash`, `Clone` or `Display` until it writes them, as a
  type with a `Drop` (§6.1).

**Generic code** may drop a `T`, so a linear type cannot stand for a plain type parameter. One that is written `@linear T` takes it, and the
body then has to use up every `T`:
```sway
pub enum Option<@linear T> { Some(T), None }

impl<@linear T> Option<T> { pub fn unwrap(sink self) -> T { ... } }
impl<T> Option<T> { pub fn unwrap_or(sink self, sink fallback: T) -> T { ... } }   // drops one of the two
```
- An instance is linear if the argument for such a parameter is: `Option<Tx>` is, `Option<i32>` is not.
- The methods of an `impl` whose parameter is not marked do not exist for a linear argument. An `impl Drop` needs no mark: it never runs for a
  linear instance.
- Generic code is still checked once and compiled once (§6.2). Nothing of this is there when the program runs.

**Closures.** `[sink tx] || tx.rollback()` uses `tx` up only if it is called. So its type is `@linear sink fn()`, whose values have to be used up too: a call
does that. No other callable can take a linear value. One that only borrows it, `[tx]`, can be of any type.

**Behind a `Ptr`** the compiler does not see what is there (§4.7). `p.take()` gives a value that has to be used up. Before `p.free()`, `p.drop_in_place()` or `p.write(...)`,
the `unsafe` code makes sure that no such value is lost.

**Limits.** A path that ends in a panic, `todo()` or a loop without an end drops nothing and owes nothing, and a program can exit at any time. So this
finds the paths on which code forgets a value. It is no promise that the running program ends every one.

---

## 5. Control Flow & Error Handling

### 5.0 Every path returns

A function or block closure with a return type must not be able to reach its end. Its last statement, or one before
it, has to be one that cannot fall through:

- `return`, or a call to `panic` or `todo` (§5.4)
- a block containing such a statement
- an `if` with an `else` where neither branch can fall through
- a `match` where no arm can fall through
- `while true` with no `break` of its own

The rule is structural: conditions are not evaluated (other than the literal `true` above), so `while` and `for`
can otherwise always fall through. There is no implicit last-expression return, and `main` follows the same rule.

### 5.0.1 `for` loops

`for i in a..b` counts from `a` up to `b`, not including `b`. `for x in v` goes over the elements of a `Slice<T>`, or of a
value whose type has an accessor `borrow as_slice(self) -> Slice<T>` (such as `Vec<T>` and `Map<K, V>`):

- `v` is evaluated once. A temporary, as in `for r in make()`, lives until the loop ends and is dropped on every way out.
- `x` is read-only: a copy if `T` is `@copy`, otherwise borrowed from `v`, so it cannot be moved out. A `str` element can be
  kept, since keeping one copies it.
- Inside the loop, `v` cannot be changed, assigned or moved. To change elements, loop over the indexes.

### 5.0.2 Function-local declarations

`fn` (including `unsafe fn`), `struct`, and `enum` declarations may appear inside a function body or block without `pub` (and without `pub` fields or `@test`):

- Each declaration is scoped to its enclosing block from its declaration onward, shadowing outer declarations of the same name.
- Local `fn` declarations do not capture outer runtime variables (`let`, `var`, parameters, or outer type parameters): they are plain functions with local visibility. They may refer to outer constants, local types, and local functions, may be recursive, may declare their own type parameters, and are used by closures without being captured (§3.5).
- Local `struct` and `enum` types support `@copy`, field defaults, generic type parameters, and structural traits (`Eq`, `Hash`, `Clone`, `core.Display`) just like top-level types, and cannot escape their enclosing function's signature or a closure's inferred return type.

### 5.1 Shallow `match`
`match` inspects a single enum, struct implementing `Eq`, integer, `bool`, `str` or `unit` (no nested patterns or guards in v0.1):
```sway
match sink res {
    Result.Ok(val) => use_val(val),
    Result.Err(e)  => return Result.Err(e),
}

match word {
    "let" | "var" => declaration(),
    "fn"          => function(),
    _             => expression(),
}
```
- **Patterns:** a variant (`Result.Ok(val)`, `Result.Ok(_)`, `Red`, or `lib.Color.Red` for another package's enum), an integer or character
  literal, `true`, `false`, a text, or `_`. A constant (`MAX`, `lib.MAX`) stands for its value, so that numbers, texts, structs and variants without a payload can have names. In a match on an enum, a variant of that name comes first; a name that is
  no constant is an error, never a new variable. Text is compared by content, and structs are compared with `Eq`. Duplicate patterns are errors. Different struct constants can overlap under custom `Eq`; in that case the first matching arm runs.
- **Several patterns:** `'a' | 'b' => ...` runs the arm for any of them. Such an arm cannot bind a payload, but may leave it out: `A(_) | B(_)`.
- **Owning match:** `match sink x` gives the variable `x` to the match, as passing `x` to a `sink` parameter gives it to a call, and a match on
  a temporary (`match make() { ... }`) owns it too. Each arm then owns what it matched: its binding owns the payload and
  may move it (`return Result.Err(e)`), and whatever the arm does not move is dropped when it ends, the whole value in an
  arm that binds no payload. `x` is moved after the match whichever arm ran, so no drop flag is needed (§4.5). Like an
  argument to a `sink` parameter, `match sink` takes a variable, not a field.
- Otherwise payload binding borrows from the matched value, read-only.
- A payload binding is a bare name: the match decides whether it owns or borrows the payload, so no mode is written on
  it. A binding cannot change the payload in place.
- A borrowed non-`@copy` binding refers to the contents of the matched variable for the whole arm. Within that arm the variable, or
  the field that was matched, cannot be assigned, moved or passed as `inout`. Other fields can, and so can `_` arms and
  arms that bind a `@copy` payload. `return o` is allowed, because it ends the arm.
- Exhaustiveness is checked against the enum's variant set. Integers, `str`, and structs need a `_` arm.

### 5.1.1 `let ... else`
`let` with a pattern takes the payload out of one variant, and leaves if the value is another:
```rust
let Option.Some(user) = users.get(id) else {
    return Result.Err(Error.NotFound)
}
greet(user)
```
It is the `match` below, in which the rest of the block is the arm of the pattern:
```rust
match users.get(id) {
    Option.Some(user) => { greet(user) },
    _ => { return Result.Err(Error.NotFound) },
}
```
- **The `else` block** cannot fall through, by the rule of §5.0, for which `break` and `continue` count as well. It does not see the
  names of the pattern, nor what the value held instead: to use the error of a `Result`, write a `match`.
- **The pattern** is one variant, and the value an enum. For numbers, texts and `bool`, use `if`. A name alone (`let x = ...`) is
  an ordinary `let`, so a variant without a payload is written with its enum: `let Color.Red = c else { ... }`.
- **Ownership** is that of a `match`. A temporary, such as the result of a call, is owned, so `user` can be moved. A variable or field is
  borrowed, until the end of the block. `let Option.Some(user) = sink found else { ... }` takes the variable `found`, as `match sink found`
  does, and it is gone in the `else` block too. Temporaries of the value live until the end of the block.
- **Scope:** the name belongs to the block that the `let` is in, as with any other `let`, so the block cannot have another of the
  same name.

### 5.1.2 Taking a value apart
A `let` can take a whole struct or array and make a variable of each part:
```sway
let Point { x, y: height } = origin()     // x, and height for the field y
let lib.Pair { first, second: _ } = sink pair
let [a, b] = sink two                     // [T; 2]
```
- **Every part is named**, once. A field gives its name to the variable unless another follows a `:`. `_` drops the part, after the others are out.
- **Ownership:** the `let` takes the value, and the variables own the parts. As in a `match`, a variable that moves is written with `sink`
  (`= sink pair`), and a new value or a `@copy` variable without it. It takes a variable, not a field.
- **Who may:** the package that declares the struct, and others if all its fields are `pub`. If it is `@linear`, only its own package (§4.8).
- **With an `impl Drop`,** only its own package, and in `unsafe` code: its `drop` does not run, so the code after the `let` has to do that work.
- A `Slice` only lends its elements and cannot be taken apart. There is no such form of `var`, and patterns do not nest.

### 5.2 `?` Propagation
`expr?` is syntactic sugar:
- On `Result<T, E>`: unwraps `Ok(v)` or executes `return Result.Err(e)`.
- On `Option<T>`: unwraps `Some(v)` or executes `return Option.None`.

`o?` treats `o` the way naming `o` would. Where a value is needed (`let b = o?`, an argument to a `sink` parameter) and the payload is not
`@copy`, it moves the whole of `o`, and the argument is written `sink o?` (§4.3). Elsewhere (`o?.len()`) it borrows `o`, which stays usable. A `Result` whose error is not
`@copy` gives the error away on the early return, so even a borrowing `?` needs an operand that the function owns.
While a non-`@copy` payload is in use, the same statement may not also move `o` or pass it as `inout`:
`o?.len() + clear(inout o)` is an error.

### 5.3 Panics
An out-of-bounds index and a division by zero panic. So does `panic(msg: str)`. A panic prints a message and where it happened to `stderr` and calls `abort()`. No stack unwinding.

`panic(msg)` says that something is wrong, and often that is how the function was called. So it names the line that called the function
it is in, and then its own:
```
panic at main.aster:3: no players
  in std/core/option.aster:26
```
- This holds for every function and method, with nothing to write, in dev and release builds. `a.expect("no players")` at line 3 is such a call.
- Only the direct call is named. In a dev build, a stack trace has the calls before it.
- There is no such line, and only the panic's own is printed, in `main`, a `@test` function, a closure and a method of a trait, and when the
  function was used as a value (`run(fail)`).
- A failed check, such as an index out of bounds or an overflow, is reported at its own line only.
- In an accessor that gives a place, a panic of either kind is reported only at the line that says `value[i]` (§4.6).

**Stack traces.** In a dev build, the calls that led to a panic of either kind follow its message, unless there is only one:
```
panic at main.aster:11: no players
  in std/core/option.aster:26
called from:
  main.aster:11  best_player
  main.aster:15  report
  main.aster:22  main
```
- The first line is the place that the message names. A function that called itself is there once, with how many times.
- The program starts the `aster` that built it to find the functions and lines. Without that, or on macOS without the build's
  cache, which has the debug information there, it prints only the message.
- A release build prints no trace and has nothing for it. Setting `ASTER_TRACE=0` turns it off.
- The trace is for people to read. Its format may change.

### 5.4 `todo()`
`todo()`, or `todo(msg: str)`, stands for code that is still to be written, so that the rest of the program can be built and tested:
```rust
fn parse_token(raw: str) -> Result<i64, AuthError> {
    return todo("parse the header")
}
```
- It has whatever type is expected where it stands. Where none is known, as in `let x = todo()`, it is an error. As a statement it
  has no value.
- Reaching it is a panic at its own line: `not yet implemented`, or `not yet implemented: parse the header`.
- In a dev build and in `aster check`, each one is a warning that says what type is expected there, for the packages of the project.
- A release build rejects every `todo()` of the program and its packages, and says what type is expected there.
- A function or variable named `todo` hides it.

### 5.5 Unused results

A `Result` or an `Option` may say that something failed, so an expression statement whose value is one of them is an error:
```rust
file.write(data)          // error: this Result<usize, fs.Error> is not used
file.write(data)?         // passes the failure on
_ = file.write(data)      // ignores it
```
- `_ = expr` evaluates `expr` and drops what it gives right away. A move-only variable is moved, as by
  `let x = expr`. `_` is not a name: it cannot be read, and `let _`, `var _` and `const _` are errors.
- The rule is the same for every function, with nothing to write where it is declared. Values of all other types can be left unused.
- It also holds for the statement of a `match` arm, for what `?` gives (an `Option` inside a `Result`, say), and for a closure
  `|x| expr` that is expected to return `unit`. Ignoring the value there takes a block: `|x| { _ = expr }`.
- In generic code, a value whose type is a type parameter is not checked, whatever the parameter stands for.
- A value of a `@linear` type can be neither left unused nor given to `_` (§4.8).

---

## 6. Generics & Flat Traits

### 6.1 Flat Traits
A trait declares method signatures only:
```sway
trait Ord {
    fn cmp(self, other: Self) -> i32
}

trait Default {
    fn default() -> Self
}

trait Drop {
    fn drop(inout self)
}
```
- No associated types, no default method bodies, no supertraits, no blanket impls.
- **Static trait methods:** A trait method may omit `self` (such as `fn default() -> Self` or `fn from_str(s: str) -> Option<Self>`). It is called on a type parameter as `T.default()` in generic code, on a concrete type as `Point.default()`, `i32.default()`, or `Box<i32>.default()`, and as `Self.default()` inside an impl block. Static trait methods live in the trait's witness table alongside instance methods.
- **Coherence:** `impl Trait for Type` is allowed only in the package that defines `Type` **or** the one that defines
  `Trait` (Rust's rule). A built-in type such as `i64` or `str` belongs to no package, so only the trait's package can
  implement a trait for it. Imports have no cycles, so two packages can never both implement one trait for one type.
- A trait of another package is named with its package: `impl core.Display for Point`, `fn f<T: core.Ord>`.
- The parameters of a method in an impl have the types, modes and names that the trait gives them. An impl may write `_` for
  one that it ignores (§4.3, Argument names).
- A method may have type parameters of its own (`fn push<T: Display>(inout self, v: T)`), except in a trait impl. On a
  generic type they come after the type's, and their names must differ from its: `impl<T> Mutex<T> { fn lock<R>(...) }`.
- Calling a trait's method on a value (`p.show()`) or a static trait method on a type (`Point.default()`) needs its impl in sight: in the package of the call, the package of the
  type, `std/core`, or a package that the calling one imports. So an impl that the trait's package has for a type of
  another package, or for a built-in type, can be called this way only where the trait's package is imported, as Rust
  asks for the trait to be in scope. What the imported packages import makes no difference. Generic functions are not
  affected: a bound names its trait.
- A type may implement two traits that have a method of the same name. Calling it on a value of that type (`p.show()`) or as a static method on the type (`Point.make()`) is an
  error that names both traits, unless the type has a method of its own with that name, which comes first. To choose a trait,
  call the method where only that trait is known: in a function with the bound `T: Named`. Operators and generic
  functions are not affected, since each asks for one trait.

**Structural traits.** A struct or enum has `Eq`, `Hash`, `Clone` and `core.Display` by itself when everything it holds has
them. There is nothing to write:

```sway
struct Point { x: i32, y: i32 }
enum Shape { Dot, Circle(i32), Path(Point) }

p == q                          // every field, or the same variant and its payload
let r = p.clone()               // Clone never makes a copy by itself: only `@copy` does that
points.insert(sink p, "here")   // Eq and Hash make it a Map key
io.println(r)                   // Point { x: 1, y: 2 }
io.println(Shape.Circle(3))     // Shape.Circle(3), and Shape.Dot
```

- **A written impl comes first**, one trait at a time. A type with a password in it writes its own `Display`, and a struct that
  holds it prints what that says. On a generic type a written impl stands for the whole type, even if it is for one instance.
- **`Hash` needs the `Eq` that comes by itself.** Equal values must have equal hashes, so a type with an `Eq` of its own has no
  `Hash` until it writes one.
- **A type with an `impl Drop` of its own gets none of them.** It owns something that the compiler cannot see in its fields,
  such as an open file, so its package decides what a copy or a comparison means. A type that only holds things to drop,
  such as a `str`, is not affected.
- **Callables and pointers have none of them**, so a type that holds an `fn`, an `inout fn`, a `sink fn`, an `extern "C" fn` or
  a `Ptr` writes the ones that it needs. What a callable holds cannot be compared or copied, and `==` on two pointers
  compares the addresses, not what is there.
- **On a generic type**, each type parameter needs the trait (`Eq + Hash` for `Hash`), whether or not a field uses it.
- **A type that leads back to itself** (`struct Node { children: vec.Vec<Node> }`) has none of them where the answer would
  depend on itself. Writing the impl for one type of the circle settles it for the others.
- A type without a trait is still a valid type. Only using the trait is an error, which names the field or type argument in
  the way: `its field "x" of type f64 does not implement Hash`.
- The type's package works this out and its interface says so, including for private fields: adding a field without `Hash`
  to a `pub` type is a change to what the package offers.

**`Display`** (`fn write(self, inout b: Builder)`, in `std/core`) is how a value writes itself as text for people to read.
`std/core` implements it, in Aster, for the number types, `bool`, `str`, `Option` (`Some(3)`, `None`) and `Result` (`Ok(3)`,
`Err(e)`), and `std/vec` and `std/map` for `Vec` (`[1, 2]`) and `Map` (`{a: 1}`). `Builder.push` and `io.print`/`println` take any `T: Display`, so `io.println(p)` prints a `Point`. The
form that comes by itself looks like the literal that makes the value, except that text is not quoted. `core.push_syntax` adds the
text around and between parts, such as `[` and `, `, and `test.eq` uses it to find the parts that differ.

**`Encode`** (`fn encode(self, out: inout fn(sink Event))`, in `std/core`) is how a value says what it is made of, so that a
library can write it in a format of its own, as `json.encode(v)` does. A type asks for it with an impl that has no methods, and the
compiler writes the method:

```sway
struct Conf { host: str, port: u16 }
impl core.Encode for Conf {}

io.println(json.encode(Conf { host: "a", port: 80 }))   // {"host":"a","port":80}
```

- **It has to be asked for**, unlike the four above: it tells all fields, private ones as well, to whoever calls it, and once a
  value is saved or sent, the names of its fields are a format that others rely on.
- `encode` calls `out` with one `core.Event` after another: here `Begin("Conf")`, `Field("host")`, `Text("a")`, `Field("port")`,
  `Uint(80)`, `End`. A variant without a payload is its name as a `Text`, and one with a payload is a value with that one part:
  `Shape.Circle(3)` is `{"Circle":3}` in JSON.
- Everything that the type holds needs `Encode`. If something lacks it, the impl is an error that names it. The number types, `bool`, `str`,
  `Vec` and a `Map` with `str` keys have it, `Option` is its value or `Event.None`, and `Result` is an enum like any other.
- It is an impl like one with a method, so a type may lead back to itself or have an `impl Drop`. A generic type says what it
  needs: `impl<T: core.Encode> core.Encode for Pair<T> {}`.
- To leave out a field or to give it another name, write the method. `self.host.encode(inout out)` encodes a part.
- An impl without methods means this for `core.Encode` and `core.Decode` only. For any other trait it is an error, unless the trait has none.

**`Decode`** (in `std/core`) is the way back: it makes a value from the events that `Encode` tells, so `json.Decoder<Conf>.decode(text)`
reads what `json.encode` writes. It is asked for in the same way, and the compiler writes the method from the same fields, so the two
agree after one is added or renamed:

```sway
trait Decode {
    fn decode(sink first: Event, next: inout fn() -> Result<Event, DecodeError>) -> Result<Self, DecodeError>
}

struct Conf { host: str, port: u16 = 80, proxy: Option<str> }
impl core.Decode for Conf {}

let c = json.Decoder<Conf>.decode("{\"host\":\"a\"}")?   // Conf { host: a, port: 80, proxy: None }
```

- `first` is the first event of the value, and each call of `next` gives one more. `decode` takes all events of its value and none after them.
- **Fields may be in any order.** A field that the type does not have is skipped, and if one is there twice, the last counts. One that is
  missing is its default if it has one (§3.3), `None` if its type is written as an `Option`, and otherwise an error.
- **Values have to fit.** An integer out of range is an error, and so is a number with a fraction for an integer. A float takes an integer too.
  An array `[T; N]` needs a list of exactly `N`.
- A format may leave out what its text does not say: the name in `Begin` may be empty and the number in `List` may be 0.
- After an error, the parts that were read are dropped. So a `@linear` type cannot have the compiler write its `Decode`.
- Everything that the type holds needs `Decode`; the types of `std` with `Encode` have it. A generic type says what it needs:
  `impl<T: core.Decode> core.Decode for Pair<T> {}`.
- It fills private fields, and does not call a function of the type that checks them. A type with rules for its values writes the method,
  with `core.Fields` or `core.read_variant`, as `std/core/decode.aster` shows.

**`Ord`** (`fn cmp(self, other: Self) -> i32`, in `std/core`) is the order of a type's values, and what `<`, `<=`, `>` and `>=`
call: `a < b` is `a.cmp(b) < 0`, and so on. Nothing has it by itself, since fields do not say which of them comes first:

```sway
impl core.Ord for Version {
    fn cmp(self, other: Self) -> i32 {
        if self.major != other.major { return self.major.cmp(other.major) }
        return self.minor.cmp(other.minor)
    }
}

fn less<T: core.Ord>(a: T, b: T) -> bool { return a < b }
```

- **The result's sign is the answer:** negative if `self` comes before `other`, 0 if neither comes first, positive if it
  comes after.
- **It is one order for all values.** `a.cmp(b)` and `b.cmp(a)` have opposite signs or are both 0, and if `a` comes before `b`
  and `b` before `c`, then `a` comes before `c`.
- **It agrees with `Eq`** if the type has both: `a.cmp(b)` is 0 exactly when `a == b`. So a type ordered by some of its fields
  compares the others last, or writes an `Eq` that leaves them out too. The compiler checks none of this.
- **The operators mean this trait only**, also in a package that does not import `std/core`. Another trait named `Ord` is a
  trait like any other.
- **Integers, `bool` and `str` have it; floats do not**, because `NaN` has no place in an order. The operators compare numbers
  directly, without `cmp`, so floats still have all four, but not in generic code that asks for `core.Ord`.

> **Implementation note:** `Drop`, `Eq`, `Clone`, `Hash` and `Sendable` are known to the compiler. `Display`, `Encode`, `Decode` and `Ord`
> are ordinary traits in `std/core`; the compiler writes the impls of `Display`, and those of `Encode` and `Decode` that have no methods, and calls `Ord` for the ordering operators.

**`Hash`** (`fn hash(self) -> u64`) is what `Map` keys need, with `Eq`. Integers, `bool`, `str` and `unit` have it; floats do not, because
`NaN` is not equal to itself. Hashes depend on a random seed chosen when the program starts, so that someone who picks a
program's keys cannot make them collide on purpose: text is hashed with SipHash-1-3, numbers with a seeded mixing function.
A hash must therefore not be saved or sent to another program.

**Several bounds** (`fn f<K: Eq + Hash>`, `impl<K: Eq + Hash, V> Map<K, V>`) are allowed on functions and impl blocks. A
generic function receives, for each type parameter, its descriptor and one witness table per bound. A method called on
the type parameter must belong to exactly one of its bounds.

### 6.2 Witness-Table Polymorphism
Generic code is checked once against its bounds and compiled once, in the package that declares it (D3 in
[PRINCIPLES.md](docs/PRINCIPLES.md)). A dev build copies nothing per type argument. A release build makes a version of
the compiled body for each type it is used with (§8.2), which changes how fast a program runs and nothing else: one body is
checked, and errors never depend on a type argument.
- **Generic functions** receive, for each type parameter, its descriptor and one witness table per bound.
- **Generic structs and enums** are types like any other once applied: `Vec<i32>` is a concrete C `struct` in every package
  that names it. Their methods are generic functions over the impl block's type parameters, so `impl<T: Eq> Vec<T>` is
  checked once, and `Vec<R>.contains` exists only where `R: Eq` (the call site checks the bound, never the body). An error
  in a generic method is reported when its package is checked, whether or not anything uses it.
- **Generic code** may use instances of its type parameters: `fn f<T: Clone>(v: Vec<T>) -> Vec<T>`, `Option<T>`, or
  `G<Option<T>>` inside `G<T>`'s own method, which needs no copy per level.
- `Drop` for a generic struct cannot have bounds: every instance is dropped the same way.
- **Structural traits** (§6.1) are impls like the written ones: type-checking adds them, and those of a generic type are
  compiled like any generic method.

### 6.3 `Sendable`
A type is `Sendable` if its values may be used from another thread (D16): moved to it, or read by several at once. It is a
built-in trait with no methods, which the compiler works out:

| Type | `Sendable` |
| :--- | :--- |
| Numbers, `bool`, `str`, `extern "C" fn` | Yes |
| `Ptr<T>`, `Ptr<unit>` included | No |
| A struct or enum, `@copy` or not | If everything in it is, or if its package promises it (below) |
| `Slice<T>` | If `T` is |
| A type parameter `T` | If it has the bound: `T: Sendable` |
| `fn`, `inout fn`, `sink fn` | If written `@sendable` (§3.5) |

It is required where a value gets to another thread: by `thread.spawn`, by a package's functions that run a closure on
another thread, and by `Shared<T>.new`, `Mutex<T>.new` and `Receiver<T>.new`. In `std/sync` only these constructors ask for
it. If a `Shared<T>` exists, its `T` was checked, so `fn f<T>(s: sync.Shared<T>)` needs no bound.

One marker is enough for what Rust splits into `Send` and `Sync`. A type that is not safe to read while it changes says so
with `inout self`, and exclusivity (§4.4) then keeps other readers out.

**Promises.** The compiler cannot check a type whose safety is in C code or behind a `Ptr`, such as a mutex. Its package
promises it, with the reason:

```sway
@because("value is only reached inside lock, which holds the mutex")
unsafe impl<T> Sendable for Mutex<T> {}
```

- It must be `unsafe` and give a reason. A wrong one makes a data race possible in safe code.
- One that the compiler can work out itself is an error, so the ones that remain mean something.
- Only the package that declares the type can make it. An external package needs `"unsafe"` under `[allow]` for it (§7.1), and
  the error prints the reason.
- It may ask for `Sendable` arguments, `unsafe impl<T: Sendable> Sendable for Own<T> {}`, and for nothing else.
- Often none is needed: build on `Mutex`, `Atomic` or `core.Own<T>` (§3.6) instead of `Ptr<T>`.

**Types that stay on their thread.** A window, or a C library's handle, may only be used on the thread that made it. If it
is kept as a pointer, it already is not `Sendable`. If it is kept as a number, a `thread.Bound` field says so. Such a type can be
used, stored and captured by callbacks freely on its own thread. `Bound.new()` panics in a task, since a task that waits may
go on on another thread (§10.3).

> **Implementation note:** `Sendable` has no witness table. As a bound it is a flag that only the checker sees, so it costs
> nothing at run time, and a `.iface` file says why each `pub` type is not `Sendable`.

---

## 7. Packages & Separate Compilation

- A **package** is a directory of `.aster` files.
- Imports form a **strictly acyclic DAG** (`import "std/io"`). Cyclic imports are a compile error.
- Every package depends on `std/core`, whose `Option` and `Result` it sees without importing it (§3.2).
- Items are package-private by default; `pub` exports them.
- What a package exports can use only its `pub` types and traits: in the `pub` fields of a `pub` struct, the payloads of a `pub`
  enum, the signatures of `pub` functions and methods and of a `pub` trait's methods, and the type of a `pub const`. To hide what
  a type is made of, make the type `pub` and its fields private: other packages can then hold and pass its values, but not look inside.
- Compiling a package produces three artifacts in the build cache:
  1. **`pkg.iface`** — binary/JSON summary of `pub` structs, enums, traits, and function signatures. A `pub` generic struct or
     enum is written as the source of its declaration and the signatures of its impl blocks, without method bodies. The impls
     that the compiler added (§6.1) are marked, with their bounds if the type is generic, and a type that lacks one of
     those traits says why. Importers use these answers and do not work them out again.
  2. **`pkg.h`** — generated C11 header declaring the package's exported types, traits, and function prototypes.
  3. **`pkg.c` → `pkg.o`** — compiled object file.
- Modifying a function body only recompiles that package's `.c` → `.o` and re-links; dependent packages are not re-parsed
  or re-typechecked. This holds for the methods of generic types too, which are compiled only where they are declared.
  The exception is a function that gets its first `panic(msg)` or loses its last one: its calls pass the line they are at
  (§5.3, §8.3), so the packages that can call it are rebuilt.

**Type identity.** A type is identified by its declaring package and name: `a.Pt` and `b.Pt` are unrelated, and so are
`Slice<a.Pt>` and `Slice<b.Pt>`. The same holds for traits. A `.iface` file writes its own package's types bare and every
other type qualified (`pkg/path.Name`). A package may expose types of its dependencies in its signatures; importers do not
need to import those packages unless they name the types.

**What a change rebuilds.** A package sees the interfaces and headers of the packages it imports, of those that these
mention, and so on, and it is rebuilt when one of them changes. A `.iface` file lists the packages that it and its header
mention: in a signature, a field (also a private one, since importers need the size), a bound, an impl or the source of a
generic type, and in a release build in what its generic functions call (§8.2). So a new `pub fn` in a package rebuilds
what imports it, and the packages above those only if a type of that package can reach them. Neither the checker nor the
C compiler is given any other interface or header, so nothing can be used that a rebuild would miss. A header defines only
the types that its declarations need, and a type that only function bodies use is defined in the `.c` file: changing it
rebuilds nothing else.

### 7.1 External packages (`aster.pkg`)

A project's root may hold a declarative `aster.pkg` (D15). It names external packages, imported as `@org/name`:

```toml
name = "myapp"

[deps]
"@alice/json"  = { url = "https://example.com/json-1.2.0.tar.gz" }
"@bob/csv"     = { git = "https://example.com/csv.git", tag = "v1.0.0" }
"@carol/tasks" = { git = "https://example.com/tasks.git", tag = "v0.3.0" }

[allow]
"@bob/csv"     = ["std/fs"]
"@carol/tasks" = ["unsafe"]
```

- An import is `std/<name>`, `@org/name` (or `@org/name/subpkg`), or a path relative to the project root. A path has no empty,
  `.` or `..` part.
- `aster fetch` downloads `git` and `url` dependencies and pins each by SHA-256 in `aster.lock`; `aster vendor` copies the locked
  sources into `vendor/`. The hash covers every file, and the target of every symlink. Aster drops anything named `.git`,
  `.aster-cache` or `.DS_Store`, and the links in a `url` archive. `build` and `check` never use the network, and no dependency
  can run code during a build.
- An external package, direct or indirect, may use only what the **root** `aster.pkg` lists for it under `[allow]`. Anything else
  is an error, which gives the line to add. An entry is one of:
  - `"unsafe"`: `unsafe`, `extern "C"`, companion `.c` files, `link` and `unsafe impl Sendable` (§6.3).
  - A restricted package that it imports, or one above it. `std/fs` and `std/os` are restricted, and so is any package that its
    own project lists in `restricted`. All others need no entry. A line for `"@org/name"` is also about its subpackages.
- `restricted = ["@org/name"]` names packages of this project that other projects' dependencies may import only if `[allow]`
  there says so. An entry covers the packages below it. It is meant for packages that reach outside the program, to files,
  other programs or the network, so that the lines under `[allow]` stay short and worth reading.
- `[allow]` is about what a package's own code uses. It does not follow what goes through others: a package that may use
  `std/fs` can offer files to one that may not. And one that has `"unsafe"`, or can start programs with `std/os`, can do what
  the program can.
- An external package can import `std` packages and `@org/name` ones, but none of the project by its path.
- `link` names the C libraries that the project's packages call. A dependency names its libraries in its own `aster.pkg`.
  Programs that import it link them too. An entry can also specify the headers of an installed library (§7.2).
  - `link = ["sqlite3", "openssl"]` names installed libraries. Aster asks `pkg-config` how to compile the generated wrappers
    and companion C files and to link the program. If `pkg-config` is not installed, Aster reads the library's `.pc` file
    itself, from `$PKG_CONFIG_PATH`, then from `$PKG_CONFIG_LIBDIR` or, if that is not set, the `lib` and `share`
    directories of `/usr/local`, `/usr` and, on macOS, `/opt/homebrew`. If nothing describes the library, Aster tries
    `-l<name>` for unversioned libraries. When a build fails and the linker cannot find such a library, the error names it.
  - `link = ["openssl >= 3.0, < 4"]` limits the version. Either bound may be omitted. The build fails if the library cannot
    be resolved within those bounds. `aster.lock` does not pin installed libraries.
  - `link = [{ name = "rx", path = "native" }]` names a library that comes with the package, ready-built, so that whoever
    imports it need not have it or the language it is written in. `path` is a directory beside `aster.pkg` that holds a
    static library for each platform: `native/darwin-arm64/librx.a`, `native/linux-amd64/librx.a` and so on. The build fails
    on a platform that has none, and if two packages bring different libraries of one name. For a dependency,
    `aster.lock` pins these files with the rest of its contents, and the error about `[allow]` says that it contains one. Such
    a library has no version limits and no `headers`: its header goes beside the `.aster` files.
- `std/*`, the runtime and locked dependencies are cached for the whole machine in `~/.cache/aster/` on Linux and
  `~/Library/Caches/aster/` on macOS (`$ASTER_CACHE_DIR` overrides it).
- `$ASTER_HOME` is the toolchain's home (default `~/.aster`). `install.sh` puts each installation under `$ASTER_HOME/versions/`.
  The directory is named for the version, with a suffix if that version's directory already exists. It holds `bin/aster`,
  `std/`, `runtime/` and the `templates/` of `aster init`. `$ASTER_HOME/bin/aster` is a symbolic link to the installation in use.
- The compiler looks for `std/`, the runtime and the templates in `$ASTER_HOME`, the working directory and its parents, the
  source file's directory and its parents, and beside its own binary or in the folder above it, once links are followed. So an
  installed compiler finds those of its own version. They are copied to `<cache>/toolchain/<hash>/` when something is compiled
  with them (§8.5), and copied again if that copy is missing or its contents have changed.

### 7.2 Calling C

```rust
extern "C" fn sqlite3_open(path: str, out: Ptr<Ptr<unit>>) -> i32
```

An ordinary `extern "C"` function needs a C prototype. Use `f(void)` for a function with no arguments. In C11, `f()`
leaves the arguments unspecified. Aster checks the function's type in the generated wrapper, including declarations
from system headers where the C compiler may suppress warnings.

For each installed library named by a string, Aster looks for `name.h` and `name/name.h`, also trying the shorter name after
removing a leading `lib`. To override one library, use an inline table in `aster.pkg` before `[deps]`.

```toml
link = [
    "sqlite3",
    { name = "openssl >= 3.0", headers = ["openssl/crypto.h", "openssl/ssl.h"] },
]
```

Here Aster still discovers `sqlite3.h` automatically. The table requires a `name` with the same optional version bounds
as a string entry and a nonempty `headers` list. Aster includes those installed headers in order and skips guessing for
that library. Paths are relative to the C compiler's include directories.

`extern "C"` is about how a function is called, not what it is written in. A static library from Rust (`#[no_mangle] extern "C"`,
`crate-type = ["staticlib"]`), Zig (`export fn`), C++ (`extern "C"`) or Go (`//export`, `-buildmode=c-archive`) is called in the
same way. Its header can sit beside the `.aster` files. A C++ library that uses the C++ runtime needs that linked too:
`link = [{ name = "rx", path = "native" }, "c++"]`. The name `"c++"` stands for the platform's own runtime, which is
`libstdc++` on Linux and `libc++` on macOS.

When generating C wrappers, Aster also includes standard C headers and every `.h` file directly in the package directory.
For companion C code, declare the function in a header beside the `.c` file and include that header in the `.c` file
so the compiler checks the definition too. Keep private headers in a subdirectory. Native companion C code can include
`runtime.h` with quotes or angle brackets.

- Aster generates a C wrapper that takes the Aster types and calls the function declared in the header. Clang and GCC
  reject wrong argument counts, many narrowing conversions and incompatible pointer types. The build does not verify
  that a linked binary matches its headers. Calls still require `unsafe`.
- `extern "C" fn(A) -> R` is a C function pointer, for callbacks that C takes or returns and for fields. It holds the
  address of a function and nothing else, so it is `@copy`, can be compared with `==`, and is `Sendable`. Its parameters
  and result are numbers, `bool`, `Ptr<T>` or another `extern "C" fn`, with no modes. The name of an Aster function with
  that signature becomes one where the type is expected (`signal(2, on_int)`); a closure or another callable cannot, as
  C would have nowhere to keep what it holds. Calling one is `unsafe`, like any call into C, and a closure can wrap it:
  `[p] |x| { unsafe { return p(x) } }`.
- The C compiler checks these pointers against the header, including parameter counts, parameter types and result types.
  An old-style C function pointer such as `int (*)()` can match multiple signatures, and system headers can suppress the
  missing-prototype warning. This applies to callbacks passed in or returned. Use fully prototyped callback types or a
  companion C adapter, including when a C signature uses types Aster cannot express, such as a callback taking
  `const void*`.
- A variadic function or a macro can be declared with the arguments it is called with. C applies its usual variadic
  argument promotions, and the prototype checks the fixed arguments. Macro expansions are checked as C expressions.
  A macro alias can hide an unprototyped function, and system-header macros can suppress conversion diagnostics.
  Use a fully prototyped C adapter when a macro requires stronger checks or when the types of arguments passed
  through `...` depend on a format string or another value.
- `str` is passed as a `const char*`, which is good for the call. C that keeps text for longer has to copy it, since the
  text can be in the `str` itself (§3.2) and moves with it. Nonempty, non-generic `@copy` structs with primitive fields (numbers, `bool` and
  `Ptr<unit>`) can be passed and returned by value. The C wrapper copies fields by name between the Aster struct and a C
  type of the same name. The C compiler handles field order, padding and alignment, and diagnoses missing fields and
  incompatible conversions. Extra C fields are zero-initialized when passing a value and ignored when returning one.
  The caller is responsible for ensuring that omitted fields can safely be zero.
- For pointers to C structs, use an empty Aster struct as an opaque handle or a companion C adapter. Nested structs,
  enums, `Slice` and generic structs by value require a C adapter.
- With ordinary pointer and integer conversions the checks permit differences in signedness and `const`. They also
  leave the target types of `Ptr<unit>`, pointers to pointers and pointers to 64-bit integers or `isize`/`usize` unchecked.
  Function pointers passed through those unchecked pointer types can bypass signature validation.
- A package rebuilds when a file included by its wrappers or companion C files changes. Aster controls the compiler's
  ordinary make dependency flags. If dependency data is missing or unreliable, including when a library directly
  forwards dependency flags to the preprocessor, the affected compilation is reusable only within the current build.
  Generated Aster headers retain their timestamps when their contents stay the same,
  so changing a dependency's implementation alone does not force recompilation. Programs that link installed libraries
  relink on every build. `aster check` and the language server do not read C headers.
- Dependency tracking records the files actually included. If an installed header is added or an include search
  directory changes so an existing include would resolve to a different file, do a clean build. Clear the project's
  `.aster-cache/` and the shared Aster cache's `build/` directory for affected locked dependencies. The shared cache
  is `$ASTER_CACHE_DIR` or the platform's user cache directory under `aster/`. Locked dependency sources in its
  `src/` directory can remain.
- The `aster_` prefix is reserved for native Aster C backends (§8). Extern declarations using this prefix call the
  native ABI directly, with Aster-specific types and parameter modes, and bypass foreign header checks. Use other names
  for ordinary C functions. A backend may call its functions `aster_<package>_<function>`: the compiler names an Aster
  function `aster_<package>_F_<function>`, so the two never clash. Public native externs export their native signature
  to importing packages. Calls to native backends still require `unsafe`, including imported calls.
- A `str` reaches a native backend as an `AsterStr`. What the struct holds is not part of the ABI and can change with any
  version of Aster: a backend reads the text through functions of `runtime.h`, never through its fields.

  | Function | |
  | :--- | :--- |
  | `aster_str_len(&s)`, `aster_str_ptr(&s)` | The length in bytes, and the bytes, for as long as the variable `s` keeps its value and its place: a function that takes `s` as a parameter cannot return them |
  | `aster_cstr(s)` | The text of the variable `s` as a C string, for as long as `aster_str_ptr(&s)` lasts, or `NULL` if it holds a zero byte |
  | `aster_str_from_bytes(p, n)` | New text: a copy of `n` bytes |
  | `aster_str_lit(p, n)` | Text that is never freed, such as a C string literal |
  | `aster_str_retain(s)`, `aster_str_drop(&s)` | A copy to keep, and the end of one |

---

## 8. C11 Lowering, ABI & Runtime

### 8.1 Core Type Lowering

| Aster Type | C11 Representation |
| :--- | :--- |
| `i32`, `u64`, `bool`, `f64` | `int32_t`, `uint64_t`, `bool`, `double` |
| `unit` | `AsterUnit`, a `uint8_t`, wherever a value is stored; C's `void` as a function's return type |
| `[T; N]` | `typedef struct { T data[N]; } aster_Arr_<N>_<T>;` (or `struct { uint8_t _empty; }` when `N == 0`), guarded so every package header can emit it. |
| `Slice<T>` | `typedef struct { T* ptr; size_t len; } aster_Slice_<T>;`, one shared definition per element type, guarded so every package header can emit it (and `Option`/`Result` likewise). Generic code sees `aster_Slice_void`, the same layout with an untyped pointer. |
| `Ptr<T>` | `T*` (`void*` in generic code) |
| `Ptr<unit>` | `void*` |
| `struct Point { x: f64, y: f64 }` | `typedef struct { double x; double y; } pkg_Point;` |
| `enum Res { Ok(i32), Err(u8) }` | `typedef struct { uint32_t tag; union { int32_t Ok; uint8_t Err; }; } pkg_Res;` |
| `let x: T` param | `const T* x` (or `T x` if `@copy` or `str`) |
| `inout x: T` param | `T* x` |
| `sink x: T` param | `T x` (or `T* x` moved into callee) |

### 8.2 Witness-Table ABI
Every type has a descriptor:
```c
struct AsterTypeInfo {
    size_t size;
    size_t align;
    void (*drop)(const AsterTypeInfo* self, void* value); // NULL: nothing to drop
    const AsterLayout* layout;  // a generic struct or enum instance: its type arguments and the offsets of its parts
};
```
Descriptors of concrete types are `static const`. Generic code computes those of the instances it uses, such as
`Option<T>` or `Entry<K, V>`, when the function starts, from its type parameters' descriptors and C's layout rules.

Every trait emits a witness struct; each method takes the table it is called through first, so that a table built at run
time (`Clone` for `Entry<K, V>` inside generic code) can carry the descriptors and tables its impl needs:
```c
typedef struct {
    const AsterWitnessCtx* ctx;  // NULL, or for a table built at run time, what follows it
    int32_t (*m_cmp)(const void* w, const void* self, const void* other);
} Ord_Witness;
```
A generic function `fn min<T: Ord>(a: T, b: T) -> T` receives a descriptor and a witness table per type parameter, and
returns an opaque value through a buffer its caller provides (`out_ret`, of the descriptor's size):
```c
void pkg_min(const AsterTypeInfo* ti_T, const Ord_Witness* w_T_Ord, void* out_ret, const void* a, const void* b);
```
Inside generic code, a value whose layout depends on a type parameter is a pointer to its bytes. A variant that a
generic function returns (`return Option.Some(x)`) is built directly in `out_ret`. A `match` on such a value reads its
tag and payload where they are if no arm can change it: a temporary, or a place rooted in a `let` or in a parameter
that is not `inout`. Any other scrutinee is copied first. A method of a concrete
instance, such as `Vec<i32>.push`, is called through a small wrapper with the instance's C types, which passes the
descriptors to the one compiled body.

**Versions per type.** A release build also makes a version of a generic function for each type that a package uses it with,
directly or through another generic function. A version is a small function that calls the body, always inlined, with the
type's descriptor and witness tables as constants, and with the versions of the generic functions that the body calls:
```c
static void V_sort_i64(const AsterTypeInfo* ti_T, const Ord_Witness* w_T_Ord, Vec* v) {
    pkg_sort_body(..., V_quick_i64, &TI_i64, &WI_i64_Ord, v);
}
```
That includes those of other packages that it calls with a type of its own, as the methods of a `Map` call those of
`Vec<u64>`. The C compiler makes of it the code of a function written for that type. An interface lists, in release
builds, which generic functions each one calls and with which types, so that a package can make versions of what it only
reaches through others. The shared version is called where there can be none: for a type or trait that is private to another package, and for a
function that calls itself with an ever larger type, after the first few.

### 8.3 Minimal Runtime (`runtime.h`, `core.c` and `trace.c`)
`runtime/` holds only the language ABI, safety checks and a few shared helpers (D13). `runtime.h` is included by every
generated `.c` file, and the C files are compiled once per toolchain (cached like a package) and linked in. A library's C code
lives as `*.c`/`*.h` files inside its own package directory, and is compiled and linked only when the package is imported.
So `std/sync/chan.c` is part of a program that imports `std/sync`, and external packages work the same way.
`runtime.h` has:
- `aster_panic(const char* msg, const char* file, int line)` → `fprintf` + `aster_abort(file, line)`
- `aster_panic_in(msg, file, line, in_file, in_line)`, for a `panic(msg)` that names the call as well (§5.3). The function
  it is in has two more parameters in C, the file and line of the call, as an accessor that gives a place has. Where no
  line of Aster calls it, they are `NULL` and 0.
- `aster_todo(msg, file, line)`, for a `todo()` (§5.4)
- `aster_abort(file, line)`, for the end of every panic. It is `abort()`, and a dev build, which defines `ASTER_TRACE`, prints
  the stack trace before that (§5.3). There, C's `main` first calls `aster_trace_with(aster, root)`, with the compiler's
  program and the project's directory. `trace.c` passes the addresses of the calls to `aster trace`, which is not for people
  to run.
- `aster_test_report_start()`, which `main` calls in a program of `aster test` only. The panics, values and texts of a test
  then also go to a file that `aster test` reads, for `--json` and to compare failures.
- `aster_bounds_check(size_t idx, size_t len, const char* file, int line)`
- `aster_add_i32(a, b, file, line)` and the like for every integer type, which panic on overflow (§3.1). They are C99 inline
  functions with one compiled copy in `core.c`: optimized code inlines them, and `-O0` code calls that copy, which makes a dev
  build faster to compile and to run than inlining them there does.
- `aster_alloc` / `aster_realloc` / `aster_free` (checked `malloc` wrappers), plus zero-initializing and copy/fill helpers used by `std/mem`
- The *parker* (`aster_park`, `aster_unpark`), which every wait goes through. A plain thread waits on a condition
  variable. A package that runs tasks registers a hook, which makes a task wait without holding its thread. The same wait
  lists therefore serve both (§10.3).

Library packages add, in their own C files:
- `std/thread`: `aster_thread_spawn_any` / `aster_thread_join_any` (`pthread`).
  `thread.spawn<T: Sendable>(sink f: @sendable sink fn() -> T) -> JoinHandle<T>` moves the closure to the new thread,
  which calls it (§3.5 and §6.3).
- The blocks behind `std/sync`'s handles: each starts with an atomic count of handles (`aster_handle_retain`,
  `aster_handle_release`). A mutex block adds whether it is held, by whom, and a list of waiters; a channel block a
  lock-free ring's `head`, `tail` and per-slot stamps (after Rust's bounded channel), and, under a lock taken only to
  wait or wake, lists of waiting receivers, senders and selects and the counts of senders and receivers. The values
  themselves live in memory the Aster code allocates with `Ptr<T>`, so one compiled body serves every `T` (D3).

Thread safety follows from ownership, call-site exclusivity (§4.4) and the compiler's `Sendable` checks (§6.3),
provided that underlying `unsafe` code is sound. `Sendable` adds no witness table or runtime check.

### 8.4 C11 Compiler Invocations
Every build prints which profile it used; `--timings` adds where the time went (Aster to C, C to objects, linking).
All C is compiled with `-std=c11 -fwrapv -fno-strict-aliasing`. Aster's operators check for overflow (§3.1); `-fwrapv` keeps
what the generated C computes besides them defined.

- **Dev build (default): fast to build.** The project's own packages are not optimized; std, locked dependencies and
  the runtime are compiled once per machine, cached, and optimized, so dev binaries do not run unoptimized std code.
  ```sh
  clang ... -O0 -g -DASTER_TRACE -c pkg.c -o pkg.o         # the project's packages
  clang ... -O2 -gline-tables-only -c std_core.c -o ...   # std, dependencies, runtime (gcc: -O2 -g1)
  clang *.o -lpthread -o app                              # skipped when nothing changed
  ```
- **Release build (`--release`): fast to run.** Each package compiles at `-O2` and makes versions of generic functions
  for the types it uses (§8.2). Small std helpers in package headers can be inlined by their callers.
  ```sh
  clang ... -O2 -c pkg.c -o pkg.o
  clang *.o -lpthread -o app
  ```
  Add `--lto` to `--release` for link-time optimization across packages. For example, with clang and lld:
  ```sh
  clang ... -O2 -flto=thin -c pkg.c -o pkg.o
  clang -O2 -flto=thin -fuse-ld=lld -Xlinker --thinlto-cache-dir=<cache>/lto *.o -lpthread -o app
  ```
  ThinLTO optimizes each package on its own core, and its cache keeps the code generated for every package whose
  inputs did not change, so a release rebuild costs about what the change costs. Apple's linker runs ThinLTO itself
  (`-Xlinker -cache_path_lto -Xlinker <cache>/lto`). Without an lld from clang's LLVM release or a newer one (an older lld cannot
  read clang's bitcode), clang falls back to full LTO (`-flto`), which re-optimizes the whole program on one core at
  every link; gcc uses its own LTO (`-flto=auto`).

### 8.5 Source Paths in Panics and Debug Information
**Panics** call every file by a name that says nothing about where it is, in C files and headers too. So a program does not
name directories of the machine that built it.

| Package | Name |
| :--- | :--- |
| The project's own | The path from the directory of `aster.pkg`: `app/main.aster:3` |
| A dependency, however it was obtained | `@org/pkg/file.aster:5` |
| `std/` and the runtime | `std/vec/vec.aster:102`, `std/core/core.c:34`, `runtime/runtime.h:340` |

Without an `aster.pkg`, names start where imports are looked up, and a file that is built on its own has just its name. A C
compiler without `-fmacro-prefix-map` (before gcc 8 and clang 10) leaves `__FILE__` in C files a path.

**Errors** of `aster check` and `aster build`, and **debug information** of a dev build, have to lead to the file itself, so
they have its path. A project's packages therefore recompile after the project has moved.

The objects of `std/`, the runtime and locked dependencies are shared by every project on the machine (§7.1), and do not
depend on where their sources were. They are compiled from a copy in the shared cache, in a directory named after its
contents. So gdb and lldb show the sources that were compiled, whatever has happened to a checkout since:

| Sources | Directory |
| :--- | :--- |
| `std/`, `runtime/` | `<cache>/toolchain/<hash>/` |
| A locked dependency | `<cache>/src/<sha256>/`, with the SHA-256 in `aster.lock` |

- **To work on `std/`** or to step through it, build with `--debug-std`. It compiles `std/`, dependencies and the runtime like
  the project's own packages: with `-O0 -g`, from where the files are, and into the project's own `.aster-cache`. Breakpoints
  in the checkout's files then work, and variables can be seen. Nothing is shared with other builds.
- **On another machine**, or once the cache is cleared, say where the sources are now: in an installed compiler of
  the same version, where `aster env` prints them, or in a checkout of that version:
  ```sh
  (gdb)  set substitute-path <cache>/toolchain/<hash> /path/to/aster
  (lldb) settings set target.source-map <cache>/toolchain/<hash> /path/to/aster
  ```
- C files that shared code reads from `std/` and the runtime count by their contents, not by path or time, when Aster
  decides what to recompile (§7.2).

---

## 9. v0.1 Go Compiler Pipeline

```
.aster files
   │
   ▼
1. Lexer & Pratt Parser       (internal/lexer, internal/parser -> flat slice-based AST)
   │
   ▼
2. Package Resolver           (DAG check, load dep .iface files)
   │
   ▼
3. Type & Trait Checker       (forward-only inference, flat trait lookup, structural traits)
   │
   ▼
4. Ownership & Drop Checker   (read-only/inout/sink parameters, call-site exclusivity, move states, drop schedule)
   │
   ▼
5. C11 Emitter                (emit pkg.iface + pkg.h + pkg.c)
   │
   ▼
6. C Compiler & Linker        (per-package .o cache -> final native binary)
```

---

## 10. Standard Library (v0.1)

The standard library is ordinary Aster code in `std/` and goes through the same package pipeline as user code. The compiler
does not special-case `std/*` import paths. See [std/README.md](std/README.md) for the full API.

| Package | Contents |
| :--- | :--- |
| `std/core` | `Option`, `Result` (its prelude), `Ord`, `min`, `max`, `swap`, `drop`, `split_at`, `Display`, `to_str`, `push_syntax`, `Encode`, `Decode`, `Builder`, `Own<T>` (§3.6). `Drop`, `Sendable`, `Eq`, `Clone` and `Hash` are compiler built-ins (§6.1). |
| `std/text` | Searching, trimming, splitting, joining, replacing and `format` over `str`; number parsing |
| `std/io` | `print`, `println`, `eprint`, `eprintln` for any `T: core.Display`, `flush`, `read_line`; the `Reader` and `Writer` traits |
| `std/mem` | `unsafe fn` allocation wrappers over `Ptr<unit>` and `Buffer`, an owned, bounds-checked byte buffer |
| `std/vec` | `Vec<T>`, a growable array that owns its elements, with a stable `sort` and `sort_by` |
| `std/map` | `Map<K, V>`, an insertion-ordered hash map (`Eq + Hash` keys) |
| `std/thread` | OS threads: `spawn<T: Sendable>(sink f: @sendable sink fn() -> T) -> JoinHandle<T>`; `Bound`, for types that stay on their thread (§6.3) |
| `std/sync` | `Mutex<T>`, `Shared<T>`, `Atomic` (an `i64`), channels as `Receiver<T>` and `Sender<T>`, and `select` (§10.1) |
| `std/time` | `Instant`, `SystemTime`, `Duration`, `sleep` |
| `std/os` | Arguments, environment, working directory, exit; running other programs with `Command`, also in the background |
| `std/fs` | Files, directories, links, temporary files, and paths |
| `std/json` | `Value`, `parse` and `pretty`: reading and writing JSON; `encode`, for any type with `core.Encode`, and `Decoder`, for any with `core.Decode` |
| `std/sha256` | SHA-256 of a text, at once or in parts |
| `std/test` | Test assertion helpers (`assert`, `eq`, `ne`, `fail`) and property tests (`check`) for `aster test` |

Two packages are official but not part of `std` or of this specification:
[`@aster/task`](https://github.com/dspaccapeli/aster-task) for tasks and fork-join, and
[`@aster/net`](https://github.com/dspaccapeli/aster-net) for TCP. A project adds them like any external package (§7.1). Their
repositories have their own versions and describe what they offer.

### 10.1 Sharing state across threads

A value moved into `thread.spawn` belongs to that thread alone. What threads share goes through `std/sync`, whose types
are *handles*: `clone()` gives another handle to the same mutex, value or channel, each handle is moved to its thread
with a `sink` capture like any value, and what they share is freed with the last handle. Nothing else is shared. What a closure takes
to another thread, what it returns from there and what a handle holds must be `Sendable` (§6.3), so safe code has no data
races as long as the `unsafe` code below it is right.

```sway
let total = sync.Mutex<i64>.new(0)
let t = total.clone()
let h = thread.spawn([sink t] || {
    t.lock(|n| { n += 1 })                 // the value is reached only inside lock's closure
    return 0
})
let jobs = sync.Receiver<Job>.new(64)      // a bounded channel
let tx = jobs.sender()
_ = tx.send(sink job)                       // waits while 64 are queued
jobs.each(|job| run(job))                  // until every sender is gone
```

- `Mutex<T>.lock<R>(self, f: inout fn(inout T) -> R) -> R` runs `f` with the lock held. `f` cannot keep the value
  (it is `inout`, §3.2), so no guard outlives the lock. Locking the same mutex again inside `f` panics rather than
  deadlocks. A panic aborts (D2), so there is no poisoning.
- `Shared<T>.read<R>(self, f: inout fn(T) -> R) -> R` reads a value nobody changes.
- `Atomic` holds an `i64`: `load`, `store`, `add` (returns the new value), `compare_exchange`.
- `Receiver<T>.new(capacity)` makes a channel; `sender()` adds a sender. `send(sink v: T) -> Option<T>` waits while the
  channel is full and gives `v` back, as `Some(v)`, if no receiver is left. `recv() -> Option<T>` waits for a value and
  is `None` once the channel has had a sender and all of them are gone; `each(f)` loops until then. Several receivers
  share one stream, each value going to one of them. The stream ends when the senders are dropped, or given to `close()`.
- Values still queued when the last handle goes are dropped.
- **Values that must be used up** (§4.8) can go through a channel, whose handles are then linear as well. A receiver ends with
  `drain_with(f)`, which gives `f` each value until the stream ends, and a sender with `close()`. So nothing is left in the queue. `thread.spawn` can
  take and return such values too, and the `JoinHandle` has to be joined. A `Mutex` or `Shared` cannot hold one: which handle is the last
  shows only when the program runs.

- `sync.select(body)` waits on several channels. `body` gets a `Select` and names the cases: `s.recv(rx, f)` takes a
  value from `rx` and runs `f` with it, `s.send(tx, f)` sends what `f` returns once `tx` has room, and
  `s.timeout(ms, f)` runs `f` if nothing came for `ms` milliseconds (`0` is a default). One case runs, then `select` returns `true`; it returns `false` once every channel it waits on has ended
  and it has no timeout. It runs `body` several times (to count the cases, try them, and try again after waking), so
  `body` should only call `s`'s methods. Each call tries a random case first, so no channel is starved.

```sway
while sync.select([jobs, quit, stop] |s| {
    s.recv(jobs, |job| run(job))
    s.recv(quit, [stop] |q| { stop = true })
    s.timeout(5000, || io.eprintln("idle"))
}) { if stop { break } }
```

### 10.2 Borrowing across threads

`thread.spawn` takes a `@linear sink fn`, which owns what it captures, because the thread may outlive the call. A function that runs
closures on other threads and returns only when they are done can take `@sendable inout fn()` instead, and then they may
borrow the caller's variables. The compiler checks their captures for `Sendable` (§6.3) and enforces exclusive access to
overlapping places (§4.4). Results come back through captured variables. That the function really waits is a promise of the
`unsafe` code below it.

`std` has no such function, but a package can. Say that `tasks.both(f: @sendable inout fn(), g: @sendable inout fn())` runs `f`
and `g` at the same time:

```sway
fn scale(inout s: Slice<f64>, k: f64) {
    if s.len() <= 4096 {
        for i in 0..s.len() { s[i] *= k }
        return
    }
    core.split_at(inout s, s.len() / 2, [k] |lo, hi| {  // two halves that can be changed at the same time
        tasks.both([lo, k] || scale(inout lo, k), [hi, k] || scale(inout hi, k))
    })
}
scale(inout v.as_slice(), 2.0)
```

- `core.split_at(inout s, mid, f)` runs `f` with `s[0..mid]` and `s[mid..]` as two `inout` slices. It is ordinary
  Aster over `s.as_ptr()`, and panics if `mid` is past the end.
- Two threads may read the same variable at once. That is safe because a value changes only through an `inout`
  argument or a `sink` capture, which the exclusivity rule keeps to one closure. A library type whose read-only (`self`) methods change memory
  through `Ptr` is not `Sendable`, so the closures cannot use it, unless its package promises that this is safe (§6.3).

### 10.3 Threads and tasks

`std/thread` starts OS threads. A package can also offer *tasks*: lightweight threads, many of which share one OS thread
(D12). For the language and `std`:

- Tasks and threads follow the same rules for closures (§3.5) and `Sendable` (§6.3), and share through the same `std/sync` types.
  So which one runs a piece of code is a choice made where it starts, not a kind of function (no `async`, P5).
- Waiting in `std/sync` or in `time.sleep` goes through the runtime's parker (§8.3): a task lets other tasks use its OS thread
  meanwhile, and a plain thread just waits.
- The C code of a package can wait through the parker too. A call that blocks without it holds the OS thread, also in a task:
  reading a file, `io.read_line`, or joining a `JoinHandle` of `std/thread`.
- A task that waited may go on on another thread. A value that must stay on one thread cannot be made in a task
  (`thread.Bound`, §6.3).

How tasks are scheduled, how large their stacks are and how they are started is up to the package.
