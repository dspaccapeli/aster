package tests

import (
	"strings"
	"testing"

	"aster-lang/internal/driver"
)

const argNamesLib = `
pub fn copy(inout to: i32, from: i32) { to = from }
pub struct P<T> { pub v: T }
impl<T> P<T> {
    pub fn new(sink v: T) -> P<T> { return P { v: v } }
    pub fn set(inout self, sink v: T, twice: bool) { self.v = v }
    pub fn map<U>(self, f: fn(T) -> U, other: U) -> U { return f(self.v) }
}
`

const argNamesApp = `import "std/io"
import "std/json"
import "lib"
import "std/core"
trait Put { fn put(inout self, sink item: Job, at: usize) }
struct Job { id: i32 }
impl Drop for Job { fn drop(inout self) { io.println(self.id) } }
struct Q { n: i32 }
impl Put for Q { fn put(inout self, sink item: Job, at: usize) { self.n += item.id } }
struct C { a: i32 }
impl core.Encode for C {}
impl core.Decode for C {}
fn area(x: i32, y: i32, w: i32, h: i32) -> i32 { return (w - x) * (h - y) }
fn both<T: Put>(inout t: T) { t.put(item: Job { id: 1 }, at: 0) }
fn apply(f: fn(i32) -> i32, n: i32) -> i32 { return f(n) }
fn pick<T: Clone>(a: T, b: T, first: bool) -> T { if first { return a.clone() } return b.clone() }

fn decode(sink e: core.Event, next: inout fn() -> Result<core.Event, core.DecodeError>) -> Result<C, core.DecodeError> {
    return C.decode(first: sink e, next: inout next)
}

fn main() {
    fn local(a: i32, b: i32) -> i32 { return a - b }
    io.println(area(1, 2, w: 10, h: 12))
    io.println(area(x: 1, 2, w: 10, 12))
    var n = 0
    lib.copy(to: inout n, from: 7)
    io.println(n)
    var q = Q { n: 0 }
    both(t: inout q)
    let j = Job { id: 5 }
    q.put(item: sink j, at: 2)
    io.println(q.n)
    io.println(apply(f: |x| x * 2, n: 4))
    io.println(pick(a: "a", b: "b", first: false))
    io.println(local(a: 5, b: 2))
    var p = lib.P<i32>.new(v: 3)
    p.set(4, twice: true)
    io.println(p.map(f: |x| x + 1, other: 9))
    io.println("abc".eq(other: "abc"))
    io.println((C { a: 1 }).eq(other: C { a: 1 }))
    let text = json.encode(v: C { a: 1 })
    io.println(json.Decoder<C>.decode(s: text).unwrap() == C { a: 1 })
    if true { io.println(area(x: 0, y: 0, w: 2, h: 3)) }
}
`

const argNamesWant = "90\n90\n7\n1\n5\n6\n8\nb\n3\n5\ntrue\ntrue\ntrue\n6\n"

// Arguments can have names in calls of all kinds of declared functions, also imported ones and those the compiler writes.
func TestArgumentNames(t *testing.T) {
	t.Parallel()
	root := writeProject(t, map[string]string{"lib/lib.aster": argNamesLib, "app/main.aster": argNamesApp})
	opts := packageOptions(t)
	opts.Output = root + "/bin"
	if _, err := driver.BuildProject(root, "app", opts); err != nil {
		t.Fatal(err)
	}
	if code, out := runSanitized(t, opts.Output); code != 0 || out != argNamesWant {
		t.Fatalf("exit %d, output:\n%s", code, out)
	}

	// The names are part of the interface, so a build does not reuse what it made for the old ones.
	writeFile(t, root+"/lib/lib.aster", strings.Replace(argNamesLib, "from: i32) { to = from }", "value: i32) { to = value }", 1))
	_, err := driver.BuildProject(root, "app", opts)
	if want := `"copy" has no parameter "from": argument 2 is for "value"`; err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("want an error containing %q, got: %v", want, err)
	}
}

