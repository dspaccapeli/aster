package main

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

func TestCLIHelpAndVersion(t *testing.T) {
	for _, flag := range []string{"--help", "-h", "help"} {
		var out, errBuf bytes.Buffer
		if code := run([]string{flag}, &out, &errBuf); code != 0 {
			t.Fatalf("%s: exit %d, stderr %q", flag, code, errBuf.String())
		}
		if !strings.Contains(out.String(), "Usage:") {
			t.Fatalf("%s: expected usage in stdout, got %q", flag, out.String())
		}
	}
	for _, flag := range []string{"--version", "-v", "version"} {
		var out, errBuf bytes.Buffer
		if code := run([]string{flag}, &out, &errBuf); code != 0 {
			t.Fatalf("%s: exit %d, stderr %q", flag, code, errBuf.String())
		}
		if !strings.Contains(out.String(), "aster") {
			t.Fatalf("%s: expected version in stdout, got %q", flag, out.String())
		}
	}
}

// TestCLIHelpCoversAllSubcommands verifies that every user-facing subcommand dispatched in cmd/aster/main.go
// (excluding internal hidden ones like "trace" and flag/help/version aliases) appears in `aster --help` output.
func TestCLIHelpCoversAllSubcommands(t *testing.T) {
	fset := token.NewFileSet()
	const mainPath = "main.go"
	f, err := parser.ParseFile(fset, mainPath, nil, 0)
	if err != nil {
		t.Fatalf("parse %s: %v", mainPath, err)
	}

	// Internal hidden commands and help/version aliases that are intentionally not listed as separate subcommands.
	skip := map[string]bool{
		"-h":        true,
		"--help":    true,
		"help":      true,
		"-v":        true,
		"--version": true,
		"version":   true,
		"trace":     true,
	}

	var subcommands []string
	for _, decl := range f.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Name.Name != "run" || fn.Body == nil {
			continue
		}
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			sw, ok := n.(*ast.SwitchStmt)
			if !ok {
				return true
			}
			ident, ok := sw.Tag.(*ast.Ident)
			if !ok || ident.Name != "cmd" {
				return true
			}
			for _, stmt := range sw.Body.List {
				cc, ok := stmt.(*ast.CaseClause)
				if !ok {
					continue
				}
				for _, expr := range cc.List {
					lit, ok := expr.(*ast.BasicLit)
					if !ok || lit.Kind != token.STRING {
						continue
					}
					val, err := strconv.Unquote(lit.Value)
					if err != nil || skip[val] {
						continue
					}
					subcommands = append(subcommands, val)
				}
			}
			return false
		})
	}

	if len(subcommands) == 0 {
		t.Fatalf("found no subcommands in switch cmd in %s", mainPath)
	}

	var out, errBuf bytes.Buffer
	if code := run([]string{"--help"}, &out, &errBuf); code != 0 {
		t.Fatalf("aster --help: exit %d, stderr %q", code, errBuf.String())
	}
	help := out.String()

	for _, sub := range subcommands {
		re := regexp.MustCompile(`(?m)^\s+aster\s+` + regexp.QuoteMeta(sub) + `\b`)
		if !re.MatchString(help) {
			t.Errorf("subcommand %q in cmd/aster/main.go is missing from `aster --help` output:\n%s", sub, help)
		}
	}
}

