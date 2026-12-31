package types_test

import (
	"strings"
	"testing"

	"aster-lang/internal/pkg"
)

func TestStandardTypeHints(t *testing.T) {
	const vecHint = `; did you mean vec.Vec<T>? Add: import "std/vec"`
	const strHint = `; did you mean str, or core.Builder to put text together? Add: import "std/core"`
	for _, tc := range []struct{ src, want string }{
		{"fn f(x: String) {}", `unknown type "String"` + strHint},
		{"fn f(x: string) {}", `unknown type "string"` + strHint},
		{"fn f() { let s = String.new() }", `undefined identifier "String"` + strHint},
		{"fn f() { let s = String(1) }", `undefined function "String"` + strHint},
		{"fn f(x: Vec<i32>) {}", `unknown type "Vec"` + vecHint},
		{"fn f(x: Vec) {}", `unknown type "Vec"` + vecHint},
		{"fn f() { let v = Vec<i32>.new() }", `undefined identifier "Vec"` + vecHint},
		{"fn f() { let v = Vec { n: 1 } }", `unknown struct "Vec"` + vecHint},
		{"impl Vec {}", `impl target type "Vec" not found` + vecHint},
		{"struct S { m: Map<str, i32> }", `unknown type "Map"; did you mean map.Map<K, V>? Add: import "std/map"`},
		{"struct S { m: HashMap<str, i32> }", `unknown type "HashMap"; did you mean map.Map<K, V>? Add: import "std/map"`},
		{"fn f() { let x = Some(1) }", `undefined function "Some"; did you mean Option.Some(...)?`},
		{"fn f() { let x = None }", `undefined identifier "None"; did you mean Option.None?`},
		{"fn f() { let x = Ok(1) }", `undefined function "Ok"; did you mean Result.Ok(...)?`},
		{"fn f() { let x = Err(1) }", `undefined function "Err"; did you mean Result.Err(...)?`},
		{"fn f(x: Other<i32>) {}", "unknown type \"Other\"\n"},
		{"struct P {}\nfn f(x: P<i32>) {}", `type "P" does not take type arguments`},
		{"fn f(x: i32<i32>) {}", `type "i32" does not take type arguments`},
	} {
		fs, diags := checkWithBag(tc.src, nil)
		if got := diags.Format(fs); !strings.Contains(got, tc.want) {
			t.Errorf("%s\nexpected an error containing %q, got:\n%s", tc.src, tc.want, got)
		}
	}
}

func TestStandardTypeHintWithTheImport(t *testing.T) {
	fs, diags := checkWithBag("import \"std/vec\"\nfn f(x: Vec<i32>) {}", map[string]*pkg.Interface{"vec": {PkgPath: "std/vec"}})
	if got := diags.Format(fs); !strings.Contains(got, "did you mean vec.Vec<T>?\n") {
		t.Errorf("expected a hint that does not ask for the import, got:\n%s", got)
	}
}

func TestOwnTypesGetNoHint(t *testing.T) {
	src := "struct Vec<T> { x: T }\nstruct String {}\nfn f(v: Vec<i32>, s: String) {}\n"
	if fs, diags := checkWithBag(src, nil); diags.HasErrors() {
		t.Errorf("unexpected errors:\n%s", diags.Format(fs))
	}
}

func TestEmptyRustLoopHint(t *testing.T) {
	fs, diags := checkWithBag("fn f() { loop {} }", nil)
	if got := diags.Format(fs); !strings.Contains(got, "use `while true { ... }`") {
		t.Errorf("expected a loop hint, got:\n%s", got)
	}
	fs, diags = checkWithBag("struct loop {}\nfn f() { loop {} }", nil)
	if diags.HasErrors() {
		t.Errorf("unexpected errors for an empty struct literal:\n%s", diags.Format(fs))
	}
}

func TestMissingReturnPointsOutLastExpressions(t *testing.T) {
	const note = "note: a block has no value of its own: if this is the result, write `return` before it"
	for _, tc := range []struct {
		src   string
		notes int
	}{
		{"fn f(x: i32) -> i32 { x + 1 }", 1},
		{"fn f() -> i64 { 0 }", 1},
		{"fn f(x: bool) -> i32 { if x { 1 } else { 2 } }", 2},
		{"fn f(x: bool) -> i32 { if x { return 1 } else { 2 } }", 1},
		{"fn f(x: i32) -> i32 {\n    match x {\n        1 => 2,\n        _ => { 3 },\n    }\n}", 2},
		{"fn g() { fn f() -> i32 { 1 } }", 1},
		{"fn g() { let f: fn(i32) -> i32 = |x| { x } }", 1},
		{"fn f() -> i32 {}", 0},
		{"fn f(x: bool) -> i32 { if x { return 1 } }", 0},
		{"fn g() {}\nfn f() -> i32 { g() }", 0},
	} {
		fs, diags := checkWithBag(tc.src, nil)
		got := diags.Format(fs)
		if !strings.Contains(got, "can reach its end without returning") || strings.Count(got, note) != tc.notes {
			t.Errorf("%s\nexpected a missing return with %d notes, got:\n%s", tc.src, tc.notes, got)
		}
	}
}
