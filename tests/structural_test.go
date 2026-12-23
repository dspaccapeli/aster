package tests

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"aster-lang/internal/driver"
	"aster-lang/internal/pkg"
)

// Structs and enums have Eq, Hash, Clone and core.Display by themselves when all that they hold does.
var structuralPrograms = []struct{ name, src, want string }{
	{"every trait of every kind of type", `import "std/core"
import "std/io"
import "std/map"

struct Point { x: i32, y: i32 }
struct Line { from: Point, to: Point, label: str }
struct Empty {}
struct Pair<A, B> { a: A, b: B }
enum Shape { Dot, Circle(i32), Path(Line), Named(str) }
enum Either<L, R> { Left(L), Right(R) }

fn text<T: core.Display>(v: T) -> str {
    var b = core.Builder.new()
    b.push(v)
    return b.to_str()
}

fn same_hash<T: Eq + Hash>(a: T, b: T) -> bool { return a == b && a.hash() == b.hash() }

fn main() -> i32 {
    let p = Point { x: 1, y: 2 }
    io.println(p)
    io.println(text(p).len() as i32)
    io.println(p == Point { x: 1, y: 2 })
    io.println(p != Point { x: 1, y: 3 })
    io.println(p.hash() == Point { x: 1, y: 2 }.hash())
    io.println(p.hash() == Point { x: 2, y: 1 }.hash())

    let l = Line { from: p.clone(), to: Point { x: 3, y: 4 }, label: text("a b") }
    io.println(l.clone() == l)
    io.println(l)

    io.println(Empty {})
    io.println(same_hash(Empty {}, Empty {}.clone()))

    io.println(Shape.Dot)
    io.println(Shape.Circle(3))
    io.println(Shape.Path(l.clone()))
    io.println(Shape.Named("quoted?").clone())
    io.println(Shape.Dot == Shape.Dot)
    io.println(Shape.Dot == Shape.Circle(0))
    io.println(Shape.Circle(1) == Shape.Circle(2))
    io.println(same_hash(Shape.Path(l.clone()), Shape.Path(l.clone())))

    let q = Pair<Point, Either<i32, str>> { a: p.clone(), b: Either.Right("r") }
    io.println(q)
    io.println(q.clone() == q)
    io.println(same_hash(q, q.clone()))
    io.println(text(Either<Point, Empty>.Left(p.clone())))

    var m = map.Map<Pair<Shape, i32>, str>.new()
    m.insert(Pair<Shape, i32> { a: Shape.Circle(1), b: 2 }, "found")
    io.println(m[Pair<Shape, i32> { a: Shape.Circle(1), b: 2 }])
    io.println(m.contains(Pair<Shape, i32> { a: Shape.Dot, b: 2 }))
    return 0
}
`, `Point { x: 1, y: 2 }
20
true
true
true
false
true
Line { from: Point { x: 1, y: 2 }, to: Point { x: 3, y: 4 }, label: a b }
Empty {}
true
Shape.Dot
Shape.Circle(3)
Shape.Path(Line { from: Point { x: 1, y: 2 }, to: Point { x: 3, y: 4 }, label: a b })
Shape.Named(quoted?)
true
false
false
true
Pair { a: Point { x: 1, y: 2 }, b: Either.Right(r) }
true
true
Either.Left(Point { x: 1, y: 2 })
found
false
`},

	{"written impls come first, one trait at a time", `import "std/core"
import "std/io"

struct Secret { user: str, password: str }
impl core.Display for Secret {
    fn write(self, inout b: core.Builder) {
        b.push(self.user)
        b.push(":***")
    }
}
struct Login { secret: Secret, ok: bool }

struct Near { v: i32 }
impl Eq for Near { fn eq(self, other: Near) -> bool { return self.v / 10 == other.v / 10 } }
struct Two { a: Near, b: i32 }

struct Token { id: i32 }
impl Clone for Token { fn clone(self) -> Token { return Token { id: self.id + 1 } } }
struct Holder { t: Token }

struct Box<T> { v: T, n: i32 }
impl<T: Eq> Eq for Box<T> { fn eq(self, other: Box<T>) -> bool { return self.v == other.v } }

fn main() -> i32 {
    let l = Login { secret: Secret { user: "bob", password: "hunter2" }, ok: true }
    io.println(l)
    io.println(l == l.clone())
    io.println(Two { a: Near { v: 11 }, b: 1 } == Two { a: Near { v: 19 }, b: 1 })
    io.println(Two { a: Near { v: 11 }, b: 1 } == Two { a: Near { v: 21 }, b: 1 })
    io.println(Holder { t: Token { id: 1 } }.clone())
    let b = Box<str> { v: "v", n: 1 }
    io.println(b == Box<str> { v: "v", n: 2 })
    io.println(b.clone())
    return 0
}
`, `Login { secret: bob:***, ok: true }
true
true
false
Holder { t: Token { id: 2 } }
true
Box { v: v, n: 1 }
`},

	{"written impls break a circle", `import "std/core"
import "std/io"
import "std/vec"

struct Node { v: i32, children: vec.Vec<Node> }
impl Eq for Node {
    fn eq(self, other: Node) -> bool { return self.v == other.v && self.children == other.children }
}
impl Clone for Node {
    fn clone(self) -> Node { return Node { v: self.v, children: self.children.clone() } }
}
impl core.Display for Node {
    fn write(self, inout b: core.Builder) {
        b.push(self.v)
        for c in self.children { b.push("(") b.push(c) b.push(")") }
    }
}
struct Doc { root: Node, title: str }

fn leaf(v: i32) -> Node { return Node { v: v, children: vec.Vec<Node>.new() } }

fn main() -> i32 {
    var root = leaf(1)
    root.children.push(leaf(2))
    let d = Doc { root: root, title: "t" }
    var e = d.clone()
    io.println(d == e)
    e.root.children.push(leaf(3))
    io.println(d == e)
    io.println(e)
    return 0
}
`, `true
false
Doc { root: 1(2)(3), title: t }
`},

	{"clones of what is moved", `import "std/core"
import "std/io"
import "std/vec"

struct Rec { name: str, xs: vec.Vec<i32> }

fn text(n: i32) -> str {
    var b = core.Builder.new()
    b.push(n)
    return b.to_str()
}

fn main() -> i32 {
    var xs = vec.Vec<i32>.new()
    xs.push(1)
    let a = Rec { name: text(1000), xs: xs }
    var b = a.clone()
    b.xs.push(2)
    io.println(a == b)
    io.println(b.name)
    io.println(a.xs.len() as i32)
    let o: Option<Rec> = Option.Some(a)
    let p = o.clone()
    io.println(p == o)
    match p { Some(r) => { io.println(r.name) }, None => {} }
    match o { Some(r) => { io.println(r.xs.len() as i32) }, None => {} }
    return 0
}
`, "false\n1000\n1\ntrue\n1000\n1\n"},

	{"methods of the same name", `import "std/core"
import "std/io"

trait Saved { fn write(self) -> i32 }
struct Row { id: i32 }
impl Saved for Row { fn write(self) -> i32 { return self.id * 2 } }

trait Tested { fn eq(self, other: i32) -> bool }
struct Cell { id: i32 }
impl Tested for Cell { fn eq(self, other: i32) -> bool { return self.id == other } }
impl Cell { fn hash(self) -> str { return "its own" } }

fn save<T: Saved>(v: T) -> i32 { return v.write() }
fn test<T: Tested>(v: T) -> bool { return v.eq(3) }
fn hash_of<T: Hash>(v: T) -> bool { return v.hash() == v.hash() }

fn main() -> i32 {
    let r = Row { id: 4 }
    io.println(save(r))
    io.println(r)
    let c = Cell { id: 3 }
    io.println(test(c))
    io.println(c == Cell { id: 3 })
    io.println(c.hash())
    io.println(hash_of(c))
    return 0
}
`, "8\nRow { id: 4 }\ntrue\ntrue\nits own\ntrue\n"},

	{"a trait named Display of the package's own", `import "std/io"

trait Display { fn write(self) -> i32 }
struct Row { id: i32 }
impl Display for Row { fn write(self) -> i32 { return self.id } }

fn show<T: Display>(v: T) -> i32 { return v.write() }

fn main() -> i32 {
    io.println(show(Row { id: 4 }))
    io.println(Row { id: 4 })
    return 0
}
`, "4\nRow { id: 4 }\n"},

	{"written impls for types that hold a callable", `import "std/core"
import "std/io"
import "std/vec"

struct Button { name: str, on: inout fn(i32) -> i32 }
impl Eq for Button { fn eq(self, other: Button) -> bool { return self.name == other.name } }
impl core.Display for Button { fn write(self, inout b: core.Builder) { b.push(self.name) } }
struct Panel { button: Button, n: i32 }

struct Lazy<T> { f: fn() -> T, name: str }
impl<T> Eq for Lazy<T> { fn eq(self, other: Lazy<T>) -> bool { return self.name == other.name } }
struct Tag<T> { v: T, n: i32 }

fn same<T: Eq>(a: T, b: T) -> bool { return a == b }
fn lazy(sink s: str) -> Lazy<str> { return Lazy<str> { f: [sink s] || s, name: "l" } }

fn main() -> i32 {
    let k = 4
    let p = Panel { button: Button { name: "ok", on: [sink k] |x| x + k }, n: 1 }
    io.println(p == Panel { button: Button { name: "ok", on: |x| x }, n: 1 })
    io.println(p)
    let a: Tag<Lazy<str>> = Tag { v: lazy("a"), n: 1 }
    let b: Tag<Lazy<str>> = Tag { v: lazy("b"), n: 1 }
    io.println(same(a, b))
    var v = vec.Vec<Lazy<str>>.new()
    v.push(lazy("c"))
    var w = vec.Vec<Lazy<str>>.new()
    io.println(v == w)
    return 0
}
`, "true\nPanel { button: ok, n: 1 }\ntrue\nfalse\n"},
}

