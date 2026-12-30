package tests

import (
	"strings"
	"testing"

	"aster-lang/internal/driver"
)

const constStructLib = `
@copy
pub struct Port { pub v: u16 }

@copy
struct Nanos { value: u64 }

@copy
pub struct Span { ns: Nanos }

impl Span {
    pub fn nanos(self) -> u64 { return self.ns.value }
}

pub const HTTP: Port = Port { v: 80 }
pub const HTTPS: Port = Port { v: 443 }
pub const ZERO: Span = Span { ns: Nanos { value: 0 } }
pub const ONE_SEC: Span = Span { ns: Nanos { value: 1000000000 } }

pub struct Endpoint {
    pub host: str = "localhost",
    pub port: Port = HTTP,
    pub timeout: Span = ONE_SEC,
}

pub struct Tagged<T> {
    pub item: T,
    pub port: Port = HTTPS,
}

struct Hidden { n: i32, text: str = "a default that is longer than a short text" }
struct Mark<T> { code: i32 }

// Other packages can leave out hidden and mark, but do not know their types.
pub struct Opaque {
    pub hidden: Hidden = Hidden { n: 1 },
    pub mark: Mark<Hidden> = Mark<Hidden> { code: 20 },
    pub k: i32 = 300,
}

impl Opaque {
    pub fn sum(self) -> i32 { return self.hidden.n + self.mark.code + self.k + self.hidden.text.len() as i32 * 1000 }
}

pub const OPAQUE = Opaque {}

// An Eq for one instance only takes a @copy struct by value.
@copy
pub struct Level<T> { pub code: u8 }

impl Eq for Level<i32> {
    fn eq(self, other: Self) -> bool { return self.code % 10 == other.code % 10 }
}

pub const LEVEL = Level<i32> { code: 3 }

// Array lengths that go through what other packages do not see.
struct Inner { n: usize }
pub struct Size { inner: Inner = Inner { n: 3 }, extra: usize = 1 }
pub const SIZE = Size {}
pub const SMALL = Size { extra: 0 }

pub struct Buf<T> {
    pub rows: [[T; SIZE.inner.n]; (Size { extra: 2 }).extra], // two rows
    pub same: [T; (SIZE == SMALL) as usize + 1],
    pub call: fn([T; SIZE.inner.n]) -> i32,
}

impl<T> Buf<T> {
    pub fn apply(self, row: [T; SIZE.inner.n]) -> i32 { return (self.call)(row) }
}

pub enum Maybe<T> { None, Some([T; (Size {}).inner.n]) }
`

