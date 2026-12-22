package tests

import (
	"strings"
	"testing"

	"aster-lang/internal/driver"
)

// Every R prints its id when dropped and dot() prints a dot, so the output shows when each value goes. A sink
// parameter takes its argument without a keyword at the call site, whatever kind of call it is.
const implicitSinkPrelude = `
extern "C" fn putchar(c: i32) -> i32
struct R { id: i32 }
impl Drop for R { fn drop(inout self) { unsafe { putchar(48 + self.id) } } }
@copy struct C { n: i32 }
fn dot() { unsafe { putchar(46) } }
fn mk(i: i32) -> R { return R { id: i } }
fn none() -> Option<i32> { return Option.None }
fn eat(sink r: R) -> i32 { dot()
 return r.id }
fn peek(r: R) -> i32 { return r.id }
fn eat2(sink a: R, sink b: R) { dot() }
fn eat_n(sink r: R, n: i32) -> i32 { return r.id + n }
fn eat_c(sink c: C) -> i32 { return c.n }
fn eat_s(sink s: str) -> usize { return s.len() }
fn eat_g<T>(sink x: T) { dot() }
fn feed(sink r: R, f: fn(sink R) -> i32) -> i32 { return f(r) }
fn early(sink r: R, stop: bool) -> i32 { if stop { return 0 }
 dot()
 return r.id }
impl R { fn absorb(self, sink other: R) -> i32 { dot()
 return self.id + other.id } }
trait Sinker { fn sink_into(self, sink r: R) -> i32 }
impl Sinker for C { fn sink_into(self, sink r: R) -> i32 { return eat(r) } }
fn via<T: Sinker>(s: T, sink r: R) -> i32 { return s.sink_into(r) }
`

func TestImplicitSinkRuns(t *testing.T) {
	cases := []struct{ name, want, body string }{
		{"last use of a variable moves it", ".1.", `let r = mk(1)
 let n = eat(r)
 dot()`},
		{"a read-only parameter borrows instead", ".1", `let r = mk(1)
 let n = peek(r)
 dot()`},
		{"temporary", ".1.", `let n = eat(mk(1))
 dot()`},
		{"two arguments, dropped by the callee", ".21.", `let a = mk(1)
 let b = mk(2)
 eat2(a, b)
 dot()`},
		{"method argument", ".21", `let a = mk(1)
 let n = a.absorb(mk(2))`},
		{"generic", ".1.", `let r = mk(1)
 eat_g(r)
 dot()`},
		{"trait method through a bound", ".1.", `let r = mk(1)
 let n = via(C { n: 0 }, r)
 dot()`},
		{"function value", ".1.", `let f: fn(sink R) -> i32 = eat
 let r = mk(1)
 let n = f(r)
 dot()`},
		{"scoped closure", ".1.", `let r = mk(1)
 let n = feed(r, |x| eat(x))
 dot()`},
		{"owned closure", ".1.", `let f: fn(sink R) -> i32 = [] |x| eat(x)
 let r = mk(1)
 let n = f(r)
 dot()`},
		{"Ptr.write", ".1", `let r = mk(1)
 unsafe {
     let p = Ptr<R>.alloc(1)
     p.write(r)
     dot()
     p.drop_in_place()
     p.free()
 }`},
		{"a @copy value is copied", "2", `let c = C { n: 1 }
 let n = eat_c(c) + eat_c(c)
 unsafe { putchar(48 + n) }`},
		{"a str is shared", "4", `let s = "ab"
 let n = eat_s(s) + eat_s(s)
 unsafe { putchar(48 + n as i32) }`},
		{"callee returns early", "1.", `let n = early(mk(1), true)
 dot()`},
		{"callee runs to the end", ".1.", `let n = early(mk(1), false)
 dot()`},
		{"a fresh value each iteration", ".1.2", `for i in 1..3 { let r = mk(i)
 let n = eat(r) }`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			src := implicitSinkPrelude + "fn main() -> i32 {\n " + tc.body + "\n return 0\n}\n"
			code, out := buildAndRun(t, src)
			if code != 0 || out != tc.want {
				t.Fatalf("exit %d, output %q, want %q", code, out, tc.want)
			}
		})
	}
}

