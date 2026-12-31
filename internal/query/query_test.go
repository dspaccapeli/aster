package query

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"aster-lang/internal/diag"
	"aster-lang/internal/driver"
)

// index writes files to a new directory and indexes the packages in it.
func index(t *testing.T, files map[string]string) (*Index, string) {
	t.Helper()
	root := t.TempDir()
	for name, text := range files {
		file := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	ws, err := driver.LoadWorkspace(root+"/...", driver.Options{})
	if err != nil {
		t.Fatal(err)
	}
	return New(ws), root
}

// checked is index for packages that must not have errors.
func checked(t *testing.T, files map[string]string) (*Index, string) {
	t.Helper()
	ix, root := index(t, files)
	for _, p := range ix.pkgs {
		for _, m := range p.Errors {
			t.Fatalf("%s: %s", p.Name, m.Rendered)
		}
	}
	return ix, root
}

func at(root string, r diag.Range) string {
	file, err := filepath.Rel(root, r.File)
	if err != nil || strings.HasPrefix(file, "..") {
		file = filepath.Base(r.File)
	}
	return fmt.Sprintf("%s:%d:%d", filepath.ToSlash(file), r.Start.Line, r.Start.Column)
}

func names(symbols []*Symbol) []string {
	var out []string
	for _, s := range symbols {
		out = append(out, s.Name)
	}
	return out
}

func equal(t *testing.T, what string, got, want []string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("%s:\n got  %q\n want %q", what, got, want)
	}
}

func references(t *testing.T, ix *Index, root, name string) []string {
	t.Helper()
	_, uses, _, err := ix.References(name)
	if err != nil {
		t.Fatalf("references %s: %v", name, err)
	}
	var out []string
	for _, u := range uses {
		out = append(out, at(root, u.At))
	}
	return out
}

func TestReferencesAcrossPackages(t *testing.T) {
	ix, root := checked(t, map[string]string{
		"a/a.aster": "pub fn size() -> i32 { return 1 }\npub fn twice() -> i32 { return size() * 2 }\n",
		"b/b.aster": "pub fn size() -> i32 { return 2 }\n",
		"app/main.aster": `import "a"
import "b"
fn main() {
    _ = a.size() + b.size() + a.twice() + size()
}
`,
		"app/more.aster":      "import \"a\"\nfn size() -> i32 { return a.size() }\n",
		"app/main_test.aster": "import \"std/test\"\n@test\nfn sizes() { test.eq(size(), 1) }\n",
	})
	for name, want := range map[string][]string{
		"a.size":   {"a/a.aster:2:32", "app/main.aster:4:11", "app/more.aster:2:29"},
		"b.size":   {"app/main.aster:4:22"},
		"app.size": {"app/main.aster:4:43", "app/main_test.aster:3:22"},
		"twice":    {"app/main.aster:4:33"},
		"sizes":    nil,
	} {
		equal(t, name, references(t, ix, root, name), want)
	}

	_, _, _, err := ix.References("size")
	var failure *Failure
	if !errors.As(err, &failure) || failure.Code != diag.AmbiguousName {
		t.Fatalf("size: %v", err)
	}
	equal(t, "candidates", names(failure.Candidates), []string{"a.size", "app.size", "b.size", "std/test.Gen.size"})
	if _, _, _, err := ix.References("sise"); !errors.As(err, &failure) || failure.Code != diag.UndefinedName {
		t.Errorf("sise: %v", err)
	}
	if found, _ := ix.Symbols("ize"); found != nil {
		t.Errorf("part of a name found %q", names(found))
	}
}

// Locals, parameters and functions in functions that hide a name are not uses of it.
func TestReferencesAndShadowing(t *testing.T) {
	ix, root := checked(t, map[string]string{"main.aster": `const n = 1
fn step(x: i32) -> i32 { return x + n }
fn param(n: i32) -> i32 { return n }
fn local() -> i32 {
    let before = n
    let n = before
    return n
}
fn closure() -> i32 {
    let f: fn(i32) -> i32 = |n| n + 1
    return f(n)
}
fn inner() -> i32 {
    fn step(x: i32) -> i32 { return x }
    return step(1)
}
fn matched(o: Option<i32>) -> i32 {
    match o {
        Some(n) => { return n },
        None => { return n },
    }
}
fn unwrapped(o: Option<i32>) -> i32 {
    let Some(n) = o else { return n }
    return step(n)
}
fn looped() {
    for n in 0..3 { _ = n }
    _ = n
}
fn main() {}
`})
	equal(t, "n", references(t, ix, root, "n"), []string{
		"main.aster:2:37", "main.aster:5:18", "main.aster:11:14", "main.aster:20:26", "main.aster:24:35", "main.aster:29:9",
	})
	equal(t, "step", references(t, ix, root, "step"), []string{"main.aster:25:12"})
}

