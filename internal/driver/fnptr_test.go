package driver_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"aster-lang/internal/driver"
)

func TestFnValuesRun(t *testing.T) {
	src := `
struct Op { run: fn(i32) -> i32 }
struct Cell { n: i32 }

fn double(x: i32) -> i32 { return x * 2 }
fn inc(x: i32) -> i32 { return x + 1 }
fn bump(inout c: Cell) { c.n += 1 }
fn read(c: Cell) -> i32 { return c.n }
fn apply(f: fn(i32) -> i32, x: i32) -> i32 { return f(x) }
fn pick(first: bool) -> fn(i32) -> i32 {
    if first { return double }
    return inc
}
fn compose(g: fn(fn(i32) -> i32, i32) -> i32) -> i32 { return g(inc, 1) }
fn first_of(fs: Slice<fn(i32) -> i32>) -> fn(i32) -> i32 { return fs[0] }
fn each(f: scoped fn(i32)) { f(1) }

fn main() -> i32 {
    let f = double
    let a: i32 = f(1)                        // 2
    let b: i32 = apply(inc, 2)               // 3
    let op = Op { run: pick(true) }
    let c: i32 = op.run(3)                   // 6
    var cell = Cell { n: 0 }
    let m = bump
    m(inout cell)
    let r = read
    let d: i32 = r(cell)                     // 1
    let e: i32 = compose(apply)              // 2
    let fs: Slice<fn(i32) -> i32> = [inc, double]
    let head = first_of(fs)
    let g: i32 = head(4) + fs[1](4)          // 5 + 8
    var h: i32 = 0
    each(|x| { h += f(x) + op.run(x) })      // 4
    var v = pick(false)
    v = pick(true)
    return a + b + c + d + e + g + h + v(5)  // 41
}
`
	code, out := buildAndRun(t, src)
	if code != 41 {
		t.Fatalf("exit code = %d, want 41\n%s", code, out)
	}
}

func TestFnValueRejections(t *testing.T) {
	const pre = `extern "C" fn abs(x: i32) -> i32
fn inc(x: i32) -> i32 { return x + 1 }
fn takes_scoped(f: scoped fn()) {}
struct R { v: i32 }
fn eat(sink r: R) {}
`
	cases := []struct{ name, src, wantErr string }{
		{"signature mismatch", `fn t(f: fn(i64) -> i32) {}
fn main() -> i32 {
    t(inc)
    return 0
}`, "expected fn(i64) -> i32"},
		{"wrong argument type", `fn main() -> i32 {
    let f = inc
    return f(true)
}`, "bool"},
		{"extern as a value inside unsafe", `fn main() -> i32 {
    unsafe { let f = abs }
    return 0
}`, "cannot be used as a function value"},
		{"function with a scoped fn parameter", `fn main() -> i32 {
    let f = takes_scoped
    return 0
}`, "cannot be used as a function value"},
		{"sink through a fn value moves", `fn main() -> i32 {
    let f = eat
    let r = R { v: 1 }
    f(sink r)
    return r.v
}`, "moved"},
		{"calling a generic fn type", `fn g<T>(sink x: T, f: fn(sink T) -> i32) -> i32 { return f(sink x) }
fn main() -> i32 { return 0 }`, "mentions a type parameter"},
		{"fn value for a type parameter", `fn id<T>(sink x: T) {}
fn main() -> i32 {
    id(inc)
    return 0
}`, "cannot be passed for the type parameter"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, diagText, err := driver.CheckSource("neg.aster", []byte(pre+tc.src))
			if err == nil {
				t.Fatalf("expected compile error containing %q, but it compiled", tc.wantErr)
			}
			if !strings.Contains(diagText, tc.wantErr) {
				t.Fatalf("expected error containing %q, got:\n%s", tc.wantErr, diagText)
			}
		})
	}
}

// fn types in a public signature or field are written to the .iface file and read back, including
// nested ones, and every package must agree on their C types.
func TestFnValuesAcrossPackages(t *testing.T) {
	root := t.TempDir()
	rtDir, _ := filepath.Abs("../../runtime")
	_ = os.MkdirAll(filepath.Join(root, "lib"), 0755)
	_ = os.MkdirAll(filepath.Join(root, "app"), 0755)
	lib := `
pub struct Op { pub run: fn(i32, i32) -> i32 }
pub fn add(a: i32, b: i32) -> i32 { return a + b }
pub fn apply(g: fn(i32, i32) -> i32) -> i32 { return g(20, 1) }
pub fn twice(h: fn(fn(i32, i32) -> i32) -> i32, g: fn(i32, i32) -> i32) -> i32 { return h(g) }
pub fn chooser() -> fn(fn(i32, i32) -> i32) -> i32 { return apply }
`
	app := `import "lib"
fn sub(a: i32, b: i32) -> i32 { return a - b }
fn main() -> i32 {
    let op = lib.Op { run: lib.add }
    let pick = lib.chooser()
    return op.run(1, 2) + lib.twice(lib.apply, sub) + pick(lib.add)  // 3 + 19 + 21
}
`
	_ = os.WriteFile(filepath.Join(root, "lib", "lib.aster"), []byte(lib), 0644)
	_ = os.WriteFile(filepath.Join(root, "app", "main.aster"), []byte(app), 0644)
	out := filepath.Join(root, "bin")
	if _, err := driver.BuildProject(root, "app", driver.Options{RuntimeDir: rtDir, Output: out}); err != nil {
		t.Fatalf("build failed:\n%v", err)
	}
	if code := runBin(t, out); code != 43 {
		t.Fatalf("exit code = %d, want 43", code)
	}
}
