package tests

import (
	"fmt"
	"strings"
	"testing"

	"aster-lang/internal/driver"
)

// Every R prints its id when dropped, and dot() prints a dot, so the output shows when each value goes.
const temporariesPrelude = `
import "std/vec"
extern "C" fn putchar(c: i32) -> i32
struct R { id: i32 }
impl Drop for R { fn drop(inout self) { unsafe { putchar(48 + self.id) } } }
impl R { fn get(self) -> i32 { return self.id }
 fn dup(self, n: i32) -> R { return R { id: n } } }
struct P { a: R, b: R }
trait Sh { fn sh(self) -> i32 }
impl Sh for R { fn sh(self) -> i32 { return self.id } }
fn mk(i: i32) -> R { return R { id: i } }
fn opt(i: i32) -> Option<R> { if i == 0 { return Option.None }
 return Option.Some(R { id: i }) }
fn res(i: i32) -> Result<i32, R> { if i == 0 { return Result.Ok(0) }
 return Result.Err(R { id: i }) }
fn pk(r: R) -> i32 { return r.id }
fn pk2(r: R, n: i32) -> i32 { return r.id + n }
fn eat(sink r: R, n: i32) -> i32 { return r.id + n }
fn gen<T: Sh>(x: T) -> i32 { return x.sh() }
fn pair(sink a: R, sink b: R) -> P { return P { a: a, b: b } }
fn ap(f: fn() -> i32) -> i32 { return f() }
fn apv(f: fn()) { f() }
fn dot() { unsafe { putchar(46) } }
fn wrap(sink p: P) -> R { return R { id: p.a.id } }
fn fr() -> Result<i32, R> { return Result.Ok(res(1)? + res(2)?) }
fn say(c: i32) -> i32 { unsafe { putchar(c) }
 return c }
fn add3(a: i32, b: i32, c: i32) -> i32 { return a + b + c }
fn inc(inout i: i32) -> i32 { i += 1
 return i }
fn idt<T>(sink x: T) -> T { return x }
`

