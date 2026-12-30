package types_test

import (
	"strings"
	"testing"

	"aster-lang/internal/diag"
	"aster-lang/internal/lexer"
	"aster-lang/internal/parser"
	"aster-lang/internal/pkg"
	"aster-lang/internal/types"
)

func checkWithBag(src string, imports map[string]*pkg.Interface) (*diag.FileSet, *diag.Bag) {
	fs := diag.NewFileSet()
	diags := &diag.Bag{}
	f := fs.AddFile("test.aster", []byte(src))
	toks := lexer.Scan(f, diags)
	astFile := parser.Parse(f.ID, toks, diags)
	if !diags.HasErrors() {
		types.CheckWithImports("main", astFile, imports, fs, diags)
	}
	return fs, diags
}

func TestUnusedVariableWarnings(t *testing.T) {
	src := `
fn main() {
    let used = 1
    let unused = 2
    let _ignored = 3
    let _ = 4
    var also_unused = 5
    const UNUSED_CONST: i32 = 6
    let _ = used
}
enum Maybe { No, Yes(i32) }
fn unwrap(m: Maybe) -> i32 {
    let Maybe.Yes(unused_payload) = m else { return 0 }
    let Maybe.Yes(_ignored) = m else { return 0 }
    let Maybe.Yes(used) = m else { return 0 }
    return used
}
`
	fs, diags := checkWithBag(src, nil)
	if diags.HasErrors() {
		t.Fatalf("unexpected errors:\n%s", diags.Format(fs))
	}
	warns := diags.FormatWarnings(fs)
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

func buildIface(t *testing.T, pkgPath, src string) *pkg.Interface {
	t.Helper()
	fs := diag.NewFileSet()
	diags := &diag.Bag{}
	f := fs.AddFile(pkgPath+".aster", []byte(src))
	toks := lexer.Scan(f, diags)
	astFile := parser.Parse(f.ID, toks, diags)
	if diags.HasErrors() {
		t.Fatalf("parse %s: %s", pkgPath, diags.Format(fs))
	}
	checked := types.CheckWithImports(pkgPath, astFile, nil, fs, diags)
	if diags.HasErrors() {
		t.Fatalf("check %s: %s", pkgPath, diags.Format(fs))
	}
	return types.BuildInterface(pkgPath, checked, fs)
}

func TestUnusedImportWarning(t *testing.T) {
	fooIface := buildIface(t, "foo", "pub fn noop() {}\n")
	barIface := buildIface(t, "bar", "pub fn hi() {}\n")
	src := `
import "foo"
import "bar"

fn main() {
    bar.hi()
}
`
	fs, diags := checkWithBag(src, map[string]*pkg.Interface{
		"foo": fooIface,
		"bar": barIface,
	})
	if diags.HasErrors() {
		t.Fatalf("unexpected errors:\n%s", diags.Format(fs))
	}
	warns := diags.FormatWarnings(fs)
	if !strings.Contains(warns, `warning: unused import "foo"`) {
		t.Errorf("expected unused import warning for foo, got:\n%s", warns)
	}
	if strings.Contains(warns, `"bar"`) {
		t.Errorf("did not expect unused import warning for bar:\n%s", warns)
	}
}

func TestImportUsedOnlyInTraitBound(t *testing.T) {
	traits := buildIface(t, "traits", "pub trait Value { fn value(self) -> i32 }\n")
	fs, diags := checkWithBag(`
import "traits"
fn get<T: traits.Value>(x: T) -> i32 { return x.value() }
`, map[string]*pkg.Interface{"traits": traits})
	if diags.HasErrors() || diags.HasWarnings() {
		t.Fatalf("unexpected diagnostics:\n%s", diags.Format(fs))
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
		fs, diags := checkWithBag(src, nil)
		out := diags.Format(fs)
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
		fs, diags := checkWithBag(src, nil)
		out := diags.Format(fs)
		if !strings.Contains(out, `error: cannot assign to immutable variable "x"`) ||
			!strings.Contains(out, `note: declared as immutable here`) {
			t.Errorf("expected immutable assign with declaration note, got:\n%s", out)
		}
	})
}