const shapes = `pub trait Area { fn area(self) -> i32 }
pub enum Shade { Light, Dark(i32) }
pub struct Point { pub x: i32, y: i32 }
struct Hidden { pub z: i32 }
impl Point {
    pub fn new(x: i32) -> Point { return Point { x: x, y: 0 } }
    fn secret(self) -> i32 { return self.y }
    pub fn x(self) -> i32 { return self.x }
}
impl Area for Point { fn area(self) -> i32 { return self.x() + self.secret() } }
impl Area for Hidden { fn area(self) -> i32 { return self.z } }
pub fn total<T: Area>(t: T) -> i32 { return t.area() }
fn hidden() -> i32 { return Hidden { z: 1 }.area() }
`

func TestReferencesToMembers(t *testing.T) {
	ix, root := checked(t, map[string]string{
		"shapes/shapes.aster":      shapes,
		"shapes/shapes_test.aster": "import \"std/test\"\n@test\nfn hides() { test.eq(hidden(), 1) }\n",
		"app/main.aster": `import "shapes"
struct Point { x: i32 }
impl shapes.Area for Point { fn area(self) -> i32 { return self.x } }
fn depth(s: shapes.Shade) -> i32 {
    match s {
        shapes.Shade.Light => { return 0 },
        shapes.Shade.Dark(d) => { return d },
    }
}
fn main() {
    let p = shapes.Point.new(1)
    _ = p.x + p.x() + p.area() + shapes.total(Point { x: 1 }) + depth(shapes.Shade.Dark(2))
}
`,
	})
	for name, want := range map[string][]string{
		"shapes.Area":         {"app/main.aster:3:13", "shapes/shapes.aster:10:6", "shapes/shapes.aster:11:6", "shapes/shapes.aster:12:17"},
		"shapes.Area.area":    {"shapes/shapes.aster:12:47"},
		"shapes.Point":        {"app/main.aster:11:20", "shapes/shapes.aster:5:6", "shapes/shapes.aster:6:27", "shapes/shapes.aster:6:42", "shapes/shapes.aster:10:15"},
		"shapes.Point.area":   {"app/main.aster:12:25"},
		"shapes.Point.x":      {"app/main.aster:12:11", "shapes/shapes.aster:6:50", "shapes/shapes.aster:8:41"},
		"shapes.Point.x()":    {"app/main.aster:12:17", "shapes/shapes.aster:10:58"},
		"app.Point":           {"app/main.aster:3:22", "app/main.aster:12:47"},
		"app.Point.x":         {"app/main.aster:3:65", "app/main.aster:12:55"},
		"Shade.Dark":          {"app/main.aster:7:22", "app/main.aster:12:84"},
		"Shade.Light":         {"app/main.aster:6:22"},
		"Hidden.area":         {"shapes/shapes.aster:13:45"},
		"shapes.hidden":       {"shapes/shapes_test.aster:3:22"},
		"Hidden.Area.area":    {"shapes/shapes.aster:13:45"},
		"shapes.Point.secret": {"shapes/shapes.aster:10:69"},
	} {
		equal(t, name, references(t, ix, root, name), want)
	}

	// A field and a method with the same name are two declarations.
	found, _ := ix.Symbols("shapes.Point.x")
	equal(t, "shapes.Point.x", names(found), []string{"shapes.Point.x"})
	_, _, _, err := ix.References("Point.x")
	var failure *Failure
	if !errors.As(err, &failure) {
		t.Fatalf("Point.x: %v", err)
	}
	equal(t, "Point.x", names(failure.Candidates), []string{"app.Point.x", "shapes.Point.x", "shapes.Point.x()"})
	found, _ = ix.Symbols("Point.x()")
	equal(t, "Point.x()", names(found), []string{"shapes.Point.x()"})
	found, _ = ix.Symbols("Area.area")
	equal(t, "Area.area", names(found), []string{"shapes.Area.area"})
}