const constStructApp = `import "std/io"
import "lib"
import "reexport"

@copy
struct UserId { pub v: i64 }

struct Label { pub text: str }

@copy
struct Point { pub x: i32 = 10, pub y: i32 = 20 }

@copy
struct Rect { pub origin: Point = ORIGIN, pub w: i32, pub h: i32 }

@copy
struct Empty {}

@copy
struct Pair<A, B> { pub a: A, pub b: B }

@copy
struct Marker<T> { code: u8 }

@copy
struct ModKey { pub id: i32, pub meta: i32 }

impl Eq for ModKey {
    fn eq(self, other: Self) -> bool { return self.id == other.id }
}

const ROOT: UserId = UserId { v: 0 }
const GUEST: UserId = UserId { v: 1 }
const ORIGIN: Point = Point { x: 0, y: 0 }
const FROM_DEFAULTS: Point = Point {}
const ORIGIN_X: i32 = ORIGIN.x
const DEFAULT_Y: i32 = FROM_DEFAULTS.y
const DEFAULT_RECT: Rect = Rect { w: 5, h: 6 }
const RECT_X: i32 = DEFAULT_RECT.origin.x
const LONG_LABEL: Label = Label { text: "a constant struct holding a long heap-sized string" }
const EMPTY: Empty = Empty {}
const PAIR_ZERO: Pair<i32, i32> = Pair<i32, i32> { a: 0, b: 0 }
const PAIR_ONE: Pair<i32, i32> = Pair<i32, i32> { a: 1, b: 2 }
const KEY_A: ModKey = ModKey { id: 7, meta: 0 }
const KEY_B: ModKey = ModKey { id: 7, meta: 1 }

const TWICE = Pair<Point, Point> { a: ORIGIN, b: ORIGIN }
const SAME = TWICE == Pair<Point, Point> { a: ORIGIN, b: ORIGIN }
const assert(SAME)
const assert(reexport.ONE_SEC == lib.ONE_SEC)

struct Buffer { slots: [i32; SIZE.slots + (SAME as usize)] }
struct Size { hint: usize = SIZE.slots, slots: usize = 7 }
const SIZE = Size { hint: 4 }
const assert(Size {}.hint == 7)

fn classify_user(id: UserId) -> str {
    const ADMIN: UserId = UserId { v: 2 }
    match id {
        ROOT => return "root",
        GUEST | ADMIN => return "privileged",
        _ => return "regular",
    }
}

fn classify_span(s: lib.Span) -> str {
    match s {
        lib.ZERO => return "zero",
        lib.ONE_SEC => return "one_sec",
        _ => return "other",
    }
}

fn classify_label(sink l: Label) -> str {
    match sink l {
        LONG_LABEL => return "long",
        _ => return "other",
    }
}

fn classify_pair(p: Pair<i32, i32>) -> str {
    match p {
        PAIR_ZERO => return "zero",
        PAIR_ONE => return "one",
        _ => return "other",
    }
}

fn classify_mod(k: ModKey) -> str {
    match k {
        KEY_A => return "matched",
        KEY_B => return "shadowed",
        _ => return "other",
    }
}

fn classify_marker<T: Eq>(value: Marker<T>) -> str {
    const MARKED = Marker<T> { code: 1 }
    match value {
        MARKED => return "marked",
        _ => return "unmarked",
    }
}

fn main() -> i32 {
    io.println(ORIGIN)
    io.println(FROM_DEFAULTS)
    io.println(ORIGIN_X)
    io.println(DEFAULT_Y)
    io.println(DEFAULT_RECT)
    io.println(RECT_X)
    io.println(EMPTY)

    let ep = lib.Endpoint {}
    io.println(ep.host)
    io.println(ep.port.v)
    io.println(ep.timeout.nanos())

    let t = lib.Tagged<i32> { item: 9 }
    io.println(t.item)
    io.println(t.port.v)

    let l = LONG_LABEL
    io.println(l.text)

    // Closure uses const struct without capturing it.
    let get_root: fn() -> i64 = || ROOT.v + lib.HTTP.v as i64
    io.println(get_root())

    io.println(classify_user(ROOT))
    io.println(classify_user(GUEST))
    io.println(classify_user(UserId { v: 2 }))
    io.println(classify_user(UserId { v: 99 }))

    io.println(classify_span(lib.ZERO))
    io.println(classify_span(reexport.ONE_SEC))

    io.println(classify_label(LONG_LABEL))
    io.println(classify_label(Label { text: "short" }))

    io.println(classify_pair(PAIR_ZERO))
    io.println(classify_pair(PAIR_ONE))
    io.println(classify_pair(Pair<i32, i32> { a: 3, b: 4 }))

    // Custom Eq matches on id only (ignoring meta).
    io.println(classify_mod(ModKey { id: 7, meta: 999 }))
    io.println(classify_mod(ModKey { id: 8, meta: 0 }))
    io.println(classify_marker(Marker<i32> { code: 1 }))
    io.println(classify_marker(Marker<i32> { code: 0 }))
    return 0
}
`

const constStructWant = `Point { x: 0, y: 0 }
Point { x: 10, y: 20 }
0
20
Rect { origin: Point { x: 0, y: 0 }, w: 5, h: 6 }
0
Empty {}
localhost
80
1000000000
9
443
a constant struct holding a long heap-sized string
80
root
privileged
privileged
regular
zero
one_sec
long
other
zero
one
other
matched
other
marked
unmarked
`

func TestConstStructsAndMatch(t *testing.T) {
	t.Parallel()
	runConstStructApp(t, constStructApp, constStructWant)
}

// What a package keeps private can still be part of the constants, defaults and array lengths that it exports.
func TestConstStructsHidePrivateParts(t *testing.T) {
	t.Parallel()
	runConstStructApp(t, `import "std/io"
import "lib"
import "reexport"

const PARTLY = lib.Opaque { k: 400 }

struct Holder { opaque: lib.Opaque = lib.OPAQUE, n: i32 }

// In a release build, this calls Eq through what its caller passes.
fn level<T: Eq>(x: T, l: lib.Level<i32>) -> str {
    match l {
        lib.LEVEL => return "level",
        _ => return "other",
    }
}

fn last(row: [i32; 3]) -> i32 { return row[2] }

fn main() -> i32 {
    let partly = lib.Opaque { k: 500 }
    io.println(partly.sum())
    io.println(PARTLY.sum())
    io.println(Holder { n: 1 }.opaque.sum())
    io.println(lib.Tagged<lib.Opaque> { item: lib.Opaque {} }.item.sum())
    io.println(reexport.DEFAULTS.sum())

    io.println(level("x", lib.Level<i32> { code: 13 }))
    io.println(level(1, lib.Level<i32> { code: 4 }))

    let b = lib.Buf<i32> { rows: [[1, 2, 3], [4, 5, 6]], same: [7], call: last }
    io.println(b.apply(b.rows[1]))
    let m: lib.Maybe<str> = lib.Maybe.Some(["a", "b", "c"])
    match m {
        Some(texts) => io.println(texts[2]),
        None => {},
    }
    return 0
}
`, `42521
42421
42321
42321
42321
level
other
6
c
`)
}

