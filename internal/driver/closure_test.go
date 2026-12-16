package driver_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"aster-lang/internal/driver"
)

// closuresProgram exercises the non-escaping closures of slice 08: capture by reference, inout and
// sink parameters, early returns, closures that call or forward other closures, methods taking
// closures, and Drop locals inside a closure body. It returns 42 when every check holds.
const closuresProgram = `
import "std/mem"

struct Owner {
    buf: mem.Buffer,
}

fn make(n: usize) -> Owner {
    return Owner { buf: mem.new_buffer(n) }
}

fn each(xs: Slice<i32>, f: scoped fn(i32)) {
    var i: usize = 0
    while i < xs.len() {
        f(xs[i])
        i += 1
    }
}

// closure with a sink parameter of a Drop type
fn with_owner(f: scoped fn(sink Owner) -> usize) -> usize {
    return f(make(16))
}

// closure with inout parameter
fn bump(inout n: i32, f: scoped fn(inout i32)) {
    f(inout n)
    f(inout n)
}

fn find_first(xs: Slice<i32>, pred: scoped fn(i32) -> bool) -> i32 {
    var i: usize = 0
    while i < xs.len() {
        if pred(xs[i]) {
            return xs[i]
        }
        i += 1
    }
    return -1
}

// forwarding a closure parameter to another call
fn twice(xs: Slice<i32>, f: scoped fn(i32)) {
    each(xs, f)
    each(xs, f)
}

// calling a closure from inside another closure (nested capture)
fn outer(xs: Slice<i32>, f: scoped fn(i32)) {
    each(xs, |x| { f(x * 10) })
}

struct Acc { total: i32 }

impl Acc {
    fn visit(inout self, xs: Slice<i32>, f: scoped fn(i32) -> i32) {
        var i: usize = 0
        while i < xs.len() {
            self.total += f(xs[i])
            i += 1
        }
    }
}

fn main() -> i32 {
    let xs: Slice<i32> = [1, 2, 3, 4]
    var sum: i32 = 0
    each(xs, |x| { sum += x })                       // 10

    var sum2: i32 = 0
    twice(xs, |x| { sum2 += x })                     // 20

    var sum3: i32 = 0
    outer(xs, |x| { sum3 += x })                     // 100

    let keep = make(4)                               // captured Drop value: borrowed, never dropped by the closure
    let n = with_owner(|o| {
        let extra = make(8)                          // closure's own Drop local
        if o.buf.len() == 16 && keep.buf.len() == 4 {
            return extra.buf.len() + o.buf.len()     // early return drops o and extra
        }
        return 0
    })                                               // 24

    var k: i32 = 1
    bump(inout k, |v| { v = v * 3 })           // 9

    let first_big = find_first(xs, |x| x > 2)        // 3
    let lim: i32 = 2
    let first_big2 = find_first(xs, |x| { return x > lim })   // 3

    var acc = Acc { total: 0 }
    var calls: i32 = 0
    acc.visit(xs, |x| { calls += 1
        return x * 2 })                              // total 20, calls 4

    if sum == 10 && sum2 == 20 && sum3 == 100 && n == 24 && k == 9 && first_big == 3 && first_big2 == 3 && acc.total == 20 && calls == 4 {
        return 42
    }
    return 1
}
`

func TestClosuresRunAndDropCorrectly(t *testing.T) {
	for _, san := range append([]string{""}, sanitizerModes()...) {
		name := san
		if name == "" {
			name = "plain"
		}
		t.Run(name, func(t *testing.T) {
			bin := sanitizedProgram(t, closuresProgram, san)
			code, out := runSanitized(t, bin)
			if code != 42 {
				t.Fatalf("exit code = %d, want 42\n%s", code, out)
			}
			if san != "" && strings.Contains(out, "ERROR:") {
				t.Fatalf("sanitizer report:\n%s", out)
			}
		})
	}
}

const closureHeader = `
struct R { id: i32 }
impl Drop for R {
    fn drop(inout self) {}
}
fn mk(id: i32) -> R { return R { id: id } }
fn take(sink r: R) {}
fn each(xs: Slice<i32>, f: scoped fn(i32)) {
    var i: usize = 0
    while i < xs.len() {
        f(xs[i])
        i += 1
    }
}
fn apply(inout a: i32, f: scoped fn(i32) -> i32) { a = f(a) }
fn run(f: scoped fn()) { f() }
fn run_r(f: scoped fn(sink R)) { f(mk(1)) }
`

