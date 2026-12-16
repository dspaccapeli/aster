package driver_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"aster-lang/internal/driver"
)

// Slice 15: generic code compiled once. A type parameter brings its descriptor and one witness table per bound.

// A function may bound a type parameter by several traits, also across packages, and a generic function may pass
// its own type parameter on to another bounded generic function.
func TestSeveralBoundsAndGenericCalls(t *testing.T) {
	_, build := writePkgs(t, map[string]string{
		"lib": `pub fn same<K: Eq + Hash>(a: K, b: K) -> bool { return a.eq(b) && a.hash() == b.hash() }
pub fn twice<T: Eq + Hash>(a: T, b: T) -> i32 {
    if same(a, b) { return 2 }
    return 1
}
`,
		"app": `import "lib"
@derive(Eq, Hash)
struct P { x: i32, name: str }
fn local<T: Hash + Eq>(a: T, b: T) -> i32 { return lib.twice(a, b) }
fn main() -> i32 {
    let p = P { x: 1, name: "a" }
    let q = P { x: 1, name: "b" }
    return local(3, 3) * 64 + local("x", "y") * 16 + lib.twice(p, q) * 4 + local(true, true)
}
`,
	})
	code, _, err := build()
	if err != nil {
		t.Fatal(err)
	}
	if code != 150 {
		t.Fatalf("exit %d, want 150", code)
	}
}

func TestBoundErrors(t *testing.T) {
	cases := []struct{ name, src, want string }{
		{"missing one of two bounds", `fn f<T: Eq + Hash>(x: T) {}
fn main() -> i32 { f(1.5)
 return 0 }`, `type f64 does not implement trait "Hash"`},
		{"passing a type parameter that lacks a bound", `fn f<T: Eq + Hash>(x: T) {}
fn g<T: Eq>(x: T) { f(x) }
fn main() -> i32 { return 0 }`, `type T does not implement trait "Hash"`},
		{"a method no bound has", `fn f<T: Eq + Hash>(x: T) -> bool { return x.nope() }
fn main() -> i32 { return 0 }`, `none of the traits bounding T has a method "nope"`},
		{"a method in two bounds", `trait A { fn go(self) -> i32 }
trait B { fn go(self) -> i32 }
fn f<T: A + B>(x: T) -> i32 { return x.go() }
fn main() -> i32 { return 0 }`, `method "go" of T is in both A and B`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := writeProject(t, map[string]string{"app/main.aster": tc.src + "\n"})
			err := driver.CheckProject(root, "app", packageOptions(t))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want an error with %q", err, tc.want)
			}
		})
	}
}

// Option<T> and Result<T, E> are values of generic code: built, matched, returned, propagated with ? and dropped
// through descriptors computed when the function starts.
const optionOfTProgram = `import "std/io"
import "std/string"
fn text(s: str) -> str { var b = string.Builder.new()
 b.push(s)
 return b.to_str() }
@derive(Debug)
struct Oops { code: i32, why: str }
fn first<T: Clone>(xs: Slice<T>) -> Option<T> {
    if xs.len() == 0 { return Option<T>.None }
    return Option.Some(xs[0].clone())
}
fn or<T: Clone>(o: Option<T>, d: T) -> T {
    match o {
        Option.Some(v) => { return v.clone() },
        Option.None => { return d.clone() },
    }
}
fn again<T: Clone>(xs: Slice<T>) -> Option<T> {
    let a = first(xs)?
    return Option.Some(a)
}
fn check<T>(sink x: T, ok: bool) -> Result<T, Oops> {
    if ok { return Result.Ok(x) }
    return Result.Err(Oops { code: 7, why: text("no") })
}
fn twice<T>(sink x: T) -> Result<T, Oops> {
    let y = check(sink x, true)?
    return check(sink y, false)
}
fn dropped<T>(sink x: T) {
    let o = Option<T>.Some(x)
    let n: Option<T> = Option<T>.None
}
fn main() -> i32 {
    let none: Slice<str> = []
    let words = [text("a"), text("b")]
    io.println(or(first(words), text("none")))
    io.println(or(first(none), text("none")))
    io.println_i32(or(again([7, 8]), 0))
    dropped(text("gone"))
    match twice(text("t")) {
        Result.Ok(v) => { io.println(v) },
        Result.Err(e) => { io.println(e.why) },
    }
    match check(5, true) {
        Result.Ok(v) => { return v },
        Result.Err(e) => { return e.code },
    }
}
`