// A ? that returns before the call is made leaves the argument with its owner, which drops it once.
func TestImplicitSinkEarlyReturnBeforeCall(t *testing.T) {
	src := implicitSinkPrelude + `fn g() -> Option<i32> {
    let r = mk(1)
    return Option.Some(eat_n(r, none()?))
}
fn main() -> i32 {
    let o = g()
    dot()
    return 0
}
`
	code, out := buildAndRun(t, src)
	if code != 0 || out != "1." {
		t.Fatalf("exit %d, output %q, want %q", code, out, "1.")
	}
}

func TestImplicitSinkRejections(t *testing.T) {
	cases := []struct{ name, src, want string }{
		{"call-site sink is gone", "fn f() { let r = mk(1)\n let n = eat(sink r) }",
			"'sink' is not written at a call site: a sink parameter moves its argument, so write `f(x)` instead of `f(sink x)`"},
		{"call-site sink on a method", "fn f(a: R) { let n = a.absorb(sink mk(2)) }", "'sink' is not written at a call site"},
		{"call-site let is gone", "fn f() { let r = mk(1)\n let n = eat(let r) }", "`let` is not a parameter mode: leave it out, the parameter decides whether the argument is borrowed or moved"},
		{"inout for a sink parameter", "fn f() { var r = mk(1)\n let n = eat(inout r) }", `argument 1 to "eat" is a sink parameter, cannot pass inout: write it without 'inout'`},
		{"borrowed parameter", "fn f(r: R) -> i32 { return eat(r) }", `cannot move out of borrowed parameter "r"`},
		{"inout parameter", "fn f(inout r: R) -> i32 { return eat(r) }", `cannot move out of borrowed parameter "r"`},
		{"moved twice", "fn f() { let r = mk(1)\n let a = eat(r)\n let b = eat(r) }", `use of moved value "r"`},
		{"the same value to two sink parameters", "fn f() { let r = mk(1)\n eat2(r, r) }", "cannot pass \"r\" as sink while it is already passed as sink"},
		{"read and moved in one call", "fn both(r: R, sink s: R) {}\nfn f() { let r = mk(1)\n both(r, r) }", "already passed as read-only in the same call"},
		{"changed and moved in one call", "fn both(inout r: R, sink s: R) {}\nfn f() { var r = mk(1)\n both(inout r, r) }", "already passed as inout in the same call"},
		{"moved inside its own argument list", "fn f() { let r = mk(1)\n let n = eat_n(r, peek(r)) }", `use of moved value "r"`},
		{"a field", "struct P { a: R, b: R }\nfn f(sink p: P) -> i32 { return eat(p.a) }", "partial move out of struct field"},
		{"moved in one branch", "fn f(b: bool) { let r = mk(1)\n if b { let n = eat(r) }\n let m = peek(r) }", "conditional move"},
		{"moved in a loop", "fn f() { let r = mk(1)\n while true { let n = eat(r) } }", "cannot move variable \"r\" defined outside loop"},
		{"captured by a scoped closure", "fn f() { let r = mk(1)\n let n = feed(mk(2), [r] |x| eat(r)) }", `cannot move "r" out of a closure that only borrows it`},
		{"a borrowed generic value", "fn f<T>(x: T) { eat_g(x) }", `cannot move out of borrowed parameter "x"`},
		{"through a function value", "fn f(g: fn(sink R) -> i32, r: R) -> i32 { return g(r) }", `cannot move out of borrowed parameter "r"`},
		{"Ptr.write of a borrowed value", "fn f(p: Ptr<R>, r: R) { unsafe { p.write(r) } }", `cannot move out of borrowed parameter "r"`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, text, err := driver.CheckSource("neg.aster", []byte(implicitSinkPrelude+tc.src+"\nfn main() -> i32 { return 0 }\n"))
			if err == nil || !strings.Contains(text, tc.want) {
				t.Fatalf("want an error containing %q, got:\n%s", tc.want, text)
			}
		})
	}
}