func TestClosureRejections(t *testing.T) {
	cases := []struct {
		name    string
		src     string
		wantErr string
	}{
		{"cannot be returned", `fn make() -> scoped fn(i32) -> i32 { return 1 }
fn main() -> i32 { return 0 }`, "only allowed as parameter types"},
		{"cannot be a struct field", `struct B { f: scoped fn(i32) }
fn main() -> i32 { return 0 }`, "only allowed as parameter types"},
		{"cannot be a let annotation", closureHeader + `fn main() -> i32 {
    let f: scoped fn(i32) = 1
    return 0
}`, "only allowed as parameter types"},
		{"cannot be bound to a variable", closureHeader + `fn main() -> i32 {
    let f = |x: i32| x + 1
    return 0
}`, "passed directly as a function argument"},
		{"closure parameter cannot be copied into a variable", closureHeader + `fn keep(f: scoped fn(i32)) { var g = f }
fn main() -> i32 { return 0 }`, "can only be called or passed directly"},
		{"closure parameter cannot be returned", closureHeader + `fn keep(f: scoped fn(i32)) -> i32 { return f }
fn main() -> i32 { return 0 }`, "can only be called or passed directly"},
		{"closure parameter must be let", `fn keep(sink f: scoped fn(i32)) {}
fn main() -> i32 { return 0 }`, "must be a plain 'let' parameter"},
		{"an extern taking a closure called in safe code", `extern "C" fn cb(f: scoped fn(i32))
fn main() -> i32 {
    cb(|x| {})
    return 0
}`, "unsafe"},
		{"closure in a struct literal", closureHeader + `struct H { n: i32 }
fn main() -> i32 {
    let h = H { n: |x: i32| x }
    return 0
}`, "passed directly as a function argument"},
		{"wrong arity", closureHeader + `fn main() -> i32 {
    each([1, 2], |x, y| { })
    return 0
}`, "closure takes 2 parameter(s)"},
		{"wrong body type", closureHeader + `fn main() -> i32 {
    var v: i32 = 0
    apply(inout v, |x| true)
    return v
}`, "closure body has type bool"},
		{"annotated parameter type must match", closureHeader + `fn main() -> i32 {
    each([1, 2], |x: bool| { })
    return 0
}`, "has type bool"},
		{"lambda for a non-closure parameter", closureHeader + `fn main() -> i32 {
    take(|x| x)
    return 0
}`, "parameter has a scoped fn(...) type"},
		{"assigning a captured let", closureHeader + `fn main() -> i32 {
    let total: i32 = 0
    each([1, 2], |x| { total += x })
    return total
}`, "cannot assign to immutable variable"},
		{"closure return type built from a type parameter", `fn g<T>(x: T, f: scoped fn(T) -> Option<T>) {}
fn main() -> i32 { return 0 }`, "a closure's return type can be a type parameter, but not"},
		{"closure parameter types must be inferable before the closure", closureHeader + `fn g<T>(f: scoped fn(T), xs: Slice<T>) {}
fn main() -> i32 {
    g(|x| { }, [1, 2])
    return 0
}`, "cannot infer the closure's parameter types"},
		{"concrete closure cannot be forwarded to a generic closure parameter", closureHeader + `fn g<T>(xs: Slice<T>, f: scoped fn(T)) {}
fn h(xs: Slice<i32>, f: scoped fn(i32)) { g(xs, f) }
fn main() -> i32 { return 0 }`, "cannot be forwarded to the generic parameter"},
		{"generic slice element type must agree", closureHeader + `fn g<T>(xs: Slice<T>, f: scoped fn(T)) {}
fn main() -> i32 {
    g([1, 2], |x: bool| { })
    return 0
}`, "closure parameter \"x\" has type bool"},
		{"closure cannot bind a type parameter", closureHeader + `fn id<T>(sink x: T) -> T { return x }
fn keep(f: scoped fn(i32)) { let g = id(f) }
fn main() -> i32 { return 0 }`, "cannot be passed for the type parameter"},
		{"closure reads what the call passes inout", closureHeader + `fn main() -> i32 {
    var v: i32 = 1
    apply(inout v, |x| x + v)
    return v
}`, `this closure captures "v" as let while it is already passed as inout`},
		{"closure writes what the call also reads", closureHeader + `fn two(a: i32, f: scoped fn()) {}
fn main() -> i32 {
    var v: i32 = 1
    two(v, || { v += 1 })
    return v
}`, `this closure captures "v" as inout while it is already passed as let`},
		{"closure writes what the call passes inout", closureHeader + `fn main() -> i32 {
    var v: i32 = 1
    apply(inout v, |x| { v = 2
        return x })
    return v
}`, "aliasing violation"},
		{"closure argument conflicts with a later argument", closureHeader + `fn two(f: scoped fn(), inout a: i32) {}
fn main() -> i32 {
    var v: i32 = 1
    two(|| { let z = v }, inout v)
    return v
}`, `cannot pass "v" as inout while a closure argument already captures it as let`},
		{"two closures capturing the same variable", closureHeader + `fn pair(f: scoped fn(), g: scoped fn()) {}
fn main() -> i32 {
    var v: i32 = 1
    pair(|| { v += 1 }, || { v += 2 })
    return v
}`, "two closure arguments capture"},
		{"cannot move a captured value out", closureHeader + `fn main() -> i32 {
    let r = mk(1)
    run(|| { take(sink r) })
    return 0
}`, "cannot move captured variable"},
		{"cannot capture a moved value", closureHeader + `fn main() -> i32 {
    let r = mk(1)
    take(sink r)
    run(|| { let n = r.id })
    return 0
}`, "which has been moved"},
		{"closure parameter dropped exactly once", closureHeader + `fn main() -> i32 {
    run_r(|r| { take(sink r)
        take(sink r) })
    return 0
}`, "use of moved value"},
		{"loop control cannot cross the closure boundary", closureHeader + `fn main() -> i32 {
    var i: i32 = 0
    while i < 3 {
        run(|| { break })
        i += 1
    }
    return 0
}`, "break outside of loop"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, diagText, err := driver.CheckSource("neg.aster", []byte(tc.src))
			if err == nil {
				t.Fatalf("expected compile error containing %q, but it compiled", tc.wantErr)
			}
			if !strings.Contains(diagText, tc.wantErr) {
				t.Fatalf("expected error containing %q, got:\n%s", tc.wantErr, diagText)
			}
		})
	}
}

