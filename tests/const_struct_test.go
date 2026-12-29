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
	root := writeProject(t, map[string]string{
		"lib/lib.aster": constStructLib,
		"reexport/lib.aster": `import "lib"
pub const ONE_SEC = lib.ONE_SEC
`,
		"app/main.aster": constStructApp,
	})
	for _, san := range append([]string{""}, sanitizerModes()...) {
		if code, out := runSanitized(t, sanitizedPackage(t, root+"/app", san)); code != 0 || out != constStructWant {
			t.Fatalf("%s: exit %d, output:\n%s", san, code, out)
		}
	}
	opts := packageOptions(t)
	opts.Release, opts.Output = true, root+"/bin"
	if _, err := driver.BuildProject(root, "app", opts); err != nil {
		t.Fatal(err)
	}
	if code, out := runSanitized(t, opts.Output); code != 0 || out != constStructWant {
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