func TestCLIParseArgsFlexibleAndValidated(t *testing.T) {
	target, opts, _, err := parseArgs("build", []string{"--release", "--sanitizer=undefined", "-o", "outbin", "examples/hello.aster"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if target != "examples/hello.aster" || !opts.Release || opts.Sanitizer != "undefined" || opts.Output != "outbin" {
		t.Fatalf("unexpected parse result: target=%q opts=%+v", target, opts)
	}

	rTarget, rOpts, _, err := parseArgs("run", []string{"examples/hello.aster", "--", "--flag", "arg1"})
	if err != nil {
		t.Fatalf("run -- args error: %v", err)
	}
	if rTarget != "examples/hello.aster" || len(rOpts.Args) != 2 || rOpts.Args[0] != "--flag" || rOpts.Args[1] != "arg1" {
		t.Fatalf("unexpected run args: target=%q args=%v", rTarget, rOpts.Args)
	}
	for _, cmd := range []string{"build", "run", "check"} {
		if target, _, _, err := parseArgs(cmd, nil); err != nil || target != "." {
			t.Fatalf("%s: target=%q, err=%v", cmd, target, err)
		}
	}
	if target, opts, _, err := parseArgs("build", []string{"--release"}); err != nil || target != "." || !opts.Release || opts.LTO {
		t.Fatalf("build --release: target=%q opts=%+v err=%v", target, opts, err)
	}
	if target, opts, _, err := parseArgs("build", []string{"--release", "--lto"}); err != nil || target != "." || !opts.Release || !opts.LTO {
		t.Fatalf("build --release --lto: target=%q opts=%+v err=%v", target, opts, err)
	}
	if target, opts, _, err := parseArgs("run", []string{"--", "--flag", "arg1"}); err != nil || target != "." || strings.Join(opts.Args, " ") != "--flag arg1" {
		t.Fatalf("run -- args: target=%q args=%v err=%v", target, opts.Args, err)
	}

	rejects := []struct {
		cmd  string
		args []string
		want string
	}{
		{"check", []string{"--release", "app"}, "not valid for \"check\""},
		{"check", []string{"-o", "out", "app"}, "only valid for \"build\""},
		{"run", []string{"-o", "out", "app"}, "only valid for \"build\""},
		{"build", []string{"--sanitizer=bogus", "app"}, "unknown sanitizer"},
		{"build", []string{"-o"}, "requires a"},
		{"build", []string{"a", "b"}, "unexpected extra argument"},
	}
	for _, tc := range rejects {
		if _, _, _, err := parseArgs(tc.cmd, tc.args); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%s %v: got %v, want error containing %q", tc.cmd, tc.args, err, tc.want)
		}
	}
}

func TestCLILSPHelpAndArgs(t *testing.T) {
	var out, errBuf bytes.Buffer
	if code := run([]string{"lsp", "--help"}, &out, &errBuf); code != 0 {
		t.Fatalf("lsp --help: exit %d, stderr %q", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "aster lsp") {
		t.Fatalf("expected aster lsp in usage, got %q", out.String())
	}

	out.Reset()
	errBuf.Reset()
	if code := run([]string{"lsp", "--bogus"}, &out, &errBuf); code != 2 {
		t.Fatalf("lsp --bogus: expected exit 2, got %d", code)
	}
}

func TestCLITestHelpAndFlags(t *testing.T) {
	var out, errBuf bytes.Buffer
	if code := run([]string{"test", "--help"}, &out, &errBuf); code != 0 {
		t.Fatalf("test --help: exit %d, stderr %q", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "aster test") {
		t.Fatalf("expected aster test in usage, got %q", out.String())
	}

	out.Reset()
	errBuf.Reset()
	if code := run([]string{"test", "--bogus"}, &out, &errBuf); code != 2 {
		t.Fatalf("test --bogus: expected exit 2, got %d", code)
	}

	for _, flag := range []string{"--timeout=bad", "--shrink-time=bad", "--shrink-time"} {
		out.Reset()
		errBuf.Reset()
		if code := run([]string{"test", flag}, &out, &errBuf); code != 2 {
			t.Fatalf("test %s: expected exit 2, got %d", flag, code)
		}
	}
}

// The run parser leaves --timings alone after "--", where it is the program's argument.
func TestParseArgsTimings(t *testing.T) {
	target, opts, flags, err := parseArgs("run", []string{"--timings", "a.aster", "--", "--timings"})
	if err != nil || !flags.timings || target != "a.aster" || strings.Join(opts.Args, " ") != "--timings" {
		t.Fatalf("run: target %q, args %v, timings %v, err %v", target, opts.Args, flags.timings, err)
	}
	if _, _, flags, _ := parseArgs("build", []string{"a.aster"}); flags.timings {
		t.Fatal("timings on without the flag")
	}
	if _, _, _, err := parseArgs("check", []string{"--timings", "a.aster"}); err == nil {
		t.Fatal("check accepted --timings")
	}
}

func TestCLIDiagnosticsOrderedAcrossPackages(t *testing.T) {
	needCC(t)
	root := t.TempDir()
	app := filepath.Join(root, "a_app")
	src := filepath.Join(app, "main.aster")
	writeFile(t, filepath.Join(root, "z_dep", "lib.aster"), "pub fn value() -> i32 { let unused_dep = 1; return 0 }\n")
	writeFile(t, src, "import \"z_dep\"\nfn main() -> i32 { let unused_app = 1; return z_dep.value() }\n")

	invoke := func(wantCode int, args ...string) string {
		t.Helper()
		var out, stderr bytes.Buffer
		if code := run(args, &out, &stderr); code != wantCode {
			t.Fatalf("aster %v exited %d, want %d:\n%s", args, code, wantCode, stderr.String())
		}
		return stderr.String()
	}
	ordered := func(output, first, second string) {
		t.Helper()
		a, b := strings.Index(output, first), strings.Index(output, second)
		if a < 0 || b < 0 || a >= b {
			t.Fatalf("want %q before %q:\n%s", first, second, output)
		}
	}

	want := invoke(0, "check", app)
	ordered(want, "warning: unused variable \"unused_app\"", "warning: unused variable \"unused_dep\"")
	var checked checkJSON
	if code := runJSON(t, &checked, "check", root+"/..."); code != 0 || len(checked.Diagnostics) != 2 ||
		checked.Diagnostics[0].File != src || filepath.Base(filepath.Dir(checked.Diagnostics[1].File)) != "z_dep" {
		t.Fatalf("recursive check diagnostics out of order: exit %d, %+v", code, checked)
	}
	outPath := filepath.Join(root, "out")
	for range 2 {
		got := invoke(0, "build", app, "-o", outPath)
		// The build summary includes the elapsed time, separate from diagnostics.
		warnings, _, _ := strings.Cut(got, "\nbuilt ")
		if warnings+"\n" != want {
			t.Fatalf("cold/cached build diagnostics %q, want %q", warnings+"\n", want)
		}
	}

	writeFile(t, src, "import \"z_dep\"\nfn main() -> i32 { return missing() + z_dep.value() }\n")
	want = invoke(1, "check", app)
	var built buildJSON
	if code := runJSON(t, &built, "build", app); code != 1 || len(built.Diagnostics) != 2 ||
		built.Diagnostics[0].Severity != "error" || built.Diagnostics[1].Severity != "warning" {
		t.Fatalf("build diagnostics out of order: exit %d, %+v", code, built)
	}
	ordered(want, "error: undefined function \"missing\"", "warning: unused variable \"unused_dep\"")
	for _, cmd := range []string{"check", "build", "run"} {
		if got := invoke(1, cmd, app); got != want {
			t.Fatalf("%s diagnostics %q, want %q", cmd, got, want)
		}
	}
}

// The order must not depend on how the file's path is given, on the working directory, or on which of these an earlier
// build cached.
func TestCLISingleFileDiagnosticsOrder(t *testing.T) {
	needCC(t)
	repo, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("ASTER_HOME", repo) // the working directory changes below
	root := t.TempDir()
	app := filepath.Join(root, "a_app")
	src := filepath.Join(app, "main.aster")
	writeFile(t, filepath.Join(root, "z_dep", "lib.aster"), "pub fn value() -> i32 { let unused_dep = 1; return 0 }\n")
	writeFile(t, src, "import \"z_dep\"\nfn main() -> i32 { let unused_app = 1; return z_dep.value() }\n")

	outPath := filepath.Join(root, "out")
	for _, tc := range []struct{ dir, target string }{
		{app, "main.aster"},
		{app, "./main.aster"},
		{root, "a_app/main.aster"},
		{app, "../a_app/main.aster"},
		{app, src},
		{app, "main.aster"},
	} {
		t.Chdir(tc.dir)
		for _, args := range [][]string{{"check", tc.target}, {"build", tc.target, "-o", outPath}} {
			var out, stderr bytes.Buffer
			if code := run(args, &out, &stderr); code != 0 {
				t.Fatalf("aster %v exited %d:\n%s", args, code, stderr.String())
			}
			a, b := strings.Index(stderr.String(), "\"unused_app\""), strings.Index(stderr.String(), "\"unused_dep\"")
			if a < 0 || b < 0 || a >= b {
				t.Errorf("aster %v in %s: want unused_app before unused_dep:\n%s", args, tc.dir, stderr.String())
			}
		}
	}
}

func TestParseTestArgsTimings(t *testing.T) {
	if _, opts, _, err := parseTestArgs([]string{"--timings", "./..."}); err != nil || !opts.Timings {
		t.Fatalf("parseTestArgs with --timings: opts=%+v, err=%v", opts, err)
	}
	if _, opts, _, err := parseTestArgs(nil); err != nil || opts.Timings {
		t.Fatalf("parseTestArgs without --timings: opts=%+v, err=%v", opts, err)
	}
}
