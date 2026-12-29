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
const assert(assert)
`
	program := `const CAPACITY: usize = 64
const assert: bool = true
enum PacketKind { Hello, Ack, Data }
fn main() {}
`
	got, diagnostics, err := driver.CheckSource("main.aster", []byte(assertions+program))
	if err != nil {
		t.Fatalf("check failed: %v\n%s", err, diagnostics)
	}
	blankLines := strings.Repeat("\n", strings.Count(assertions, "\n"))
	want, _, err := driver.CheckSource("main.aster", []byte(blankLines+program))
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
		{"non-bool", "const assert(1)", "a compile-time assertion condition must be bool"},
		{"call", "const assert(runtime())\nfn runtime() -> bool { return true }", "can only use literals, operators, casts and other constants"},
		{"evaluation", "const assert(1 / 0 == 0)", "division by zero"},
		{"nonliteral message", `const MSG = "why"` + "\nconst assert(false, MSG)", "expected string"},
		{"extra argument", `const assert(false, "why", "extra")`, "expected )"},
		{"pub", "pub const assert(true)", "a compile-time assertion cannot be pub"},
		{"attribute", "@copy\nconst assert(true)", "attributes are not supported on constants"},
		{"local", "fn f() { const assert(true) }", "expected ="},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, diagnostics, err := driver.CheckSource("main.aster", []byte(tc.src+"\nfn main() {}\n"))
			if err == nil || !strings.Contains(diagnostics, tc.want) {
				t.Fatalf("expected %q, got %v\n%s", tc.want, err, diagnostics)
			}
		})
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
