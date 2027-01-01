package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"aster-lang/internal/diag"
)

// runJSON runs a command with --json and reads its result into v. That has to be all it prints.
func runJSON(t *testing.T, v any, args ...string) (code int) {
	t.Helper()
	var out, errOut bytes.Buffer
	code = run(append(args, "--json"), &out, &errOut)
	if errOut.Len() > 0 {
		t.Errorf("%v: printed on stderr: %s", args, &errOut)
	}
	if strings.Count(out.String(), "\n") != 1 {
		t.Errorf("%v: not one line: %s", args, &out)
	}
	dec := json.NewDecoder(&out)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		t.Fatalf("%v: %v", args, err)
	}
	return code
}

// jsonProject writes files and returns their directory without symbolic links, as the results have it.
func jsonProject(t *testing.T, files map[string]string) string {
	t.Helper()
	t.Setenv("ASTER_CACHE_DIR", t.TempDir())
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for name, text := range files {
		writeFile(t, filepath.Join(root, filepath.FromSlash(name)), text)
	}
	return root
}

func TestCheckJSON(t *testing.T) {
	root := jsonProject(t, map[string]string{
		"app/main.aster": "import \"lib\"\nfn main() -> i32 { return lib.one() }\n",
		"lib/lib.aster":  "pub fn one() -> i32 {\n    return \"<one>\"\n}\n",
		"ok/main.aster":  "fn main() {\n    let x = 1\n}\n",
	})
	lib, ok := filepath.Join(root, "lib"), filepath.Join(root, "ok")
	mismatch := diag.Message{
		Severity: "error", Code: diag.TypeMismatch, Text: "cannot return value of type str from function returning i32",
		Range: &diag.Range{File: filepath.Join(lib, "lib.aster"), Start: diag.LineCol{Line: 2, Column: 5}, End: diag.LineCol{Line: 2, Column: 19}},
	}
	unused := diag.Message{
		Severity: "warning", Code: diag.UnusedVariable, Text: `unused variable "x"`,
		Range: &diag.Range{File: filepath.Join(ok, "main.aster"), Start: diag.LineCol{Line: 2, Column: 5}, End: diag.LineCol{Line: 2, Column: 14}},
	}
	for _, tc := range []struct {
		args       []string
		code       int
		want       []diag.Message
		notChecked []string
	}{
		{[]string{"check", root + "/..."}, 1, []diag.Message{mismatch, unused}, []string{filepath.Join(root, "app")}},
		{[]string{"check", lib}, 1, []diag.Message{mismatch}, nil},
		{[]string{"check", lib, "--tests"}, 1, []diag.Message{mismatch}, nil},
		{[]string{"check", filepath.Join(lib, "lib.aster")}, 1, []diag.Message{mismatch}, nil},
		{[]string{"check", ok}, 0, []diag.Message{unused}, nil},
	} {
		var got checkJSON
		code := runJSON(t, &got, tc.args...)
		if code != tc.code || got.OK != (code == 0) || !slices.Equal(got.NotChecked, tc.notChecked) {
			t.Errorf("%v: exit %d with %+v, want exit %d, not checked: %v", tc.args, code, got, tc.code, tc.notChecked)
		}
		equal := func(a, b diag.Message) bool {
			return a.Severity == b.Severity && a.Code == b.Code && a.Text == b.Text && a.Rendered == b.Rendered && a.Range != nil && *a.Range == *b.Range
		}
		if !slices.EqualFunc(got.Diagnostics, tc.want, equal) {
			t.Errorf("%v: got %+v, want %+v", tc.args, got.Diagnostics, tc.want)
		}
	}

	var gone checkJSON
	if code := runJSON(t, &gone, "check", filepath.Join(root, "gone")); code != 1 || gone.OK || len(gone.Diagnostics) != 1 || gone.Diagnostics[0].Range != nil {
		t.Errorf("a target that does not exist: exit %d with %+v", code, gone)
	}

	// As text, the same is on stderr.
	var out, errOut bytes.Buffer
	code := run([]string{"check", root + "/..."}, &out, &errOut)
	for _, want := range []string{"lib.aster:2:5: error: cannot return", "main.aster:2:5: warning: unused", filepath.Join(root, "app") + " was not checked"} {
		if !strings.Contains(errOut.String(), want) {
			t.Errorf("as text: want %q in:\n%s", want, &errOut)
		}
	}
	if code != 1 || out.Len() > 0 {
		t.Errorf("as text: exit %d, printed on stdout: %s", code, &out)
	}
}

