package tests

import (
	"path/filepath"
	"strings"
	"testing"

	"aster-lang/internal/diag"
	"aster-lang/internal/driver"
)

func TestConstAssert(t *testing.T) {
	assertions := `const assert(CAPACITY > 0 && (CAPACITY & (CAPACITY - 1)) == 0, "capacity must be a power of two")
const assert((PacketKind.Data as i32) == 2)
const assert(assert, WHY)
`
	program := `const CAPACITY: usize = 64
const assert: bool = true
const WHY = "a constant can be named assert"
enum PacketKind { Hello, Ack, Data }
fn main() {
LOCAL}
`
	local := "    const assert(CAPACITY == 64)\n"
	got, diagnostics, err := driver.CheckSource("main.aster", []byte(assertions+strings.Replace(program, "LOCAL", local, 1)))
	if err != nil {
		t.Fatalf("check failed: %v\n%s", err, diagnostics)
	}
	blankLines := strings.Repeat("\n", strings.Count(assertions, "\n"))
	want, _, err := driver.CheckSource("main.aster", []byte(blankLines+strings.Replace(program, "LOCAL", "\n", 1)))
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatal("passing assertions changed the emitted C")
	}
}

func TestConstAssertErrors(t *testing.T) {
	for _, tc := range []struct {
		name string
		src  string
		want string
	}{
		{"false", "const assert(false)", "compile-time assertion failed"},
		{"message", `const assert(false, "keep 100% available")`, "compile-time assertion failed: keep 100% available"},
		{"constant message", "const assert(false, WHY)\nconst WHY = \"why\"", "compile-time assertion failed: why"},
		{"non-bool", "const assert(1)", "a compile-time assertion condition must be bool"},
		{"call", "const assert(runtime())\nfn runtime() -> bool { return true }", "can only use literals, operators, casts and other constants"},
		{"evaluation", "const assert(1 / 0 == 0)", "division by zero"},
		{"non-str message", "const assert(true, 3)", "a compile-time assertion message must be str, got i32"},
		{"message call", "const assert(true, why())\nfn why() -> str { return \"\" }", "the value of a compile-time assertion message can only use literals"},
		{"extra argument", `const assert(false, "why", "extra")`, "expected )"},
		{"pub", "pub const assert(true)", "a compile-time assertion cannot be pub"},
		{"attribute", "@copy\nconst assert(true)", "attributes are not supported on compile-time assertions"},
		{"local", "fn f() { const N = 1\nconst assert(N == 2, \"why\") }", "main.aster:2:1: error: compile-time assertion failed: why"},
		{"local shadows", "const N = 1\nfn f() { const N = 2\nconst assert(N == 1) }", "compile-time assertion failed"},
		{"local enum", "fn f() { enum E { A, B }\nconst assert((E.B as i32) == 0) }", "compile-time assertion failed"},
		{"local variable", "fn f() { let n = 1\nconst assert(n == 1) }", "can only use literals, operators, casts and other constants"},
		{"local pub", "fn f() { pub const assert(true) }", "'pub' is not allowed on local declarations"},
		{"local attribute", "fn f() { @copy const assert(true) }", "attributes are not supported on compile-time assertions"},
		{"method", "struct S { x: i32 }\nimpl S { fn m(self) { const assert(false) } }", "compile-time assertion failed"},
		{"generic function", "fn f<T>(x: T) { const assert(false) }", "compile-time assertion failed"},
		{"closure", "fn f(g: fn(i32) -> i32) {}\nfn h() { f(|x| { const assert(false); return x }) }", "compile-time assertion failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, diagnostics, err := driver.CheckSource("main.aster", []byte(tc.src+"\nfn main() {}\n"))
			if err == nil || !strings.Contains(diagnostics, tc.want) {
				t.Fatalf("expected %q, got %v\n%s", tc.want, err, diagnostics)
			}
		})
	}
}