func TestOptionAndResultOfT(t *testing.T) {
	code, out, errOut := buildProjectAndRun(t, optionOfTProgram)
	if code != 5 || out != "a\nnone\n7\nno\n" {
		t.Fatalf("exit %d, output %q, stderr %q", code, out, errOut)
	}
}

func TestOptionAndResultOfTUnderSanitizers(t *testing.T) {
	for _, san := range requireSanitizers(t) {
		code, out := runSanitized(t, sanitizedProgram(t, optionOfTProgram, san))
		if code != 5 || !strings.HasPrefix(out, "a\nnone\n7\nno\n") {
			t.Fatalf("%s: exit %d, output %q", san, code, out)
		}
	}
}

// The methods of generic structs are checked and compiled once (D3). Pair's layout depends on its type parameters, so
// generic code reaches its fields through offsets; Vec's and Map's do not. Generic functions take and return instances,
// a witness table for an instance of type parameters (Eq for Vec<T>, Clone for Entry<K, V> inside Map) is built at
// run time, and G<Option<T>> inside G<T>'s method needs no copy of the method per level.
const genericStructsProgram = `import "std/io"
import "std/vec"
import "std/map"
import "std/string"

fn text(s: str) -> str { var b = string.Builder.new()
 b.push(s)
 return b.to_str() }

// Its layout depends on A and B, so generic code reaches its fields through offsets.
struct Pair<A, B> { a: A, n: i32, b: B }

impl<A, B> Pair<A, B> {
    fn new(sink a: A, sink b: B) -> Pair<A, B> { return Pair<A, B> { a: a, n: 1, b: b } }
    fn count(self) -> i32 { return self.n }
    fn bump(inout self) { self.n += 1 }
    fn set_b(inout self, sink b: B) { self.b = b }
}
impl<A: Clone, B> Pair<A, B> {
    fn first(self) -> A { return self.a.clone() }
}
impl<A: Eq, B: Eq> Eq for Pair<A, B> {
    fn eq(self, other: Pair<A, B>) -> bool { return self.a.eq(other.a) && self.b.eq(other.b) && self.n == other.n }
}

fn total<T>(v: vec.Vec<T>) -> usize { return v.len() }
fn copied<T: Clone>(v: vec.Vec<T>) -> vec.Vec<T> { return v.clone() }
fn has<T: Eq>(vs: vec.Vec<vec.Vec<T>>, x: vec.Vec<T>) -> bool { return vs.contains(x) }
fn wrap<T>(sink x: T) -> Pair<T, str> { return Pair<T, str>.new(sink x, text("w")) }
fn same<T: Eq>(a: Pair<T, T>, b: Pair<T, T>) -> bool { return a.eq(b) }

// G<Option<T>> inside G<T>'s method: each call is one more level, with no copy of the method per level.
struct G<T> { depth: i32 }
impl<T> G<T> {
    fn deeper(self, n: i32) -> i32 {
        if n == 0 { return self.depth }
        let g = G<Option<T>> { depth: self.depth + 1 }
        return g.deeper(n - 1)
    }
}

fn main() -> i32 {
    var p = Pair<str, i32>.new(text("x"), 7)
    p.bump()
    p.set_b(9)
    io.println(p.first())
    io.println_i32(p.count())
    var q = Pair<str, i32>.new(text("x"), 9)
    if p.eq(q) { return 1 }
    q.bump()
    if !p.eq(q) { return 11 }

    var v = vec.Vec<str>.new()
    v.push(text("a"))
    v.push(text("b"))
    let w = copied(v)
    io.println_usize(total(w))

    var vs = vec.Vec<vec.Vec<i32>>.new()
    var one = vec.Vec<i32>.new()
    one.push(1)
    vs.push(one.clone())
    if !has(vs, one) { return 2 }
    one.push(2)
    if has(vs, one) { return 12 }

    var m = map.Map<str, i32>.new()
    m.insert(text("k"), 1)
    let m2 = m.clone()
    if !m.eq(m2) { return 3 }
    m["k"] += 1
    if m.eq(m2) { return 4 }

    let pw = wrap(5)
    io.println(pw.b)
    if !same(Pair<i32, i32>.new(1, 2), Pair<i32, i32>.new(1, 2)) { return 5 }

    let g = G<i32> { depth: 0 }
    io.println_i32(g.deeper(3))
    return 0
}
`

