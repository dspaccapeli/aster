package tests

import (
	"strings"
	"testing"

	"aster-lang/internal/driver"
)

// Every R prints its id when dropped and dot() prints a dot, so the output shows when each value goes. A call writes
// `sink` before a variable that it takes, whatever kind of call it is, and not before a copy, a text or a new value.
const sinkArgPrelude = `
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
fn feed(sink r: R, f: fn(sink R) -> i32) -> i32 { return f(sink r) }
fn early(sink r: R, stop: bool) -> i32 { if stop { return 0 }
 dot()
 return r.id }
impl R { fn absorb(self, sink other: R) -> i32 { dot()
 return self.id + other.id }
 fn finish(sink self) -> i32 { return eat(sink self) } }
fn some(sink r: R) -> Option<R> { return Option.Some(r) }
fn run(sink f: sink fn()) { f() }
fn call(f: fn()) { f() }
trait Sinker { fn sink_into(self, sink r: R) -> i32 }
impl Sinker for C { fn sink_into(self, sink r: R) -> i32 { return eat(sink r) } }
fn via<T: Sinker>(s: T, sink r: R) -> i32 { return s.sink_into(sink r) }
`

func TestSinkArgumentRuns(t *testing.T) {
	t.Parallel()
	cases := []struct{ name, want, body string }{
		{"last use of a variable moves it", ".1.", `let r = mk(1)
 let n = eat(sink r)
 dot()`},
		{"a read-only parameter borrows instead", ".1", `let r = mk(1)
 let n = peek(r)
 dot()`},
		{"temporary", ".1.", `let n = eat(mk(1))
 dot()`},
		{"two arguments, dropped by the callee", ".21.", `let a = mk(1)
 let b = mk(2)
 eat2(sink a, sink b)
 dot()`},
		{"method argument", ".21", `let a = mk(1)
 let n = a.absorb(mk(2))`},
		{"generic", ".1.", `let r = mk(1)
 eat_g(sink r)
 dot()`},
		{"trait method through a bound", ".1.", `let r = mk(1)
 let n = via(C { n: 0 }, sink r)
 dot()`},
		{"function value", ".1.", `let f: fn(sink R) -> i32 = eat
 let r = mk(1)
 let n = f(sink r)
 dot()`},
		{"lent closure", ".1.", `let r = mk(1)
 let n = feed(sink r, |x| eat(sink x))
 dot()`},
		{"owned closure", ".1.", `let f: fn(sink R) -> i32 = [] |x| eat(sink x)
 let r = mk(1)
 let n = f(sink r)
 dot()`},
		{"in parentheses", ".1.", `let r = mk(1)
 let n = eat(sink (r))
 dot()`},
		{"a consuming receiver has no marker", ".1.", `let r = mk(1)
 let n = r.finish()
 dot()`},
		{"a constructor has no marker", ".1.", `let r = mk(1)
 let o = Option.Some(r)
 match sink o { Option.Some(x) => { let n = eat(sink x) } _ => {} }
 dot()`},
		{"a closure in a variable, and a new one", ".1.2.", `let a = mk(1)
 let b = mk(2)
 let f: sink fn() = [sink a] || { let n = eat(sink a) }
 run(sink f)
 run([sink b] || { dot() })
 dot()`},
		{"Ptr.write", ".1", `let r = mk(1)
 unsafe {
     let p = Ptr<R>.alloc(1)
     p.write(sink r)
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
 let n = eat(sink r) }`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			src := sinkArgPrelude + "fn main() -> i32 {\n " + tc.body + "\n return 0\n}\n"
			code, out := buildAndRun(t, src)
			if code != 0 || out != tc.want {
				t.Fatalf("exit %d, output %q, want %q", code, out, tc.want)
			}
		})
	}
}

