package driver_test

import (
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"aster-lang/internal/driver"
)

// Every R prints its id when it is dropped.
const containersPrelude = `
import "std/io"
import "std/vec"
import "std/string"
struct R { id: i32 }
impl Drop for R { fn drop(inout self) { io.print_i32(self.id) } }
fn nums(n: i32) -> vec.Vec<i32> { var v = vec.Vec<i32>.new()
 for i in 0..n { v.push(i) }
 return v }
fn rs(n: i32) -> vec.Vec<R> { var v = vec.Vec<R>.new()
 for i in 0..n { v.push(R { id: i }) }
 return v }
fn show(xs: Slice<i32>) { for i in 0..xs.len() { io.print_i32(xs[i]) }
 io.print(";") }
fn dot() { io.print(".") }
fn text(s: str) -> string.String { return string.String.from(s) }
`

var containerPrograms = []struct{ name, want, src string }{
	{"empty", "true00", `var v = vec.Vec<R>.new()
 io.print_bool(v.is_empty())
 io.print_usize(v.len())
 io.print_usize(v.capacity())`},
	{"push and index", "099", `var v = nums(100)
 io.print_i32(v[0])
 io.print_i32(v[99])`},
	{"growth keeps elements", "true", `let v = nums(1000)
 var ok = v.len() == 1000
 for i in 0..v.len() { if v[i] != i as i32 { ok = false } }
 io.print_bool(ok)`},
	{"elements are dropped once", ".43210", `let v = rs(5)
 dot()`},
	{"pop", "222.10", `var v = rs(3)
 match v.pop() { Option.Some(r) => { io.print_i32(r.id) }, Option.None => {} }
 v.push(R { id: 2 })
 match v.pop() { Option.Some(r) => {}, Option.None => {} }
 dot()`},
	{"pop empty", "none", `var v = vec.Vec<R>.new()
 match v.pop() { Option.Some(r) => {}, Option.None => { io.print("none") } }`},
	{"replacing an element drops the old one", "1.270", `var v = rs(3)
 v[1] = R { id: 7 }
 dot()`},
	{"insert", "901238;", `var v = nums(4)
 v.insert(0, 9)
 v.insert(5, 8)
 show(v.as_slice())`},
	{"insert owned", "2190", `var v = rs(3)
 v.insert(1, R { id: 9 })`},
	{"remove", "1.1203", `var v = rs(4)
 let x = v.remove(1)
 io.print_i32(x.id)
 dot()
 let y = v.remove(0)
 v.push(sink y)
 v.swap(0, 2)
 v.swap(1, 2)
 v.swap(0, 1)
 v.swap(0, 2)
 v.swap(1, 1)`},
	{"swap", "012", `var v = rs(3)
 v.swap(0, 2)`},
	{"truncate and clear", "32.1.0/4", `var v = rs(4)
 v.truncate(2)
 v.truncate(9)
 dot()
 v.truncate(1)
 dot()
 v.clear()
 io.print("/")
 io.print_usize(v.capacity())`},
	{"reserve", "truetrue", `var v = vec.Vec<i64>.with_capacity(50)
 let before = v.capacity()
 for i in 0..50 { v.push(1) }
 io.print_bool(before == v.capacity())
 v.reserve(100)
 io.print_bool(v.capacity() >= 150)`},
	{"contains and index_of", "truefalse2none", `let v = nums(5)
 io.print_bool(v.contains(4))
 io.print_bool(v.contains(5))
 match v.index_of(2) { Option.Some(i) => { io.print_usize(i) }, Option.None => {} }
 match v.index_of(9) { Option.Some(i) => {}, Option.None => { io.print("none") } }`},
	{"extend, eq and clone", "0120101;truefalse", `var v = nums(3)
 let w = nums(2)
 v.extend(w.as_slice())
 v.extend([0, 1])
 show(v.as_slice())
 let u = v.clone()
 io.print_bool(u.eq(v))
 v[0] = 5
 io.print_bool(u.eq(v))`},
	{"nested", "5.10", `var v = vec.Vec<vec.Vec<R>>.new()
 v.push(rs(2))
 v[0].push(R { id: 5 })
 match v[0].pop() { Option.Some(r) => {}, Option.None => {} }
 dot()`},
	{"vector of text", "bafalse", `var v = vec.Vec<str>.new()
 v.push("a")
 v.push("b")
 io.print(v[1])
 io.print(v[0])
 io.print_bool(v.contains("c"))`},
	{"element passed inout", "3210", `var v = rs(3)
 set(inout v[0])
 io.print_i32(v[0].id)
 v[0].id = 0`},
	{"string", "Ada Lovelace12", `var s = text("Ada")
 s.push(" ")
 s.push("Lovelace")
 io.print(s.as_str())
 io.print_usize(s.len())`},
	{"string numbers", "-9223372036854775808,18446744073709551615,0,-7,1.5,false", `var s = string.String.new()
 s.push_i64(-9223372036854775807 - 1)
 s.push(",")
 s.push_u64(18446744073709551615)
 s.push(",")
 s.push_i64(0)
 s.push(",")
 s.push_i64(-7)
 s.push(",")
 s.push_f64(1.5)
 s.push(",")
 s.push_bool(false)
 io.print(s.as_str())`},
	{"string one byte at a time", "true", `var s = string.String.new()
 for i in 0..1000 { unsafe { s.push_byte(97) } }
 var t = string.String.new()
 for i in 0..500 { t.push("aa") }
 io.print_bool(s.eq(t))`},
	{"empty string", "true0[]", `var s = text("abc")
 s.clear()
 io.print_bool(s.is_empty() && s.as_str() == "")
 io.print_usize(s.len())
 io.print("[")
 io.print(s.as_str())
 io.print("]")`},
	{"string eq and clone", "truefalsea", `let a = text("a")
 var b = a.clone()
 io.print_bool(a.eq(b))
 b.push("b")
 io.print_bool(a.eq(b))
 io.print(a.as_str())`},
	{"derived impls reach into containers", "truefalse1", `let a = Doc { title: text("t"), tags: tags() }
 var b = a.clone()
 io.print_bool(a.eq(b))
 b.tags[0].push("!")
 io.print_bool(a.eq(b))
 io.print_usize(a.tags[0].len())`},
	{"view of a temporary", "ab2", `io.print(text("ab").as_str())
 io.print_usize(text("cd").as_str().len())`},
	{"view of an element", "xy", `var v = vec.Vec<string.String>.new()
 v.push(text("x"))
 v[0].push("y")
 io.print(v[0].as_str())`},
	{"text through functions", "hihi5", `let s = text("hi")
 echo(s.as_str())
 echo2(s.as_str())
 io.print_usize(keep("hello").len())`},
	{"closures see borrowed text", "2", `let s = text("hi")
 with(s.as_str(), |t| { io.print_usize(t.len()) })`},
}