func TestStructuralTraits(t *testing.T) {
	for _, tc := range structuralPrograms {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			code, out := buildAndRunProject(t, writeProject(t, map[string]string{"app/main.aster": tc.src}), "app")
			if code != 0 || out != tc.want {
				t.Fatalf("exit %d, got:\n%s\nwant:\n%s", code, out, tc.want)
			}
		})
	}
}

func TestStructuralTraitsUnderSanitizers(t *testing.T) {
	for _, san := range requireSanitizers(t) {
		for _, tc := range structuralPrograms {
			t.Run(san+"/"+tc.name, func(t *testing.T) {
				t.Parallel()
				code, out := runSanitized(t, sanitizedProgram(t, tc.src, san))
				if code != 0 || out != tc.want || hasSanitizerReport(out) {
					t.Fatalf("exit %d, got:\n%s\nwant:\n%s", code, out, tc.want)
				}
			})
		}
	}
}

// A type without a trait stays valid. Using the trait is an error that says which part of the type is in the way.
func TestStructuralTraitRejections(t *testing.T) {
	const own = `it has a Drop of its own, so only an explicit impl can provide it`
	cases := []struct{ name, src, want string }{
		{"a float has no Hash", `struct P { x: f64 }
fn f(p: P) -> u64 { return p.hash() }`,
			`type P has no method "hash" because it does not implement Hash: its field "x" of type f64 does not implement Hash`},
		{"through a variant", `struct P { x: f32 }
enum E { A, B(P) }
fn f(e: E) -> u64 { return e.hash() }`,
			`its variant "B" of type P does not implement Hash: its field "x" of type f32 does not implement Hash`},
		{"as a bound", `struct P { x: f64 }
fn h<T: Hash>(v: T) {}
fn f(p: P) { h(p) }`, `type P does not implement trait "Hash" required by "h": its field "x" of type f64 does not implement Hash`},
		{"a function in a field", `struct P { f: fn() }
fn f(a: P, b: P) -> bool { return a == b }`,
			`operator == does not work on P: type does not implement Eq: its field "f" of type fn() -> unit does not implement Eq`},
		{"an inout fn in a field", `struct P { f: inout fn() -> i32 }
fn f(a: P) -> P { return a.clone() }`,
			`type P has no method "clone" because it does not implement Clone: its field "f" of type inout fn() -> i32 does not implement Clone`},
		{"a sink fn in a variant", `enum E { A, B(sink fn()) }
fn f(a: E) -> u64 { return a.hash() }`, `its variant "B" of type sink fn() -> unit does not implement Eq`},
		{"a C function pointer in a field", `struct P { f: extern "C" fn(i32) }
fn f(a: P, b: P) -> bool { return a == b }`, `its field "f" of type extern "C" fn(i32) -> unit does not implement Eq`},
		{"a raw pointer in a field", `struct P { p: Ptr<i32> }
fn f(a: P) -> P { return a.clone() }`, `its field "p" of type Ptr<i32> does not implement Clone`},

		{"a Drop of its own, Eq", `struct R { x: i32 }
impl Drop for R { fn drop(inout self) {} }
fn f(a: R, b: R) -> bool { return a == b }`, `type does not implement Eq: ` + own},
		{"a Drop of its own, Clone", `struct R { x: i32 }
impl Drop for R { fn drop(inout self) {} }
fn f(a: R) -> R { return a.clone() }`, `does not implement Clone: ` + own},
		{"a Drop of its own, Display", `import "std/io"
struct R { x: i32 }
impl Drop for R { fn drop(inout self) {} }
fn f(a: R) { io.println(a) }`, `type R does not implement trait "Display" required by "println": ` + own},
		{"a field with a Drop of its own", `struct R { x: i32 }
impl Drop for R { fn drop(inout self) {} }
struct H { r: R }
fn f(a: H) -> H { return a.clone() }`, `its field "r" of type R does not implement Clone: ` + own},
		{"a generic Drop of its own", `struct R<T> { x: T }
impl<T> Drop for R<T> { fn drop(inout self) {} }
fn f(a: R<i32>) -> R<i32> { return a.clone() }`, `does not implement Clone: ` + own},

		{"an Eq of its own leaves out Hash", `struct K { x: i32 }
impl Eq for K { fn eq(self, other: K) -> bool { return true } }
fn f(a: K) -> u64 { return a.hash() }`,
			`does not implement Hash: it has an Eq of its own, which its Hash must agree with, so only an explicit impl can provide it`},
		{"an Eq of its own on a generic type leaves out Hash", `struct K<T> { x: T }
impl<T: Eq> Eq for K<T> { fn eq(self, other: K<T>) -> bool { return true } }
fn f(a: K<i32>) -> u64 { return a.hash() }`, `does not implement Hash: it has an Eq of its own`},
		{"an impl for one instance stands for the whole generic type", `struct K<T> { x: T }
impl Clone for K<i32> { fn clone(self) -> K<i32> { return K<i32> { x: self.x } } }
fn f(a: K<bool>) -> K<bool> { return a.clone() }`, `its impl is for K<i32>`},

		{"no bound on a type parameter", `struct Box<T> { v: T }
fn f<T>(a: Box<T>, b: Box<T>) -> bool { return a == b }`, `operator == does not work on Box<T>: type does not implement Eq: T does not implement Eq`},
		{"Hash asks for Eq as well", `struct Box<T> { v: T }
fn f<T: Hash>(a: Box<T>) -> u64 { return a.hash() }`, `type Box<T> has no method "hash" because T does not implement Eq`},
		{"a type parameter that no field uses", `struct Tag<T> { n: i32 }
fn f(a: Tag<fn()>, b: Tag<fn()>) -> bool { return a == b }`, `fn() -> unit does not implement Eq`},

		{"a circle", `import "std/vec"
struct Node { v: i32, children: vec.Vec<Node> }
fn f(a: Node, b: Node) -> bool { return a == b }`,
			`type does not implement Eq: that would depend on itself, through Node.children, so only an explicit impl can provide it`},
		{"a circle of two types, from the second", `import "std/vec"
struct A { bs: vec.Vec<B> }
struct B { a: vec.Vec<A> }
fn f(b: B) -> B { return b.clone() }`, `that would depend on itself, through B.a and A.bs, so only an explicit impl can provide it`},
		{"a circle through a generic type", `import "std/vec"
struct P<T> { v: vec.Vec<T> }
struct L { p: Option<P<L>> }
fn f(b: L) -> L { return b.clone() }`, `that would depend on itself, through L.p`},
		{"a circle that also holds a type without the trait", `import "std/vec"
struct Node { f: fn(), children: vec.Vec<Node> }
fn f(a: Node) -> Node { return a.clone() }`, `its field "f" of type fn() -> unit does not implement Clone`},
		{"what holds a circle", `import "std/vec"
struct Node { children: vec.Vec<Node> }
struct Doc { root: Node }
fn f(a: Doc) -> Doc { return a.clone() }`, `its field "root" of type Node does not implement Clone: that would depend on itself, through Node.children`},

		{"a method of two traits", `trait Named { fn show(self) -> i32 }
trait Listed { fn show(self) -> i32 }
struct P { x: i32 }
impl Named for P { fn show(self) -> i32 { return 1 } }
impl Listed for P { fn show(self) -> i32 { return 2 } }
fn f(p: P) -> i32 { return p.show() }`, `method "show" of P is in both Named and Listed`},
		{"a method of a trait and of an inferred one", `trait Saved { fn write(self) -> i32 }
struct P { x: i32 }
impl Saved for P { fn write(self) -> i32 { return 1 } }
fn f(p: P) -> i32 { return p.write() }`, `method "write" of P is in both Saved and std/core.Display`},

		{"Clone does not make a type copied", `fn take(sink p: P) {}
struct P { x: i32 }
fn f(sink p: P) -> i32 { take(p) return p.x }`, `use of moved value`},

		{"@derive", `@derive(Eq, Clone)
struct P { x: i32 }`, `@derive was removed: P implements Eq, Hash, Clone and core.Display by itself when everything it holds does. Delete this line`},
		{"@derive on a generic enum", `@derive(Eq)
enum E<T> { A(T) }`, `@derive was removed: E implements`},
		{"@derive of an unknown trait", `@derive(Sendable)
struct P { x: i32 }`, `@derive was removed`},
		{"@derive(Debug)", `@derive(Debug)
struct P { x: i32 }`, `Debug was removed: print a value with io.println`},
		{"a Debug bound", `fn f<T: Debug>(v: T) {}`, `unknown trait bound "Debug": Debug was removed`},
		{"an impl of Debug", `struct P { x: i32 }
impl Debug for P { fn debug_print(self) {} }`, `unknown trait "Debug": Debug was removed`},
		{"debug_print", `struct P { x: i32 }
fn f(p: P) { p.debug_print() }`, `type P has no method "debug_print": Debug was removed: print a value with io.println`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := writeProject(t, map[string]string{"app/main.aster": tc.src + "\nfn main() -> i32 { return 0 }\n"})
			err := driver.CheckProject(root, "app", packageOptions(t))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v\nwant an error with %q", err, tc.want)
			}
		})
	}
}

