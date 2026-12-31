package driver_test

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"aster-lang/internal/diag"
	"aster-lang/internal/driver"
)

// checkedPackages gives the diagnostics as "file:line code", with files relative to root, and the packages not checked.
func checkedPackages(t *testing.T, root, target string, tests bool) (diags, notChecked []string) {
	t.Helper()
	before := countFiles(t, root)
	sum, err := driver.CheckPackages(target, driver.CheckOptions{Build: packageOptions(t), Tests: tests})
	if err != nil {
		t.Fatal(err)
	}
	if after := countFiles(t, root); after != before {
		t.Errorf("check left %d new files", after-before)
	}
	rel := func(file string) string {
		r, err := filepath.Rel(root, file)
		if err != nil {
			t.Fatal(err)
		}
		return filepath.ToSlash(r)
	}
	for _, m := range sum.Diagnostics {
		at := "-"
		if m.Range != nil {
			at = fmt.Sprintf("%s:%d", rel(m.File), m.Start.Line)
		}
		diags = append(diags, at+" "+string(m.Code))
	}
	for _, dir := range sum.NotChecked {
		notChecked = append(notChecked, rel(dir))
	}
	if ok := len(notChecked) == 0 && !slices.ContainsFunc(sum.Diagnostics, func(m diag.Message) bool { return m.Severity == "error" }); sum.OK() != ok {
		t.Errorf("OK() = %v with %v, not checked: %v", sum.OK(), diags, notChecked)
	}
	return diags, notChecked
}

