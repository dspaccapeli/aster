package tests

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"aster-lang/internal/driver"
)

// Two packages may each export a type (or trait) with the same name. They are different types, and so
// is everything built from them: Slice<a.Pt> is not Slice<b.Pt>.

const samePkgA = `
extern "C" fn putchar(c: i32) -> i32
pub struct Pt { pub x: i32 }
pub enum Err { One, Two(i32) }
pub struct Res { pub id: i32 }
impl Drop for Res { fn drop(inout self) { unsafe { putchar(65) } } }
pub trait Show { fn show(self) -> i32 }
impl Show for i32 { fn show(self) -> i32 { return 1 } }
pub fn show<T: Show>(v: T) -> i32 { return v.show() }
pub fn each(f: fn(Pt) -> i32) -> i32 { return f(Pt { x: 1 }) }
pub fn call(f: fn(Pt) -> i32) -> i32 { return f(Pt { x: 1 }) }
`

const samePkgB = `
extern "C" fn putchar(c: i32) -> i32
pub struct Pt { pub p: i64, pub q: i32 }
pub enum Err { Bad(i64) }
pub struct Res { pub big: i64, pub id: i32 }
impl Drop for Res { fn drop(inout self) { unsafe { putchar(66) } } }
pub trait Show { fn extra(self) -> i32
    fn show(self) -> i32 }
impl Show for i32 { fn extra(self) -> i32 { return 100 }
    fn show(self) -> i32 { return 2 } }
pub fn show<T: Show>(v: T) -> i32 { return v.show() }
pub fn each(f: fn(Pt) -> i32) -> i32 { return f(Pt { p: 9, q: 2 }) }
pub fn call(f: fn(Pt) -> i32) -> i32 { return f(Pt { p: 9, q: 2 }) }
`

// writePkgs writes one source file per package and returns a function that builds package app.
func writePkgs(t *testing.T, pkgs map[string]string) (root string, build func() (int, *driver.BuildReport, error)) {
	t.Helper()
	root = t.TempDir()
	rtDir, _ := filepath.Abs("../runtime")
	for name, src := range pkgs {
		_ = os.MkdirAll(filepath.Join(root, name), 0755)
		if err := os.WriteFile(filepath.Join(root, name, name+".aster"), []byte(src), 0644); err != nil {
			t.Fatal(err)
		}
	}
	return root, func() (int, *driver.BuildReport, error) {
		out := filepath.Join(root, "bin")
		rep, err := driver.BuildProject(root, "app", driver.Options{RuntimeDir: rtDir, Output: out})
		if err != nil {
			return 0, nil, err
		}
		return runBin(t, out), rep, nil
	}
}

func TestSameNamedTypesFromTwoPackages(t *testing.T) {
	t.Parallel()
	const imports = "import \"a\"\nimport \"b\"\n"
	cases := []struct {
		name, src string
		want      int
	}{
		{"lent callable", `fn main() -> i32 { return a.each(|v| v.x) * 10 + b.each(|v| v.q) }`, 12},
		{"fn", `fn fa(v: a.Pt) -> i32 { return v.x }
fn fb(v: b.Pt) -> i32 { return v.q }
fn main() -> i32 { return a.call(fa) * 10 + b.call(fb) }`, 12},
		{"slice", `fn both(s: Slice<a.Pt>, t: Slice<b.Pt>) -> i32 { return s[0].x * 10 + t[0].q }
fn main() -> i32 { return both([a.Pt { x: 1 }], [b.Pt { p: 9, q: 2 }]) }`, 12},
		{"option and result holding droppable types", `fn main() -> i32 {
    let s: Option<a.Res> = Option.Some(a.Res { id: 1 })
    let t: Option<b.Res> = Option.Some(b.Res { big: 9, id: 2 })
    let u: Result<a.Res, a.Err> = Result.Ok(a.Res { id: 3 })
    let v: Result<b.Res, b.Err> = Result.Ok(b.Res { big: 9, id: 4 })
    var r: i32 = 0
    match s { Option.Some(x) => { r += x.id }, Option.None => {} }
    match t { Option.Some(x) => { r += x.id }, Option.None => {} }
    match u { Result.Ok(x) => { r += x.id }, Result.Err(e) => {} }
    match v { Result.Ok(x) => { r += x.id }, Result.Err(e) => {} }
    return r
}`, 10},
		{"generic struct", `struct Box<T> { v: T }
impl<T> Box<T> { fn one(self) -> i32 { return 1 } }
fn main() -> i32 {
    let s = Box<a.Pt> { v: a.Pt { x: 1 } }
    let t = Box<b.Pt> { v: b.Pt { p: 9, q: 2 } }
    let u = Box<a.Res> { v: a.Res { id: 3 } }
    let w = Box<b.Res> { v: b.Res { big: 9, id: 4 } }
    return s.v.x + t.v.q + u.v.id + w.v.id + s.one() + t.one()
}`, 12},
		{"a local type with the same name too", `struct Pt { z: i32 }
fn both(s: Slice<a.Pt>, t: Slice<Pt>) -> i32 { return s[0].x + t[0].z }
fn main() -> i32 { return both([a.Pt { x: 1 }], [Pt { z: 5 }]) }`, 6},
		{"traits", `fn main() -> i32 { return a.show(5) * 10 + b.show(5) }`, 12},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, build := writePkgs(t, map[string]string{"a": samePkgA, "b": samePkgB, "app": imports + tc.src})
			code, _, err := build()
			if err != nil {
				t.Fatalf("build failed:\n%v", err)
			}
			if code != tc.want {
				t.Fatalf("exit code = %d, want %d", code, tc.want)
			}
		})
	}
}