func TestGenericStructMethodsCompiledOnce(t *testing.T) {
	code, out, errOut := buildProjectAndRun(t, genericStructsProgram)
	if code != 0 || out != "x\n2\n2\nw\n3\n" {
		t.Fatalf("exit %d, output %q, stderr %q", code, out, errOut)
	}
}

func TestGenericStructMethodsCompiledOnceUnderSanitizers(t *testing.T) {
	for _, san := range requireSanitizers(t) {
		code, out := runSanitized(t, sanitizedProgram(t, genericStructsProgram, san))
		if code != 0 || !strings.HasPrefix(out, "x\n2\n2\nw\n3\n") {
			t.Fatalf("%s: exit %d, output %q", san, code, out)
		}
	}
}

// A generic method is checked where it is declared, whether or not anything uses it.
func TestGenericMethodCheckedWithoutUsers(t *testing.T) {
	root := writeProject(t, map[string]string{"lib/l.aster": `pub struct C<T> { v: T }
impl<T> C<T> { pub fn same(self) -> i32 { return self.v } }
`})
	err := driver.CheckProject(root, "lib", packageOptions(t))
	if err == nil || !strings.Contains(err.Error(), "l.aster:2:") {
		t.Fatalf("got %v, want an error in l.aster line 2", err)
	}
}

// Editing the body of a generic method recompiles only the package that declares it: the others call it, and its
// interface holds signatures only.
func TestEditingAGenericBodyRebuildsOnlyItsPackage(t *testing.T) {
	lib := `pub struct Box<T> { v: T, n: i32 }
impl<T> Box<T> {
    pub fn new(sink v: T) -> Box<T> { return Box<T> { v: v, n: 1 } }
    pub fn n(self) -> i32 { return self.n }
}
`
	root, build := writePkgs(t, map[string]string{
		"lib": lib,
		"app": `import "lib"
fn main() -> i32 { let b = lib.Box<str>.new("a")
 return b.n() }
`,
	})
	if code, _, err := build(); err != nil || code != 1 {
		t.Fatalf("exit %d, %v", code, err)
	}
	edited := strings.Replace(lib, "return self.n }", "let k = 40\n        return self.n + k\n    }", 1)
	if err := os.WriteFile(filepath.Join(root, "lib", "lib.aster"), []byte(edited), 0644); err != nil {
		t.Fatal(err)
	}
	code, rep, err := build()
	if err != nil || code != 41 {
		t.Fatalf("exit %d, %v", code, err)
	}
	if len(rep.Recompiled) != 1 || rep.Recompiled[0] != "lib" {
		t.Fatalf("recompiled %v, want only [lib]", rep.Recompiled)
	}
}

func TestGenericImplErrors(t *testing.T) {
	cases := []struct{ name, src, want string }{
		{"two impls of a trait", `struct C<T> { v: T }
impl<T: Eq> Eq for C<T> { fn eq(self, other: C<T>) -> bool { return true } }
impl<T: Eq> Eq for C<T> { fn eq(self, other: C<T>) -> bool { return false } }`, "duplicate impl of Eq for C"},
		{"Drop with a bound", `struct C<T> { v: T }
impl<T: Eq> Drop for C<T> { fn drop(inout self) {} }`, "Drop for a generic struct cannot have bounds"},
		{"an impl parameter the target lacks", `struct C<T> { v: T }
impl<T, U> C<T> { fn f(self) {} }`, "type parameter U of this impl does not appear in C<...>"},
		{"a bound the argument lacks", `struct C<T> { v: T }
impl<T: Hash> C<T> { fn h(self) -> u64 { return self.v.hash() } }
fn main() -> i32 { let c = C<f64> { v: 1.5 }
 c.h()
 return 0 }`, `type C<f64> has no method "h" because f64 does not implement Hash`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			src := tc.src
			if !strings.Contains(src, "fn main") {
				src += "\nfn main() -> i32 { return 0 }"
			}
			root := writeProject(t, map[string]string{"app/main.aster": src + "\n"})
			err := driver.CheckProject(root, "app", packageOptions(t))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want an error with %q", err, tc.want)
			}
		})
	}
}