func TestCheckJSONEmptyDirectoryWithTests(t *testing.T) {
	root := jsonProject(t, map[string]string{
		"empty/README":         "No sources here.",
		"only/only_test.aster": "@test\nfn works() {}\n",
	})
	empty, only := filepath.Join(root, "empty"), filepath.Join(root, "only")
	var got checkJSON
	if code := runJSON(t, &got, "check", empty, "--tests"); code != 1 || got.OK ||
		len(got.Diagnostics) != 1 || got.Diagnostics[0].Code != diag.Import ||
		!strings.Contains(got.Diagnostics[0].Text, "no .aster files") || len(got.NotChecked) != 0 {
		t.Errorf("empty directory: exit %d with %+v", code, got)
	}
	if code := runJSON(t, &got, "check", only, "--tests"); code != 0 || !got.OK || len(got.Diagnostics) != 0 {
		t.Errorf("directory with only test files: exit %d with %+v", code, got)
	}
}

func TestBuildJSON(t *testing.T) {
	needCC(t)
	root := jsonProject(t, map[string]string{
		"app/main.aster": "fn main() {\n    let x = 1\n}\n",
		"bad/main.aster": "fn main() { nope() }\n",
		"c/main.aster":   "fn main() {}\n",
		"c/c.c":          "this is not C\n",
	})
	app := filepath.Join(root, "app")
	// The second build has the package in its cache, and the warning too.
	for i, recompiled := range [][]string{{"app"}, {}} {
		var got buildJSON
		if code := runJSON(t, &got, "build", app, "--timings"); code != 0 || !got.OK {
			t.Fatalf("build %d: exit %d with %+v", i, code, got)
		}
		if len(got.Diagnostics) != 1 || got.Diagnostics[0].Code != diag.UnusedVariable || got.Diagnostics[0].Start.Line != 2 {
			t.Errorf("build %d: want a warning, got %+v", i, got.Diagnostics)
		}
		if _, err := os.Stat(got.Output); err != nil || got.Output != filepath.Join(app, "app") {
			t.Errorf("build %d: output %q: %v", i, got.Output, err)
		}
		if got.Timings == nil || slices.Contains(got.Timings.Recompiled, "app") != (len(recompiled) > 0) || got.Timings.Linked != (len(recompiled) > 0) {
			t.Errorf("build %d: timings %+v, want recompiled to have %v", i, got.Timings, recompiled)
		}
	}
	for dir, want := range map[string]diag.Code{"bad": diag.UndefinedName, "c": diag.CCompiler} {
		var got buildJSON
		code := runJSON(t, &got, "build", filepath.Join(root, dir))
		if code != 1 || got.OK || got.Output != "" || got.Timings != nil || len(got.Diagnostics) != 1 || got.Diagnostics[0].Code != want {
			t.Errorf("%s: exit %d with %+v, want a %s", dir, code, got, want)
		}
	}
}

func TestReleaseTodoJSON(t *testing.T) {
	needCC(t)
	root := jsonProject(t, map[string]string{
		"app/main.aster": "import \"lib\"\nfn main() { lib.pending(); todo() }\n",
		"lib/lib.aster":  "pub fn pending() { todo() }\n",
	})
	var got buildJSON
	if code := runJSON(t, &got, "build", filepath.Join(root, "app"), "--release"); code != 1 || got.OK || len(got.Diagnostics) != 2 {
		t.Fatalf("release build: exit %d with %+v", code, got)
	}
	for i, file := range []string{"app/main.aster", "lib/lib.aster"} {
		d := got.Diagnostics[i]
		if d.Code != diag.Todo || d.Severity != "error" || d.Range == nil || d.File != filepath.Join(root, filepath.FromSlash(file)) {
			t.Errorf("diagnostic for %s: %+v", file, d)
		}
	}
}

