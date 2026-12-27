package tests

import (
	"strings"
	"testing"

	"aster-lang/internal/driver"
)

// <, <=, > and >= call the cmp of std/core's Ord. The program prints what was wrong, or ord-ok.
const ordOperatorProgram = `
import "std/core"
import "std/io"
import "std/time"
import "std/vec"

const AFTER = "b" < "a"
const BYTES = "Z" < "a" && "ab" < "abc" && "a" <= "a" && !("a" > "a") && "é" > "z"
const BOOLS = false < true && !(true < true) && true >= true && !(false > false)

// Owns a str, so it is not @copy, and orders by a part of itself only after the other.
struct Version {
    major: i32,
    tag: str,
}

impl core.Ord for Version {
    fn cmp(self, other: Self) -> i32 {
        if self.major != other.major {
            return self.major.cmp(other.major)
        }
        return self.tag.cmp(other.tag)
    }
}

fn version(major: i32, tag: str) -> Version {
    var b = core.Builder.new()
    b.push(tag)
    return Version { major: major, tag: b.into_str() }
}

// Only the sign of cmp counts, also that of the i32 that has no negation.
@copy
enum Extreme {
    Low,
    High,
}

impl core.Ord for Extreme {
    fn cmp(self, other: Self) -> i32 {
        if self == other { return 0 }
        if self == Extreme.Low { return -2147483648 }
        return 2147483647
    }
}

struct Box<T> {
    v: T,
}

impl<T: core.Ord> core.Ord for Box<T> {
    fn cmp(self, other: Self) -> i32 {
        return self.v.cmp(other.v)
    }
}

fn box<T>(sink v: T) -> Box<T> {
    return Box { v: v }
}

// Each operator, as a digit: 1 for true.
fn ops<T: core.Ord>(a: T, b: T) -> i32 {
    var n = 0
    if a < b { n += 1000 }
    if a <= b { n += 100 }
    if a > b { n += 10 }
    if a >= b { n += 1 }
    return n
}

fn box_ops<T: core.Ord>(a: Box<T>, b: Box<T>) -> i32 {
    var n = 0
    if a < b { n += 1000 }
    if a <= b { n += 100 }
    if a > b { n += 10 }
    if a >= b { n += 1 }
    return n
}

// The operator in a closure uses the witness table of the function around it.
fn below<T: core.Ord>(xs: Slice<T>, limit: T) -> i32 {
    var n = 0
    each(xs, [limit, n] |x| { if x < limit { n += 1 } })
    return n
}

fn each<T>(xs: Slice<T>, f: inout fn(T)) {
    for x in xs { f(x) }
}

fn traced(inout log: core.Builder, major: i32) -> Version {
    log.push(major)
    return version(major, "t")
}

fn traced_copy<T: Clone>(inout log: core.Builder, x: T, name: str) -> T {
    log.push(name)
    return x.clone()
}

fn traced_less<T: core.Ord + Clone>(inout log: core.Builder, a: T, b: T) -> bool {
    return traced_copy(inout log, a, "a") < traced_copy(inout log, b, "b")
}

fn grow(inout v: Version) -> Version {
    v.major += 10
    return version(v.major, "g")
}

fn main() -> i32 {
    if AFTER || !BYTES || !BOOLS { return 1 }

    // str and bool, as variables: std/core has their impls.
    let apple = "apple"
    let banana = "banana"
    if !(apple < banana) || !(apple <= banana) || apple > banana || apple >= banana { return 2 }
    if apple < apple || !(apple <= apple) || apple > apple || !(apple >= apple) { return 3 }
    if !("" < "a") || !("ab" < "abc") || !("Z" < "a") || !("é" > "z") { return 4 }
    let no = false
    let yes = true
    if !(no < yes) || yes <= no || !(yes > no) || no >= yes { return 5 }

    // Library types.
    let short = time.Duration.from_millis(5)
    let long = time.Duration.from_secs(1)
    if !(short < long) || !(short <= short) || short > long || !(long >= short) { return 6 }
    let t0 = time.now()
    if time.now() < t0 { return 7 }
    if !(time.SystemTime.from_unix_secs(1) < time.SystemTime.from_unix_secs(2)) { return 8 }

    // An impl of this package, for a type that is not @copy: comparing only reads the operands.
    let a = version(1, "a")
    let b = version(1, "b")
    if !(a < b) || !(a <= b) || a > b || a >= b { return 9 }
    if a < a || !(a <= a) || a > a || !(a >= a) { return 10 }
    if a.tag != "a" || b.tag != "b" { return 11 }
    if !(version(1, "z") < version(2, "a")) { return 12 }
    let vs = vec.Vec<Version>.new().with(version(3, "x")).with(version(4, "x"))
    if vs[0] >= vs[1] { return 13 }

    if !(Extreme.Low < Extreme.High) || !(Extreme.High > Extreme.Low) || Extreme.Low >= Extreme.High { return 14 }

    // Generic code, through witness tables, for types of every kind.
    if ops(1, 2) != 1100 || ops(2, 2) != 101 || ops(3, 2) != 11 { return 15 }
    if ops("a", "b") != 1100 || ops(a, b) != 1100 || ops(b, a) != 11 || ops(a, a) != 101 { return 16 }
    if ops(long, short) != 11 || ops(false, true) != 1100 { return 17 }
    let u: u64 = 18446744073709551615
    if ops(u, 1) != 11 { return 18 }

    // An impl of a generic type: of an instance, and in generic code.
    if !(box(1) < box(2)) || box("b") <= box("a") { return 19 }
    if ops(box(1), box(2)) != 1100 || box_ops(box("b"), box("a")) != 11 { return 20 }
    if ops(box(box(7)), box(box(7))) != 101 { return 21 }

    if below([1, 5, 3, 9], 5) != 2 || below(["a", "c", "b"], "c") != 2 { return 22 }

    // Operands are evaluated once each, from left to right, for > as well.
    var log = core.Builder.new()
    if traced(inout log, 1) > traced(inout log, 2) { return 23 }
    if !(traced(inout log, 4) >= traced(inout log, 3)) { return 24 }
    if !traced_less(inout log, "x", "y") { return 25 }
    if log.into_str() != "1243ab" { return 26 }
    var g = version(0, "g")
    if !(grow(inout g) < grow(inout g)) || g.major != 20 { return 27 }
    if grow(inout g) < g { return 28 }

    // The right side of && runs only if it is needed, and its temporaries are dropped there.
    var lazy = core.Builder.new()
    if a > b && traced(inout lazy, 1) < traced(inout lazy, 2) { return 29 }
    if lazy.into_str() != "" { return 30 }
    var n = 0
    while version(n, "w") < version(3, "w") { n += 1 }
    if n != 3 { return 31 }

    // Numbers keep C's operators and literal types; NaN is unordered.
    let zero = 0.0
    let nan = zero / zero
    if nan < 1.0 || nan <= nan || nan > 1.0 || nan >= nan || 1.0 < nan { return 32 }
    let small: f32 = 1.5
    if !(small < 2) || !(-zero <= zero) || -zero < zero { return 33 }
    if !(u > 9223372036854775808) || !(3 < u) { return 34 }

    io.println("ord-ok")
    return 0
}
`

