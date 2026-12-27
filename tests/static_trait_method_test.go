package tests

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"aster-lang/internal/driver"
)

const staticTraitProgram = `
import "std/core"
import "std/io"

trait Default {
    fn default() -> Self
}

trait FromStr {
    fn from_str(s: str) -> Option<Self>
}

trait Combine {
    fn combine(sink a: Self, sink b: Self) -> Self
    fn bump(inout x: Self, by: i32)
}

trait Named {
    fn label() -> str
}

// @copy struct with Default, FromStr, Combine, and Named (where inherent label() takes precedence).
@copy
struct Point {
    x: i32,
    y: i32,
}

impl Point {
    fn label() -> str {
        return "inherent-point"
    }
}

impl Default for Point {
    fn default() -> Self {
        return Point { x: 10, y: 20 }
    }
}

impl FromStr for Point {
    fn from_str(s: str) -> Option<Self> {
        if s == "origin" {
            return Option.Some(Point { x: 0, y: 0 })
        }
        if s == "def" {
            return Option.Some(Self.default())
        }
        return Option.None
    }
}

impl Combine for Point {
    fn combine(sink a: Self, sink b: Self) -> Self {
        return Point { x: a.x + b.x, y: a.y + b.y }
    }
    fn bump(inout x: Self, by: i32) {
        x.x += by
        x.y += by
    }
}

impl Named for Point {
    fn label() -> str {
        return "trait-point"
    }
}

// Move-only struct owning a str (tests Drop and sink/inout ownership).
struct Tag {
    name: str,
    count: i32,
}

impl Default for Tag {
    fn default() -> Self {
        var b = core.Builder.new()
        b.push("def")
        return Tag { name: b.into_str(), count: 1 }
    }
}

impl FromStr for Tag {
    fn from_str(s: str) -> Option<Self> {
        if s == "" {
            return Option.None
        }
        var b = core.Builder.new()
        b.push(s)
        return Option.Some(Tag { name: b.into_str(), count: 1 })
    }
}

impl Combine for Tag {
    fn combine(sink a: Self, sink b: Self) -> Self {
        var out = core.Builder.new()
        out.push(a.name)
        out.push("+")
        out.push(b.name)
        return Tag { name: out.into_str(), count: a.count + b.count }
    }
    fn bump(inout x: Self, by: i32) {
        x.count += by
    }
}

// Non-generic enum implementing Default.
@copy
enum Mode {
    Idle,
    Active(i32),
}

impl Default for Mode {
    fn default() -> Self {
        return Mode.Active(7)
    }
}

// Primitive type implementing Default and FromStr.
impl Default for i32 {
    fn default() -> Self {
        return 42
    }
}

impl FromStr for i32 {
    fn from_str(s: str) -> Option<Self> {
        if s == "99" {
            return Option.Some(99)
        }
        return Option.None
    }
}

// Generic struct implementing Default and FromStr.
struct Box<T> {
    val: T,
}

impl<T: Default> Default for Box<T> {
    fn default() -> Self {
        return Box<T> { val: T.default() }
    }
}

impl<T: FromStr> FromStr for Box<T> {
    fn from_str(s: str) -> Option<Self> {
        match T.from_str(s) {
            Some(v) => return Option.Some(Box<T> { val: v })
            None => return Option.None
        }
    }
}

// Generic enum implementing Default.
enum Wrap<T> {
    Empty,
    Full(T),
}

impl<T: Default> Default for Wrap<T> {
    fn default() -> Self {
        return Wrap<T>.Full(T.default())
    }
}

fn reset<T: Default>(inout x: T) {
    x = T.default()
}

fn parse_or_default<T: FromStr + Default>(s: str, sink _hint: T) -> T {
    match T.from_str(s) {
        Some(v) => return v
        None => return T.default()
    }
}

fn combine_with_default<T: Default + Combine>(sink a: T, by: i32) -> T {
    var b = T.default()
    T.bump(inout b, by)
    return T.combine(sink a, sink b)
}

fn trait_label<T: Named>(_v: T) -> str {
    return T.label()
}

fn nested_box_default<T: Default>(_v: T) -> Box<T> {
    return Box<T>.default()
}

fn via_closure<T: Default>(_v: T, f: fn(T) -> bool) -> bool {
    return f(T.default())
}

fn main() -> i32 {
    // Concrete static trait calls on struct, enum, primitive.
    let p0 = Point.default()
    if p0.x != 10 || p0.y != 20 { return 1 }
    if i32.default() != 42 { return 2 }

    match Mode.default() {
        Active(n) => { if n != 7 { return 3 } }
        Idle => return 3
    }

    // Inherent vs trait precedence.
    if Point.label() != "inherent-point" { return 4 }
    if trait_label(p0) != "trait-point" { return 5 }

    // Self.default() inside impl FromStr for Point.
    match Point.from_str("def") {
        Some(p) => { if p.x != 10 || p.y != 20 { return 6 } }
        None => return 6
    }

    // Generic functions calling T.default() and T.from_str().
    var p = Point { x: 1, y: 2 }
    reset(inout p)
    if p.x != 10 || p.y != 20 { return 7 }

    let p_parsed = parse_or_default("origin", Point { x: 5, y: 5 })
    if p_parsed.x != 0 || p_parsed.y != 0 { return 8 }

    let p_fallback = parse_or_default("nope", Point { x: 5, y: 5 })
    if p_fallback.x != 10 || p_fallback.y != 20 { return 9 }

    // Primitive through generic bounds.
    if parse_or_default("99", 0) != 99 { return 10 }
    if parse_or_default("bad", 0) != 42 { return 11 }

    // Move-only struct with sink & inout static trait methods.
    var t = Tag { name: "init", count: 0 }
    reset(inout t)
    if t.name != "def" || t.count != 1 { return 12 }

    let t_parsed = parse_or_default("hi", Tag.default())
    if t_parsed.name != "hi" || t_parsed.count != 1 { return 13 }

    let t_comb = combine_with_default(sink t_parsed, 5)
    if t_comb.name != "hi+def" || t_comb.count != 7 { return 14 }

    let p_comb = combine_with_default(Point { x: 1, y: 2 }, 3)
    if p_comb.x != 14 || p_comb.y != 25 { return 15 }

    // Generic struct & generic enum with static trait methods (explicit & inferred).
    let bp: Box<Point> = Box.default()
    if bp.val.x != 10 || bp.val.y != 20 { return 16 }

    let bt = Box<Tag>.default()
    if bt.val.name != "def" { return 17 }

    match Box<i32>.from_str("99") {
        Some(b) => { if b.val != 99 { return 18 } }
        None => return 18
    }

    let bnested = nested_box_default(p0)
    if bnested.val.x != 10 || bnested.val.y != 20 { return 19 }

    // Generic struct passed as a trait bound to another generic function (localWitness + adapter).
    let bparsed = parse_or_default("origin", Box<Point>.default())
    if bparsed.val.x != 0 || bparsed.val.y != 0 { return 20 }

    let bfallback = parse_or_default("", Box<Tag>.default())
    if bfallback.val.name != "def" { return 21 }

    // Generic enum implementing Default.
    match Wrap<i32>.default() {
        Full(v) => { if v != 42 { return 22 } }
        Empty => return 22
    }

    // Static trait method inside a generic function with closure.
    if !via_closure(p0, |x| x.x == 10 && x.y == 20) { return 23 }

    io.println("static-trait-ok")
    return 0
}
`

