package main

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"aster-lang/internal/diag"
)

// listProject has a dependency with more permissions than it needs, one with fewer, and one that nothing imports.
func listProject(t *testing.T) string {
	return jsonProject(t, map[string]string{
		"shop/aster.pkg": "name = \"shop\"\n[deps]\n\"@x/one\" = { path = \"../one\" }\n\"@x/idle\" = { url = \"https://example.com/idle.tar.gz\" }\n" +
			"[allow]\n\"@x/one\" = [\"unsafe\", \"std/fs\"]\n\"@x/gone\" = [\"std/os\"]\n",
		"shop/app/main.aster":      "import \"lib\"\nimport \"@x/one\"\nfn main() { lib.hi(); one.a() }\n",
		"shop/app/main_test.aster": "import \"lib\"\nimport \"std/test\"\n@test fn ok() { lib.hi() }\n",
		// A type error is no concern of a list, and a method called main makes no program.
		"shop/lib/lib.aster": "pub struct S { n: i32 }\nimpl S { fn main(self) {} }\npub fn hi() { let x: i32 = \"\" }\n",
		"one/aster.pkg":      "[deps]\n\"@x/two\" = { path = \"../two\" }\n",
		"one/one.aster":      "import \"std/fs\"\nimport \"@x/two/sub\"\npub fn a() { _ = fs.remove(\"x\"); sub.b() }\n",
		"two/sub/sub.aster":  "import \"std/os\"\npub fn b() { unsafe {} }\n",
	})
}

func TestListJSON(t *testing.T) {
	root := listProject(t)
	shop := filepath.Join(root, "shop")
	var res listJSON
	if code := runJSON(t, &res, "list", shop+"/..."); code != 0 || !res.OK || res.Version != 1 || len(res.Diagnostics) != 0 || len(res.Projects) != 1 {
		t.Fatalf("status %d, %+v", code, res)
	}
	p := res.Projects[0]
	if p.Name != "shop" || p.Dir != shop || !p.Complete || len(p.Packages) != 2 || len(p.Dependencies) != 4 {
		t.Fatalf("project: %+v", p)
	}
	app, lib := p.Packages[0], p.Packages[1]
	if app.Name != "app" || !app.Program || !app.Tests || !slices.Equal(app.Imports, []string{"@x/one", "lib"}) || !slices.Equal(app.TestImports, []string{"std/test"}) {
		t.Errorf("app: %+v", app)
	}
	if lib.Name != "lib" || lib.Dir != filepath.Join(shop, "lib") || lib.Program || lib.Tests || lib.Imports == nil || len(lib.Imports) != 0 {
		t.Errorf("lib: %+v", lib)
	}
	gone, idle, one, two := p.Dependencies[0], p.Dependencies[1], p.Dependencies[2], p.Dependencies[3]
	if gone.Name != "@x/gone" || gone.Source != "" || len(gone.Packages) != 0 || !slices.Equal(*gone.Unused, []string{"std/os"}) {
		t.Errorf("gone: %+v", gone)
	}
	if idle.Name != "@x/idle" || idle.Source != "url+https://example.com/idle.tar.gz" || idle.Dir != "" || len(*idle.Unused) != 0 {
		t.Errorf("idle: %+v", idle)
	}
	oneFile := filepath.Join(root, "one", "one.aster")
	if one.Source != "path+../one" || one.Dir != filepath.Dir(oneFile) || len(one.Uses) != 1 || one.Uses[0] != (useJSON{Name: "std/fs", Range: span(oneFile, 1, 1, 16)}) ||
		!slices.Equal(one.Packages[0].Imports, []string{"@x/two/sub", "std/fs"}) || len(one.NotAllowed) != 0 || !slices.Equal(*one.Unused, []string{"unsafe"}) {
		t.Errorf("one: %+v unused %v", one, *one.Unused)
	}
	if two.Name != "@x/two" || two.Source != "path+"+filepath.Join(root, "two") || two.Packages[0].Name != "@x/two/sub" || len(two.Uses) != 2 ||
		two.Uses[0].Reason != "unsafe block" || !slices.Equal(two.NotAllowed, []string{"unsafe", "std/os"}) || len(two.Allowed) != 0 {
		t.Errorf("two: %+v", two)
	}

	// Another package may need what this one does not, so nothing is called unused.
	res = listJSON{}
	if code := runJSON(t, &res, "list", filepath.Join(shop, "lib")); code != 0 || res.Projects[0].Complete || len(res.Projects[0].Packages) != 1 || res.Projects[0].Dependencies[0].Unused != nil {
		t.Errorf("one package: status %d, %+v", code, res)
	}
}