// A value that is never stored in a variable is dropped at the end of its statement, or of its match. When a
// `?` returns early, so is everything that was still waiting to move into a call or literal.
func TestTemporariesAreDropped(t *testing.T) {
	t.Parallel()
	cases := []struct{ name, want, src string }{
		{"statement", "1.", `fn main() -> i32 { mk(1)
 dot()
 return 0 }`},
		{"argument", "1.", `fn main() -> i32 { let n = pk(mk(1))
 dot()
 return 0 }`},
		{"receiver", "1.", `fn main() -> i32 { let n = mk(1).get()
 dot()
 return 0 }`},
		{"method chain", "21.", `fn main() -> i32 { let n = mk(1).dup(2).get()
 dot()
 return 0 }`},
		{"field read", "1.", `fn main() -> i32 { let n = mk(1).id
 dot()
 return 0 }`},
		{"struct literal", "1.", `fn main() -> i32 { let n = pk(R { id: 1 })
 dot()
 return 0 }`},
		{"matched literal", "1.", `fn main() -> i32 { match Option<R>.Some(mk(1)) { Option.Some(r) => {}, Option.None => {} }
 dot()
 return 0 }`},
		{"match", ".1.", `fn main() -> i32 { match opt(1) { Option.Some(r) => { dot() }, Option.None => {} }
 dot()
 return 0 }`},
		{"break out of a match", ".1.", `fn main() -> i32 { while true { match opt(1) { Option.Some(r) => { dot()
 break }, Option.None => {} } }
 dot()
 return 0 }`},
		{"continue out of a match", "12.", `fn main() -> i32 { for i in 1..3 { match opt(i) { Option.Some(r) => { continue }, Option.None => {} } }
 dot()
 return 0 }`},
		{"return out of a match", "1", `fn g() -> i32 { match opt(1) { Option.Some(r) => { return r.id }, Option.None => { return 0 } } }
fn main() -> i32 { return g() - 1 }`},
		{"return", "1", `fn main() -> i32 { return pk(mk(1)) - 1 }`},
		{"if condition", "1..", `fn main() -> i32 { if pk(mk(1)) == 1 { dot() }
 dot()
 return 0 }`},
		{"while condition", "111.", `fn main() -> i32 { var i = 0
 while pk(mk(1)) + i < 3 { i += 1 }
 dot()
 return 0 }`},
		{"right of && that does not run", ".", `fn main() -> i32 { if false && pk(mk(1)) == 1 { }
 dot()
 return 0 }`},
		{"right of && that runs", "1.", `fn main() -> i32 { if true && pk(mk(1)) == 2 { }
 dot()
 return 0 }`},
		{"reverse order", "21.", `fn main() -> i32 { let n = pk(mk(1)) + pk(mk(2))
 dot()
 return 0 }`},
		{"generic argument", "1.", `fn main() -> i32 { let n = gen(mk(1))
 dot()
 return 0 }`},
		{"for bounds", "1.", `fn main() -> i32 { for i in 0..pk(mk(1)) { }
 dot()
 return 0 }`},
		{"assignment", "1.", `fn main() -> i32 { var n = 0
 n = pk(mk(1))
 dot()
 return 0 }`},
		{"closure result", "1.", `fn main() -> i32 { let n = ap(|| pk(mk(1)))
 dot()
 return 0 }`},
		{"unit closure", "1.", `fn main() -> i32 { apv(|| pk(mk(1)))
 dot()
 return 0 }`},
		{"sink argument", "1.", `fn main() -> i32 { let n = eat(mk(1), 2)
 dot()
 return 0 }`},
		{"? on a temporary", "1.", `fn f() -> Option<i32> { let n = opt(1)?.get()
 dot()
 return Option.Some(1) }
fn main() -> i32 { let x = f()
 return 0 }`},
		{"field of a ?", "1.", `fn f() -> Option<i32> { let n = opt(1)?.id * 0
 dot()
 return Option.Some(1) }
fn main() -> i32 { let x = f()
 return 0 }`},
		{"early return drops temporaries", "1", `fn f() -> Option<i32> { let n = pk2(mk(1), opt(0)?.id)
 dot()
 return Option.Some(1) }
fn main() -> i32 { let x = f()
 return 0 }`},
		{"early return drops waiting sink arguments", "1", `fn f() -> Option<i32> { let n = eat(mk(1), opt(0)?.id)
 dot()
 return Option.Some(1) }
fn main() -> i32 { let x = f()
 return 0 }`},
		{"early return drops waiting moved variables", "1", `fn f() -> Option<i32> { let r = mk(1)
 let n = eat(sink r, opt(0)?.id)
 dot()
 return Option.Some(1) }
fn main() -> i32 { let x = f()
 return 0 }`},
		{"early return drops waiting fields", "1", `fn f() -> Option<i32> { let p = P { a: mk(1), b: opt(0)? }
 dot()
 return Option.Some(1) }
fn main() -> i32 { let x = f()
 return 0 }`},
		{"early return from nested literals", "21", `fn f() -> Option<i32> { let p = P { a: mk(1), b: wrap(P { a: mk(2), b: opt(0)? }) }
 dot()
 return Option.Some(1) }
fn main() -> i32 { let x = f()
 return 0 }`},
		{"early return out of a match", "1", `fn f() -> Option<i32> { match opt(1) { Option.Some(r) => { let z = opt(0)? }, Option.None => {} }
 dot()
 return Option.Some(1) }
fn main() -> i32 { let x = f()
 return 0 }`},
		{"error taken out of a temporary", ".1", `fn f() -> Option<i32> { dot()
 match fr() { Result.Ok(v) => {}, Result.Err(e) => { return Option.None } }
 dot()
 return Option.Some(1) }
fn main() -> i32 { let x = f()
 return 0 }`},
		{"early return after two temporaries", "12", `fn f() -> Option<i32> { let n = mk(2).get() + mk(1).get() + opt(0)?.id
 dot()
 return Option.Some(1) }
fn main() -> i32 { let x = f()
 return 0 }`},
		{"operands run left to right", "ab.", `fn main() -> i32 { let n = say(97) + say(98)
 dot()
 return 0 }`},
		{"arguments run left to right", "abc.", `fn main() -> i32 { let n = add3(say(97), say(98), say(99))
 dot()
 return 0 }`},
		{"a later operand changes an earlier one", "1.", `fn main() -> i32 { var i = 1
 let n = i * 10 + inc(inout i)
 if n == 12 { let z = mk(1) }
 dot()
 return 0 }`},
		{"&& runs left to right", "ab.", `fn main() -> i32 { if say(97) == 97 && say(98) == 98 { }
 dot()
 return 0 }`},
		{"two matches", "1.2.", `fn main() -> i32 { match opt(1) { Option.Some(r) => {}, Option.None => {} }
 dot()
 match opt(2) { Option.Some(r) => {}, Option.None => {} }
 dot()
 return 0 }`},
		{"else if", "12..", `fn main() -> i32 { if pk(mk(1)) == 2 { } else if pk(mk(2)) == 2 { dot() }
 dot()
 return 0 }`},
		{"generic result", "1.", `fn main() -> i32 { let n = gen(idt(mk(1)))
 dot()
 return 0 }`},
		{"fn value call", "1.", `fn main() -> i32 { let g = pk
 let n = g(mk(1))
 dot()
 return 0 }`},
		{"index of an assigned element", "10.2", `fn main() -> i32 { var s = vec.Vec<R>.new().with(mk(1))
 s[pk(mk(0)) as usize] = mk(2)
 if true { }
 dot()
 return 0 }`},
	}
	// One program runs every case, because building one per case would take most of the suite's time.
	var fns, calls strings.Builder
	for i, tc := range cases {
		src := tc.src
		for _, name := range []string{"main", "f", "g"} {
			if strings.Contains(src, "fn "+name+"()") {
				src = strings.ReplaceAll(src, name+"()", fmt.Sprintf("%s%d()", name, i))
			}
		}
		fns.WriteString(src + "\n")
		fmt.Fprintf(&calls, "    if main%d() != 0 { return %d }\n    unsafe { putchar(10) }\n", i, i+1)
	}
	src := temporariesPrelude + fns.String() + "fn main() -> i32 {\n" + calls.String() + "    return 0\n}"
	for _, san := range append([]string{""}, sanitizerModes()...) {
		if san == "thread" {
			continue // nothing here uses threads
		}
		code, out := runSanitized(t, sanitizedProgram(t, src, san))
		lines := strings.Split(out, "\n")
		if code != 0 || len(lines) != len(cases)+1 {
			t.Fatalf("exit %d, %d lines for %d cases:\n%s", code, len(lines)-1, len(cases), out)
		}
		for i, tc := range cases {
			if lines[i] != tc.want {
				t.Errorf("%s (sanitizer %q): got %q, want %q", tc.name, san, lines[i], tc.want)
			}
		}
	}
}