// Todo and ordinary errors share source order and retain their notes.
func TestReleaseTodoJSONWithOtherError(t *testing.T) {
	needCC(t)
	root := jsonProject(t, map[string]string{
		"app/main.aster":   "import \"lib\"\nfn main() { lib.pending(); helper() }\n",
		"app/helper.aster": "fn helper() {}\n",
		"lib/lib.aster":    "pub fn pending() { todo() }\n",
	})
	var got buildJSON
	if code := runJSON(t, &got, "build", filepath.Join(root, "app", "main.aster"), "--release"); code != 1 || len(got.Diagnostics) != 2 {
		t.Fatalf("release build: exit %d with %+v", code, got)
	}
	if d := got.Diagnostics[0]; d.Code != diag.UndefinedName || len(d.Notes) != 1 || !strings.Contains(d.Notes[0], "helper.aster") {
		t.Errorf("first: %+v", d)
	}
	if d := got.Diagnostics[1]; d.Code != diag.Todo || len(d.Notes) != 0 {
		t.Errorf("second: %+v", d)
	}
}

// A package is built again for each one with tests that imports it, but its warnings are there once.
func TestTestJSONHasEachWarningOnce(t *testing.T) {
	needCC(t)
	root := jsonProject(t, map[string]string{
		"app/main.aster":      "import \"lib\"\nfn main() { lib.f() }\n",
		"app/main_test.aster": "@test\nfn app_works() {}\n",
		"lib/lib.aster":       "pub fn f() {\n    let x = 1\n}\n",
		"lib/lib_test.aster":  "@test\nfn lib_works() {}\n",
	})
	var got testsJSON
	if code := runJSON(t, &got, "test", root+"/..."); code != 0 || got.Passed != 2 || len(got.Diagnostics) != 1 || got.Diagnostics[0].Code != diag.UnusedVariable {
		t.Errorf("exit %d with %+v", code, got)
	}
}

func TestTodoPanicJSON(t *testing.T) {
	needCC(t)
	root := jsonProject(t, map[string]string{
		"app/main_test.aster": "@test\nfn pending() { todo(\"finish this\") }\n",
	})
	file := filepath.Join(root, "app", "main_test.aster")
	var got testsJSON
	if code := runJSON(t, &got, "test", file); code != 1 || got.OK || got.Failed != 1 || len(got.Tests) != 1 || len(got.Diagnostics) != 1 {
		t.Fatalf("test: exit %d with %+v", code, got)
	}
	if d := got.Diagnostics[0]; d.Code != diag.Todo || d.Severity != "warning" || d.Range == nil || d.File != file || d.Start.Line != 2 {
		t.Errorf("warning: %+v", d)
	}
	if p := got.Tests[0].Panic; p == nil || p.Message != "not yet implemented: finish this" || p.File != file || p.Line != 2 {
		t.Errorf("panic: %+v", p)
	}
}

