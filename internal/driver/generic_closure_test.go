package driver_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"aster-lang/internal/driver"
)

// genericClosuresProgram exercises closures over generic element types: Slice<T> parameters,
// scoped fn(T) parameters, closures written inside generic functions (which capture the function's type
// information), trait-bounded T, and move-only Drop elements. It returns 42 when every check holds.
const genericClosuresProgram = `
import "std/mem"

trait Ord {
    fn cmp(self, other: Self) -> i32
}

@copy
struct N { v: i32 }
impl Ord for N {
    fn cmp(self, other: N) -> i32 { return self.v - other.v }
}

struct Owner { id: i32 }
impl Drop for Owner {
    fn drop(inout self) {}
}

fn for_each<T>(xs: Slice<T>, f: scoped fn(T)) {
    var i: usize = 0
    while i < xs.len() {
        f(xs[i])
        i += 1
    }
}

fn count_if<T>(xs: Slice<T>, pred: scoped fn(T) -> bool) -> i32 {
    var n: i32 = 0
    for_each(xs, |x| { if pred(x) { n += 1 } })
    return n
}

fn index_of<T>(xs: Slice<T>, pred: scoped fn(T) -> bool) -> i32 {
    var i: usize = 0
    while i < xs.len() {
        if pred(xs[i]) {
            return i as i32
        }
        i += 1
    }
    return -1
}

// the closure written inside the generic function uses the Ord witness of T
fn count_ge<T: Ord>(xs: Slice<T>, pivot: T) -> i32 {
    var n: i32 = 0
    for_each(xs, |x| { if x.cmp(pivot) >= 0 { n += 1 } })
    return n
}

fn visit_owners(xs: Slice<Owner>, f: scoped fn(Owner)) {
    var i: usize = 0
    while i < xs.len() {
        f(xs[i])
        i += 1
    }
}

fn main() -> i32 {
    let a: Slice<i32> = [1, 2, 3, 4, 5]
    var total: i32 = 0
    for_each(a, |x| { total += x })                  // 15
    let big = count_if(a, |x| x > 2)                  // 3
    let at = index_of(a, |x| x == 4)                  // 3
    let ns: Slice<N> = [N { v: 1 }, N { v: 7 }, N { v: 9 }]
    let ge = count_ge(ns, N { v: 7 })                 // 2
    var ids: i32 = 0
    for_each(ns, |n| { ids += n.v })                  // 17
    let nb = count_if(ns, |n| n.v > 3)                // 2
    var oid: i32 = 0
    let owners: Slice<Owner> = [Owner { id: 3 }, Owner { id: 4 }]
    visit_owners(owners, |o| { oid += o.id })         // 7
    for_each(owners, |o| { oid += o.id })             // generic over a Drop element: +7
    if oid != 14 {
        return 2
    }
    if total == 15 && big == 3 && at == 3 && ge == 2 && ids == 17 && nb == 2 {
        return 42
    }
    return 1
}
`