const structuralLib = `import "std/core"
import "std/vec"

pub trait Saved { fn write(self) -> i32 }

pub struct Rec { pub name: str, pub n: i32 }
impl Saved for Rec { fn write(self) -> i32 { return 7 } }

pub struct Box<T> { pub v: T }
pub struct Weighed<T> { pub v: T, pub w: f64 }
pub enum Shape { Dot, Named(str) }
pub struct Secret { pub user: str, pub password: str }
impl core.Display for Secret {
    fn write(self, inout b: core.Builder) { b.push(self.user) b.push(":***") }
}
pub struct Session { secret: Secret, pub n: i32 }
impl Session {
    pub fn new(n: i32) -> Session { return Session { secret: Secret { user: "bob", password: "hunter2" }, n: n } }
}

pub struct Res { pub x: i32 }
impl Drop for Res { fn drop(inout self) {} }
pub struct Holds { pub r: Res }
pub struct Node { pub v: i32, pub kids: vec.Vec<Node> }
pub struct Loose<T> { pub v: T }
impl<T: Eq> Eq for Loose<T> { fn eq(self, other: Loose<T>) -> bool { return true } }
pub struct Hook { run: fn() -> str }
`

// The importer takes the traits of a type from its package's interface.
func TestStructuralTraitsAcrossPackages(t *testing.T) {
	root := writeProject(t, map[string]string{"lib/lib.aster": structuralLib, "app/main.aster": `import "std/core"
import "std/io"
import "std/map"
import "lib"

struct Outer { rec: lib.Rec, box: lib.Box<lib.Rec>, shape: Option<lib.Shape> }

fn text<T: core.Display>(v: T) -> str {
    var b = core.Builder.new()
    b.push(v)
    return b.to_str()
}
fn save<T: lib.Saved>(v: T) -> i32 { return v.write() }

fn main() -> i32 {
    let r = lib.Rec { name: text(42), n: 1 }
    io.println(r)
    io.println(r.clone() == r)
    io.println(save(r))
    io.println(lib.Session.new(2))
    io.println(lib.Session.new(2) == lib.Session.new(2).clone())
    let o = Outer { rec: r.clone(), box: lib.Box<lib.Rec> { v: r.clone() }, shape: Option.Some(lib.Shape.Named("z")) }
    io.println(o)
    io.println(o.clone() == o)
    var m = map.Map<lib.Box<lib.Rec>, i32>.new()
    m.insert(lib.Box<lib.Rec> { v: r.clone() }, 9)
    io.println(m[lib.Box<lib.Rec> { v: r }])
    io.println(lib.Weighed<lib.Shape> { v: lib.Shape.Dot, w: 1.5 })
    return 0
}
`})
	const want = `Rec { name: 42, n: 1 }
true
7
Session { secret: bob:***, n: 2 }
true
Outer { rec: Rec { name: 42, n: 1 }, box: Box { v: Rec { name: 42, n: 1 } }, shape: Some(Shape.Named(z)) }
true
9
Weighed { v: Shape.Dot, w: 1.5 }
`
	if code, out := buildAndRunProject(t, root, "app"); code != 0 || out != want {
		t.Fatalf("exit %d, got:\n%s\nwant:\n%s", code, out, want)
	}
	for _, san := range sanitizerModes() {
		code, out := runSanitized(t, sanitizedPackage(t, filepath.Join(root, "app"), san))
		if code != 0 || out != want {
			t.Fatalf("%s: exit %d, got:\n%s\nwant:\n%s", san, code, out, want)
		}
	}
}