func TestCheckPackages(t *testing.T) {
	const (
		lib    = "pub fn one() -> i32 { return 1 }\n"
		useLib = "import \"lib\"\nfn main() -> i32 { return lib.one() }\n"
		broken = lib + "fn bad() -> i32 { return nope }\n"
	)
	for _, tc := range []struct {
		name       string
		files      map[string]string
		target     string // from the project, ./... if empty
		tests      bool
		diags      []string
		notChecked []string
	}{
		{name: "nothing wrong", files: map[string]string{"app/main.aster": useLib, "lib/lib.aster": lib}},
		{
			name: "every package, although one has errors",
			files: map[string]string{
				"app/main.aster": useLib, "lib/lib.aster": broken,
				"other/main.aster": "fn main() -> i32 { return true }\n", "warned/main.aster": "fn main() { let x = 1 }\n",
			},
			diags:      []string{"lib/lib.aster:2 undefined-name", "other/main.aster:1 type-mismatch", "warned/main.aster:1 unused-variable"},
			notChecked: []string{"app"},
		},
		{
			name: "a warning once, however many import the package",
			files: map[string]string{
				"a/main.aster": useLib, "b/main.aster": useLib,
				"lib/lib.aster": lib + "fn f() { let x = 1 }\n",
			},
			diags: []string{"lib/lib.aster:2 unused-variable"},
		},
		{
			// It is "util" on its own, and "deep/util" for the one that imports it.
			name: "a package below another, once",
			files: map[string]string{
				"aster.pkg":            "name = \"demo\"\n",
				"app/main.aster":       "import \"deep/util\"\nfn main() -> i32 { return util.one() }\n",
				"deep/util/util.aster": lib + "fn f() { let x = 1 }\n",
			},
			diags: []string{"deep/util/util.aster:2 unused-variable"},
		},
		{
			// Both import "part", and each means the one next to it.
			name: "one import path for two packages",
			files: map[string]string{
				"x/app/main.aster": "import \"part\"\nfn main() -> i32 { return part.x() }\n", "x/part/part.aster": "pub fn x() -> i32 { return 1 }\n",
				"y/app/main.aster": "import \"part\"\nfn main() -> i32 { return part.y() }\n", "y/part/part.aster": "pub fn y() -> i32 { return 1 }\n",
			},
		},
		{
			name: "an import that is not found",
			files: map[string]string{
				"app/main.aster": useLib, "lib/lib.aster": "import \"gone\"\n" + lib,
			},
			diags:      []string{"lib/lib.aster:1 import"},
			notChecked: []string{"app"},
		},
		{
			name: "an import cycle blocks its importers",
			files: map[string]string{
				"app/main.aster": "import \"a\"\nfn main() {}\n",
				"a/a.aster":      "import \"b\"\npub fn a() {}\n",
				"b/b.aster":      "import \"a\"\npub fn b() {}\n",
				"ok/ok.aster":    "fn f() { let x = 1 }\n",
			},
			diags:      []string{"ok/ok.aster:1 unused-variable", "- import", "- import"},
			notChecked: []string{"app"},
		},
		{
			name:  "an imported package with only test files",
			tests: true,
			files: map[string]string{
				"app/main.aster":       "import \"only\"\nfn main() {}\n",
				"only/only_test.aster": "@test\nfn works() {}\n",
			},
			diags:      []string{"- import"},
			notChecked: []string{"app"},
		},
		{
			name:  "other people's packages are left out",
			files: map[string]string{"app/main.aster": "fn main() {}\n", "vendor/@a/b/b.aster": "nonsense", ".hidden/x.aster": "nonsense"},
		},
		{
			name: "tests are left out",
			files: map[string]string{
				"lib/lib.aster": lib, "lib/lib_test.aster": "@test\nfn t() { nope() }\n", "only/only_test.aster": "@test\nfn t() { nope() }\n",
			},
		},
		{
			name:  "with tests",
			tests: true,
			files: map[string]string{
				"lib/lib.aster": lib, "lib/lib_test.aster": "@test\nfn t() { nope() }\n", "only/only_test.aster": "@test\nfn t() { nope() }\n",
			},
			diags: []string{"lib/lib_test.aster:2 undefined-name", "only/only_test.aster:2 undefined-name"},
		},
		{
			// `aster build` does not have what the tests declare.
			name:  "a package that needs its tests",
			tests: true,
			files: map[string]string{
				"lib/lib.aster": "pub fn one() -> i32 { return helper() }\n", "lib/lib_test.aster": "fn helper() -> i32 { return 1 }\n",
			},
			diags: []string{"lib/lib.aster:1 undefined-name"},
		},
		{
			name:   "one package with its tests",
			target: "lib",
			tests:  true,
			files: map[string]string{
				"app/main.aster": "nonsense", "lib/lib.aster": lib + "fn f() { let x = 1 }\n", "lib/lib_test.aster": "@test\nfn t() { nope() }\n",
			},
			diags: []string{"lib/lib.aster:2 unused-variable", "lib/lib_test.aster:2 undefined-name"},
		},
		{
			name:   "all below a directory",
			target: "in/...",
			files:  map[string]string{"in/a/a.aster": "fn main() { nope() }\n", "out/a.aster": "nonsense"},
			diags:  []string{"in/a/a.aster:1 undefined-name"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			root := writeProject(t, tc.files)
			target := filepath.Join(root, "...")
			if tc.target != "" {
				target = filepath.Join(root, filepath.FromSlash(tc.target))
			}
			diags, notChecked := checkedPackages(t, root, target, tc.tests)
			if !slices.Equal(diags, tc.diags) {
				t.Errorf("got  %q\nwant %q", diags, tc.diags)
			}
			if !slices.Equal(notChecked, tc.notChecked) {
				t.Errorf("not checked: got %q, want %q", notChecked, tc.notChecked)
			}
		})
	}
}

func TestCheckPackagesTarget(t *testing.T) {
	root := writeProject(t, map[string]string{"empty/readme.txt": "", "app/main.aster": "fn main() {}\n"})
	for target, want := range map[string]string{
		"empty/...":      "no .aster files found",
		"gone/...":       "no such file or directory",
		"app/main.aster": "is not a directory",
	} {
		if _, err := driver.CheckPackages(filepath.Join(root, filepath.FromSlash(target)), driver.CheckOptions{Build: packageOptions(t)}); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: got %v, want an error with %q", target, err, want)
		}
	}
}