// An entry of [allow] is used if it covers an import, also one of a package below it.
func TestListAllowBelow(t *testing.T) {
	root := jsonProject(t, map[string]string{
		"aster.pkg": "[deps]\n\"@x/net\" = { path = \"deps/net\" }\n\"@x/use\" = { path = \"deps/use\" }\n" +
			"[allow]\n\"@x/use\" = [\"@x/net/tls\", \"@x/net/udp\"]\n",
		"app/main.aster":         "import \"@x/use\"\nfn main() { use.a() }\n",
		"deps/net/aster.pkg":     "name = \"@x/net\"\nrestricted = [\"@x/net\"]\n",
		"deps/net/tls/tls.aster": "pub fn t() {}\n",
		"deps/net/raw/raw.aster": "pub fn r() {}\n",
		"deps/use/aster.pkg":     "name = \"@x/use\"\n",
		"deps/use/use.aster":     "import \"@x/net/tls\"\nimport \"@x/net/raw\"\npub fn a() { tls.t(); raw.r() }\n",
	})
	var res listJSON
	runJSON(t, &res, "list", root+"/...")
	if len(res.Projects) != 3 || res.Projects[0].Dir != root {
		t.Fatalf("each aster.pkg is a project: %+v", res)
	}
	use := res.Projects[0].Dependencies[1]
	if len(use.Uses) != 1 || use.Uses[0].Name != "@x/net" || !slices.Equal(use.NotAllowed, []string{"@x/net"}) || !slices.Equal(*use.Unused, []string{"@x/net/udp"}) {
		t.Errorf("%+v unused %v", use, use.Unused)
	}
}

func TestListWithErrors(t *testing.T) {
	root := jsonProject(t, map[string]string{
		"aster.pkg":      "[allow]\n\"@x/one\" = [\"unsafe\"]\n",
		"app/main.aster": "import \"@x/none\"\nimport \"lib\"\nfn main() {}\n",
		"lib/lib.aster":  "pub fn a() { let }\n",
	})
	var res listJSON
	if code := runJSON(t, &res, "list", root+"/..."); code != 1 || res.OK || len(res.Diagnostics) != 2 || res.Diagnostics[0].Code != diag.Import || res.Diagnostics[1].Code != diag.Syntax {
		t.Fatalf("status %d, %+v", code, res)
	}
	p := res.Projects[0]
	if p.Complete || len(p.Packages) != 2 || !p.Packages[0].Program || !slices.Equal(p.Packages[0].Imports, []string{"@x/none", "lib"}) || p.Dependencies[0].Unused != nil {
		t.Errorf("%+v", p)
	}

	writeFile(t, filepath.Join(root, "aster.pkg"), "nonsense = 1\n")
	res = listJSON{}
	if code := runJSON(t, &res, "list", root+"/..."); code != 1 || len(res.Projects[0].Packages) != 2 || !slices.ContainsFunc(res.Diagnostics, func(m diag.Message) bool {
		return m.Code == diag.Manifest && strings.Contains(m.Text, root)
	}) {
		t.Errorf("broken aster.pkg: status %d, %+v", code, res)
	}
	res = listJSON{}
	if code := runJSON(t, &res, "list", filepath.Join(root, "none")); code != 1 || len(res.Diagnostics) != 1 || res.Projects == nil {
		t.Errorf("no such directory: status %d, %+v", code, res)
	}
}