const containersHelpers = `
fn set(inout r: R) { r.id = 3 }
fn echo(s: str) { io.print(s) }
fn echo2(s: str) { echo(s) }
fn keep(sink s: str) -> str { return s }
fn with(s: str, f: scoped fn(str)) { f(s) }
fn tags() -> vec.Vec<string.String> { var v = vec.Vec<string.String>.new()
 v.push(text("a"))
 return v }
@derive(Eq, Clone)
struct Doc { title: string.String, tags: vec.Vec<string.String> }
`

func containerProgram(body string) string {
	return containersPrelude + containersHelpers + "fn main() -> i32 { " + body + "\n return 0 }\n"
}

func TestContainers(t *testing.T) {
	for _, tc := range containerPrograms {
		t.Run(tc.name, func(t *testing.T) {
			code, out, errOut := buildProjectAndRun(t, containerProgram(tc.src))
			if code != 0 || out != tc.want {
				t.Fatalf("got exit %d, output %q, stderr %q; want %q", code, out, errOut, tc.want)
			}
		})
	}
}

func TestContainersUnderSanitizers(t *testing.T) {
	requireSanitizers(t)
	// All programs in one, to build once.
	var fns, calls strings.Builder
	want := ""
	for i, tc := range containerPrograms {
		name := "case" + strings.Repeat("x", i)
		fns.WriteString("fn " + name + "() { " + tc.src + "\n }\n")
		calls.WriteString(" " + name + "()\n")
		want += tc.want
	}
	src := containersPrelude + containersHelpers + fns.String() + "fn main() -> i32 {\n" + calls.String() + " return 0 }\n"
	code, out := runSanitized(t, sanitizedProgram(t, src, "address"))
	if code != 0 || out != want {
		t.Fatalf("exit %d, output %q, want %q", code, out, want)
	}
}

