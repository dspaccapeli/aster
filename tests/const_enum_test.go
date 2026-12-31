package tests

import (
	"strings"
	"testing"

	"aster-lang/internal/driver"
)

const constEnumLib = `enum Hidden { A, B(i32) }
struct Inner { h: Hidden, u: unit }
pub enum Level { Debug, Info, Named(str) }
pub enum Mode { Slow, Fast }
pub struct Conf {
    pub level: Level = Level.Info
    pub name: Option<str> = Option.None
    pub mode: Mode = Mode.Fast
    pub u: unit = unit
}
pub struct Sealed { inner: Inner, pub n: i32 }
pub const SEALED = Sealed { inner: Inner { h: Hidden.B(7), u: unit }, n: 1 }
pub const START = Mode.Fast
pub const NAMED = Level.Named("x")
pub const NONE: Option<Level> = Option.None
pub const NOTHING = unit
enum Wrap { W(Inner), E }
pub struct Outer { w: Wrap }
pub const WRAPPED = Outer { w: Wrap.W(Inner { h: Hidden.B(8), u: unit }) }
pub struct Box<T> { pub v: T, pub mode: Mode = Mode.Fast, pub o: Option<i64> = Option.Some(1 << 40) }
`

const constEnumMid = `import "lib"
pub const AGAIN = lib.SEALED
pub const WRAPPED = lib.WRAPPED
pub const BOTH: Result<lib.Mode, lib.Level> = Result.Err(lib.NAMED)
`

const constEnumApp = `import "std/io"
import "std/map"
import "std/core"
import "lib"
import "mid"

struct Buf { d: [i32; SIZE as usize + (KIND == Kind.B) as usize] }
struct Early { d: [i32; (Tag.Named(1) == Tag.Named(1)) as usize] }
enum Tag { Named(i32) }
const SIZE = Kind.C
const KIND: Kind = Kind.B
enum Kind { A, B, C }
const SOME = Option.Some(3)
const DEEP: Option<Option<Kind>> = Option.Some(Option.Some(Kind.C))
const FLAG = Option<bool>.None
const assert(SOME == Option.Some(3) && SOME != Option.None && DEEP != Option.None)
const assert(lib.NAMED == lib.Level.Named("x") && unit == unit && lib.START != lib.Mode.Slow)

fn show<T: core.Display>(x: T) { io.println(x) }
fn speed(m: lib.Mode) -> str {
    match m {
        lib.START => return "fast"
        lib.Mode.Slow => return "slow"
    }
}
fn kind(k: Kind) -> str {
    const FIRST = Kind.A
    match k { FIRST | KIND => { return "ab" } _ => { return "c" } }
}
fn default<T>(sink v: T) -> lib.Box<T> { return lib.Box { v: v } }
fn nothing() {}
fn is<T: Eq + Hash + Clone>(a: T, b: T) -> bool { return a == b && a.hash() == b.hash() && a.clone() == b }
fn u(x: unit) -> i32 { match x { unit => return 1 } }

fn main() {
    let early = Early { d: [0] }
    let b = Buf { d: [0; 3] }
    io.println(early.d.len())
    io.println(b.d.len())
    let c = lib.Conf {}
    io.println(c)
    io.println(lib.Conf { level: lib.Level.Named("n"), name: Option.Some("me") })
    match c.level { lib.Level.Info => io.println("info") _ => {} }
    io.println(lib.SEALED)
    io.println(mid.AGAIN == lib.SEALED)
    io.println(mid.WRAPPED)
    io.println(mid.BOTH)
    io.println(speed(lib.START))
    io.println(speed(lib.Mode.Slow))
    io.println(kind(Kind.B))
    io.println(kind(SIZE))
    show(SOME)
    show(DEEP)
    show(FLAG)
    show(lib.NONE)
    match lib.NAMED { lib.Level.Named(s) => io.println(s) _ => {} }
    io.println(default("t"))
    io.println(default(4).o.unwrap())
    let r: Result<unit, str> = Result.Ok(unit)
    io.println(r)
    show(unit)
    show(nothing())
    io.println(is(unit, unit))
    io.println(is(r, Result.Ok(unit)))
    io.println(unit == unit)
    io.println(unit != nothing())
    var m = map.Map<unit, i32>.new()
    m.insert(unit, 4)
    io.println(m.get(unit))
    io.println(dup(unit))
    io.println(dup(Units { a: [unit; 3], u: unit }))
    io.println(Units { a: [unit; 3], u: unit })
    let one = unit
    let same = one.clone()
    io.println(same)
    io.println(one.hash() == same.hash())
    io.println(u(lib.NOTHING))
    match nothing() { unit => io.println("void") }
    match unit { _ => io.println("any") }
    var k = SIZE
    k = Kind.A
    io.println(k)
}
struct Units { a: [unit; 3], u: unit }
fn dup<T: Clone + Eq>(x: T) -> bool {
    let y = x.clone()
    let o = Option.Some(x.clone())
    return y == x && o == Option.Some(x.clone())
}
`