func TestListKeepsResolvedImportsAfterErrors(t *testing.T) {
	root := listProject(t)
	shop := filepath.Join(root, "shop")
	writeFile(t, filepath.Join(shop, "app", "main.aster"), "import \"missing\"\nimport \"@x/one\"\nfn main() {}\n")
	var res listJSON
	if code := runJSON(t, &res, "list", filepath.Join(shop, "app")); code != 1 || len(res.Diagnostics) != 1 {
		t.Fatalf("status %d, %+v", code, res)
	}
	p := res.Projects[0]
	for _, name := range []string{"@x/one", "@x/two"} {
		if !slices.ContainsFunc(p.Dependencies, func(d dependencyJSON) bool {
			return d.Name == name && len(d.Packages) == 1 && len(d.Uses) > 0 && d.Unused == nil
		}) {
			t.Errorf("missing partial audit for %s: %+v", name, p.Dependencies)
		}
	}
}

func TestListResolvesTestsOfImportedPackages(t *testing.T) {
	root := jsonProject(t, map[string]string{
		"aster.pkg":          "name = \"shop\"\n",
		"app/main.aster":     "import \"lib\"\nfn main() { lib.a() }\n",
		"lib/lib.aster":      "pub fn a() {}\n",
		"lib/lib_test.aster": "import \"missing\"\n@test fn check() {}\n",
	})
	var res listJSON
	if code := runJSON(t, &res, "list", filepath.Join(root, "app")); code != 1 || len(res.Diagnostics) != 1 || res.Diagnostics[0].Code != diag.Import {
		t.Fatalf("status %d, %+v", code, res)
	}
	if got := res.Projects[0].Packages[1]; got.Name != "lib" || !slices.Equal(got.TestImports, []string{"missing"}) {
		t.Errorf("lib: %+v", got)
	}

	// Each test would discover the other package's ordinary files. Combining the test graphs would create a cycle.
	writeFile(t, filepath.Join(root, "app", "main.aster"), "fn main() {}\n")
	writeFile(t, filepath.Join(root, "app", "main_test.aster"), "import \"lib\"\n@test fn check() {}\n")
	writeFile(t, filepath.Join(root, "lib", "lib_test.aster"), "import \"app\"\n@test fn check() {}\n")
	res = listJSON{}
	if code := runJSON(t, &res, "list", filepath.Join(root, "app")); code != 0 || len(res.Projects[0].Packages) != 2 {
		t.Fatalf("status %d, %+v", code, res)
	}
}

func TestListLinkedPackageAndEmptyProject(t *testing.T) {
	root := jsonProject(t, map[string]string{
		"shop/aster.pkg":       "name = \"shop\"\n[deps]\n\"@x/dep\" = { path = \"../dep\" }\n[allow]\n\"@x/dep\" = [\"unsafe\"]\n",
		"shop/empty/aster.pkg": "name = \"empty\"\n",
		"linked/main.aster":    "import \"@x/dep\"\nfn main() { dep.a() }\n",
		"dep/dep.aster":        "pub fn a() { unsafe {} }\n",
	})
	shop := filepath.Join(root, "shop")
	if err := os.Symlink(filepath.Join(root, "linked"), filepath.Join(shop, "linked")); err != nil {
		t.Skipf("cannot create a directory symlink: %v", err)
	}
	var res listJSON
	if code := runJSON(t, &res, "list", shop+"/..."); code != 0 || len(res.Projects) != 2 {
		t.Fatalf("status %d, %+v", code, res)
	}
	p, empty := res.Projects[0], res.Projects[1]
	if !p.Complete || len(p.Packages) != 1 || p.Packages[0].Name != "linked" || len(p.Dependencies) != 1 ||
		p.Dependencies[0].Unused == nil || len(*p.Dependencies[0].Unused) != 0 {
		t.Errorf("shop: %+v", p)
	}
	if empty.Name != "empty" || !empty.Complete || len(empty.Packages) != 0 {
		t.Errorf("empty: %+v", empty)
	}

	writeFile(t, filepath.Join(shop, "empty", "aster.pkg"), "nonsense = 1\n")
	if err := os.Symlink(shop, filepath.Join(shop, "loop")); err != nil {
		t.Fatal(err)
	}
	res = listJSON{}
	if code := runJSON(t, &res, "list", shop+"/..."); code != 1 || len(res.Diagnostics) != 2 ||
		res.Projects[0].Complete || res.Projects[0].Dependencies[0].Unused != nil {
		t.Fatalf("status %d, %+v", code, res)
	}
}