// str is ordered by its bytes as unsigned numbers, then by its length. Each pair is checked against a loop that does that.
const strOrderProgram = `
import "std/core"
import "std/io"
import "std/vec"

fn by_bytes(a: str, b: str) -> i32 {
    for i in 0..core.min(a.len(), b.len()) {
        if a[i] < b[i] { return -1 }
        if a[i] > b[i] { return 1 }
    }
    return a.len().cmp(b.len())
}

fn long(n: i32, last: str) -> str {
    var b = core.Builder.new()
    for i in 0..n { b.push("x") }
    b.push(last)
    return b.into_str()
}

fn main() -> i32 {
    var xs: vec.Vec<str> = vec.Vec.new()
    let word = "abcabd"
    xs.push("")
    xs.push(core.Builder.new().into_str())
    xs.push(word[2..2].clone())
    xs.push(word[0..3].clone())
    xs.push(word[3..6].clone())
    xs.push("ab")
    xs.push("abc")
    xs.push("abca")
    xs.push("B")
    xs.push("a\0")
    xs.push("a\0b")
    xs.push("a\0c")
    xs.push("~")
    xs.push("é")
    xs.push("€")
    xs.push("😀")
    for n in [7, 8, 9, 63, 64, 65, 1000] {
        xs.push(long(n, ""))
        xs.push(long(n, "a"))
        xs.push(long(n, "é"))
    }
    for a in xs {
        for b in xs {
            let want = by_bytes(a, b)
            if a.cmp(b) != want { return 1 }
            if (a < b) != (want < 0) || (a <= b) != (want <= 0) { return 2 }
            if (a > b) != (want > 0) || (a >= b) != (want >= 0) { return 3 }
            if (a == b) != (want == 0) { return 4 }
        }
    }
    io.println("str-order-ok")
    return 0
}
`

