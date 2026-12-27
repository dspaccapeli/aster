package driver_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"aster-lang/internal/driver"
)

// writeProject creates files, given by path, under a new directory and returns it.
func writeProject(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for name, src := range files {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(src), 0644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func packageOptions(t *testing.T) driver.Options {
	t.Helper()
	dir := func(name string) string {
		abs, err := filepath.Abs(filepath.Join("..", "..", name))
		if err != nil {
			t.Fatal(err)
		}
		return abs
	}
	return driver.Options{StdDir: dir("std"), RuntimeDir: dir("runtime")}
}

func countFiles(t *testing.T, root string) int {
	t.Helper()
	n := 0
	if err := filepath.WalkDir(root, func(_ string, _ os.DirEntry, err error) error { n++; return err }); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestCheckExamplesAndStd(t *testing.T) {
	opts := packageOptions(t)
	root := filepath.Join("..", "..")
	var found int
	for _, pattern := range []string{"examples/*.aster", "examples/*/*.aster", "examples/*/*/*.aster", "std/*/*.aster"} {
		files, err := filepath.Glob(filepath.Join(root, filepath.FromSlash(pattern)))
		if err != nil {
			t.Fatal(err)
		}
		for _, file := range files {
			found++
			// A file of a package with several files is checked with the package, below, not on its own.
			if siblings, _ := filepath.Glob(filepath.Join(filepath.Dir(file), "*.aster")); len(siblings) == 1 || pattern == "examples/*.aster" {
				if err := driver.CheckFile(file, opts); err != nil {
					t.Errorf("check %s: %v", file, err)
				}
			}
			if pattern == "examples/*.aster" {
				continue // standalone programs, not a package
			}
			dir, err := filepath.Abs(filepath.Dir(file))
			if err != nil {
				t.Fatal(err)
			}
			if err := driver.CheckProject(filepath.Dir(dir), filepath.Base(dir), opts); err != nil {
				t.Errorf("check %s: %v", dir, err)
			}
		}
	}
	if found < 9 {
		t.Fatalf("only %d files found", found)
	}
}

// `aster check` reports what `aster build` does, for a directory and for a single file, and writes nothing.
func TestCheckMatchesBuild(t *testing.T) {
	const lib = "pub fn one() -> i32 { return 1 }\n"
	cases := []struct {
		name  string
		files map[string]string
		want  []string // in the error; empty if the program is valid
	}{
		{"valid", map[string]string{
			"app/main.aster": "import \"lib\"\nimport \"std/io\"\nfn main() -> i32 { io.println(\"\")\n return lib.one() - 1 }",
			"lib/lib.aster":  lib,
		}, nil},
		{"type error in an import", map[string]string{
			"app/main.aster": "import \"lib\"\nfn main() -> i32 { return lib.one() }",
			"lib/lib.aster":  lib + "fn bad() -> i32 { return nope }\n",
		}, []string{"lib.aster:2:26: error: undefined identifier \"nope\""}},
		{"borrow error in an import", map[string]string{
			"app/main.aster": "import \"lib\"\nfn main() -> i32 { return lib.one() }",
			"lib/lib.aster": lib + "struct R { id: i32 }\nimpl Drop for R { fn drop(inout self) {} }\nfn eat(sink r: R) {}\n" +
				"fn bad(sink r: R) { eat(sink r)\n eat(sink r) }\n",
		}, []string{"lib.aster:6:"}},
		{"misuse of an import", map[string]string{
			"app/main.aster": "import \"lib\"\nfn main() -> i32 { return lib.two() }",
			"lib/lib.aster":  lib,
		}, []string{"main.aster:2:", "two"}},
		{"missing import", map[string]string{
			"app/main.aster": "import \"std/io\"\nimport \"gone\"\nfn main() -> i32 { return 0 }",
		}, []string{"main.aster:2:8: error: package \"gone\" not found"}},
		{"import cycle", map[string]string{
			"app/main.aster": "import \"lib\"\nfn main() -> i32 { return 0 }",
			"lib/lib.aster":  "import \"app\"\n" + lib,
		}, []string{"import cycle detected: app -> lib -> app"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			root := writeProject(t, tc.files)
			opts := packageOptions(t)
			file := filepath.Join(root, "app", "main.aster")
			before := countFiles(t, root)
			checkDir, checkFile := driver.CheckProject(root, "app", opts), driver.CheckFile(file, opts)
			if after := countFiles(t, root); after != before {
				t.Errorf("check left %d new files", after-before)
			}
			opts.Output = filepath.Join(t.TempDir(), "out")
			_, buildDir := driver.BuildProject(root, "app", opts)
			_, buildFile := driver.BuildFile(file, opts)

			for what, pair := range map[string][2]error{"directory": {checkDir, buildDir}, "file": {checkFile, buildFile}} {
				check, build := pair[0], pair[1]
				if (check == nil) != (build == nil) || check != nil && check.Error() != build.Error() {
					t.Errorf("%s: check and build differ\ncheck: %v\nbuild: %v", what, check, build)
				}
				if (check == nil) != (len(tc.want) == 0) {
					t.Fatalf("%s: got error %v, want %q", what, check, tc.want)
				}
				for _, want := range tc.want {
					if !strings.Contains(check.Error(), want) {
						t.Errorf("%s: want an error containing %q, got:\n%v", what, want, check)
					}
				}
			}
		})
	}
}

func TestRunFileWithImports(t *testing.T) {
	root := writeProject(t, map[string]string{
		"app/main.aster":  "import \"lib\"\nfn main() -> i32 { return lib.seven() }",
		"app/other.aster": "this is not Aster", // a single file is built without its siblings
		"lib/lib.aster":   "pub fn seven() -> i32 { return 7 }",
	})
	code, err := driver.RunFile(filepath.Join(root, "app", "main.aster"), packageOptions(t))
	if err != nil || code != 7 {
		t.Fatalf("exit %d, error %v, want exit 7", code, err)
	}
}

func TestPositionsInMultiFilePackages(t *testing.T) {
	files := map[string]string{
		"app/a.aster": "fn main() -> i32 {\n    return helper(0)\n}",
		"app/b.aster": "import \"std/io\"\n\nfn helper(n: i32) -> i32 {\n    io.println(\"\")\n    return 1 / n\n}\n",
	}
	root := writeProject(t, files)
	opts := packageOptions(t)
	opts.Output = filepath.Join(t.TempDir(), "out")
	rep, err := driver.BuildProject(root, "app", opts)
	if err != nil {
		t.Fatal(err)
	}
	outBytes, runErr := exec.Command(rep.OutputBin).CombinedOutput()
	out := string(outBytes)
	if runErr == nil || !strings.Contains(out, "b.aster:5: division by zero") {
		t.Errorf("err=%v, want a panic at b.aster:5, got:\n%s", runErr, out)
	}

	files["app/b.aster"] = strings.Replace(files["app/b.aster"], "1 / n", "nope", 1)
	err = driver.CheckProject(writeProject(t, files), "app", opts)
	want := "b.aster:5:12: error: undefined identifier \"nope\"\n 5 |     return nope\n"
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("want %q, got:\n%v", want, err)
	}
}

func TestFileOfAPackageSuggestsTheDirectory(t *testing.T) {
	t.Parallel()
	root := writeProject(t, map[string]string{
		"app/a.aster": "fn main() -> i32 { return helper() }",
		"app/b.aster": "const ANSWER: i32 = 42\nstruct Point { x: i32 }\ntrait Greet { fn hi(self) -> i32 }\nfn helper() -> i32 { return 0 }\n",
		"app/c.aster": "fn c() -> i32 { return nowhere() }",
		"app/d.aster": "fn main() -> i32 { let p = Point { x: ANSWER }\n return p.x }",
		"app/e.aster": "struct Box { v: i32 }\nimpl Greet for Box { fn hi(self) -> i32 { return self.v } }\nfn main() -> i32 { return 0 }",
		"app/f.aster": "impl Point { fn get(self) -> i32 { return self.x } }\nfn main() -> i32 { return 0 }",
		"app/g.aster": "fn use_greet<T: Greet>(x: T) -> i32 { return 0 }\nfn main() -> i32 { return 0 }",
	})
	opts := packageOptions(t)
	for _, tc := range []struct {
		file, wantName string
	}{
		{"a.aster", "helper"},
		{"d.aster", "Point"},
		{"e.aster", "Greet"},
		{"f.aster", "Point"},
		{"g.aster", "Greet"},
	} {
		err := driver.CheckFile(filepath.Join(root, "app", tc.file), opts)
		wantNote := `note: "` + tc.wantName + `" is declared in`
		if err == nil || !strings.Contains(err.Error(), wantNote) || !strings.Contains(err.Error(), "b.aster") {
			t.Errorf("%s: want %q mentioning b.aster, got: %v", tc.file, wantNote, err)
		}
	}
	err := driver.CheckFile(filepath.Join(root, "app", "c.aster"), opts)
	if err == nil || strings.Contains(err.Error(), "note:") {
		t.Errorf("want an error without a note, got: %v", err)
	}
}