// A closure passed to a generic method is compiled with the method's calling convention, which passes T by pointer,
// also when the method forwards it to another, or passes its own closure.
func TestClosuresIntoGenericMethods(t *testing.T) {
	code, out, errOut := buildProjectAndRun(t, `import "std/vec"
struct Bag<T> { items: vec.Vec<T>, k: i32 }
impl<T> Bag<T> {
    fn new() -> Bag<T> { return Bag<T> { items: vec.Vec.new(), k: 3 } }
    fn add(inout self, sink x: T) { self.items.push(sink x) }
    fn sum(self, f: scoped fn(T) -> i32) -> i32 {
        var s = 0
        for x in self.items { s += f(x) * self.k }
        return s
    }
    fn sum2(self, f: scoped fn(T) -> i32) -> i32 { return self.sum(f) + self.sum(|x| 1) }
}
struct P { a: i32, name: str }
fn main() -> i32 {
    var b = Bag<P>.new()
    b.add(P { a: 2, name: "x" })
    b.add(P { a: 5, name: "y" })
    let base = 10
    return b.sum(|p| p.a + base) - 51 + b.sum2(|p| p.a)
}
`)
	if code != 57 {
		t.Fatalf("exit %d, output %q, stderr %q", code, out, errOut)
	}
}

// Generic enums work like generic structs: checked and compiled once, their methods called through wrappers, built in
// generic code through descriptors, and their arguments inferred from a payload. @derive on a generic type writes an
// impl bounded by the derived trait (`impl<T: Eq> Eq for Shape<T>`), compiled once too.
const genericEnumsProgram = `import "std/io"
import "std/string"
import "std/vec"

fn text(s: str) -> str { var b = string.Builder.new()
 b.push(s)
 return b.to_str() }

enum Either<L, R> { Left(L), Right(R) }

impl<L, R> Either<L, R> {
    fn is_left(self) -> bool {
        match self {
            Either.Left(x) => { return true },
            Either.Right(y) => { return false },
        }
    }
}
impl<L: Clone, R: Clone> Either<L, R> {
    fn swap(self) -> Either<R, L> {
        match self {
            Either.Left(x) => { return Either<R, L>.Right(x.clone()) },
            Either.Right(y) => { return Either<R, L>.Left(y.clone()) },
        }
    }
    fn left_or(self, d: L) -> L {
        match self {
            Either.Left(x) => { return x.clone() },
            Either.Right(y) => { return d.clone() },
        }
    }
}

@derive(Eq, Clone, Hash, Debug)
enum Shape<T> { Dot, Circle(T), Pair(Duo<T>) }

@derive(Eq, Clone, Hash, Debug)
struct Duo<T> { a: T, b: T, n: i32 }

fn count_left<L, R>(xs: vec.Vec<Either<L, R>>) -> i32 {
    var n = 0
    for x in xs { if x.is_left() { n += 1 } }
    return n
}

fn same<T: Eq>(a: Shape<T>, b: Shape<T>) -> bool { return a.eq(b) }

fn main() -> i32 {
    let e = Either<i32, str>.Left(4)
    let f: Either<i32, str> = Either.Right(text("r"))
    if !e.is_left() || f.is_left() { return 1 }
    let g = f.swap()
    io.println_i32(g.left_or(text("d")).len() as i32)
    var xs = vec.Vec<Either<str, i32>>.new()
    xs.push(Either.Left(text("a")))
    xs.push(Either.Right(3))
    xs.push(Either.Left(text("b")))
    io.println_i32(count_left(xs))

    let s1 = Shape.Circle(text("x"))
    let s2 = s1.clone()
    if !s1.eq(s2) { return 2 }
    if s1.hash() != s2.hash() { return 3 }
    let d1 = Shape<str>.Pair(Duo<str> { a: text("p"), b: text("q"), n: 1 })
    if same(d1, s1) { return 4 }
    if !same(d1, d1.clone()) { return 5 }
    d1.debug_print()
    io.println("")
    let dot: Shape<i32> = Shape.Dot
    dot.debug_print()
    io.println("")
    return 0
}
`