const containerPrelude = `
struct R { id: i32 }
impl Drop for R { fn drop(inout self) {} }
struct V { p: Ptr<R> }
impl V {
    borrow [i: usize](inout self) -> R { unsafe { return self.p.add(i) } }
    fn clear(inout self) -> i32 { return 0 }
}
fn pk2(r: R, n: i32) -> i32 { return r.id + n }
fn eat(sink r: R) -> bool { return true }
`

func TestTemporaryRejections(t *testing.T) {
	t.Parallel()
	cases := []struct{ name, src, want string }{
		{"container changed while its element is passed", "fn f(inout v: V) { let n = pk2(v[0], v.clear()) }", "an element of it is already in use"},
		{"move that may not happen", "fn f(sink r: R, b: bool) { if b && eat(sink r) { } }", "moved only if the right side of && runs"},
		{"error out of a temporary's field", `struct S { r: Result<i32, R> }
fn mk() -> S { return S { r: Result.Ok(1) } }
fn f() -> Result<i32, R> { return Result.Ok(mk().r?) }`, "would move the error out of a value"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, text, err := driver.CheckSource("neg.aster", []byte(containerPrelude+tc.src+"\nfn main() -> i32 { return 0 }"))
			if err == nil || !strings.Contains(text, tc.want) {
				t.Fatalf("want an error containing %q, got:\n%s", tc.want, text)
			}
		})
	}
}