func TestStrOrder(t *testing.T) {
	t.Parallel()
	code, out := buildAndRunProject(t, writeProject(t, map[string]string{"app/main.aster": strOrderProgram}), "app")
	if code != 0 || strings.TrimSpace(out) != "str-order-ok" {
		t.Fatalf("exit %d, output %q", code, out)
	}
}

func TestOrdOperators(t *testing.T) {
	t.Parallel()
	code, out := buildAndRunProject(t, writeProject(t, map[string]string{"app/main.aster": ordOperatorProgram}), "app")
	if code != 0 || strings.TrimSpace(out) != "ord-ok" {
		t.Fatalf("exit %d, output %q", code, out)
	}
}

func TestOrdOperatorsUnderSanitizers(t *testing.T) {
	t.Parallel()
	for _, san := range requireSanitizers(t) {
		code, out := runSanitized(t, sanitizedProgram(t, ordOperatorProgram, san))
		if code != 0 || strings.TrimSpace(out) != "ord-ok" {
			t.Fatalf("%s: exit %d, output %q", san, code, out)
		}
		code, out = runSanitized(t, sanitizedProgram(t, strOrderProgram, san))
		if code != 0 || strings.TrimSpace(out) != "str-order-ok" {
			t.Fatalf("%s, str: exit %d, output %q", san, code, out)
		}
	}
}

// The operators mean std/core's Ord wherever they are written: in a package that does not import it, on a type of a
// package that is not imported either, and next to other traits named Ord.
func TestOrdOperatorsAcrossPackages(t *testing.T) {
	t.Parallel()
	root := writeProject(t, map[string]string{
		"lib/lib.aster": `import "std/core"

pub struct Name {
    pub text: str,
}

impl core.Ord for Name {
    fn cmp(self, other: Self) -> i32 { return self.text.cmp(other.text) }
}

pub struct Box<T> {
    pub v: T,
}

impl<T: core.Ord> core.Ord for Box<T> {
    fn cmp(self, other: Self) -> i32 { return self.v.cmp(other.v) }
}

pub fn less<T: core.Ord>(a: T, b: T) -> bool { return a < b }
`,
		"names/names.aster": `import "lib"

pub fn name(text: str) -> lib.Name { return lib.Name { text: text } }

pub fn boxed(n: i32) -> lib.Box<i32> { return lib.Box { v: n } }
`,
		// An Ord that orders the other way round.
		"rank/rank.aster": `pub trait Ord {
    fn cmp(self, other: Self) -> i32
}

impl Ord for i32 {
    fn cmp(self, other: Self) -> i32 {
        if self > other { return -1 }
        if self < other { return 1 }
        return 0
    }
}

// This package's own Ord decides here, and an operator on its result is the one for numbers.
pub fn first<T: Ord>(a: T, b: T) -> bool { return a.cmp(b) < 0 }

pub fn sorted(a: str, b: str) -> bool { return a <= b }
`,
		"both/both.aster": `import "std/core"
import "rank"

@copy
pub struct Num {
    pub n: i32,
}

impl core.Ord for Num {
    fn cmp(self, other: Self) -> i32 { return three_way(self.n, other.n) }
}

impl rank.Ord for Num {
    fn cmp(self, other: Self) -> i32 { return three_way(other.n, self.n) }
}

fn three_way(a: i32, b: i32) -> i32 {
    if a < b { return -1 }
    if a > b { return 1 }
    return 0
}

pub fn less<T: rank.Ord + core.Ord>(a: T, b: T) -> bool { return a < b }
`,
		"app/main.aster": `import "both"
import "lib"
import "names"
import "rank"

fn main() -> i32 {
    if !(names.name("a") < names.name("b")) || names.name("a") >= names.name("b") { return 1 }
    if names.boxed(2) <= names.boxed(1) { return 2 }
    if !lib.less("a", "b") || !lib.less(names.name("a"), names.name("b")) || lib.less(names.boxed(1), names.boxed(1)) { return 3 }
    if !("a" < "b") || !rank.sorted("a", "b") || rank.sorted("b", "a") { return 4 }
    let one = both.Num { n: 1 }
    let two = both.Num { n: 2 }
    if !(one < two) || !both.less(one, two) || both.less(two, one) { return 5 }
    if rank.first(one, two) || !rank.first(two, one) { return 6 }
    return 0
}
`,
	})
	if code, out := buildAndRunProject(t, root, "app"); code != 0 {
		t.Fatalf("exit %d, output %q", code, out)
	}
}