// Programs that depend on codes need the same ones however a message is worded.
func TestDiagnosticCodes(t *testing.T) {
	t.Parallel()
	const box = "struct Box { v: i32 }\nimpl Drop for Box { fn drop(inout self) {} }\nfn eat(sink b: Box) {}\n"
	opts := packageOptions(t)
	for _, tc := range []struct {
		code diag.Code
		src  string
	}{
		{diag.Syntax, "fn main( {}"},
		{diag.Syntax, "fn main() { let s = \"no end }"},
		{diag.Type, "fn main() { break }"},
		{diag.UndefinedName, "fn main() { nope() }"},
		{diag.UndefinedName, "fn main() { let _: Nope = 1 }"},
		{diag.NotExported, "import \"std/io\"\nfn main() { io.nope() }"},
		{diag.NoSuchMember, "struct P { x: i32 }\nfn main() { let p = P { x: 1 }\n let _ = p.y }"},
		{diag.DuplicateName, "fn f() {}\nfn f() {}\nfn main() {}"},
		{diag.TypeMismatch, "fn main() { let _: i32 = true }"},
		{diag.ArgumentCount, "fn f(a: i32) {}\nfn main() { f() }"},
		{diag.ArgumentMode, "fn f(inout a: i32) {}\nfn main() { var x: i32 = 1\n f(x) }"},
		{diag.ArgumentMode, box + "fn main() { let b = Box { v: 1 }\n eat(b) }"},
		{diag.CannotInfer, "fn main() { let _ = Option.None }"},
		{diag.NotImplemented, "trait T { fn t(self) }\nfn f<A: T>(a: A) {}\nfn main() { f(1) }"},
		{diag.ImplMismatch, "trait T { fn t(self) }\nstruct S { x: i32 }\nimpl T for S {}\nfn main() {}"},
		{diag.Coherence, "import \"std/vec\"\nimpl vec.Vec<i32> { fn f(self) {} }\nfn main() {}"},
		{diag.NotSendable, "fn f(sink g: @sendable sink fn()) {}\nfn h(sink p: Ptr<i32>) { f([sink p] || { let _ = p }) }\nfn main() {}"},
		{diag.MissingField, "struct P { x: i32 }\nfn main() { let _ = P {} }"},
		{diag.MissingReturn, "fn f() -> i32 {}\nfn main() {}"},
		{diag.MissingCapture, "fn f(g: fn() -> i32) {}\nfn main() { let x: i32 = 1\n f(|| x) }"},
		{diag.UnusedResult, "fn f() -> Result<i32, str> { return Result.Ok(1) }\nfn main() { f() }"},
		{diag.NonExhaustiveMatch, "fn main() { match true { true => {} } }"},
		{diag.OutOfRange, "fn main() { let _: u8 = 300 }"},
		{diag.Immutable, "fn main() { let x = 1\n x = 2 }"},
		{diag.NeedsUnsafe, "unsafe fn f() {}\nfn main() { f() }"},
		{diag.UseAfterMove, box + "fn main() { let b = Box { v: 1 }\n eat(sink b)\n eat(sink b) }"},
		{diag.ConditionalMove, box + "fn f(c: bool) { let b = Box { v: 1 }\n if c { eat(sink b) } }\nfn main() {}"},
		{diag.MoveOutOfBorrow, box + "fn f(b: Box) { eat(sink b) }\nfn main() {}"},
		{diag.Aliasing, "fn f(inout a: i32, inout b: i32) {}\nfn main() { var x: i32 = 1\n f(inout x, inout x) }"},
		{diag.BorrowEscapes, "fn main() { let _ = [1, 2] }"},
		{diag.Import, "import \"gone\"\nfn main() {}"},
	} {
		err := driver.CheckFile(filepath.Join(writeProject(t, map[string]string{"p/main.aster": tc.src}), "p", "main.aster"), opts)
		if msgs := diag.ErrorMessages(err); len(msgs) == 0 || msgs[0].Code != tc.code || msgs[0].Range == nil {
			t.Errorf("%q: want a %s with a position, got %+v\n%v", tc.src, tc.code, msgs, err)
		}
	}
}

// docs/JSON.md lists every code, and no others.
func TestCodesAreDocumented(t *testing.T) {
	read := func(path string) string {
		data, err := os.ReadFile(filepath.Join("..", "..", filepath.FromSlash(path)))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	find := func(pattern, text string) (found []string) {
		for _, m := range regexp.MustCompile(pattern).FindAllStringSubmatch(text, -1) {
			found = append(found, m[1])
		}
		slices.Sort(found)
		return found
	}
	_, table, _ := strings.Cut(read("docs/JSON.md"), "| Code | Meaning |")
	table, _, _ = strings.Cut(table, "\n\n")
	documented := find("(?m)^\\| `([a-z-]+)` \\|", table)
	declared := find(`Code = "([a-z-]+)"`, read("internal/diag/code.go"))
	if len(declared) == 0 || !slices.Equal(documented, declared) {
		t.Errorf("docs/JSON.md has  %q\nthe compiler has  %q", documented, declared)
	}
}