// The left side of && and || decides alone where it can, as at run time, so that a condition can guard its other half.
func TestConstShortCircuit(t *testing.T) {
	for _, tc := range []struct {
		name string
		src  string
		want string // in the errors, or "" if there are none
	}{
		{"guarded power of two", "const N: usize = 0\nconst assert(N > 0 && N & (N - 1) == 0, \"why\")", "compile-time assertion failed: why"},
		{"and", "const N: usize = 0\nconst assert(!(N > 0 && N - 1 < 8))", ""},
		{"or", "const N: usize = 0\nconst assert(N == 0 || N - 1 < 8)", ""},
		{"constant", "const N: usize = 0\nconst OK = N == 0 || N - 1 < 8\nconst assert(OK)", ""},
		{"right side decides", "const N: usize = 9\nconst assert(N > 0 && N - 1 < 8)", "compile-time assertion failed"},
		{"right side fails", "const N: usize = 0\nconst assert(N < 8 && N - 1 < 8)", "constant -1 does not fit in usize"},
		{"left side fails", "const N: usize = 0\nconst assert(N - 1 < 8 || true)", "constant -1 does not fit in usize"},
		{"types are checked", "const assert(false && 1)", "bool"},
		{"zero divisor", "const N = 0\nconst assert(N == 0 || 8 / N > 1)", "division by zero"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, diagnostics, err := driver.CheckSource("main.aster", []byte(tc.src+"\nfn main() {}\n"))
			if tc.want == "" && err != nil || !strings.Contains(diagnostics, tc.want) || tc.want != "" && err == nil {
				t.Fatalf("expected %q, got %v\n%s", tc.want, err, diagnostics)
			}
		})
	}
}

// Assertions in functions leave nothing behind, also in generic code that another package makes its own version of.
func TestConstAssertInFunctionsRuns(t *testing.T) {
	t.Parallel()
	root := writeProject(t, map[string]string{
		"aster.pkg": "name = \"app\"\n",
		"lib/lib.aster": "const HIDDEN = 2\n" +
			"pub fn same<T>(sink x: T) -> T {\n    const K = 3\n    const assert(K == HIDDEN + 1, \"k\")\n    return x\n}\n",
		"app/main.aster": "import \"lib\"\nfn pick(n: i32) -> i32 {\n    const LOW = 1\n    match n {\n" +
			"        LOW => const assert(LOW == 1)\n        _ => { const assert(LOW < 2) }\n    }\n    return lib.same(n)\n}\n" +
			"fn main() -> i32 {\n    const assert = 3\n    const assert(assert == 3)\n    return pick(4) + assert\n}\n",
	})
	for _, release := range []bool{false, true} {
		opts := packageOptions(t)
		opts.Release = release
		opts.CacheDir, opts.Output = filepath.Join(root, "cache"), filepath.Join(root, "bin")
		if _, err := driver.BuildProject(root, "app", opts); err != nil {
			t.Fatal(err)
		}
		if code := runBin(t, opts.Output); code != 7 {
			t.Errorf("release %v: exit code %d, want 7", release, code)
		}
	}
}

func TestConstAssertImportedConstant(t *testing.T) {
	root := writeProject(t, map[string]string{
		"aster.pkg":      "name = \"app\"\n",
		"lib/lib.aster":  "pub const WIRE_TAG = 3\n",
		"app/main.aster": "fn main() {}\n",
		"app/wire.aster": "import \"lib\"\nconst assert(lib.WIRE_TAG == 2, \"wire tag must stay 2\")\n",
	})
	err := driver.CheckProject(root, "app", packageOptions(t))
	messages := diag.ErrorMessages(err)
	if len(messages) != 1 || messages[0].Code != diag.ConstAssertFailed || messages[0].Range == nil ||
		filepath.Base(messages[0].File) != "wire.aster" || messages[0].Start.Line != 2 {
		t.Fatalf("expected the assertion diagnostic at wire.aster:2, got %+v (error: %v)", messages, err)
	}
}