// Disjoint variables may be borrowed by the closure and passed to the same call.
func TestClosureCapturesDisjointFromCallArguments(t *testing.T) {
	src := closureHeader + `fn main() -> i32 {
    var v: i32 = 1
    var w: i32 = 2
    apply(inout v, |x| x + w)
    each([1, 2], |x| { w += x })
    return v + w
}`
	if _, diagText, err := driver.CheckSource("ok.aster", []byte(src)); err != nil {
		t.Fatalf("unexpected error:\n%s", diagText)
	}
}

// A pub function with a scoped fn(...) parameter is described in the package's .iface and can be called with
// a closure from another package, including closure types that mention the library's own types.
func TestClosuresAcrossPackages(t *testing.T) {
	root := t.TempDir()
	libDir := filepath.Join(root, "iter")
	appDir := filepath.Join(root, "app")
	for _, d := range []string{libDir, appDir} {
		if err := os.MkdirAll(d, 0755); err != nil {
			t.Fatal(err)
		}
	}
	lib := `
@copy
pub struct Pt {
    pub x: i32,
    pub y: i32,
}

pub struct Grid {
    pub w: i32,
}

pub fn each(n: i32, f: scoped fn(i32)) {
    var i: i32 = 0
    while i < n {
        f(i + 1)
        i += 1
    }
}

pub fn fold_pts(a: Pt, b: Pt, f: scoped fn(Pt) -> i32) -> i32 {
    return f(a) + f(b)
}

pub fn edit(inout g: Grid, f: scoped fn(inout Grid)) {
    f(inout g)
}

impl Grid {
    pub fn each_col(self, f: scoped fn(i32)) {
        var c: i32 = 0
        while c < self.w {
            f(c)
            c += 1
        }
    }
}
`
	app := `
import "iter"

fn main() -> i32 {
    var sum: i32 = 0
    iter.each(3, |x| { sum += x })                               // 1+2+3 = 6
    let scale: i32 = 10
    let a = iter.Pt { x: 1, y: 2 }
    let b = iter.Pt { x: 3, y: 4 }
    let weighted = iter.fold_pts(a, b, |p| p.x * scale + p.y)    // 12 + 34 = 46
    var g = iter.Grid { w: 2 }
    iter.edit(inout g, |h| { h.w += 3 })                        // w = 5
    var cols: i32 = 0
    g.each_col(|c| { cols += c })                                // 0+1+2+3+4 = 10
    if sum == 6 && weighted == 46 && g.w == 5 && cols == 10 {
        return 42
    }
    return 1
}
`
	if err := os.WriteFile(filepath.Join(libDir, "iter.aster"), []byte(lib), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(appDir, "main.aster"), []byte(app), 0644); err != nil {
		t.Fatal(err)
	}
	for _, san := range append([]string{""}, sanitizerModes()...) {
		bin := filepath.Join(t.TempDir(), "app")
		rt, _ := filepath.Abs("../../runtime")
		if _, err := driver.BuildProject(root, "app", driver.Options{RuntimeDir: rt, Output: bin, Sanitizer: san, CacheDir: filepath.Join(t.TempDir(), "cache")}); err != nil {
			t.Fatalf("build (sanitizer %q): %v", san, err)
		}
		if code, out := runSanitized(t, bin); code != 42 {
			t.Fatalf("sanitizer %q: exit code = %d, want 42\n%s", san, code, out)
		}
	}
}

// A generic function may take a closure whose signature uses only concrete types.
func TestClosureParameterInGenericFunction(t *testing.T) {
	src := `
trait Ord {
    fn cmp(self, other: Self) -> i32
}
fn pick<T: Ord>(sink a: T, sink b: T, note: scoped fn(i32)) -> T {
    note(a.cmp(b))
    if a.cmp(b) >= 0 {
        return a
    }
    return b
}
@copy
struct N { v: i32 }
impl Ord for N {
    fn cmp(self, other: N) -> i32 { return self.v - other.v }
}
fn main() -> i32 {
    var seen: i32 = 0
    let r = pick(N { v: 5 }, N { v: 9 }, |d| { seen = d })
    if r.v == 9 && seen == -4 {
        return 42
    }
    return 1
}
`
	code, out := buildAndRun(t, src)
	if code != 42 {
		t.Fatalf("exit code = %d, want 42\n%s", code, out)
	}
}