func TestExports(t *testing.T) {
	ix, root := checked(t, map[string]string{
		"lib/shapes/shapes.aster":      shapes,
		"lib/shapes/shapes_test.aster": "@test\npub fn tests() {}\n",
		"old/shapes/shapes.aster":      "fn nothing() {}\n",
	})
	want := []string{
		"trait pub trait Area", "method fn area(self) -> i32",
		"enum pub enum Shade", "variant Light", "variant Dark(i32)",
		"struct pub struct Point", "field pub x: i32",
		"method pub fn new(x: i32) -> Point", "method pub fn x(self) -> i32", "method fn area(self) -> i32",
		"function pub fn total<T: Area>(t: T) -> i32",
	}
	for _, path := range []string{"lib/shapes", filepath.Join(root, "lib/shapes")} {
		name, exported, _, err := ix.Exports(path)
		if err != nil || name != "lib/shapes" {
			t.Fatalf("%s: %q, %v", path, name, err)
		}
		var got []string
		for _, s := range exported {
			got = append(got, string(s.Kind)+" "+s.Signature)
		}
		equal(t, path, got, want)
	}
	if _, exported, _, err := ix.Exports("old/shapes"); err != nil || exported != nil {
		t.Errorf("old/shapes: %q, %v", names(exported), err)
	}
	var failure *Failure
	if _, _, _, err := ix.Exports("shapes"); !errors.As(err, &failure) || failure.Code != diag.AmbiguousName || !strings.Contains(failure.Text, "old/shapes") {
		t.Errorf("shapes: %v", err)
	}
	if _, _, _, err := ix.Exports("std/nothing"); !errors.As(err, &failure) || failure.Code != diag.Import {
		t.Errorf("std/nothing: %v", err)
	}
	// Nothing here imports it.
	if name, exported, _, err := ix.Exports("std/sha256"); err != nil || name != "std/sha256" || !slices.Contains(names(exported), "std/sha256.hex") {
		t.Errorf("std/sha256: %q, %q, %v", name, names(exported), err)
	}
	if found, _ := ix.Symbols("std/json.nothing"); found != nil {
		t.Errorf("std/json.nothing: %q", names(found))
	}
}

// Files with a main of their own are programs of their own.
func TestDirectoryOfPrograms(t *testing.T) {
	ix, root := checked(t, map[string]string{
		"demos/one.aster": "fn help() {}\nfn main() { help() }\n",
		"demos/two.aster": "fn help() {}\nfn main() { help() }\n",
	})
	found, _ := ix.Symbols("help")
	equal(t, "help", names(found), []string{"demos/one.help", "demos/two.help"})
	equal(t, "two", references(t, ix, root, "demos/two.help"), []string{"demos/two.aster:2:13"})
}

func TestPackagesWithErrors(t *testing.T) {
	ix, root := index(t, map[string]string{
		"a/a.aster":   "pub fn wrong() -> i32 { return \"\" }\npub fn right() -> i32 { return 1 }\nfn own() -> i32 { return right() }\n",
		"b/b.aster":   "import \"a\"\nfn main() { _ = a.right() }\n",
		"c/c.aster":   "import \"b\"\nfn main() {}\n",
		"ok/ok.aster": "pub fn fine() {}\nfn main() { fine() }\n",
		"no/no.aster": "import \"nowhere\"\npub fn lost() {}\n",
		"sx/sx.aster": "pub fn half() {}\nfn main() { half( }\n",
	})
	_, uses, unchecked, err := ix.References("right")
	if err != nil || len(uses) != 1 || at(root, uses[0].At) != "a/a.aster:3:26" {
		t.Errorf("right: %v, %v", uses, err)
	}
	if len(unchecked.Errors) != 1 || unchecked.Errors[0].Code != diag.TypeMismatch {
		t.Errorf("errors: %+v", unchecked.Errors)
	}
	equal(t, "not checked", unchecked.Packages, []string{"b"})

	// What does not have the name does not matter for it.
	if _, uses, unchecked, err := ix.References("fine"); err != nil || len(uses) != 1 || unchecked.Errors != nil || unchecked.Packages != nil {
		t.Errorf("fine: %v, %+v, %v", uses, unchecked, err)
	}
	for _, name := range []string{"lost", "half"} {
		found, unchecked := ix.Symbols(name)
		if len(found) != 1 || len(unchecked.Errors) < 3 {
			t.Errorf("%s: %q, %+v", name, names(found), unchecked.Errors)
		}
	}
}