func TestGenericClosuresRunAndDropCorrectly(t *testing.T) {
	for _, san := range append([]string{""}, sanitizerModes()...) {
		name := san
		if name == "" {
			name = "plain"
		}
		t.Run(name, func(t *testing.T) {
			bin := sanitizedProgram(t, genericClosuresProgram, san)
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

const namedFnAndFieldCaptureProgram = `
struct R { id: i32 }
impl Drop for R {
    fn drop(inout self) {}
}
struct Pair { a: i32, b: i32 }

fn double(x: i32) -> i32 { return x * 2 }
fn bump(inout x: i32) { x += 5 }
fn eat(sink r: R) {}

fn apply(a: i32, f: scoped fn(i32) -> i32) -> i32 { return f(a) }
fn twice(inout a: i32, f: scoped fn(inout i32)) {
    f(inout a)
    f(inout a)
}
fn use_r(f: scoped fn(sink R)) { f(R { id: 1 }) }
fn add_to(inout a: i32, f: scoped fn(i32) -> i32) { a = f(a) }

fn main() -> i32 {
    var v: i32 = 1
    twice(inout v, bump)                 // 11
    use_r(eat)
    var p = Pair { a: 1, b: 10 }
    add_to(inout p.a, |x| x + p.b)      // p.a = 11; the closure reads only p.b
    var q = Pair { a: 0, b: 0 }
    twice(inout q.a, |x| { x += q.b + 1 }) // writes q.a through the argument, reads q.b: q.a = 2
    if apply(v, double) == 22 && p.a == 11 && q.a == 2 {
        return 42
    }
    return 1
}
`

func TestNamedFunctionsAndFieldCapturesRun(t *testing.T) {
	for _, san := range append([]string{""}, sanitizerModes()...) {
		name := san
		if name == "" {
			name = "plain"
		}
		t.Run(name, func(t *testing.T) {
			bin := sanitizedProgram(t, namedFnAndFieldCaptureProgram, san)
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

func TestNamedFunctionAndFieldCaptureRejections(t *testing.T) {
	cases := []struct{ name, src, wantErr string }{
		{"named function with the wrong signature", `fn f(x: i32) -> i32 { return x }
fn run(g: scoped fn(i32)) {}
fn main() -> i32 { run(f)
    return 0 }`, `does not match the expected type`},
		{"named function with the wrong mode", `fn f(inout x: i32) {}
fn run(g: scoped fn(i32)) {}
fn main() -> i32 { run(f)
    return 0 }`, `does not match the expected type`},
		{"named function for a generic closure parameter", `fn show(x: i32) {}
fn each<T>(xs: Slice<T>, f: scoped fn(T)) {}
fn main() -> i32 {
    each([1, 2], show)
    return 0
}`, `named function cannot be passed to the generic closure parameter`},
		{"closure uses the field the call passes inout", `struct P { a: i32, b: i32 }
fn add_to(inout a: i32, f: scoped fn(i32) -> i32) { a = f(a) }
fn main() -> i32 {
    var p = P { a: 1, b: 2 }
    add_to(inout p.a, |x| x + p.a)
    return 0
}`, `aliasing violation`},
		{"closure uses the whole struct while a field is passed inout", `struct P { a: i32, b: i32 }
fn read(p: P) -> i32 { return p.a }
fn add_to(inout a: i32, f: scoped fn(i32) -> i32) { a = f(a) }
fn main() -> i32 {
    var p = P { a: 1, b: 2 }
    add_to(inout p.a, |x| x + read(p))
    return 0
}`, `aliasing violation`},
		{"closure writes a field the call reads", `struct P { a: i32, b: i32 }
fn two(a: i32, f: scoped fn()) {}
fn main() -> i32 {
    var p = P { a: 1, b: 2 }
    two(p.a, || { p.a = 5 })
    return 0
}`, `aliasing violation`},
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

// The dev backend is tcc. It is not installed everywhere, so this runs only when it is on PATH.
func TestClosureProgramsBuildWithTCC(t *testing.T) {
	tcc, err := exec.LookPath("tcc")
	if err != nil {
		t.Skip("tcc not installed")
	}
	rt, _ := filepath.Abs("../../runtime")
	std, _ := filepath.Abs("../../std")
	for name, src := range map[string]string{
		"closures":         closuresProgram,
		"generic closures": genericClosuresProgram,
		"named and fields": namedFnAndFieldCaptureProgram,
	} {
		t.Run(name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "app")
			_ = os.MkdirAll(dir, 0755)
			_ = os.WriteFile(filepath.Join(dir, "main.aster"), []byte(src), 0644)
			bin := filepath.Join(t.TempDir(), "bin")
			if _, err := driver.BuildProject(filepath.Dir(dir), "app", driver.Options{
				RuntimeDir: rt, StdDir: std, CacheDir: filepath.Join(t.TempDir(), "cache"), Output: bin, CC: tcc,
			}); err != nil {
				t.Fatalf("tcc build failed:\n%v", err)
			}
			if code := runBin(t, bin); code != 42 {
				t.Fatalf("exit code = %d, want 42", code)
			}
		})
	}
}