func TestArgumentNameErrors(t *testing.T) {
	t.Parallel()
	const decls = `
enum E { A(i32) }
trait Put { fn put(self, item: i32) }
struct Q { n: i32 }
impl Put for Q { fn put(self, _: i32) {} }
fn copy(to: i32, from: i32) {}
fn same<T>(x: T, y: T) {}
fn skip(_: i32) {}
fn change(inout n: i32) {}
`
	const noName = "is for a parameter without a name: leave out"
	cases := []struct{ name, src, want string }{
		{"swapped", "fn f() { copy(from: 1, to: 2) }", `argument 1 to "copy" is for "to", not "from"`},
		{"swapped after one without", "fn f() { copy(1, to: 2) }", `argument 2 to "copy" is for "from", not "to"`},
		{"swapped in a generic call", "fn f() { same(y: 1, x: 2) }", `argument 1 to "same" is for "x", not "y"`},
		{"unknown", "fn f() { copy(1, src: 2) }", `"copy" has no parameter "src": argument 2 is for "from"`},
		{"one too many", "fn f() { copy(to: 1, from: 2, more: 3) }", `expects 2 argument(s), got 3`},
		{"a parameter that an impl ignores", "fn f(q: Q) { q.put(item: 1) }", noName + " `item:`"},
		{"unknown for a bound", "fn f<T: Put>(q: T) { q.put(thing: 1) }", `"put" has no parameter "thing": argument 1 is for "item"`},
		{"an impl with another name", "impl Put for E { fn put(self, thing: i32) {} }", "parameter 2 of \"put\" is called \"thing\", but \"item\" in trait Put: use the same name, or `_` to ignore it"},
		{"an impl that swaps names", "trait Cp { fn cp(self, to: i32, from: i32) }\nimpl Cp for Q { fn cp(self, from: i32, to: i32) {} }", "parameter 2 of \"cp\" is called \"from\", but \"to\" in trait Cp"},
		{"an impl that moves a name to an unnamed slot", "trait Cp { fn cp(self, to: i32, _: i32) }\nimpl Cp for Q { fn cp(self, _: i32, to: i32) {} }", "parameter 3 of \"cp\" is called \"to\", but \"_\" in trait Cp"},
		{"an impl of a built-in trait", "impl Eq for Q { fn eq(self, o: Q) -> bool { return true } }", "parameter 2 of \"eq\" is called \"o\", but \"other\" in trait Eq"},
		{"mode first", "fn f() { var a = 1\n change(inout n: a) }", "the name of an argument goes before its mode: write `n: inout ...`"},
		{"a mode is still needed", "fn f() { var a = 1\n change(n: a) }", `requires 'inout' at call site`},
		{"a parameter that is ignored", "fn f() { skip(_: 1) }", noName + " `_:`"},
		{"a callable", "fn f(g: fn(i32)) { g(x: 1) }", noName + " `x:`"},
		{"a function in a variable", "fn f() { let g = change\n var a = 1\n g(n: inout a) }", noName + " `n:`"},
		{"a payload", "fn f() { let e = E.A(value: 1) }", noName + " `value:`"},
		{"an inferred payload", "fn f() { let e = Option.Some(value: 1) }", noName + " `value:`"},
		{"get of a slice", "fn f(s: Slice<i32>) { let x = s.get(i: 0) }", noName + " `i:`"},
		{"wrapping_add", "fn f() { let x = (1).wrapping_add(other: 2) }", noName + " `other:`"},
		{"panic", `fn f() { panic(msg: "x") }`, noName + " `msg:`"},
		{"a method of Ptr", "unsafe fn f(p: Ptr<i32>) -> Ptr<i32> { return p.add(n: 1) }", noName + " `n:`"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := writeProject(t, map[string]string{"app/main.aster": decls + tc.src + "\nfn main() {}\n"})
			err := driver.CheckProject(root, "app", packageOptions(t))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("want an error containing %q, got: %v", tc.want, err)
			}
			errors := 1
			if tc.name == "an impl that swaps names" {
				errors = 2
			}
			if n := strings.Count(err.Error(), "error:"); n != errors {
				t.Errorf("want %d error(s), got:\n%v", errors, err)
			}
		})
	}
}