func TestStructuralTraitRejectionsAcrossPackages(t *testing.T) {
	const own = `it has a Drop of its own, so only an explicit impl can provide it`
	cases := []struct{ name, src, want string }{
		{"a Drop of its own", `fn f(a: lib.Res, b: lib.Res) -> bool { return a == b }`, `operator == does not work on lib.Res: type does not implement Eq: ` + own},
		{"a field with a Drop of its own", `fn f(a: lib.Holds) -> lib.Holds { return a.clone() }`, `its field "r" of type Res does not implement Clone: ` + own},
		{"a type of this package that holds one", `struct W { h: lib.Holds }
fn f(a: W) -> W { return a.clone() }`, `its field "h" of type lib.Holds does not implement Clone: its field "r"`},
		{"a circle", `fn f(a: lib.Node) -> lib.Node { return a.clone() }`, `that would depend on itself, through Node.kids`},
		{"a generic type with a float", `fn f(a: lib.Weighed<i32>) -> u64 { return a.hash() }`, `its field "w" of type f64 does not implement Hash`},
		{"a generic type with an Eq of its own", `fn f(a: lib.Loose<i32>) -> u64 { return a.hash() }`, `it has an Eq of its own`},
		{"an argument without the trait", `fn f(a: lib.Box<fn()>) -> lib.Box<fn()> { return a.clone() }`, `because fn() -> unit does not implement Clone`},
		{"a private callable", `fn f(a: lib.Hook, b: lib.Hook) -> bool { return a == b }`,
			`its field "run" of type fn() -> str does not implement Eq`},
		{"a type parameter without the bound", `fn f<T>(a: lib.Box<T>) -> lib.Box<T> { return a.clone() }`, `because T does not implement Clone`},
		{"a method of two traits", `fn f(a: lib.Rec) -> i32 { return a.write() }`, `method "write" of lib.Rec is in both lib.Saved and std/core.Display`},
		{"Clone does not make a type copied", `fn take(sink r: lib.Rec) {}
fn f(sink r: lib.Rec) -> i32 { take(r) return r.n }`, `use of moved value`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := writeProject(t, map[string]string{
				"lib/lib.aster":  structuralLib,
				"app/main.aster": "import \"lib\"\n" + tc.src + "\nfn main() -> i32 { return 0 }\n",
			})
			err := driver.CheckProject(root, "app", packageOptions(t))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v\nwant an error with %q", err, tc.want)
			}
		})
	}
}