func TestStaticTraitMethodsDevAndRelease(t *testing.T) {
	t.Parallel()
	for _, release := range []bool{false, true} {
		name := "dev"
		if release {
			name = "release"
		}
		t.Run(name, func(t *testing.T) {
			root := writeProject(t, map[string]string{
				"app/main.aster": staticTraitProgram,
			})
			opts := packageOptions(t)
			opts.Release = release
			opts.Output = filepath.Join(t.TempDir(), "app")
			if _, err := driver.BuildProject(root, "app", opts); err != nil {
				t.Fatalf("BuildProject (%s) failed:\n%v", name, err)
			}
			out, err := exec.Command(opts.Output).CombinedOutput()
			if err != nil {
				t.Fatalf("run (%s) failed: %v\noutput: %s", name, err, out)
			}
			if strings.TrimSpace(string(out)) != "static-trait-ok" {
				t.Fatalf("(%s) unexpected output: %q", name, out)
			}
		})
	}
}

func TestStaticTraitMethodsCrossPackage(t *testing.T) {
	t.Parallel()
	files := map[string]string{
		"traits/traits.aster": `
pub trait Default {
    fn default() -> Self
}

pub trait FromStr {
    fn from_str(s: str) -> Option<Self>
}

impl Default for i32 {
    fn default() -> Self {
        return 7
    }
}
`,
		"model/model.aster": `
import "traits"

@copy
pub struct Point {
    pub x: i32,
    pub y: i32,
}

impl traits.Default for Point {
    fn default() -> Self {
        return Point { x: 3, y: 4 }
    }
}

impl traits.FromStr for Point {
    fn from_str(s: str) -> Option<Self> {
        if s == "ok" {
            return Option.Some(Point { x: 8, y: 9 })
        }
        return Option.None
    }
}

pub struct Box<T> {
    pub val: T,
}

impl<T: traits.Default> traits.Default for Box<T> {
    fn default() -> Self {
        return Box<T> { val: T.default() }
    }
}
`,
		"util/util.aster": `
import "traits"

pub fn reset<T: traits.Default>(inout x: T) {
    x = T.default()
}

pub fn parse_or_default<T: traits.FromStr + traits.Default>(s: str, sink _hint: T) -> T {
    match T.from_str(s) {
        Some(v) => return v
        None => return T.default()
    }
}
`,
		"app/main.aster": `
import "traits"
import "model"
import "util"

fn main() -> i32 {
    if i32.default() != 7 { return 1 }
    let p = model.Point.default()
    if p.x != 3 || p.y != 4 { return 2 }

    var q = model.Point { x: 0, y: 0 }
    util.reset(inout q)
    if q.x != 3 || q.y != 4 { return 3 }

    let r1 = util.parse_or_default("ok", p)
    if r1.x != 8 || r1.y != 9 { return 4 }

    let r2 = util.parse_or_default("no", p)
    if r2.x != 3 || r2.y != 4 { return 5 }

    let b = model.Box<model.Point>.default()
    if b.val.x != 3 || b.val.y != 4 { return 6 }

    var bi = model.Box<i32> { val: 0 }
    util.reset(inout bi)
    if bi.val != 7 { return 7 }

    return 0
}
`,
	}
	for _, release := range []bool{false, true} {
		name := "dev"
		if release {
			name = "release"
		}
		t.Run(name, func(t *testing.T) {
			root := writeProject(t, files)
			opts := packageOptions(t)
			opts.Release = release
			opts.Output = filepath.Join(t.TempDir(), "app")
			if _, err := driver.BuildProject(root, "app", opts); err != nil {
				t.Fatalf("BuildProject (%s) failed:\n%v", name, err)
			}
			out, err := exec.Command(opts.Output).CombinedOutput()
			if err != nil {
				t.Fatalf("run (%s) failed: %v\noutput: %s", name, err, out)
			}
		})
	}
}

