package driver_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"aster-lang/internal/driver"
)

const platform = runtime.GOOS + "-" + runtime.GOARCH

// buildArchive writes the static library lib<name>.a, made of the C source body, into dir.
func buildArchive(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	src, obj := filepath.Join(t.TempDir(), "lib.c"), filepath.Join(t.TempDir(), "lib.o")
	if err := os.WriteFile(src, []byte(body), 0644); err != nil {
		t.Fatal(err)
	}
	if err := driver.CompileToObject(driver.ResolveCC(""), src, nil, nil, obj, false); err != nil {
		t.Fatal(err)
	}
	lib := filepath.Join(dir, "lib"+name+".a")
	if err := os.RemoveAll(lib); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("ar", "rcs", lib, obj).CombinedOutput(); err != nil {
		t.Fatalf("ar: %v\n%s", err, out)
	}
}

// bundleProject returns a project whose dependency @acme/<name> comes with a library that was built for this platform.
func bundleProject(t *testing.T, name string) string {
	t.Helper()
	root := writeProject(t, map[string]string{
		"aster.pkg":                       "[allow]\n\"@acme/" + name + "\" = [\"unsafe\"]\n[deps]\n\"@acme/" + name + "\" = { path = \"deps/" + name + "\" }\n",
		"deps/" + name + "/aster.pkg":     `link = [{ name = "greet", path = "native" }]`,
		"deps/" + name + "/greet.h":       "int greet_add(int a, int b);\n",
		"deps/" + name + "/" + "it.aster": "extern \"C\" fn greet_add(a: i32, b: i32) -> i32\npub fn add(a: i32, b: i32) -> i32 { unsafe { return greet_add(a, b) } }\n",
		"app/main.aster":                  "import \"std/io\"\nimport \"@acme/" + name + "\"\nfn main() -> i32 {\n    io.println(" + name + ".add(40, 2))\n    return 0\n}\n",
	})
	buildArchive(t, filepath.Join(root, "deps", name, "native", platform), "greet", "int greet_add(int a, int b) { return a + b; }\n")
	return root
}

// A program with a library from a package is linked again only when that library changes.
func TestBundledLibrary(t *testing.T) {
	installed := t.TempDir()
	if err := os.WriteFile(filepath.Join(installed, "greet.h"), []byte("#error the package comes with its own header\n"), 0644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("C_INCLUDE_PATH", installed)
	root := bundleProject(t, "one")
	opts := packageOptions(t)
	opts.GlobalCacheDir = t.TempDir()
	opts.Output = filepath.Join(t.TempDir(), "app")
	steps := []struct {
		body, want string
		linked     bool
	}{
		{"", "42\n", true},
		{"", "42\n", false},
		{"int greet_add(int a, int b) { return a * b + 1000; }\n", "1080\n", true},
	}
	for i, step := range steps {
		if step.body != "" {
			buildArchive(t, filepath.Join(root, "deps", "one", "native", platform), "greet", step.body)
		}
		rep, err := driver.BuildProject(root, "app", opts)
		if err != nil {
			t.Fatalf("step %d: %v", i, err)
		}
		if out, err := exec.Command(opts.Output).CombinedOutput(); err != nil || string(out) != step.want {
			t.Fatalf("step %d: got %q, %v, want %q", i, out, err, step.want)
		}
		if rep.Linked != step.linked {
			t.Fatalf("step %d: linked = %v, want %v", i, rep.Linked, step.linked)
		}
	}
}

// One manifest links the C++ runtime on every platform, though its name differs.
func TestBundledCppLibrary(t *testing.T) {
	cxx, err := exec.LookPath("c++")
	if err != nil {
		t.Skip("no C++ compiler")
	}
	root := bundleProject(t, "one")
	dep := filepath.Join(root, "deps", "one")
	src, obj := filepath.Join(t.TempDir(), "lib.cc"), filepath.Join(t.TempDir(), "lib.o")
	body := "#include <string>\nextern \"C\" int greet_add(int a, int b) { return (int)(std::string(a, 'a') + std::string(b, 'b')).size(); }\n"
	for file, text := range map[string]string{
		src:                             body,
		filepath.Join(dep, "aster.pkg"): `link = [{ name = "greet", path = "native" }, "c++"]`,
	} {
		if err := os.WriteFile(file, []byte(text), 0644); err != nil {
			t.Fatal(err)
		}
	}
	lib := filepath.Join(dep, "native", platform, "libgreet.a")
	if err := os.Remove(lib); err != nil {
		t.Fatal(err)
	}
	for _, cmd := range [][]string{{cxx, "-c", src, "-o", obj}, {"ar", "rcs", lib, obj}} {
		if out, err := exec.Command(cmd[0], cmd[1:]...).CombinedOutput(); err != nil {
			t.Fatalf("%v: %v\n%s", cmd, err, out)
		}
	}
	if out := buildAndRunLinked(t, root); out != "42\n" {
		t.Fatalf("got %q, want 42", out)
	}
}

func TestBundledLibraryErrors(t *testing.T) {
	build := func(root string) error {
		opts := packageOptions(t)
		opts.GlobalCacheDir = t.TempDir()
		opts.Output = filepath.Join(t.TempDir(), "app")
		_, err := driver.BuildProject(root, "app", opts)
		return err
	}
	want := func(err error, text string) {
		t.Helper()
		if err == nil || !strings.Contains(err.Error(), text) {
			t.Fatalf("want an error with %q, got %v", text, err)
		}
	}

	root := bundleProject(t, "one")
	native := filepath.Join(root, "deps", "one", "native")
	if err := os.Rename(filepath.Join(native, platform), filepath.Join(native, "plan9-mips")); err != nil {
		t.Fatal(err)
	}
	want(build(root), "ready-built for plan9-mips, but not for "+platform)
	if err := os.RemoveAll(native); err != nil {
		t.Fatal(err)
	}
	want(build(root), "should come with the package, but there is no")

	// Nobody can read what a library's machine code does, so the error says that there is some.
	root = bundleProject(t, "one")
	manifest := filepath.Join(root, "aster.pkg")
	text, err := os.ReadFile(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manifest, []byte(strings.Replace(string(text), `["unsafe"]`, "[]", 1)), 0644); err != nil {
		t.Fatal(err)
	}
	want(build(root), `contains the ready-built library "greet"`)

	// Two packages that each bring a library of one name would share whichever the linker saw first.
	root = bundleProject(t, "one")
	if err := os.CopyFS(filepath.Join(root, "deps", "two"), os.DirFS(filepath.Join(bundleProject(t, "two"), "deps", "two"))); err != nil {
		t.Fatal(err)
	}
	for file, text := range map[string]string{
		"aster.pkg":      "[allow]\n\"@acme/one\" = [\"unsafe\"]\n\"@acme/two\" = [\"unsafe\"]\n[deps]\n\"@acme/one\" = { path = \"deps/one\" }\n\"@acme/two\" = { path = \"deps/two\" }\n",
		"app/main.aster": "import \"@acme/one\"\nimport \"@acme/two\"\nfn main() -> i32 { return one.add(1, 2) - two.add(1, 2) }\n",
	} {
		if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(file)), []byte(text), 0644); err != nil {
			t.Fatal(err)
		}
	}
	want(build(root), "a program can only have one")
}