// The interface says which impls were inferred, under which bounds, and what each type lacks. It tells a Drop of the
// type's own from parts that are dropped with it.
func TestInterfaceOfStructuralTraits(t *testing.T) {
	root := writeProject(t, map[string]string{
		"lib/lib.aster":  structuralLib,
		"app/main.aster": "import \"lib\"\nfn main() -> i32 { return lib.Session.new(0).n }\n",
	})
	opts := packageOptions(t)
	opts.CacheDir = t.TempDir()
	opts.Output = filepath.Join(root, "bin")
	if _, err := driver.BuildProject(root, "app", opts); err != nil {
		t.Fatal(err)
	}
	found, err := filepath.Glob(filepath.Join(opts.CacheDir, "*", "lib.iface"))
	if err != nil || len(found) != 1 {
		t.Fatalf("lib.iface: found %v (%v)", found, err)
	}
	data, err := os.ReadFile(found[0])
	if err != nil {
		t.Fatal(err)
	}
	iface, err := pkg.DecodeInterface(data)
	if err != nil {
		t.Fatal(err)
	}

	impls := make(map[string][]string)
	for _, impl := range iface.Impls {
		trait := impl.Trait
		if impl.Synthesized {
			trait += " (inferred)"
		}
		impls[impl.Target] = append(impls[impl.Target], trait)
	}
	for target, want := range map[string][]string{
		"Rec":    {"Clone (inferred)", "Eq (inferred)", "Hash (inferred)", "Saved", "std/core.Display (inferred)"},
		"Secret": {"Clone (inferred)", "Eq (inferred)", "Hash (inferred)", "std/core.Display"},
		"Holds":  nil,
		"Node":   nil,
		"Hook":   nil,
	} {
		slices.Sort(impls[target])
		if !slices.Equal(impls[target], want) {
			t.Errorf("impls of %s: got %q, want %q", target, impls[target], want)
		}
	}

	for _, s := range iface.Structs {
		own, parts := s.Name == "Res", slices.Contains([]string{"Rec", "Secret", "Session", "Holds", "Node", "Hook"}, s.Name)
		if s.HasDrop != own || s.DropsParts != parts {
			t.Errorf("%s: has_drop %v, drops_parts %v", s.Name, s.HasDrop, s.DropsParts)
		}
		if lacking := slices.Contains([]string{"Res", "Holds", "Node", "Hook"}, s.Name); (len(s.Lacks) == 4) != lacking {
			t.Errorf("%s lacks %v", s.Name, s.Lacks)
		}
	}
	for _, tm := range iface.Templates {
		var got []string
		for _, inf := range tm.Inferred {
			got = append(got, inf.Trait+": "+strings.Join(inf.Bounds, " + "))
		}
		eq, hash, rest := "Eq: Eq", "Hash: Eq + Hash", []string{"Clone: Clone", "std/core.Display: std/core.Display"}
		want := map[string][]string{
			"Box":     append([]string{eq, hash}, rest...),
			"Weighed": append([]string{eq}, rest...),
			"Loose":   rest,
		}[tm.Name]
		if !slices.Equal(got, want) {
			t.Errorf("inferred for %s: got %q, want %q", tm.Name, got, want)
		}
		if _, lacks := tm.Lacks["Hash"]; lacks != (tm.Name != "Box") {
			t.Errorf("%s lacks %v", tm.Name, tm.Lacks)
		}
	}
}

// The impls of a generic type are compiled once, however many instances use them, and only those that something uses,
// since the type is not pub.
func TestInferredGenericImplsAreCompiledOnce(t *testing.T) {
	for _, args := range [][]string{{"i32"}, {"i32", "bool", "u8", "str"}} {
		src := "struct Box<T> { v: T, n: i32 }\n"
		for i, arg := range args {
			box := "Box<" + arg + ">"
			src += "fn f" + string(rune('a'+i)) + "(x: " + box + ", y: " + box + ") -> bool { return x.clone() == y && x.hash() == y.hash() }\n"
		}
		out, diags, err := driver.CheckSource("app.aster", []byte(src+"fn main() -> i32 { return 0 }\n"))
		if err != nil {
			t.Fatalf("%s", diags)
		}
		var bodies []string
		for line := range strings.Lines(out) {
			if strings.Contains(line, "_M_Box_") && strings.HasSuffix(line, ") {\n") {
				bodies = append(bodies, line)
			}
		}
		if len(bodies) != 3 { // eq, hash and clone, but not write
			t.Errorf("%d instances: compiled %d methods, want 3:\n%s", len(args), len(bodies), strings.Join(bodies, ""))
		}
	}
}