func TestStaticTraitMethodVisibility(t *testing.T) {
	t.Parallel()
	// Package `noimport` imports `model` (not `traits`):
	// - model.Point.default() is allowed (impl is in the type's package).
	// - i32.default() is rejected (impl is in `traits`, which `noimport` does not import).
	okRoot := writeProject(t, map[string]string{
		"traits/traits.aster": `
pub trait Default { fn default() -> Self }
impl Default for i32 { fn default() -> Self { return 1 } }
`,
		"model/model.aster": `
import "traits"
@copy
pub struct Point { pub x: i32 }
impl traits.Default for Point { fn default() -> Self { return Point { x: 5 } } }
`,
		"app/main.aster": `
import "model"
fn main() -> i32 {
    let p = model.Point.default()
    return p.x - 5
}
`,
	})
	if err := driver.CheckProject(okRoot, "app", packageOptions(t)); err != nil {
		t.Fatalf("expected impl in type's package to be in sight, got: %v", err)
	}

	errRoot := writeProject(t, map[string]string{
		"traits/traits.aster": `
pub trait Default { fn default() -> Self }
impl Default for i32 { fn default() -> Self { return 1 } }
`,
		"model/model.aster": `
import "traits"
pub fn def<T: traits.Default>(_x: T) -> T { return T.default() }
`,
		"app/main.aster": `
import "model"
fn main() -> i32 {
    return i32.default()
}
`,
	})
	err := driver.CheckProject(errRoot, "app", packageOptions(t))
	if err == nil || !strings.Contains(err.Error(), `Add: import "traits"`) {
		t.Fatalf("expected unseen impl error mentioning traits, got: %v", err)
	}
}