func TestContainerPanics(t *testing.T) {
	cases := []struct{ name, want, src string }{
		{"index", "main.aster:LINE: index out of bounds", "var v = nums(3)\n /*HERE*/ v[3] = 1"},
		{"index in another function", "main.aster:LINE: index out of bounds", "let v = nums(0)\n /*HERE*/ io.print_i32(v[0])"},
		{"remove", "Vec.remove: index out of bounds", `var v = nums(3)
 v.remove(3)`},
		{"insert", "Vec.insert: index out of bounds", `var v = nums(3)
 v.insert(4, 0)`},
		{"swap", "Vec.swap: index out of bounds", `var v = nums(3)
 v.swap(0, 3)`},
		{"huge capacity", "allocation too large", `var v = vec.Vec<i64>.with_capacity(0x2000_0000_0000_0001)
 v.push(1)`},
		{"capacity overflow", "Vec is too large", `var v = nums(1)
 v.reserve(0xFFFF_FFFF_FFFF_FFFF)`},
		{"text as a message", "broken", `let s = text("broken")
 panic(s.as_str())`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			src := containerProgram(tc.src)
			want := tc.want
			if before, _, ok := strings.Cut(src, "/*HERE*/"); ok {
				src = strings.Replace(src, "/*HERE*/", "", 1)
				want = strings.Replace(want, "LINE", strconv.Itoa(strings.Count(before, "\n")+1), 1)
			}
			code, _, errOut := buildProjectAndRun(t, src)
			if code == 0 || !strings.Contains(errOut, want) {
				t.Fatalf("exit %d, stderr %q, want a panic with %q", code, errOut, want)
			}
		})
	}
}