func TestSameNamedReceivers(t *testing.T) {
	ix, root := checked(t, map[string]string{
		"a/a.aster": "pub struct Job { pub n: i32 }\n",
		"b/b.aster": "pub struct Job { pub n: i32 }\n",
		"app/main.aster": `import "std/fs"
import "a"
import "b"
pub trait Run { fn run(self) }
impl Run for a.Job { fn run(self) { _ = fs.remove("x") } }
impl Run for b.Job { fn run(self) { _ = self.n } }
fn first() { let job = a.Job { n: 1 }; job.run() }
fn second() { let job = b.Job { n: 1 }; job.run() }
`,
		"client/main.aster": `import "app"
import "b"
fn main() {
    let job = b.Job { n: 1 }
    job.run()
}
`,
	})
	const first = "app.a.Job.Run.run"
	const second = "app.b.Job.Run.run"
	equal(t, first, references(t, ix, root, first), []string{"app/main.aster:7:44"})
	equal(t, second, references(t, ix, root, second), []string{"app/main.aster:8:45", "client/main.aster:5:9"})
	equal(t, "app.first", capabilities(t, ix, "app.first"), []string{"std/fs: app.first > " + first + " > std/fs.remove"})
	equal(t, "app.second", capabilities(t, ix, "app.second"), nil)
}

func TestSameNamedTraits(t *testing.T) {
	ix, _ := checked(t, map[string]string{
		"a/a.aster": "pub trait Run { fn run(self) }\n",
		"b/b.aster": "pub trait Run { fn run(self) }\n",
		"app/main.aster": `import "a"
import "b"
struct Job { n: i32 }
impl a.Run for Job { fn run(self) { _ = self.n } }
impl b.Run for Job { fn run(self) { _ = self.n } }
`,
	})
	_, _, _, err := ix.References("app.Job.run")
	var failure *Failure
	if !errors.As(err, &failure) || failure.Code != diag.AmbiguousName {
		t.Fatalf("app.Job.run: %v", err)
	}
	want := []string{"app.Job.a.Run.run", "app.Job.b.Run.run"}
	equal(t, "candidates", names(failure.Candidates), want)
	for _, name := range want {
		found, _ := ix.Symbols(name)
		equal(t, name, names(found), []string{name})
	}
}

func TestExportsScopedInTreeDependency(t *testing.T) {
	ix, root := checked(t, map[string]string{
		"aster.pkg":      "[deps]\n\"@test/dep\" = { path = \"dep\" }\n",
		"dep/dep.aster":  "pub fn greeting() {}\n",
		"app/main.aster": "fn main() {}\n",
	})
	name, exported, _, err := ix.Exports("@test/dep")
	if err != nil || name != "@test/dep" {
		t.Fatalf("@test/dep: %q, %v", name, err)
	}
	equal(t, "scoped exports", names(exported), []string{"@test/dep.greeting"})
	name, exported, _, err = ix.Exports(filepath.Join(root, "dep"))
	if err != nil || name != "dep" {
		t.Fatalf("dep: %q, %v", name, err)
	}
	equal(t, "directory exports", names(exported), []string{"dep.greeting"})
}

// The method that the compiler writes for an impl names the fields of the type, but is not in the text.
func TestWrittenMethodIsNotShown(t *testing.T) {
	ix, root := checked(t, map[string]string{"app/main.aster": `import "std/core"
struct Conf { host: str }
impl core.Decode for Conf {}
fn main() { _ = Conf { host: "a" }.host }
`})
	equal(t, "host", references(t, ix, root, "Conf.host"), []string{"app/main.aster:4:24", "app/main.aster:4:36"})
	if found, _ := ix.Symbols("Conf.decode"); found != nil {
		t.Errorf("found %q", names(found))
	}
}