func TestStaticTraitMethodErrors(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		src  string
		want string
	}{
		{
			name: "ambiguous concrete static trait method",
			src: `
trait A { fn make() -> Self }
trait B { fn make() -> Self }
struct P { x: i32 }
impl A for P { fn make() -> Self { return P { x: 1 } } }
impl B for P { fn make() -> Self { return P { x: 2 } } }
fn f() -> P { return P.make() }
`,
			want: `method "make" of P is in both A and B`,
		},
		{
			name: "ambiguous generic static trait method",
			src: `
trait A { fn make() -> Self }
trait B { fn make() -> Self }
fn f<T: A + B>(_x: T) -> T { return T.make() }
`,
			want: `method "make" of T is in both A and B`,
		},
		{
			name: "call static trait method on concrete value",
			src: `
trait Default { fn default() -> Self }
struct P { x: i32 }
impl Default for P { fn default() -> Self { return P { x: 0 } } }
fn f(p: P) -> P { return p.default() }
`,
			want: `method "default" does not take self; call it on the type, as in P.default(...)`,
		},
		{
			name: "call static trait method on generic value",
			src: `
trait Default { fn default() -> Self }
fn f<T: Default>(x: T) -> T { return x.default() }
`,
			want: `method "default" does not take self; call it on the type, as in T.default(...)`,
		},
		{
			name: "call instance trait method on concrete type",
			src: `
trait Show { fn show(self) -> i32 }
struct P { x: i32 }
impl Show for P { fn show(self) -> i32 { return self.x } }
fn f() -> i32 { return P.show() }
`,
			want: `method "show" takes self; call it on a value, as in value.show(...)`,
		},
		{
			name: "call instance trait method on type param",
			src: `
trait Show { fn show(self) -> i32 }
fn f<T: Show>(_x: T) -> i32 { return T.show() }
`,
			want: `method "show" takes self; call it on a value, as in value.show(...)`,
		},
		{
			name: "impl takes self when trait is static",
			src: `
trait From { fn from(x: Self) -> Self }
struct P { x: i32 }
impl From for P { fn from(self) -> Self { return self } }
`,
			want: `must not take self`,
		},
		{
			name: "impl omits self when trait takes self",
			src: `
trait Show { fn show(self) -> i32 }
struct P { x: i32 }
impl Show for P { fn show(x: Self) -> i32 { return x.x } }
`,
			want: `must take self as its first parameter`,
		},
		{
			name: "wrong param mode in static trait impl",
			src: `
trait Bump { fn bump(inout x: Self) }
struct P { x: i32 }
impl Bump for P { fn bump(x: Self) {} }
`,
			want: `trait Bump expects (inout P)`,
		},
		{
			name: "wrong return type in static trait impl",
			src: `
trait Default { fn default() -> Self }
struct P { x: i32 }
impl Default for P { fn default() -> i32 { return 0 } }
`,
			want: `method "default" returns i32, trait Default expects P`,
		},
		{
			name: "unsafe static method in trait impl",
			src: `
trait Default { fn default() -> Self }
struct P { x: i32 }
impl Default for P { unsafe fn default() -> Self { return P { x: 0 } } }
`,
			want: `trait method "default" cannot be unsafe`,
		},
		{
			name: "unsatisfied bound on generic struct static trait call",
			src: `
trait Default { fn default() -> Self }
struct Box<T> { val: T }
impl<T: Default> Default for Box<T> { fn default() -> Self { return Box<T> { val: T.default() } } }
struct Plain { x: i32 }
fn f() -> Box<Plain> { return Box<Plain>.default() }
`,
			want: `Plain does not implement Default`,
		},
		{
			name: "missing sink at generic static trait call site",
			src: `
trait Take { fn take(sink x: Self) -> Self }
fn f<T: Take>(sink a: T) -> T { return T.take(a) }
`,
			want: `sink`,
		},
		{
			name: "use after move with sink static trait method",
			src: `
trait Take { fn take(sink x: Self) -> Self }
fn f<T: Take>(sink a: T) -> T {
    let b = T.take(sink a)
    return a
}
`,
			want: `use of moved`,
		},
		{
			name: "missing inout at generic static trait call site",
			src: `
trait Bump { fn bump(inout x: Self) }
fn f<T: Bump>(inout a: T) { T.bump(a) }
`,
			want: `requires 'inout' at call site`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := writeProject(t, map[string]string{
				"app/main.aster": tc.src + "\nfn main() -> i32 { return 0 }\n",
			})
			err := driver.CheckProject(root, "app", packageOptions(t))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want error containing %q", err, tc.want)
			}
		})
	}
}
