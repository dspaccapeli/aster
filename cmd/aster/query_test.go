package main

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"

	"aster-lang/internal/diag"
)

func queryProject(t *testing.T) string {
	return jsonProject(t, map[string]string{
		"app/main.aster": "import \"lib\"\nfn one() -> i32 { return lib.one() }\nfn main() { _ = one(); lib.wipe() }\n",
		"lib/lib.aster":  "import \"std/fs\"\npub struct Box { pub n: i32 }\npub fn one() -> i32 { return 1 }\npub fn wipe() { _ = fs.remove(\"x\") }\npub fn call(f: fn()) { f() }\n",
		"bad/bad.aster":  "fn wrong() -> i32 { return \"\" }\n",
	})
}

func span(file string, line, from, to int) diag.Range {
	return diag.Range{File: file, Start: diag.LineCol{Line: line, Column: from}, End: diag.LineCol{Line: line, Column: to}}
}

func TestQueryJSON(t *testing.T) {
	root := queryProject(t)
	app, lib := filepath.Join(root, "app"), filepath.Join(root, "lib", "lib.aster")
	mainFile := filepath.Join(app, "main.aster")
	one := symbolJSON{Name: "lib.one", Kind: "function", Package: "lib", Pub: true, Signature: "pub fn one() -> i32", Range: span(lib, 3, 8, 11)}

	var res queryJSON
	if code := runJSON(t, &res, "query", "symbol", "one", app); code != 0 || !res.OK || res.Version != 1 || res.Query != "symbol" || res.Name != "one" || len(res.Diagnostics) != 0 {
		t.Errorf("symbol: status %d, %+v", code, res)
	}
	if len(*res.Symbols) != 2 || (*res.Symbols)[0].Name != "app.one" || (*res.Symbols)[1] != one {
		t.Errorf("symbol: %+v", *res.Symbols)
	}

	res = queryJSON{}
	if code := runJSON(t, &res, "query", "references", "lib.one", app); code != 0 || *res.Symbol != one || len(*res.References) != 1 || (*res.References)[0] != span(mainFile, 2, 30, 33) {
		t.Errorf("references: status %d, %+v", code, res)
	}

	res = queryJSON{}
	if code := runJSON(t, &res, "query", "references", "one", app); code != 1 || res.OK || res.References != nil || len(res.Candidates) != 2 || res.Candidates[1] != one ||
		len(res.Diagnostics) != 1 || res.Diagnostics[0].Code != diag.AmbiguousName || res.Diagnostics[0].Range != nil {
		t.Errorf("ambiguous: status %d, %+v", code, res)
	}

	res = queryJSON{}
	if code := runJSON(t, &res, "query", "symbol", "none", app); code != 1 || res.OK || len(res.Diagnostics) != 1 || res.Diagnostics[0].Code != diag.UndefinedName || len(*res.Symbols) != 0 {
		t.Errorf("missing: status %d, %+v", code, res)
	}

	res = queryJSON{}
	if code := runJSON(t, &res, "query", "exports", "lib", app); code != 0 || res.Package != "lib" || len(*res.Symbols) != 5 {
		t.Errorf("exports: status %d, %+v", code, res)
	}

	res = queryJSON{}
	code := runJSON(t, &res, "query", "capabilities", "app.main", app)
	if code != 0 || !*res.Complete || len(*res.Unresolved) != 0 || len(*res.Capabilities) != 1 {
		t.Fatalf("capabilities: status %d, %+v", code, res)
	}
	if c := (*res.Capabilities)[0]; c.Name != "std/fs" || strings.Join(c.Path, " ") != "app.main lib.wipe std/fs.remove" || c.File != lib {
		t.Errorf("capabilities: %+v", c)
	}

	res = queryJSON{}
	if code := runJSON(t, &res, "query", "capabilities", "lib.call", app); code != 0 || !res.OK || *res.Complete || len(*res.Unresolved) != 1 || (*res.Unresolved)[0].Function != "lib.call" {
		t.Errorf("incomplete: status %d, %+v", code, res)
	}

	res = queryJSON{}
	if code := runJSON(t, &res, "query", "capabilities", "wrong", root+"/..."); code != 1 || res.OK || *res.Complete || len(res.Diagnostics) != 1 || res.Diagnostics[0].Code != diag.TypeMismatch {
		t.Errorf("with errors: status %d, %+v", code, res)
	}
}

// Lists are never null, and the same query always prints the same.
func TestQueryJSONText(t *testing.T) {
	root := queryProject(t)
	const want = `{"ok":true,"version":1,"query":"capabilities","name":"app.one","diagnostics":[],"symbol":{"name":"app.one","kind":"function","package":"app","pub":false,"signature":"fn one() -> i32","file":"ROOT/app/main.aster","start":{"line":2,"column":4},"end":{"line":2,"column":7}},"capabilities":[],"complete":true,"unresolved":[]}` + "\n"
	for range 5 {
		var out, errOut bytes.Buffer
		if code := run([]string{"query", "capabilities", "app.one", root + "/...", "--json"}, &out, &errOut); code != 0 {
			t.Fatalf("status %d: %s", code, &errOut)
		}
		if got := strings.ReplaceAll(out.String(), filepath.ToSlash(root), "ROOT"); got != want {
			t.Fatalf("got  %s\nwant %s", got, want)
		}
	}
}

func TestQueryText(t *testing.T) {
	root := queryProject(t)
	for _, tc := range []struct {
		args        string
		code        int
		out, errOut string // parts of what is printed
	}{
		{"symbol lib.one", 0, "lib.aster:3:8: function lib.one\n    pub fn one() -> i32\n", ""},
		{"references lib.one", 0, "main.aster:2:30: fn one() -> i32 { return lib.one() }\n", ""},
		{"references Box", 0, "lib.Box is not used\n", ""},
		{"capabilities app.main", 0, "app.main may use:\n  std/fs: app.main -> lib.wipe -> std/fs.remove\n", ""},
		{"capabilities app.one", 0, "app.one: no restricted capabilities found\n", ""},
		{"capabilities call", 0, "incomplete:", ""},
		{"references one", 1, "", "app.one\n"},
		{"references none", 1, "", "error: no declaration is called \"none\"\n"},
		{"exports none", 1, "", "error: no package is called \"none\"\n"},
	} {
		var out, errOut bytes.Buffer
		code := run(append(append([]string{"query"}, strings.Fields(tc.args)...), filepath.Join(root, "app")), &out, &errOut)
		if code != tc.code || !strings.Contains(out.String(), tc.out) || !strings.Contains(errOut.String(), tc.errOut) || (tc.errOut == "") != (errOut.Len() == 0) || (tc.out == "") != (out.Len() == 0) {
			t.Errorf("%s: status %d\n%s\n%s", tc.args, code, &out, &errOut)
		}
	}
}

func TestQueryArgs(t *testing.T) {
	for args, want := range map[string]string{
		"query":                  "query needs one of",
		"query callers main":     "query needs one of",
		"query symbol":           "needs a name",
		"query symbol a b c":     "unexpected extra argument \"c\"",
		"query symbol a --deep":  "unknown flag \"--deep\"",
		"query exports --json x": "",
		"query --help":           "",
	} {
		var out, errOut bytes.Buffer
		code := run(strings.Fields(args), &out, &errOut)
		if want != "" && (code != 2 || !strings.Contains(errOut.String(), want) || out.Len() > 0) || want == "" && code == 2 {
			t.Errorf("%s: status %d: %s", args, code, &errOut)
		}
	}
}
