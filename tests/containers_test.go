package tests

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
import "std/core"
struct R { id: i32 }
impl Drop for R { fn drop(inout self) { io.print(self.id) } }
fn nums(n: i32) -> vec.Vec<i32> { var v = vec.Vec<i32>.new()
 for i in 0..n { v.push(i) }
 return v }
fn rs(n: i32) -> vec.Vec<R> { var v = vec.Vec<R>.new()
 for i in 0..n { v.push(R { id: i }) }
 return v }
fn show(xs: Slice<i32>) { for i in 0..xs.len() { io.print(xs[i]) }
 io.print(";") }
fn dot() { io.print(".") }
// Text made at run time, so that it is counted, unlike a literal.
fn text(s: str) -> str { var b = core.Builder.new()
 b.push(s)
 return b.to_str() }
`

var containerPrograms = []struct{ name, want, src string }{
	{"empty", "true00", `var v = vec.Vec<R>.new()
 io.print(v.is_empty())
 io.print(v.len())
 io.print(v.capacity())`},
	{"push and index", "099", `var v = nums(100)
 io.print(v[0])
 io.print(v[99])`},
	{"growth keeps elements", "true", `let v = nums(1000)
 var ok = v.len() == 1000
 for i in 0..v.len() { if v[i] != i as i32 { ok = false } }
 io.print(ok)`},
	{"elements are dropped once", ".43210", `let v = rs(5)
 dot()`},
	{"pop", "222.10", `var v = rs(3)
 match v.pop() { Option.Some(r) => { io.print(r.id) }, Option.None => {} }
 v.push(R { id: 2 })
 match v.pop() { Option.Some(r) => {}, Option.None => {} }
 dot()`},
	{"pop empty", "none", `var v = vec.Vec<R>.new()
 match v.pop() { Option.Some(r) => {}, Option.None => { io.print("none") } }`},
	{"replacing an element drops the old one", "1.270", `var v = rs(3)
 v[1] = R { id: 7 }
 dot()`},
	{"from a literal", "322fine", `var v = vec.from([3, 1, 2])
 v[1] = 2
 for x in v { io.print(x) }
 let texts = vec.from([text("fi"), text("ne")])
 for t in texts { io.print(t) }`},
	{"from a literal of vectors", "2131", `let v = vec.from([nums(2), nums(1)])
 io.print(v[0].len())
 io.print(v[0][1])
 let w = vec.Vec<vec.Vec<i32>>.new().with(nums(3)).with(nums(1))
 io.print(w[0].len())
 io.print(w[1].len())`},
	{"with", ".21", `let a = R { id: 1 }
 let v = vec.Vec<R>.new().with(sink a).with(R { id: 2 })
 dot()`},
	{"insert", "901238;", `var v = nums(4)
 v.insert(0, 9)
 v.insert(5, 8)
 show(v.as_slice())`},
	{"insert owned", "2190", `var v = rs(3)
 v.insert(1, R { id: 9 })`},
	{"remove", "1.1203", `var v = rs(4)
 let x = v.remove(1)
 io.print(x.id)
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
 io.print(v.capacity())`},
	{"reserve", "truetrue", `var v = vec.Vec<i64>.with_capacity(50)
 let before = v.capacity()
 for i in 0..50 { v.push(1) }
 io.print(before == v.capacity())
 v.reserve(100)
 io.print(v.capacity() >= 150)`},
	{"contains and index_of", "truefalse2none", `let v = nums(5)
 io.print(v.contains(4))
 io.print(v.contains(5))
 match v.index_of(2) { Option.Some(i) => { io.print(i) }, Option.None => {} }
 match v.index_of(9) { Option.Some(i) => {}, Option.None => { io.print("none") } }`},
	{"extend, eq and clone", "0120101;truefalse", `var v = nums(3)
 let w = nums(2)
 v.extend(w.as_slice())
 v.extend([0, 1])
 show(v.as_slice())
 let u = v.clone()
 io.print(u.eq(v))
 v[0] = 5
 io.print(u.eq(v))`},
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
 io.print(v.contains("c"))`},
	{"element passed inout", "3210", `var v = rs(3)
 set(inout v[0])
 io.print(v[0].id)
 v[0].id = 0`},
	{"builder", "Ada Lovelace12", `var b = core.Builder.new()
 b.push("Ada")
 b.push(" ")
 b.push(text("Lovelace"))
 io.print(b.to_str())
 io.print(b.len())`},
	{"builder numbers", "-9223372036854775808,18446744073709551615,0,-7,1.5,false", `var s = core.Builder.new()
 let lo: i64 = -9223372036854775807 - 1
 s.push(lo)
 s.push(",")
 s.push(18446744073709551615 as u64)
 s.push(",")
 s.push(0)
 s.push(",")
 s.push(-7)
 s.push(",")
 s.push(1.5)
 s.push(",")
 s.push(false)
 io.print(s.to_str())`},
	{"builder one byte at a time", "true", `var s = core.Builder.with_capacity(4)
 for i in 0..1000 { unsafe { s.push_byte(97) } }
 var t = core.Builder.new()
 for i in 0..500 { t.push("aa") }
 io.print(s.to_str() == t.to_str())`},
	{"empty builder", "true0[]", `var s = core.Builder.new()
 s.push("abc")
 s.clear()
 io.print(s.is_empty() && s.to_str() == "")
 io.print(s.len())
 io.print("[")
 io.print(s.to_str())
 io.print("]")`},
	{"builder goes on after to_str", "a|ab", `var b = core.Builder.new()
 b.push("a")
 let first = b.to_str()
 b.push("b")
 io.print(first)
 io.print("|")
 io.print(b.to_str())`},
	{"shared text", "truetrueab", `let a = text("a")
 var b = a
 let c = a.clone()
 io.print(a == b && b == c)
 b = text("b")
 io.print(a == c)
 io.print(a)
 io.print(b)`},
	{"inferred impls reach into containers", "truefalse1", `let a = Doc { title: text("t"), tags: tags() }
 var b = a.clone()
 io.print(a.eq(b))
 b.tags[0] = text("zz")
 io.print(a.eq(b))
 io.print(a.tags[0].len())`},
	{"text from a call", "ab2", `io.print(text("ab"))
 io.print(text("cd").len())`},
	{"text in a vector", "xy", `var v = vec.Vec<str>.new()
 v.push(text("x"))
 let x = v[0]
 v[0] = text("y")
 io.print(x)
 io.print(v[0])`},
	{"text through functions", "hihi5", `let s = text("hi")
 echo(s)
 echo2(s)
 io.print(keep(text("hello")).len())`},
	{"closures see text", "2", `let s = text("hi")
 with(s, |t| { io.print(t.len()) })`},
	{"text kept anywhere", "hi|hi|hi|hi|hi", `let s = text("hi")
 let p = P { name: s }
 let o = Option<str>.Some(s)
 let k = again(s)
 let n = Named.Name(s)
 io.print(p.name)
 io.print("|")
 match o { Option.Some(t) => { io.print(t) }, Option.None => {} }
 io.print("|")
 io.print(k)
 io.print("|")
 match n { Named.Name(t) => { io.print(t) }, Named.Nobody => {} }
 io.print("|")
 io.print(s)`},
	{"text replaced", "b.c", `var s = text("a")
 s = text("b")
 var q = P { name: text("c") }
 let old = q.name
 q.name = s
 io.print(q.name)
 io.print(".")
 io.print(old)`},
	{"text waiting for a call when ? returns", "none", `let s = text("a")
 match pair(s, Option<str>.None) { Option.Some(p) => {}, Option.None => { io.print("none") } }`},
	{"text kept in a loop", "4", `var v = vec.Vec<str>.new()
 let s = text("ab")
 for i in 0..4 { v.push(s) }
 io.print(v.len())`},
}