// A ? that returns before the call is made leaves the argument with its owner, which drops it once.
func TestSinkArgumentEarlyReturnBeforeCall(t *testing.T) {
	t.Parallel()
	src := sinkArgPrelude + `fn g() -> Option<i32> {
    let r = mk(1)
    return Option.Some(eat_n(sink r, none()?))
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

func TestSinkArgumentRejections(t *testing.T) {
	t.Parallel()
	cases := []struct{ name, src, want string }{
		{"no let at a call", "fn f() { let r = mk(1)\n let n = eat(let r) }", "`let` is not a parameter mode: leave it out, an argument without a mode is borrowed, copied or a new value"},
		{"inout for a sink parameter", "fn f() { var r = mk(1)\n let n = eat(inout r) }", `argument 1 to "eat" is a sink parameter, cannot pass inout: write it without 'inout'`},
		{"borrowed parameter", "fn f(r: R) -> i32 { return eat(sink r) }", `cannot move out of borrowed parameter "r"`},
		{"inout parameter", "fn f(inout r: R) -> i32 { return eat(sink r) }", `cannot move out of borrowed parameter "r"`},
		{"moved twice", "fn f() { let r = mk(1)\n let a = eat(sink r)\n let b = eat(sink r) }", `use of moved value "r"`},
		{"the same value to two sink parameters", "fn f() { let r = mk(1)\n eat2(sink r, sink r) }", "cannot pass \"r\" as sink while it is already passed as sink"},
		{"read and moved in one call", "fn both(r: R, sink s: R) {}\nfn f() { let r = mk(1)\n both(r, sink r) }", "already passed as read-only in the same call"},
		{"changed and moved in one call", "fn both(inout r: R, sink s: R) {}\nfn f() { var r = mk(1)\n both(inout r, sink r) }", "already passed as inout in the same call"},
		{"moved inside its own argument list", "fn f() { let r = mk(1)\n let n = eat_n(sink r, peek(r)) }", `use of moved value "r"`},
		{"a field", "struct P { a: R, b: R }\nfn f(sink p: P) -> i32 { return eat(p.a) }", "partial move out of struct field"},
		{"moved in one branch", "fn f(b: bool) { let r = mk(1)\n if b { let n = eat(sink r) }\n let m = peek(r) }", "conditional move"},
		{"moved in a loop", "fn f() { let r = mk(1)\n while true { let n = eat(sink r) } }", "cannot move variable \"r\" defined outside loop"},
		{"captured by a lent closure", "fn f() { let r = mk(1)\n let n = feed(mk(2), [r] |x| eat(sink r)) }", `cannot move "r" out of a closure that only borrows it`},
		{"a borrowed generic value", "fn f<T>(x: T) { eat_g(sink x) }", `cannot move out of borrowed parameter "x"`},
		{"through a function value", "fn f(g: fn(sink R) -> i32, r: R) -> i32 { return g(sink r) }", `cannot move out of borrowed parameter "r"`},
		{"Ptr.write of a borrowed value", "fn f(p: Ptr<R>, r: R) { unsafe { p.write(sink r) } }", `cannot move out of borrowed parameter "r"`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, text, err := driver.CheckSource("neg.aster", []byte(sinkArgPrelude+tc.src+"\nfn main() -> i32 { return 0 }\n"))
			if err == nil || !strings.Contains(text, tc.want) {
				t.Fatalf("want an error containing %q, got:\n%s", tc.want, text)
			}
		})
	}
}

// A variable that a call takes is marked with `sink`, also where nothing uses it afterwards.
func TestSinkArgumentNeedsMarker(t *testing.T) {
	t.Parallel()
	cases := []struct{ name, src, write string }{
		{"function, last use", "fn f() { let r = mk(1)\n let n = eat(r) }", "eat(sink r)"},
		{"one of several arguments", "fn f() { let r = mk(1)\n let n = eat_n(r, 1) }", "sink r"},
		{"parentheses", "fn f() { let r = mk(1)\n let n = eat((r)) }", "eat(sink r)"},
		{"method", "fn f(a: R) { let r = mk(1)\n let n = a.absorb(r) }", "absorb(sink r)"},
		{"generic", "fn f() { let r = mk(1)\n eat_g(r) }", "eat_g(sink r)"},
		{"a value of a type parameter", "fn f<T>(sink x: T) { eat_g(x) }", "eat_g(sink x)"},
		{"trait method through a bound", "fn f<T: Sinker>(s: T, sink r: R) -> i32 { return s.sink_into(r) }", "sink_into(sink r)"},
		{"trait method of a type", "fn f(sink r: R) -> i32 { return C { n: 0 }.sink_into(r) }", "sink_into(sink r)"},
		{"callable", "fn f(g: fn(sink R) -> i32, sink r: R) -> i32 { return g(r) }", "g(sink r)"},
		{"Ptr.write", "fn f(p: Ptr<R>, sink r: R) { unsafe { p.write(r) } }", "write(sink r)"},
		{"self", "impl C { fn go(sink self) { eat_g(self) } }\nimpl R { fn go(sink self) { eat_g(self) } }", "eat_g(sink self)"},
		{"a callable in a variable", "fn f(sink g: sink fn()) { run(g) }", "run(sink g)"},
		{"the payload of a variable", "fn f(sink o: Option<R>) -> Option<i32> { return Option.Some(eat(o?)) }", "eat(sink o?)"},
		{"a payload that a match owns", "fn f(sink o: Option<R>) { match sink o { Option.Some(x) => { let n = eat(x) } _ => {} } }", "eat(sink x)"},
		{"what a closure took", "fn f(sink r: R) { run([sink r] || { let n = eat(r) }) }", "eat(sink r)"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			text := checkSinkArg(t, tc.src)
			if strings.Count(text, "error:") != 1 || !strings.Contains(text, "which cannot be used after this call: write `"+tc.write+"`\n") {
				t.Fatalf("want one error that says to write %q, got:\n%s", tc.write, text)
			}
		})
	}
}

// `sink` says that a variable ends at the call, so it is an error where none does.
func TestSinkArgumentMisplacedMarker(t *testing.T) {
	t.Parallel()
	cases := []struct{ name, src, want string }{
		{"read-only parameter", "fn f() { let r = mk(1)\n let n = peek(sink r) }", `argument 1 to "peek" is a plain (read-only) parameter, cannot pass sink`},
		{"inout parameter", "fn g(inout r: R) {}\nfn f() { var r = mk(1)\n g(sink r) }", `argument 1 to "g" requires 'inout' at call site`},
		{"result of a call", "fn f() { let n = eat(sink mk(1)) }", `argument 1 to "eat" is a new value, not a variable: write it without 'sink'`},
		{"struct literal", "fn f() { let n = eat(sink R { id: 1 }) }", "is a new value"},
		{"payload of a new value", "fn f() -> Option<i32> { return Option.Some(eat(sink some(mk(1))?)) }", "is a new value"},
		{"variant without a payload", "fn f() { eat_g(sink Option<R>.None) }", "is a new value"},
		{"closure", "fn f() { run(sink [] || dot()) }", "is a new value"},
		{"function by name", "fn f() { run(sink dot) }", "is a new value"},
		{"text literal", `fn f() { let n = eat_s(sink "ab") }`, "is a new value"},
		{"@copy value", "fn f() { let c = C { n: 1 }\n let n = eat_c(sink c) }", `argument 1 to "eat_c" is copied, not moved: write it without 'sink'`},
		{"@copy value to a generic parameter", "fn f(n: i32) { eat_g(sink n) }", "is copied, not moved"},
		{"text", `fn f(s: str) { let n = eat_s(sink s) }`, `argument 1 to "eat_s" shares its text and is not moved: write it without 'sink'`},
		{"lent callable", "fn f(sink g: fn()) { call(sink g) }", `argument 1 to "call" is only lent for the call: write it without 'sink'`},
		{"constructor", "fn f(sink r: R) -> Option<R> { return Option.Some(sink r) }", "takes its payload as a struct literal takes a field: write it without 'sink'"},
		{"panic", `fn f(s: str) { panic(sink s) }`, `argument 1 to "panic" is a plain (read-only) parameter, cannot pass sink`},
		{"built-in method", "fn f(n: i32) -> i32 { return n.wrapping_add(sink n) }", `argument 1 to "wrapping_add" is a plain (read-only) parameter, cannot pass sink`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			text := checkSinkArg(t, tc.src)
			if strings.Count(text, "error:") != 1 || !strings.Contains(text, tc.want) {
				t.Fatalf("want one error containing %q, got:\n%s", tc.want, text)
			}
		})
	}
}

// An argument that cannot be moved is reported for that alone: the marker would not make it right.
func TestSinkArgumentNoMarkerAdviceWithoutPermission(t *testing.T) {
	t.Parallel()
	cases := []struct{ name, src, want string }{
		{"borrowed parameter", "fn f(r: R) -> i32 { return eat(r) }", `cannot move out of borrowed parameter "r"`},
		{"payload of a borrowed parameter", "fn f(o: Option<R>) -> Option<i32> { return Option.Some(eat(o?)) }", `cannot move out of borrowed parameter "o"`},
		{"already moved", "fn f() { let r = mk(1)\n let a = eat(sink r)\n let b = eat(r) }", `use of moved value "r"`},
		{"field", "struct P { a: R }\nfn f(sink p: P) -> i32 { return eat(p.a) }", "partial move out of struct field"},
		{"field with a marker", "struct P { a: R }\nfn f(sink p: P) -> i32 { return eat(sink p.a) }", "partial move out of struct field"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			text := checkSinkArg(t, tc.src)
			if strings.Count(text, "error:") != 1 || !strings.Contains(text, tc.want) {
				t.Fatalf("want one error containing %q, got:\n%s", tc.want, text)
			}
		})
	}
}

// Changing a parameter between plain and sink makes every call that names a move-only variable an error, in both
// directions, and leaves calls with copies and new values alone.
func TestSinkArgumentParameterModeChange(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		mode, arg string
		ok        bool
	}{
		{"", "r", true}, {"", "sink r", false}, {"sink ", "sink r", true}, {"sink ", "r", false},
		{"", "mk(1)", true}, {"sink ", "mk(1)", true},
	} {
		src := "fn g(" + tc.mode + "x: R) {}\nfn f() { let r = mk(1)\n g(" + tc.arg + ") }"
		if text := checkSinkArg(t, src); (text == "") != tc.ok {
			t.Errorf("g(%sx: R) called as g(%s): ok = %v, want %v\n%s", tc.mode, tc.arg, text == "", tc.ok, text)
		}
	}
}

// checkSinkArg checks src after the prelude and returns its errors.
func checkSinkArg(t *testing.T, src string) string {
	t.Helper()
	_, text, _ := driver.CheckSource("neg.aster", []byte(sinkArgPrelude+src+"\nfn main() -> i32 { return 0 }\n"))
	return text
}