func TestOrdOperatorErrors(t *testing.T) {
	t.Parallel()
	const ver = `import "std/core"
struct V { n: i32, s: str }
impl core.Ord for V { fn cmp(self, other: Self) -> i32 { return self.n.cmp(other.n) } }
`
	cases := []struct{ name, src, want string }{
		{"a struct without Ord", `struct P { x: i32 }
fn f(a: P, b: P) -> bool { return a < b }`, "operator < does not work on P: type does not implement std/core.Ord"},
		{"an enum without Ord", `enum E { A, B }
fn f(a: E, b: E) -> bool { return a >= b }`, "operator >= does not work on E: type does not implement std/core.Ord"},
		{"Option", `fn f(a: Option<i32>, b: Option<i32>) -> bool { return a > b }`,
			"operator > does not work on Option<i32>: type does not implement std/core.Ord"},
		{"a type parameter without a bound", `fn f<T>(a: T, b: T) -> bool { return a <= b }`,
			"operator <= does not work on T: type parameter does not implement std/core.Ord"},
		{"a type parameter with other bounds", `fn f<T: Eq + Hash>(a: T, b: T) -> bool { return a < b }`,
			"operator < does not work on T: type parameter does not implement std/core.Ord"},
		{"another trait named Ord", `trait Ord { fn cmp(self, other: Self) -> i32 }
struct P { x: i32 }
impl Ord for P { fn cmp(self, other: Self) -> i32 { return 0 } }
fn f(a: P, b: P) -> bool { return a < b }`, "operator < does not work on P: type does not implement std/core.Ord"},
		{"a bound by another trait named Ord", `trait Ord { fn cmp(self, other: Self) -> i32 }
fn f<T: Ord>(a: T, b: T) -> bool { return a < b }`,
			"operator < does not work on T: type parameter does not implement std/core.Ord"},
		{"an instance whose argument has no Ord", `import "std/core"
struct Box<T> { v: T }
impl<T: core.Ord> core.Ord for Box<T> { fn cmp(self, other: Self) -> i32 { return self.v.cmp(other.v) } }
fn f(a: Box<f64>, b: Box<f64>) -> bool { return a < b }`,
			"operator < does not work on Box<f64>: type does not implement std/core.Ord: f64 does not implement Ord"},
		{"floats have no Ord", `import "std/core"
fn f<T: core.Ord>(a: T, b: T) -> bool { return a < b }
fn g() -> bool { return f(1.0, 2.0) }`, `type f64 does not implement trait "Ord"`},
		{"pointers", `fn f(a: Ptr<i32>, b: Ptr<i32>) -> bool { return a < b }`, "operator < does not work on Ptr<i32>"},
		{"slices", `fn f(a: Slice<i32>, b: Slice<i32>) -> bool { return a < b }`, "operator < does not work on Slice<i32>"},
		{"str and a number", `fn f(a: str) -> bool { return a < 1 }`, "operator < requires matching operand types, got str and i32"},
		{"numbers of two types", `fn f(a: i32, b: i64) -> bool { return a <= b }`,
			"operator <= requires matching operand types, got i32 and i64"},
		{"a comparison compared with a number", `fn f(a: i32) -> bool { return 0 < a < 10 }`,
			"operator < requires matching operand types, got bool and i32"},
		{"moving the left operand on the right", ver + `fn take(sink v: V) -> V { return v }
fn f(sink v: V) -> bool { return v < take(sink v) }`, `cannot move "v" here: it is already in use`},
		{"changing the left operand on the right", ver + `fn next(inout v: V) -> V { v.n += 1
 return V { n: v.n, s: "" } }
fn f(inout v: V) -> bool { return v < next(inout v) }`, `cannot change "v" here: it is already in use`},
		{"an operand that was moved", ver + `fn drop_it(sink v: V) {}
fn f(sink v: V, w: V) -> bool { drop_it(sink v)
 return v < w }`, `use of moved`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := writeProject(t, map[string]string{"app/main.aster": tc.src + "\nfn main() -> i32 { return 0 }\n"})
			err := driver.CheckProject(root, "app", packageOptions(t))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want an error with %q", err, tc.want)
			}
		})
	}
}