func TestGenericEnumsAndDerive(t *testing.T) {
	code, out, errOut := buildProjectAndRun(t, genericEnumsProgram)
	want := "1\n2\nShape.Pair(Duo { a: \"p\", b: \"q\", n: 1 })\nShape.Dot\n"
	if code != 0 || out != want {
		t.Fatalf("exit %d, output %q, stderr %q", code, out, errOut)
	}
}

func TestGenericEnumsAndDeriveUnderSanitizers(t *testing.T) {
	for _, san := range requireSanitizers(t) {
		code, out := runSanitized(t, sanitizedProgram(t, genericEnumsProgram, san))
		if code != 0 || !strings.HasPrefix(out, "1\n2\nShape.Pair(") {
			t.Fatalf("%s: exit %d, output %q", san, code, out)
		}
	}
}

// Another package names a generic enum's variants through its own name, and uses a derived generic struct as a Map key:
// the interface carries what each derives.
func TestGenericEnumsAndDeriveAcrossPackages(t *testing.T) {
	root := writeProject(t, map[string]string{
		"lib/lib.aster": `@derive(Eq, Hash, Clone, Debug)
pub struct Pair<A, B> { pub a: A, pub b: B }

@derive(Eq, Clone)
pub enum Tree<T> { Leaf, Node(T) }

impl<T> Tree<T> {
    pub fn is_leaf(self) -> bool {
        match self {
            Tree.Leaf => { return true },
            Tree.Node(v) => { return false },
        }
    }
}
impl<T: Clone> Tree<T> {
    pub fn get_or(self, d: T) -> T {
        match self {
            Tree.Node(v) => { return v.clone() },
            Tree.Leaf => { return d.clone() },
        }
    }
}
`,
		"app/main.aster": `import "lib"
import "std/map"
import "std/io"
fn main() -> i32 {
    var m = map.Map<lib.Pair<str, i32>, i32>.new()
    m.insert(lib.Pair<str, i32> { a: "x", b: 1 }, 10)
    m.insert(lib.Pair<str, i32> { a: "y", b: 2 }, 20)
    let k = lib.Pair<str, i32> { a: "y", b: 2 }
    k.debug_print()
    io.println("")
    let t: lib.Tree<str> = lib.Tree.Node("n")
    let u = t.clone()
    if !t.eq(u) || t.is_leaf() { return 1 }
    io.println(u.get_or("d"))
    return m[k]
}
`,
	})
	out := filepath.Join(root, "bin")
	opts := packageOptions(t)
	opts.Output = out
	if _, err := driver.BuildProject(root, "app", opts); err != nil {
		t.Fatal(err)
	}
	if code := runBin(t, out); code != 20 {
		t.Fatalf("exit %d, want 20", code)
	}
}

func TestGenericEnumErrors(t *testing.T) {
	cases := []struct{ name, src, want string }{
		{"a unit variant of unknown arguments", `enum E<T> { A, B(T) }
fn main() -> i32 { let e = E.A
 return 0 }`, "cannot tell which E<...> this builds"},
		{"a payload of the wrong type", `enum E<T> { A, B(T) }
fn main() -> i32 { let e: E<i32> = E.B(true)
 return 0 }`, "payload expects i32, got bool"},
		{"Drop", `enum E<T> { A, B(T) }
impl<T> Drop for E<T> { fn drop(inout self) {} }`, "a generic enum cannot implement Drop yet"},
		{"a derived trait a field lacks", `@derive(Hash)
struct P<T> { v: T, f: f64 }`, `cannot @derive(Hash) for "P": "f" of type f64 does not implement Hash`},
		{"a derived trait an argument lacks", `@derive(Hash)
struct P<T> { v: T }
fn main() -> i32 { let p = P<f64> { v: 1.5 }
 let h = p.hash()
 return 0 }`, `has no method "hash" because f64 does not implement Hash`},
		{"an unknown derive", `@derive(Ord)
enum E<T> { A(T) }`, "unsupported @derive(Ord)"},
		{"derive next to an impl of the same trait", `@derive(Eq)
struct P<T> { v: T }
impl<T: Eq> Eq for P<T> { fn eq(self, other: P<T>) -> bool { return true } }`, "duplicate impl of Eq for P"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			src := tc.src
			if !strings.Contains(src, "fn main") {
				src += "\nfn main() -> i32 { return 0 }"
			}
			root := writeProject(t, map[string]string{"app/main.aster": src + "\n"})
			err := driver.CheckProject(root, "app", packageOptions(t))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want an error with %q", err, tc.want)
			}
		})
	}
}

