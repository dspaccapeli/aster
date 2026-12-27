package tests

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"aster-lang/internal/driver"
)

func TestUnsafeRejections(t *testing.T) {
	t.Parallel()
	const ext = `extern "C" fn putchar(c: i32) -> i32
unsafe fn danger(x: i32) -> i32 { return x }
`
	cases := []struct{ name, src, wantErr string }{
		{"extern call in safe code", ext + `fn main() -> i32 {
    putchar(65)
    return 0
}`, `call to extern function "putchar" is unsafe`},
		{"unsafe fn called from safe code", ext + `fn main() -> i32 {
    return danger(1)
}`, `call to unsafe function "danger" requires an`},
		{"unsafe does not leak out of its block", ext + `fn main() -> i32 {
    unsafe { putchar(65) }
    putchar(66)
    return 0
}`, `call to extern function "putchar" is unsafe`},
		{"safe fn called from an unsafe fn is not an excuse for its callers", ext + `unsafe fn wrapper() { putchar(1) }
fn main() -> i32 {
    wrapper()
    return 0
}`, `call to unsafe function "wrapper"`},
		{"extern as a function value", ext + `fn run(f: fn(i32) -> i32) {}
fn main() -> i32 {
    run(putchar)
    return 0
}`, `unsafe function "putchar" cannot be used as a value`},
		{"extern as a function pointer value", ext + `fn main() -> i32 {
    let f = putchar
    return 0
}`, `unsafe function "putchar" cannot be used as a value`},
		{"unsafe method needs an unsafe context", `struct S { v: i32 }
impl S {
    unsafe fn poke(self) -> i32 { return self.v }
}
fn main() -> i32 {
    let s = S { v: 1 }
    return s.poke()
}`, `call to unsafe function "poke" requires`},
		{"unsafe only applies to fn", `unsafe struct S {}
fn main() -> i32 { return 0 }`, `expected 'fn' or 'impl' after 'unsafe'`},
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

func TestUnsafeBlocksAndFunctionsRun(t *testing.T) {
	t.Parallel()
	src := `
extern "C" fn abs(x: i32) -> i32

unsafe fn raw_abs(x: i32) -> i32 {
    return abs(x)
}

struct S { v: i32 }
impl S {
    unsafe fn poke(self) -> i32 { return abs(self.v) }
}

fn safe_abs(x: i32) -> i32 {
    unsafe { return raw_abs(x) }
}

fn each(f: inout fn(i32)) { f(-3) }

fn main() -> i32 {
    var total: i32 = safe_abs(-4)          // 4
    let s = S { v: -5 }
    unsafe { total += s.poke() }           // 9
    // a closure written inside an unsafe block may make unsafe calls
    unsafe { each([total] |x| { total += abs(x) }) } // 12
    if total == 12 {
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

// An `unsafe fn` keeps its marker across the package boundary, so importers still need an unsafe context.
func TestUnsafeFnAcrossPackages(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	rtDir, _ := filepath.Abs("../runtime")
	_ = os.MkdirAll(filepath.Join(root, "lib"), 0755)
	_ = os.MkdirAll(filepath.Join(root, "app"), 0755)
	lib := `
extern "C" fn abs(x: i32) -> i32
pub unsafe fn raw_abs(x: i32) -> i32 { return abs(x) }
pub fn safe_abs(x: i32) -> i32 {
    unsafe { return abs(x) }
}
`
	_ = os.WriteFile(filepath.Join(root, "lib", "lib.aster"), []byte(lib), 0644)
	out := filepath.Join(root, "bin")

	bad := "import \"lib\"\nfn main() -> i32 { return lib.raw_abs(-1) }\n"
	_ = os.WriteFile(filepath.Join(root, "app", "main.aster"), []byte(bad), 0644)
	_, err := driver.BuildProject(root, "app", driver.Options{RuntimeDir: rtDir, Output: out})
	if err == nil || !strings.Contains(err.Error(), `call to unsafe function "raw_abs"`) {
		t.Fatalf("expected the importer to be rejected, got %v", err)
	}

	good := "import \"lib\"\nfn main() -> i32 {\n    unsafe { return lib.raw_abs(-40) + lib.safe_abs(-2) }\n}\n"
	_ = os.WriteFile(filepath.Join(root, "app", "main.aster"), []byte(good), 0644)
	if _, err := driver.BuildProject(root, "app", driver.Options{RuntimeDir: rtDir, Output: out}); err != nil {
		t.Fatalf("build failed:\n%v", err)
	}
	if code := runBin(t, out); code != 42 {
		t.Fatalf("exit code = %d, want 42", code)
	}
}
