package tests

import (
	"path/filepath"
	"strings"
	"testing"

	"aster-lang/internal/driver"
)

// An argument that a call gets as a copy is evaluated before the call starts, so it counts for exclusivity no more than any
// other computed value does (SPEC §4.4). Each program prints what the callee saw after it changed the place the argument
// came from: a copy passed as a pointer to that place would show the new value, or freed memory.
const argumentCopyPrelude = `import "std/core"
import "std/io"
import "std/vec"
const LONG: str = "text that is longer than fifteen bytes"
struct L { pos: i64, name: str, kept: vec.Vec<str> }
fn mk_l() -> L { return L { pos: 4, name: LONG[0..38], kept: vec.Vec<str>.new() } }
impl L {
 fn at(inout self, n: i64) { self.pos = 100
  io.println(n) }
 fn say(inout self, s: str) { self.name = "gone, and also longer than fifteen bytes"
  io.println(s) }
 fn keep(inout self, sink s: str) { self.name = "gone, and also longer than fifteen bytes"
  self.kept.push(s) }
}
@copy struct P { a: i64, b: i64, c: i64 }
impl P { fn sum(self, inout p: P) -> i64 { p.a = 50
 return self.a + self.b + self.c } }
struct Box<T> { v: T, n: i64 }
impl<T: core.Display> Box<T> { fn put(inout self, sink new: T, x: T) { self.v = new
 io.println(x) } }
fn set(inout a: i64, b: i64) { a = 9
 io.println(b) }
fn set_first(b: i64, inout a: i64) { a = 9
 io.println(b) }
fn set_p(inout p: P, q: P) { p.a = 9
 io.println(q.a) }
fn set_g<T: core.Display>(inout a: T, sink new: T, x: T) { a = new
 io.println(x) }
fn show<T: core.Display>(x: T, n: i64) { io.println(x) }
fn bump(inout n: i64) -> i64 { n += 1
 return n }
fn fill(inout v: vec.Vec<i64>) -> i64 { for i in 0..5000 { v.push(9) }
 return 0 }
fn ones() -> vec.Vec<i64> { var v = vec.Vec<i64>.new()
 v.push(1)
 return v }
fn then(n: i64, f: inout fn()) { f()
 io.println(n) }
fn call(f: fn(inout i64, i64), inout n: i64) { f(inout n, n) }
`

func TestArgumentsPassedAsCopies(t *testing.T) {
	t.Parallel()
	cases := []struct{ name, want, body string }{
		{"a field of the receiver", "4", `var l = mk_l()
 l.at(l.pos)`},
		{"the variable itself", "1", `var n: i64 = 1
 set(inout n, n)`},
		{"before the inout argument", "1", `var n: i64 = 1
 set_first(n, inout n)`},
		{"a @copy struct", "1", `var p = P { a: 1, b: 2, c: 3 }
 set_p(inout p, p)`},
		{"a @copy receiver", "6", `var p = P { a: 1, b: 2, c: 3 }
 io.println(p.sum(inout p))`},
		{"a parameter of generic type", "1", `var n: i64 = 1
 set_g(inout n, 9, n)`},
		{"a method of a generic type", "5", `var b = Box<i64> { v: 5, n: 1 }
 b.put(7, b.v)`},
		{"an element, while the vector grows", "1", `var v = ones()
 while v.len() < 5000 { v.push(v[0]) }
 io.println(v[4999])`},
		{"text given to a sink parameter", "text that is longer than fifteen bytes", `var l = mk_l()
 l.keep(l.name)
 io.println(l.kept[0])`},
		{"an element that is text", "text that is longer than fifteen bytes", `var v = vec.Vec<str>.new()
 v.push(LONG[0..38])
 while v.len() < 5000 { v.push(v[0]) }
 io.println(v[4999])`},
		{"a part of a text", "text that is longer", `var l = mk_l()
 l.say(l.name[0..19])`},
		{"all of a text as a part", "text that is longer than fifteen bytes", `var l = mk_l()
 l.say(l.name[0..38])`},
		{"a closure changes it", "1", `var n: i64 = 1
 then(n, [n] || { n = 9 })`},
		{"given to a closure", "1", `var n: i64 = 1
 call(|a, b| { a = 9
  io.println(b) }, inout n)`},
		{"a later argument changes it", "1", `var n: i64 = 1
 show(n, bump(inout n))`},
		{"a later argument frees where it was", "1", `var v = ones()
 show(v[0], fill(inout v))`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			src := argumentCopyPrelude + "fn main() -> i32 {\n " + tc.body + "\n return 0\n}\n"
			if exit, out := buildAndRun(t, src); exit != 0 || strings.TrimSpace(out) != tc.want {
				t.Fatalf("exit %d, got %q, want %q", exit, out, tc.want)
			}
			for _, san := range sanitizerModes() {
				if exit, out := runSanitized(t, sanitizedProgram(t, src, san)); exit != 0 || strings.TrimSpace(out) != tc.want {
					t.Fatalf("%s: exit %d, got %q, want %q", san, exit, out, tc.want)
				}
			}
		})
	}
}

// What a call only borrows is still used in place, so nothing else in the call may change it.
func TestArgumentsThatAreNotCopies(t *testing.T) {
	t.Parallel()
	const aliasing = "aliasing violation"
	cases := []struct{ name, body string }{
		{"text that is lent", `var l = mk_l()
 l.say(l.name)`},
		{"an element that is lent", `var v = vec.Vec<str>.new()
 show_and(inout v, v[0])`},
		{"a move-only struct", `var l = mk_l()
 both(inout l, l)`},
		{"a view", `var v = ones()
 over(inout v, v.as_slice())`},
		{"a part of a view", `var v = ones()
 over(inout v, v.as_slice()[0..1])`},
		{"changed twice", `var n: i64 = 1
 twice(inout n, inout n)`},
		{"a closure that reads it", `var n: i64 = 1
 with(inout n, [n] || n + 1)`},
	}
	const fns = `fn show_and(inout v: vec.Vec<str>, s: str) {}
fn both(inout a: L, b: L) {}
fn over(inout v: vec.Vec<i64>, s: Slice<i64>) {}
fn twice(inout a: i64, inout b: i64) {}
fn with(inout a: i64, f: fn() -> i64) {}
`
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			src := argumentCopyPrelude + fns + "fn main() -> i32 {\n " + tc.body + "\n return 0\n}\n"
			root := writeProject(t, map[string]string{"neg.aster": src})
			if err := driver.CheckFile(filepath.Join(root, "neg.aster"), packageOptions(t)); err == nil || !strings.Contains(err.Error(), aliasing) {
				t.Fatalf("want an error containing %q, got: %v", aliasing, err)
			}
		})
	}
}