func TestBorrowedTextAndViewsCannotBeKept(t *testing.T) {
	cases := []struct{ name, want, src, decls string }{
		{"view in a variable", "cannot keep the result of as_str()", `let s = text("a")
 let t = s.as_str()`, ""},
		{"view assigned", "cannot keep the result of as_str()", `let s = text("a")
 var t = ""
 t = s.as_str()`, ""},
		{"slice view in a variable", "a slice cannot be copied into another variable", `let v = nums(1)
 let t = v.as_slice()`, ""},
		{"view returned", "cannot keep the result of as_str()", ``, `fn f(s: string.String) -> str { return s.as_str() }`},
		{"view in a field", "cannot keep the result of as_str()", `let s = text("a")
 let l = L { t: s.as_str() }`, `struct L { t: str }`},
		{"view in an option", "cannot keep the result of as_str()", `let s = text("a")
 let o = Option<str>.Some(s.as_str())`, ""},
		{"view pushed", "cannot keep the result of as_str()", `let s = text("a")
 var v = vec.Vec<str>.new()
 v.push(s.as_str())`, ""},
		{"view in a slice literal", "cannot keep the result of as_str()", `let s = text("a")
 let v = ["b", s.as_str()]`, ""},
		{"view for a sink parameter", "cannot keep the result of as_str()", `let s = text("a")
 let t = keep(s.as_str())`, ""},
		{"clone of a view", "cannot keep the result of as_str()", `let s = text("a")
 let t = s.as_str().clone()`, ""},
		{"parameter returned", "cannot keep \"s\"", ``, `fn f(s: str) -> str { return s }`},
		{"parameter stored", "cannot keep \"s\"", ``, `struct L { t: str }
fn f(s: str) -> L { return L { t: s } }`},
		{"parameter in a variable", "cannot keep \"s\"", ``, `fn f(s: str) { let t = s }`},
		{"parameter pushed", "cannot keep \"s\"", ``, `fn f(inout v: vec.Vec<str>, s: str) { v.push(s) }`},
		{"parameter through inout", "cannot keep \"s\"", ``, `fn f(inout o: str, s: str) { o = s }`},
		{"parameter cloned", "cannot keep \"s\"", ``, `fn f(s: str) -> str { return s.clone() }`},
		{"self of str", "cannot keep `self`", ``, `trait Dup { fn dup(self) -> Self }
impl Dup for str { fn dup(self) -> str { return self } }`},
		{"closure parameter", "cannot keep \"t\"", `var o = ""
 with(text("a").as_str(), |t| { o = t })`, ""},
		{"captured parameter", "cannot keep \"s\"", ``, `fn f(inout o: str, s: str) { with("a", |t| { o = s }) }`},
		{"generic clone", "cannot pass borrowed text to \"cp\"", `let s = text("a")
 let t = cp(s.as_str())`, `fn cp<T: Clone>(x: T) -> T { return x.clone() }`},
		{"instance clone", "cannot keep \"x\"", `var b = Box<str> { v: "" }
 b.set(text("a").as_str())`, `struct Box<T> { v: T }
impl<T: Clone> Box<T> { fn set(inout self, x: T) { self.v = x.clone() } }`},
		{"changed while viewed", "cannot change \"s\" in the same statement as as_str() on it", `var s = text("a")
 both(s.as_str(), grow(inout s))`, `fn both(s: str, n: i32) {}
fn grow(inout s: string.String) -> i32 { s.push("b")
 return 0 }`},
		{"compared while changing", "cannot change \"s\" in the same statement as as_str() on it", `var s = text("a")
 let b = s.as_str().len() == grow(inout s)`, `fn grow(inout s: string.String) -> usize { s.push("b")
 return 0 }`},
		{"moved while viewed", "cannot move \"s\" in the same statement as as_str() on it", `let s = text("a")
 both(s.as_str(), eat(sink s))`, `fn both(s: str, n: i32) {}
fn eat(sink s: string.String) -> i32 { return 0 }`},
		{"pushed onto itself", "aliasing violation", `var s = text("a")
 s.push(s.as_str())`, ""},
		{"extended with itself", "aliasing violation", `var v = nums(2)
 v.extend(v.as_slice())`, ""},
		{"captured while viewed", "aliasing violation", `var s = text("a")
 with(s.as_str(), |t| { s.push(t) })`, ""},
		{"view of a container in use", "cannot change \"v\"", `var v = vec.Vec<string.String>.new()
 v.push(text("a"))
 both(v[0].as_str(), drain(inout v))`, `fn both(s: str, n: i32) {}
fn drain(inout v: vec.Vec<string.String>) -> i32 { v.clear()
 return 0 }`},
		{"write through a view", "invalid assignment target", `var v = nums(1)
 v.as_slice()[0] = 1`, ""},
		{"accessor returning a local's view", "must return a view of self", ``, `struct A { s: string.String }
impl A { borrow t(self) -> str { let x = text("a")
 return x.as_str() } }`},
		{"accessor returning its argument", "must return a view of self", ``, `struct A { s: string.String }
impl A { borrow t(self, x: str) -> str { return x } }`},
		{"accessor returning a literal slice", "must return a view of self", ``, `struct A { s: string.String }
impl A { borrow t(self) -> Slice<i32> { return [1] } }`},
		{"accessor of another type", "must return a view", ``, `struct A { n: i32 }
impl A { borrow t(self) -> i32 { return self.n } }`},
		{"view operation in safe code", "is unsafe", ``, `fn f(p: Ptr<u8>) -> usize { return p.as_str(3).len() }`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := writeProject(t, map[string]string{"app/main.aster": containerProgram(tc.src) + tc.decls + "\n"})
			err := driver.CheckProject(root, "app", packageOptions(t))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want an error with %q", err, tc.want)
			}
		})
	}
}