const containersHelpers = `
fn set(inout r: R) { r.id = 3 }
fn echo(s: str) { io.print(s) }
fn echo2(s: str) { echo(s) }
fn keep(sink s: str) -> str { return s }
fn again(s: str) -> str { let t = s
 return t }
struct P { name: str }
enum Named { Name(str), Nobody }
struct Two { a: str, b: str }
fn pair(a: str, sink o: Option<str>) -> Option<Two> { return Option.Some(Two { a: a, b: o? }) }
fn with(s: str, f: fn(str)) { f(s) }
fn tags() -> vec.Vec<str> { var v = vec.Vec<str>.new()
 v.push(text("a"))
 return v }
struct Doc { title: str, tags: vec.Vec<str> }
`

func containerProgram(body string) string {
	return containersPrelude + containersHelpers + "fn main() -> i32 { " + body + "\n return 0 }\n"
}

func TestContainers(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
	cases := []struct{ name, want, src string }{
		{"index", "main.aster:LINE: index out of bounds", "var v = nums(3)\n /*HERE*/ v[3] = 1"},
		{"index in another function", "main.aster:LINE: index out of bounds", "let v = nums(0)\n /*HERE*/ io.print(v[0])"},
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
 panic(s)`},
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

func TestViewsCannotBeKept(t *testing.T) {
	t.Parallel()
	cases := []struct{ name, want, src, decls string }{
		{"slice view in a variable", "a slice cannot be kept in a variable", `let v = nums(1)
 let t = v.as_slice()`, ""},
		{"extended with itself", "aliasing violation", `var v = nums(2)
 v.extend(v.as_slice())`, ""},
		{"changed while viewed", "cannot change \"v\" in the same statement as as_slice() on it", `var v = nums(1)
 both(v.as_slice(), grow(inout v))`, `fn both(s: Slice<i32>, n: i32) {}
fn grow(inout v: vec.Vec<i32>) -> i32 { v.push(1)
 return 0 }`},
		{"write through a view of a let", "cannot assign to immutable variable \"v\"", `let v = nums(1)
 v.as_slice()[0] = 1`, ""},
		{"accessor returning a local's view", "must return a view of self", ``, `struct A { v: vec.Vec<i32> }
impl A { borrow t(self) -> Slice<i32> { let x = nums(1)
 return x.as_slice() } }`},
		{"accessor returning its argument", "must return a view of self", ``, `struct A { n: i32 }
impl A { borrow t(self, x: Slice<i32>) -> Slice<i32> { return x } }`},
		{"accessor returning a literal slice", "must return a view of self", ``, `struct A { n: i32 }
impl A { borrow t(self) -> Slice<i32> { return [1] } }`},
		{"view operation in safe code", "is unsafe", ``, `fn f(p: Ptr<u8>) -> usize { return p.as_str(3).len() }`},
		{"@copy struct with text", "@copy", ``, `@copy
struct C { s: str }`},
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
	t.Parallel()
	code, out, errOut := buildProjectAndRun(t, containersPrelude+containersHelpers+`
struct Page { title: str, rows: vec.Vec<str>, nums: vec.Vec<i32> }
impl Page {
 fn name(self) -> str { if self.title.len() == 0 { return "untitled" }
 return self.title }
 borrow all(self) -> Slice<i32> { return self.nums.as_slice() }
 borrow first(self) -> Slice<i32> { return self.all() }
}
fn main() -> i32 { var p = Page { title: "", rows: tags(), nums: nums(3) }
 io.print(p.name())
 p.title = text("T")
 io.print(p.name())
 io.print(p.rows[0])
 show(p.first())
 return 0 }`)
	if want := "untitledTa012;"; code != 0 || out != want {
		t.Fatalf("exit %d, output %q, stderr %q, want %q", code, out, errOut, want)
	}
}

func TestBoundedImpls(t *testing.T) {
	t.Parallel()
	root := writeProject(t, map[string]string{"app/main.aster": containerProgram(`let v = rs(1)
 v.contains(R { id: 1 })`)})
	err := driver.CheckProject(root, "app", packageOptions(t))
	if err == nil || !strings.Contains(err.Error(), `type std/vec.Vec<R> has no method "contains" because R does not implement Eq`) {
		t.Fatalf("got %v", err)
	}
}

// An instance is the same type in every package, and its methods see the names of the package that declares it.
func TestGenericStructAcrossPackages(t *testing.T) {
	t.Parallel()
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

// Other packages resolve the fields and method signatures of a pub generic struct, so those may use only pub names.
// Its method bodies are compiled where it is declared (D3), and may use anything.
func TestPubGenericStructUsesOnlyPubNames(t *testing.T) {
	t.Parallel()
	cases := []struct{ name, want, src string }{
		{"type", `private type "P"`, `struct P { n: i32 }
pub struct C<T> { v: T, p: Ptr<P> }`},
		{"type in a signature", `private type "P"`, `struct P { n: i32 }
pub struct C<T> { v: T }
impl<T> C<T> { fn f(self, p: P) {} }`},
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
	root := writeProject(t, map[string]string{"lib/l.aster": `fn help() {}
const K: i32 = 1
struct P { n: i32 }
pub struct C<T> { v: T }
impl<T> C<T> { pub fn f(self, help: i32) -> i32 { return help }
 pub fn g(self) -> i32 { help()
 let p = P { n: K }
 return p.n } }
struct D<T> { v: T }
impl<T> D<T> { fn f(self) { help() } }
`})
	if err := driver.CheckProject(root, "lib", packageOptions(t)); err != nil {
		t.Fatal(err)
	}
}

func TestPrivateMembersOfImportedGenericStruct(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
	root := writeProject(t, map[string]string{"app/main.aster": `import "std/io"
fn main() -> i32 { while true { match io.read_line() {
 Option.Some(l) => { io.print(l.len())
 io.print(l)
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

// Threads copy and drop the same text at once, so its count must be updated atomically.
func TestTextSharedBetweenThreads(t *testing.T) {
	t.Parallel()
	src := `import "std/io"
import "std/vec"
import "std/core"
import "std/thread"
struct Job { name: str, n: i32 }
fn work(sink j: Job) -> i32 { var v = vec.Vec<str>.new()
 for i in 0..2000 { v.push(j.name)
  if v.len() > 10 { v.clear() } }
 return j.n }
fn main() -> i32 { var b = core.Builder.new()
 b.push("shared")
 let s = b.to_str()
 var hs = vec.Vec<thread.JoinHandle<i32>>.new()
 for i in 0..8 { hs.push(thread.spawn([sink s, sink i] || work(Job { name: s, n: i }))) }
 var sum = 0
 while !hs.is_empty() { sum += hs.remove(0).join() }
 io.print(s)
 io.print(sum)
 return 0 }
`
	code, out, errOut := buildProjectAndRun(t, src)
	if code != 0 || out != "shared28" {
		t.Fatalf("exit %d, output %q, stderr %q", code, out, errOut)
	}
	if len(sanitizerModes()) == 0 {
		return
	}
	for _, san := range requireSanitizers(t) {
		if code, out := runSanitized(t, sanitizedProgram(t, src, san)); code != 0 || out != "shared28" {
			t.Fatalf("%s: exit %d, output %q", san, code, out)
		}
	}
}