// @copy on a generic type makes an instance @copy when all its fields or payloads are, as Rust's derive(Copy) does.
func TestCopyGenericTypes(t *testing.T) {
	code, _, errOut := buildProjectAndRun(t, `@copy
struct P<T> { v: T }
@copy
enum E<T> { A, B(T) }
fn get(e: E<i32>) -> i32 {
    match e {
        E.B(v) => { return v },
        E.A => { return 0 },
    }
}
fn main() -> i32 {
    let p = P<i32> { v: 2 }
    let q = p
    let e = E.B(3)
    let f = e
    let s = P<str> { v: "moved" }
    let t = s
    return p.v + q.v + get(e) + get(f)
}
`)
	if code != 10 {
		t.Fatalf("exit %d, stderr %q", code, errOut)
	}
}

// Option and Result are ordinary generic enums of std/core, which every package sees by name: they derive Eq, Clone,
// Hash and Debug, infer their arguments from a payload, and are @copy when their payloads are.
func TestOptionAndResultAreOrdinaryEnums(t *testing.T) {
	code, out, errOut := buildProjectAndRun(t, `import "std/io"
import "std/map"
fn half(n: i32) -> Result<i32, str> {
    if n % 2 != 0 { return Result.Err("odd") }
    return Result.Ok(n / 2)
}
fn main() -> i32 {
    let a = Option.Some(5)
    let b = a
    if !a.eq(b) || a.hash() != b.hash() { return 1 }
    var m = map.Map<Option<str>, i32>.new()
    m.insert(Option.Some("k"), 3)
    m.insert(Option<str>.None, 4)
    half(3).debug_print()
    io.println("")
    Option<str>.None.debug_print()
    io.println("")
    match half(8) {
        Result.Ok(v) => { return m[Option.Some("k")] + m[Option<str>.None] + v },
        Result.Err(e) => { return 0 },
    }
}
`)
	if code != 11 || out != "Result.Err(\"odd\")\nOption.None\n" {
		t.Fatalf("exit %d, output %q, stderr %q", code, out, errOut)
	}
}

func TestPreludeNames(t *testing.T) {
	cases := []struct{ name, src, want string }{
		{"std/core's other names need an import", `fn main() -> i32 { return core.max_i32(1, 2) }`, `undefined`},
		{"a unit variant of unknown arguments", `fn main() -> i32 { let o = Option.None
 return 0 }`, "cannot tell which Option<...> this builds"},
		{"types print without their package", `fn f() -> Option<i32> { return Option.Some(true) }
fn main() -> i32 { return 0 }`, "payload expects i32, got bool"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := writeProject(t, map[string]string{"app/main.aster": tc.src + "\n"})
			err := driver.CheckProject(root, "app", packageOptions(t))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want an error with %q", err, tc.want)
			}
		})
	}
	// A package's own Option shadows the prelude's; importing std/core by name still works.
	for _, src := range []string{
		`enum Option { Some, None }
fn main() -> i32 { let o = Option.Some
 return 0 }`,
		`import "std/core"
fn main() -> i32 { let o: Option<i32> = Option.None
 return core.max_i32(1, 2) }`,
	} {
		root := writeProject(t, map[string]string{"app/main.aster": src + "\n"})
		if err := driver.CheckProject(root, "app", packageOptions(t)); err != nil {
			t.Fatal(err)
		}
	}
}