func TestAccessorForwardsAView(t *testing.T) {
	code, out, errOut := buildProjectAndRun(t, containersPrelude+containersHelpers+`
struct Page { title: string.String, rows: vec.Vec<string.String>, nums: vec.Vec<i32> }
impl Page {
 borrow name(self) -> str { if self.title.is_empty() { return "untitled" }
 return self.title.as_str() }
 borrow row(self, i: usize) -> str { return self.rows[i].as_str() }
 borrow all(self) -> Slice<i32> { return self.nums.as_slice() }
}
fn main() -> i32 { var p = Page { title: text(""), rows: tags(), nums: nums(3) }
 io.print(p.name())
 p.title.push("T")
 io.print(p.name())
 io.print(p.row(0))
 show(p.all())
 return 0 }`)
	if want := "untitledTa012;"; code != 0 || out != want {
		t.Fatalf("exit %d, output %q, stderr %q, want %q", code, out, errOut, want)
	}
}

func TestBoundedImpls(t *testing.T) {
	root := writeProject(t, map[string]string{"app/main.aster": containerProgram(`let v = rs(1)
 v.contains(R { id: 1 })`)})
	err := driver.CheckProject(root, "app", packageOptions(t))
	if err == nil || !strings.Contains(err.Error(), `type std/vec.Vec<R> has no method "contains" because R does not implement Eq`) {
		t.Fatalf("got %v", err)
	}
}

// An instance is the same type in every package, and its methods see the names of the package that declares it.
func TestGenericStructAcrossPackages(t *testing.T) {
	files := map[string]string{
		"util/util.aster": `pub const STEP: i32 = 10
pub fn twice(n: i32) -> i32 { return n * 2 }
`,
		"lib/a.aster": `import "util"
pub const BASE: i32 = 100
pub struct Cell<T> { v: T, hits: i32 }
`,
		"lib/b.aster": `pub fn bump(n: i32) -> i32 { return n + 1 }
pub trait Sized { fn size(self) -> i32 }
pub struct Tag { pub n: i32 }
impl Sized for Tag { fn size(self) -> i32 { return self.n } }
impl<T> Cell<T> {
 pub fn new(sink v: T) -> Cell<T> { return Cell<T> { v: v, hits: BASE } }
 pub fn touch(inout self) { self.hits = bump(self.hits) + util.STEP + util.twice(1)
 self.note() }
 fn note(inout self) { let t = Tag { n: 1 }
 self.hits += t.size() }
 pub fn hits(self) -> i32 { return self.hits }
}
impl<T: Sized> Cell<T> { pub fn size(self) -> i32 { return self.v.size() } }
pub fn make() -> Cell<i32> { return Cell.new(1) }
`,
		"mid/mid.aster": `import "lib"
pub struct Box { cell: lib.Cell<i32>, pub tag: lib.Cell<lib.Tag> }
pub fn box() -> Box { return Box { cell: lib.make(), tag: lib.Cell.new(lib.Tag { n: 5 }) } }
impl Box { pub fn touch(inout self) -> i32 { self.cell.touch()
 return self.cell.hits() } }
pub fn read(c: lib.Cell<i32>) -> i32 { return c.hits() }
`,
		"app/main.aster": `import "lib"
import "mid"
const BASE: i32 = 7
fn bump(n: i32) -> i32 { return 0 }
fn main() -> i32 { var b = mid.box()
 var c = lib.Cell<i32>.new(BASE)
 c.touch()
 if b.touch() != 114 { return 1 }
 if mid.read(c) != 114 { return 2 }
 if mid.read(lib.make()) != 100 { return 3 }
 if b.tag.size() != 5 { return 4 }
 return 0 }
`,
	}
	root := writeProject(t, files)
	opts := packageOptions(t)
	opts.Output = filepath.Join(root, "app.bin")
	build := func() *driver.BuildReport {
		t.Helper()
		rep, err := driver.BuildProject(root, "app", opts)
		if err != nil {
			t.Fatal(err)
		}
		return rep
	}
	if code := runBin(t, build().OutputBin); code != 0 {
		t.Fatalf("exit %d", code)
	}

	// A change to a method's body has to reach the packages that compiled their own copy.
	writeFile(t, filepath.Join(root, "lib", "a.aster"), strings.Replace(files["lib/a.aster"], "100", "200", 1))
	if rep := build(); runBin(t, rep.OutputBin) != 1 {
		t.Fatalf("the change did not reach its users; recompiled %v", rep.Recompiled)
	}

	// An error in such a body names the file it is in.
	writeFile(t, filepath.Join(root, "lib", "a.aster"), files["lib/a.aster"])
	writeFile(t, filepath.Join(root, "app", "main.aster"), `import "lib"
fn main() -> i32 { let c = lib.Cell<str>.new("a")
 return c.same() }
`)
	writeFile(t, filepath.Join(root, "lib", "b.aster"), files["lib/b.aster"]+`impl<T> Cell<T> {
 pub fn same(self) -> i32 { return self.v }
}
`)
	_, err := driver.BuildProject(root, "app", opts)
	if err == nil || !strings.Contains(err.Error(), filepath.Join("lib", "b.aster")+":16:") {
		t.Fatalf("got %v, want an error in lib/b.aster line 16", err)
	}
}