// Array lengths are evaluated before Eq is inferred, and those of a generic struct again while it is.
func TestConstStructComparedInGenericArrayLength(t *testing.T) {
	t.Parallel()
	runConstStructApp(t, `import "std/io"
struct Size { n: usize }
struct Pair<A, B> { a: A, b: B }
const A = Size { n: 1 }
const B = Size { n: 2 }
const PAIR = Pair<i32, Size> { a: 1, b: A }

struct Buf<T> { d: [T; (A == B) as usize + (PAIR == Pair<i32, Size> { a: 1, b: A }) as usize + (A != B) as usize] }
enum Maybe<T> { None, Some([T; (A == A) as usize]) }

impl<T> Buf<T> {
    fn len(self, other: [T; (A != A) as usize + 3]) -> i32 { return (self.d.len() * 10 + other.len()) as i32 }
}

fn main() -> i32 {
    let b = Buf<i32> { d: [1, 2] }
    io.println(b.len([3, 4, 5]))
    let m: Maybe<i32> = Maybe.Some([7])
    match m {
        Some(x) => io.println(x[0]),
        None => {},
    }
    return 0
}
`, "23\n7\n")
}

// runConstStructApp runs app, which can import lib and reexport, in each kind of build.
func runConstStructApp(t *testing.T, app, want string) {
	t.Helper()
	root := writeProject(t, map[string]string{
		"lib/lib.aster": constStructLib,
		"reexport/lib.aster": `import "lib"
pub const ONE_SEC = lib.ONE_SEC
pub const DEFAULTS = lib.Opaque {}
`,
		"app/main.aster": app,
	})
	for _, san := range append([]string{""}, sanitizerModes()...) {
		if code, out := runSanitized(t, sanitizedPackage(t, root+"/app", san)); code != 0 || out != want {
			t.Fatalf("%s: exit %d, output:\n%s", san, code, out)
		}
	}
	opts := packageOptions(t)
	opts.Release, opts.Output = true, root+"/bin"
	if _, err := driver.BuildProject(root, "app", opts); err != nil {
		t.Fatal(err)
	}
	if code, out := runSanitized(t, opts.Output); code != 0 || out != want {
		t.Fatalf("release: exit %d, output:\n%s", code, out)
	}
}