func TestListVendoredAndSeparatePrograms(t *testing.T) {
	root := jsonProject(t, map[string]string{
		"aster.pkg":               "[deps]\n\"@x/one\" = { git = \"https://example.com/one.git\", tag = \"v1\" }\n",
		"demos/a.aster":           "import \"@x/one\"\nfn main() { one.a() }\n",
		"demos/b.aster":           "fn main() {}\n",
		"vendor/@x/one/one.aster": "pub fn a() {}\n",
	})
	var res listJSON
	if code := runJSON(t, &res, "list", root+"/..."); code != 0 {
		t.Fatalf("status %d, %+v", code, res)
	}
	p := res.Projects[0]
	if len(p.Packages) != 2 || p.Packages[0].Name != "demos/a" || p.Packages[1].File != filepath.Join(root, "demos", "b.aster") {
		t.Errorf("%+v", p.Packages)
	}
	if d := p.Dependencies[0]; !d.Vendored || d.Source != "git+https://example.com/one.git#v1" || d.Dir != filepath.Join(root, "vendor", "@x", "one") {
		t.Errorf("%+v", d)
	}
}

func TestListText(t *testing.T) {
	root := listProject(t)
	const want = `shop in ROOT/shop
  app (program, tests)
    imports @x/one, lib
    tests import std/test
  lib
dependencies:
  @x/gone
    not imported
    [allow] lists std/os
    [allow] lists without need std/os
  @x/idle (url+https://example.com/idle.tar.gz)
    not imported
  @x/one (path+../one)
    imports @x/two/sub, std/fs
    uses std/fs
      ROOT/one/one.aster:1:1
    [allow] lists unsafe, std/fs
    [allow] lists without need unsafe
  @x/two (path+ROOT/two)
    @x/two/sub imports std/os
    uses unsafe (unsafe block)
      ROOT/two/sub/sub.aster:2:21
    uses std/os
      ROOT/two/sub/sub.aster:1:1
    [allow] lacks unsafe, std/os
`
	for range 5 {
		var out, errOut bytes.Buffer
		if code := run([]string{"list", filepath.Join(root, "shop") + "/..."}, &out, &errOut); code != 0 || errOut.Len() > 0 {
			t.Fatalf("status %d: %s", code, &errOut)
		}
		if got := strings.ReplaceAll(out.String(), root, "ROOT"); got != want {
			t.Fatalf("got\n%s\nwant\n%s", got, want)
		}
	}
}

func TestListArgs(t *testing.T) {
	for args, want := range map[string]string{
		"list --deep": "unknown flag \"--deep\"",
		"list a b":    "unexpected extra argument \"b\"",
		"list --help": "",
	} {
		var out, errOut bytes.Buffer
		code := run(strings.Fields(args), &out, &errOut)
		if want != "" && (code != 2 || !strings.Contains(errOut.String(), want)) || want == "" && code != 0 {
			t.Errorf("%s: status %d: %s", args, code, &errOut)
		}
	}
}