func TestSameNamedTypesAreNotInterchangeable(t *testing.T) {
	t.Parallel()
	const imports = "import \"a\"\nimport \"b\"\n"
	cases := []struct{ name, src, wantErr string }{
		{"lent callable", `fn fwd(f: fn(a.Pt) -> i32) -> i32 { return b.each(f) }
fn main() -> i32 { return fwd(|v| v.x) }`, "has type fn(a.Pt) -> i32, expected fn(b.Pt) -> i32"},
		{"ptr", `fn main() -> i32 {
    let s = Ptr<a.Pt>.null()
    let t: Ptr<b.Pt> = s
    return 0
}`, "type Ptr<b.Pt> with value of type Ptr<a.Pt>"},
		{"option", `fn f(o: Option<a.Pt>) {}
fn main() -> i32 {
    let o: Option<b.Pt> = Option.None
    f(o)
    return 0
}`, "has type Option<b.Pt>, expected Option<a.Pt>"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, build := writePkgs(t, map[string]string{"a": samePkgA, "b": samePkgB, "app": imports + tc.src})
			_, _, err := build()
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("expected error containing %q, got %v", tc.wantErr, err)
			}
		})
	}
}

// A package may expose another package's type in its own signatures, whether or not it has a type of
// the same name and whether or not the importer imports the type's package.
func TestTypesOfIndirectDependencies(t *testing.T) {
	t.Parallel()
	const a = "pub struct Pt { pub x: i32 }\n"
	const b = `import "a"
pub struct Pt { pub q: i64 }
pub struct Holder { pub inner: a.Pt }
pub fn make(n: i32) -> a.Pt { return a.Pt { x: n } }
pub fn getx(v: a.Pt) -> i32 { return v.x }
pub fn opt(n: i32) -> Option<a.Pt> { return Option.Some(a.Pt { x: n }) }
`
	direct := `import "a"
import "b"
fn main() -> i32 { return b.getx(a.Pt { x: 5 }) + b.make(2).x }
`
	_, build := writePkgs(t, map[string]string{"a": a, "b": b, "app": direct})
	if code, _, err := build(); err != nil || code != 7 {
		t.Fatalf("direct import: exit code = %d, want 7 (%v)", code, err)
	}

	indirect := `import "b"
fn main() -> i32 {
    let v = b.make(3)
    let h = b.Holder { inner: b.make(4) }
    match b.opt(5) {
        Option.Some(p) => return b.getx(v) + h.inner.x + p.x,
        Option.None => return 0,
    }
}
`
	root, build := writePkgs(t, map[string]string{"a": a, "b": b, "app": indirect})
	if code, _, err := build(); err != nil || code != 12 {
		t.Fatalf("indirect import: exit code = %d, want 12 (%v)", code, err)
	}

	// Changing the layout of a.Pt leaves b's interface text unchanged, but app must still be rebuilt.
	_ = os.WriteFile(filepath.Join(root, "a", "a.aster"), []byte("pub struct Pt { pub pad: i64, pub x: i32 }\n"), 0644)
	_ = os.WriteFile(filepath.Join(root, "b", "b.aster"), []byte(strings.ReplaceAll(b, "a.Pt { x: n }", "a.Pt { pad: 9, x: n }")), 0644)
	code, rep, err := build()
	if err != nil || code != 12 {
		t.Fatalf("after layout change: exit code = %d, want 12 (%v)", code, err)
	}
	if len(rep.Recompiled) != 3 {
		t.Fatalf("after layout change: recompiled %v, want all three packages", rep.Recompiled)
	}
}