func TestTestJSON(t *testing.T) {
	needCC(t)
	root := jsonProject(t, map[string]string{
		"app/main_test.aster": `import "std/io"
import "std/test"
import "std/vec"

@test
fn passes() { io.println("hello") }

@test
fn differs() {
    test.eq("a, want b", "c")
}

struct Pair { a: i32, b: vec.Vec<i32> }

@test
fn differs_in_parts() {
    test.eq(Pair { a: 1, b: vec.from([1, 2]) }, Pair { a: 2, b: vec.from([1]) })
}

@test
fn is_the_same() { test.ne(1, 1) }

@test
fn has_a_limit() { test.check(1000, |g| g.any_i64() < 1000) }
`,
		"bad/bad_test.aster": "@test\nfn t() { nope() }\n",
	})
	var got testsJSON
	if code := runJSON(t, &got, "test", filepath.Join(root, "app")); code != 1 || got.OK || got.Passed != 1 || got.Failed != 4 || len(got.Tests) != 5 {
		t.Fatalf("exit %d with %+v", code, got)
	}
	differs, parts, limit, same, passes := got.Tests[0], got.Tests[1], got.Tests[2], got.Tests[3], got.Tests[4]
	if differs.Name != "differs" || parts.Name != "differs_in_parts" || limit.Name != "has_a_limit" || same.Name != "is_the_same" {
		t.Fatalf("tests are out of name order: %+v", got.Tests)
	}
	if passes.Name != "passes" || passes.Package != "app" || passes.Status != "passed" || passes.DurationMS <= 0 || passes.Output != "" || passes.Panic != nil {
		t.Errorf("a test that passes: %+v", passes)
	}
	file := filepath.Join(root, "app", "main_test.aster")
	if a := differs.Assertion; differs.Status != "failed" || a == nil || a.Op != "eq" || a.Actual != "a, want b" || a.Expected == nil || *a.Expected != "c" || a.NotExpected != nil || a.Differences != nil {
		t.Errorf("test.eq: %+v, %+v", differs, a)
	}
	if p := differs.Panic; p == nil || p.Message != "test.eq failed" || p.File != file || p.Line != 10 || p.In == nil || filepath.Base(p.In.File) != "test.aster" || p.In.Line == 0 {
		t.Errorf("test.eq: panic %+v", p)
	}
	if !strings.Contains(differs.Output, "assertion failed: got a, want b, want c\n") {
		t.Errorf("test.eq: output %q", differs.Output)
	}
	if text, err := json.Marshal(parts.Assertion); err != nil || string(text) != `{"op":"eq","actual":"Pair { a: 1, b: [1, 2] }","expected":"Pair { a: 2, b: [1] }",`+
		`"differences":[{"path":".a","actual":"1","expected":"2"},{"path":".b[1]","actual":"2"}]}` {
		t.Errorf("differences: %s, %v", text, err)
	}
	if a := same.Assertion; a == nil || a.Op != "ne" || a.Actual != "1" || a.Expected != nil || a.NotExpected == nil || *a.NotExpected != "1" {
		t.Errorf("test.ne: %+v", a)
	}
	if c := limit.Counterexample; c == nil || c.Run == 0 || !c.Shrunk || c.Flaky || c.Truncated || !slices.Equal(c.Values, []valueJSON{{"any_i64", "1000"}}) {
		t.Errorf("test.check: %+v", c)
	}

	got = testsJSON{}
	if code := runJSON(t, &got, "test", filepath.Join(root, "app"), "--filter=passes", "-v"); code != 0 || !got.OK || len(got.Tests) != 1 || got.Tests[0].Output != "hello\n" {
		t.Errorf("with -v: exit %d with %+v", code, got)
	}

	// The tests that ran before a package that does not compile are still there.
	got = testsJSON{}
	if code := runJSON(t, &got, "test", root+"/..."); code != 1 || got.OK || len(got.Tests) != 5 || len(got.Diagnostics) != 1 || got.Diagnostics[0].Code != diag.UndefinedName {
		t.Errorf("with a package that does not compile: exit %d with %+v", code, got)
	}
}

func TestJSONFlags(t *testing.T) {
	for _, tc := range []struct {
		cmd  string
		args []string
		want string // in the error, or empty if there is none
	}{
		{"check", []string{"--json", "--tests", "./..."}, ""},
		{"build", []string{"--json"}, ""},
		{"run", []string{"--json"}, "only valid for"},
		{"build", []string{"--tests"}, "only valid for"},
		{"run", []string{"--tests"}, "only valid for"},
	} {
		_, _, flags, err := parseArgs(tc.cmd, tc.args)
		if tc.want == "" && (err != nil || !flags.json || flags.tests != (tc.cmd == "check")) || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
			t.Errorf("%s %v: flags %+v, error %v, want %q", tc.cmd, tc.args, flags, err, tc.want)
		}
	}
	// What a program gets after -- is its own.
	if _, opts, _, err := parseArgs("run", []string{"--", "--json"}); err != nil || !slices.Equal(opts.Args, []string{"--json"}) {
		t.Errorf("run -- --json: %v, %v", opts.Args, err)
	}
}
