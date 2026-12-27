package tests

import (
	"path/filepath"
	"strings"
	"testing"

	"aster-lang/internal/driver"
)

// A path that returns goes to neither the head of a loop nor the code after it, so it may move a variable from outside the
// loop (SPEC §4.5). Every R prints its id when dropped and dot() prints a dot, so the output shows that each is dropped once.
const loopReturnPrelude = `import "std/core"
import "std/vec"
extern "C" fn putchar(c: i32) -> i32
struct R { id: i32 }
impl Drop for R { fn drop(inout self) { unsafe { putchar(48 + self.id) } } }
fn dot() { unsafe { putchar(46) } }
fn mk(i: i32) -> R { return R { id: i } }
fn eat(sink r: R) -> bool { return r.id > 0 }
fn wrap(sink r: R) -> Option<R> { return Option.Some(r) }
fn fail(stop: bool) -> Option<i32> { if stop { return Option.None }
 return Option.Some(1) }
`

func TestReturnFromALoop(t *testing.T) {
	t.Parallel()
	cases := []struct{ name, want, fn, body string }{
		{"the variable itself", "..1", `fn f() -> R { let r = mk(1)
 var n = 0
 while true { n += 1
  dot()
  if n == 2 { return r } } }`, `let r = f()`},
		{"in a new value", ".1", `fn f() -> Option<R> { let r = mk(1)
 for i in 0..5 { if i == 3 { return Option.Some(r) } }
 return Option.None }`, `let r = f()
 dot()`},
		{"given to a call", ".1", `fn f() -> Option<R> { let r = mk(1)
 for i in 0..5 { if i == 3 { return wrap(sink r) } }
 return Option.None }`, `let r = f()
 dot()`},
		{"by a method that uses it up", "xxx", `fn f() -> str { var b = core.Builder.new()
 while true { b.push("x")
  if b.len() == 3 { return b.into_str() } } }`, `for i in 0..f().len() { unsafe { putchar(120) } }`},
		{"in a statement before the return", "1.", `fn f() { let r = mk(1)
 for i in 0..5 { if i == 3 { eat(sink r)
   return } } }`, `f()
 dot()`},
		{"the loop ends first", ".121", `fn f(n: i32) -> R { let r = mk(1)
 for i in 0..n { if i == 3 { return r } }
 dot()
 return mk(2) }`, `let r = f(9)
 let s = f(2)`},
		{"out of two loops", "9.5", `fn f(sink r: R) -> R { let other = mk(9)
 for i in 0..3 { for j in 0..3 { if i * j == 2 { return r } } }
 return other }`, `let r = f(mk(5))
 dot()`},
		{"the container that is visited", ".12", `fn f(sink v: vec.Vec<R>) -> vec.Vec<R> { for r in v { if r.id == 1 { return v } }
 return vec.Vec<R>.new() }`, `var v = vec.Vec<R>.new()
 v.push(mk(2))
 v.push(mk(1))
 let w = f(sink v)
 dot()`},
		{"in an arm of a match", ".1", `fn f() -> R { let r = mk(1)
 while true { match fail(false) { Option.Some(n) => return r
   Option.None => dot() } } }`, `let r = f()
 dot()`},
		{"when a question mark returns early", "1.", `fn f() -> Option<i32> { let r = mk(1)
 for i in 0..5 { let n = fail(i == 2)? }
 return Option.Some(2) }`, `let n = f()
 dot()`},
		{"moved and given a new value in each round", "123.", `fn f() { var r = mk(1)
 for i in 2..4 { eat(sink r)
  r = mk(i) } }`, `f()
 dot()`},
		{"out of a loop in a closure", ".1", `fn f() -> sink fn() -> R { let r = mk(1)
 return [sink r] || { while true { return r } } }`, `let g = f()
 let r = g()
 dot()`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			src := loopReturnPrelude + tc.fn + "\nfn main() -> i32 {\n " + tc.body + "\n return 0\n}\n"
			if exit, out := buildAndRun(t, src); exit != 0 || out != tc.want {
				t.Fatalf("exit %d, got %q, want %q", exit, out, tc.want)
			}
			for _, san := range sanitizerModes() {
				if exit, out := runSanitized(t, sanitizedProgram(t, src, san)); exit != 0 || !strings.Contains(out, tc.want) || hasSanitizerReport(out) {
					t.Fatalf("%s: exit %d, got %q, want %q", san, exit, out, tc.want)
				}
			}
		})
	}
}

// Any other path may reach a use of the variable, in the next round or after the loop.
func TestMovesThatALoopCannotMake(t *testing.T) {
	t.Parallel()
	const outside = `cannot move variable "r" defined outside loop, unless this path returns`
	cases := []struct{ name, want, body string }{
		{"goes round again", outside, `for i in 0..2 { eat(sink r) }`},
		{"only sometimes returns", outside, `for i in 0..2 { eat(sink r)
  if i == 1 { return 0 } }`},
		{"break", outside, `while true { eat(sink r)
  break }`},
		{"continue", outside, `for i in 0..2 { if i == 0 { eat(sink r)
   continue }
  return 0 }`},
		// The condition was false after it took r, so r is gone after the loop although the body always returns.
		{"condition", outside, `while eat(sink r) { return 0 }`},
		{"the inner of two loops", outside, `for i in 0..2 { for j in 0..2 { eat(sink r) }
  return 0 }`},
		{"used after the move", `use of moved value "r"`, `while true { eat(sink r)
  return r.id }`},
		{"given a new value only inside", `conditional move: variable "r"`, `eat(sink r)
 for i in 0..2 { r = mk(2) }`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			src := loopReturnPrelude + "fn main() -> i32 {\n var r = mk(1)\n " + tc.body + "\n return 0\n}\n"
			root := writeProject(t, map[string]string{"neg.aster": src})
			if err := driver.CheckFile(filepath.Join(root, "neg.aster"), packageOptions(t)); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("want an error containing %q, got: %v", tc.want, err)
			}
		})
	}
}