func TestConstStructErrors(t *testing.T) {
	t.Parallel()
	const main = "\nfn main() -> i32 { return 0 }\n"
	cases := []struct{ name, src, want string }{
		{
			"struct with Drop in const",
			"struct Res { id: i32 }\nimpl Drop for Res { fn drop(inout self) {} }\nconst R: Res = Res { id: 1 }",
			"a constant must be a number, bool, str or struct of constants, got Res",
		},
		{
			"struct with Drop as default",
			"struct Res { id: i32 }\nimpl Drop for Res { fn drop(inout self) {} }\nstruct Holder { r: Res = Res { id: 1 } }",
			`field "r" of type Res cannot have a default`,
		},
		{
			"struct with non-const field in const",
			"struct Wrap { opt: Option<i32> }\nconst W: Wrap = Wrap { opt: Option.None }",
			"a constant must be a number, bool, str or struct of constants, got Wrap",
		},
		{
			"const struct with runtime field",
			"struct P { x: i32 }\nfn f(v: i32) { const C: P = P { x: v } }",
			"the value of a constant can only use literals, operators, casts and other constants",
		},
		{
			"const cannot construct opaque imported struct",
			`import "lib"` + "\nconst S: lib.Span = lib.Span {}",
			"private",
		},
		{
			"pub const with a private type",
			`struct Hidden { n: i32 }
pub const VALUE = Hidden { n: 1 }`,
			"pub constant \"VALUE\" uses a private type",
		},
		{
			"assertion about a field of a private type",
			`import "lib"
const assert(lib.OPAQUE.hidden.n == 99)`,
			`the type of field "hidden" of struct lib.Opaque is private to its package`,
		},
		{
			"comparison of fields of a private type",
			`import "lib"
const assert(lib.OPAQUE.hidden != lib.OPAQUE.hidden)`,
			`the type of field "hidden" of struct lib.Opaque is private to its package`,
		},
		{
			"default from a field of a private type",
			`import "lib"
struct D { a: i32 = lib.OPAQUE.hidden.n }`,
			`the type of field "hidden" of struct lib.Opaque is private to its package`,
		},
		{
			"value of a private type for a field of another",
			`import "lib"
struct D { a: i32 }
const VALUE = D { a: lib.OPAQUE.hidden }`,
			`the type of field "hidden" of struct lib.Opaque is private to its package`,
		},
		{
			"field of a private type at run time",
			`import "lib"
fn f(o: lib.Opaque) -> i32 { return o.hidden.n }`,
			`the type of field "hidden" of struct lib.Opaque is private to its package`,
		},
		{
			"private struct in the array length of a pub generic struct",
			`struct Hidden { n: usize = 4 }
pub struct Buf<T> { pub d: [T; (Hidden { n: 3 }).n] }`,
			`cannot use the private type "Hidden"`,
		},
		{
			"private type argument in the array length of a pub generic struct",
			`struct Hidden { n: usize }
pub struct Size<T> { n: usize = 4 }
pub struct Buf<T> { pub d: [T; (Size<Hidden> {}).n] }`,
			`cannot use the private type "Hidden"`,
		},
		{
			"custom Eq in the array length of a generic struct",
			`struct Size { n: usize }
impl Eq for Size { fn eq(self, other: Self) -> bool { return true } }
const SIZE = Size { n: 1 }
struct Buf<T> { d: [T; (SIZE == SIZE) as usize] }`,
			"cannot compare Size in a constant: structural Eq is required",
		},
		{
			"match on struct without Eq",
			"struct NoEq { p: Ptr<i32> }\nfn f(x: NoEq) { match x { _ => {} } }",
			"match on NoEq requires Eq: type does not implement Eq",
		},
		{
			"duplicate struct match pattern",
			"@copy\nstruct P { x: i32 }\nconst A: P = P { x: 1 }\nconst B: P = P { x: 1 }\nfn f(p: P) { match p { A => {}\n B => {}\n _ => {} } }",
			"duplicate pattern P { x: 1 }",
		},
		{
			"signed-zero patterns are duplicates",
			`struct Key { value: f64 }
const POSITIVE = Key { value: 0.0 }
const NEGATIVE = Key { value: -0.0 }
fn f(k: Key) {
    match k {
        POSITIVE => {},
        NEGATIVE => {},
        _ => {},
    }
}`,
			"duplicate pattern Key",
		},
		{
			"nested custom Eq cannot run at compile time",
			`struct Key { value: i32 }
impl Eq for Key {
    fn eq(self, other: Self) -> bool { return self.value % 2 == other.value % 2 }
}
struct Wrapper { key: Key }
const A = Wrapper { key: Key { value: 1 } }
const B = Wrapper { key: Key { value: 3 } }
const assert(A == B)`,
			"custom Eq cannot run at compile time",
		},
		{
			"cycle between a constant and a field default",
			`struct S { x: i32 = CYCLIC.x }
const CYCLIC = S {}`,
			"defined in terms of itself",
		},
		{
			"early array length still rejects a struct with Drop",
			`struct Buffer { data: [i32; SIZE.n] }
struct Size { n: usize }
const SIZE = Size { n: 4 }
impl Drop for Size { fn drop(inout self) {} }`,
			"a constant must be a number, bool, str or struct of constants, got Size",
		},
		{
			"non-exhaustive struct match",
			"@copy\nstruct P { x: i32 }\nconst A: P = P { x: 1 }\nfn f(p: P) { match p { A => {} } }",
			"non-exhaustive match on P: wildcard '_' arm required",
		},
		{
			"non-constant variable in struct match pattern",
			"@copy\nstruct P { x: i32 }\nfn f(p: P, q: P) { match p { q => {}\n _ => {} } }",
			`"q" is not a constant`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := writeProject(t, map[string]string{"lib/lib.aster": constStructLib, "app/main.aster": tc.src + main})
			err := driver.CheckProject(root, "app", packageOptions(t))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("want an error containing %q, got: %v", tc.want, err)
			}
		})
	}
}
