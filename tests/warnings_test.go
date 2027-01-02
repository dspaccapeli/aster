package tests

import (
	"path/filepath"
	"strings"
	"testing"
)

// warningsOf returns the warnings about the package app of a project that has no errors.
func warningsOf(t *testing.T, files map[string]string) string {
	t.Helper()
	_, warnings, err := aster(t, options{}, "check", filepath.Join(writeProject(t, files), "app"))
	if err != nil {
		t.Fatalf("unexpected errors:\n%v", err)
	}
	return warnings
}

func TestUnusedVariableWarnings(t *testing.T) {
	src := `
fn main() {
    let used = 1
    let unused = 2
    let _ignored = 3
    _ = 4
    var also_unused = 5
    const UNUSED_CONST: i32 = 6
    _ = used
}
enum Maybe { No, Yes(i32) }
fn unwrap(m: Maybe) -> i32 {
    let Maybe.Yes(unused_payload) = m else { return 0 }
    let Maybe.Yes(_ignored) = m else { return 0 }
    let Maybe.Yes(used) = m else { return 0 }
    return used
}
`
	warns := warningsOf(t, map[string]string{"app/main.aster": src})
	for _, want := range []string{
		`warning: unused variable "unused"`,
		`warning: unused variable "also_unused"`,
		`warning: unused variable "UNUSED_CONST"`,
		`warning: unused variable "unused_payload"`,
	} {
		if !strings.Contains(warns, want) {
			t.Errorf("expected warning %q, got:\n%s", want, warns)
		}
	}
	for _, unwanted := range []string{`"used"`, `"_ignored"`} {
		if strings.Contains(warns, unwanted) {
			t.Errorf("did not expect warning for %s:\n%s", unwanted, warns)
		}
	}
}

func TestUnusedImportWarning(t *testing.T) {
	src := `
import "foo"
import "bar"

fn main() {
    bar.hi()
}
`
	warns := warningsOf(t, map[string]string{
		"foo/foo.aster":  "pub fn noop() {}\n",
		"bar/bar.aster":  "pub fn hi() {}\n",
		"app/main.aster": src,
	})
	if !strings.Contains(warns, `warning: unused import "foo"`) {
		t.Errorf("expected unused import warning for foo, got:\n%s", warns)
	}
	if strings.Contains(warns, `"bar"`) {
		t.Errorf("did not expect unused import warning for bar:\n%s", warns)
	}
}

func TestImportUsedOnlyInTraitBound(t *testing.T) {
	if warns := warningsOf(t, map[string]string{
		"traits/traits.aster": "pub trait Value { fn value(self) -> i32 }\n",
		"app/main.aster":      "import \"traits\"\nfn get<T: traits.Value>(x: T) -> i32 { return x.value() }\n",
	}); warns != "" {
		t.Fatalf("unexpected warnings:\n%s", warns)
	}
}

func TestTypeCheckerSecondaryLabels(t *testing.T) {
	t.Run("redefinition", func(t *testing.T) {
		src := `
fn main() {
    let x = 1
    let x = 2
}
`
		out, _ := checkSource(t, "test.aster", src)
		if !strings.Contains(out, `error: redefinition of variable "x" in the same scope`) ||
			!strings.Contains(out, `note: previous definition of "x" here`) {
			t.Errorf("expected redefinition with previous definition note, got:\n%s", out)
		}
	})

	t.Run("immutable assignment", func(t *testing.T) {
		src := `
fn main() {
    let x = 1
    x = 2
}
`
		out, _ := checkSource(t, "test.aster", src)
		if !strings.Contains(out, `error: cannot assign to immutable variable "x"`) ||
			!strings.Contains(out, `note: declared as immutable here`) {
			t.Errorf("expected immutable assign with declaration note, got:\n%s", out)
		}
	})
}