const constEnumWant = `1
3
Conf { level: Level.Info, name: None, mode: Mode.Fast, u: unit }
Conf { level: Level.Named(n), name: Some(me), mode: Mode.Fast, u: unit }
info
Sealed { inner: Inner { h: Hidden.B(7), u: unit }, n: 1 }
true
Outer { w: Wrap.W(Inner { h: Hidden.B(8), u: unit }) }
Err(Level.Named(x))
fast
slow
ab
c
Some(3)
Some(Some(Kind.C))
None
None
x
Box { v: t, mode: Mode.Fast, o: Some(1099511627776) }
1099511627776
Ok(unit)
unit
unit
true
true
true
false
Some(4)
true
true
Units { a: [unit, unit, unit], u: unit }
unit
true
1
void
any
Kind.A
`

// Enums and unit work as constants, field defaults and patterns, also from another package and with parts that are private
// to it, and unit has the structural traits.
func TestConstEnums(t *testing.T) {
	t.Parallel()
	runInEveryMode(t, map[string]string{
		"lib/lib.aster": constEnumLib, "mid/mid.aster": constEnumMid, "app/main.aster": constEnumApp,
	}, constEnumWant)
}

// In C, a function that returns a unit returns nothing, also where a trait says Self.
func TestTraitReturnsSelfForUnit(t *testing.T) {
	t.Parallel()
	code, got := buildAndRun(t, `import "std/io"
trait Same { fn same(self) -> Self }
impl Same for unit { fn same(self) -> Self { io.println("same") } }
fn go<T: Same>(x: T) -> T { return x.same() }
fn main() { io.println(go(unit)) }
`)
	if want := "same\nunit\n"; code != 0 || got != want {
		t.Fatalf("exit %d, got %q, want %q", code, got, want)
	}
}

func TestConstEnumErrors(t *testing.T) {
	t.Parallel()
	const kinds = "a constant must be a number, bool, str, unit, or a struct or enum of constants, got "
	const drop = "struct D {}\nimpl Drop for D { fn drop(inout self) {} }\nenum E { A, B(D) }\n"
	const staticMethod = "enum E { A, B }\nimpl E { fn make() -> E { return E.A } }\n"
	for _, tc := range []struct{ name, src, want string }{
		{"a call in the payload", "fn f() -> i32 { return 1 }\nconst A = Option.Some(f())", "the value of a constant can only use literals"},
		{"a static method in a constant", staticMethod + "const A = E.make()", "only enum variant constructors can be called"},
		{"a static method in an assertion", staticMethod + "const assert(E.make() == E.B)", "only enum variant constructors can be called"},
		{"a static method in a skipped branch", staticMethod + "const assert(true || E.make() == E.B)", "only enum variant constructors can be called"},
		{"a payload that needs a drop", drop + "const A = E.A", kinds + "E"},
		{"a payload that needs a drop, in an array length", "struct Z { d: [i32; (A == A) as usize] }\nconst A = E.A\n" + drop, kinds + "E"},
		{"a pointer", "const A: Option<Ptr<i32>> = Option.None", kinds + "Option<Ptr<i32>>"},
		{"an Eq of its own", "enum E { A, B }\nimpl Eq for E { fn eq(self, other: Self) -> bool { return true } }\nconst assert(E.A == E.B)", "custom Eq cannot run at compile time"},
		{"in terms of itself", "const A = Option.Some(B)\nconst B: Option<i32> = A.x", "is defined in terms of itself"},
		{"an enum that needs its own number", "enum K { A([i32; K.B as usize]), B }", "cannot use enum K while resolving its variants"},
		{"a pattern of another enum", "enum K { A, B }\nenum J { X }\nconst F = J.X\nfn f(k: K) { match k { F => {}\n _ => {} } }", `enum K has no variant "F"`},
		{"too large", "const A: Option<u8> = Option.Some(256)", "256 does not fit in u8"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, got, _ := driver.CheckSource("main.aster", []byte(tc.src+"\nfn main() {}\n"))
			if !strings.Contains(got, tc.want) {
				t.Errorf("got:\n%s\nwant: %s", got, tc.want)
			}
		})
	}
}