func TestPubGenericStructUsesOnlyPubNames(t *testing.T) {
	cases := []struct{ name, want, src string }{
		{"function", `private function "help"`, `pub struct C<T> { v: T }
fn help() {}
impl<T> C<T> { pub fn f(self) { help() } }`},
		{"constant", `private constant "K"`, `const K: i32 = 1
pub struct C<T> { v: T }
impl<T> C<T> { pub fn f(self) -> i32 { return K } }`},
		{"type", `private type "P"`, `struct P { n: i32 }
pub struct C<T> { v: T, p: Ptr<P> }`},
		{"trait", `private trait "S"`, `trait S { fn s(self) -> i32 }
pub struct C<T> { v: T }
impl<T: S> C<T> { pub fn f(self) -> i32 { return 1 } }`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := writeProject(t, map[string]string{"lib/l.aster": tc.src + "\n"})
			err := driver.CheckProject(root, "lib", packageOptions(t))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want an error with %q", err, tc.want)
			}
		})
	}
	// A local may share a private function's name, and a private generic struct may use anything.
	root := writeProject(t, map[string]string{"lib/l.aster": `fn help() {}
pub struct C<T> { v: T }
impl<T> C<T> { pub fn f(self, help: i32) -> i32 { return help } }
struct D<T> { v: T }
impl<T> D<T> { fn f(self) { help() } }
`})
	if err := driver.CheckProject(root, "lib", packageOptions(t)); err != nil {
		t.Fatal(err)
	}
}

func TestPrivateMembersOfImportedGenericStruct(t *testing.T) {
	for _, tc := range []struct{ name, want, src string }{
		{"field", `field "count" of struct std/vec.Vec is private`, `import "std/vec"
fn main() -> i32 { var v = vec.Vec<i32>.new()
 v.count = 9
 return 0 }`},
		{"method", `"hidden" of lib.C is private`, `import "lib"
fn main() -> i32 { let c = lib.C<i32>.new(1)
 c.hidden()
 return 0 }`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := writeProject(t, map[string]string{"app/main.aster": tc.src, "lib/l.aster": `pub struct C<T> { v: T }
impl<T> C<T> { pub fn new(sink v: T) -> C<T> { return C<T> { v: v } }
 fn hidden(self) {} }`})
			err := driver.CheckProject(root, "app", packageOptions(t))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want an error with %q", err, tc.want)
			}
		})
	}
}

func TestReadLine(t *testing.T) {
	root := writeProject(t, map[string]string{"app/main.aster": `import "std/io"
fn main() -> i32 { while true { match io.read_line() {
 Option.Some(l) => { io.print_usize(l.len())
 io.print(l.as_str())
 io.print("|") }
 Option.None => { break } } }
 return 0 }
`})
	opts := packageOptions(t)
	opts.Output = filepath.Join(root, "app.bin")
	rep, err := driver.BuildProject(root, "app", opts)
	if err != nil {
		t.Fatal(err)
	}
	for in, want := range map[string]string{
		"":                   "",
		"\n":                 "0|",
		"one\n\ntwo\r\nlast": "3one|0|3two|4last|",
		"a\rb\r\r\n\r":       "4a\rb\r|1\r|",
		"é\n":                "2é|",
	} {
		cmd := exec.Command(rep.OutputBin)
		cmd.Stdin = strings.NewReader(in)
		if out, err := cmd.Output(); err != nil || string(out) != want {
			t.Errorf("input %q: got %q (%v), want %q", in, out, err, want)
		}
	}
}
