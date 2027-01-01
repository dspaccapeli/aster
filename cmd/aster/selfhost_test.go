package main

import (
	"bytes"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// selfhostCheckout copies what selfhost/build.sh needs of this repository, so that a test can edit it.
func selfhostCheckout(t *testing.T) string {
	t.Helper()
	checkout := filepath.Join(t.TempDir(), "a checkout")
	for _, dir := range []string{"std", "runtime", "selfhost", "cmd/aster/templates"} {
		if err := os.CopyFS(filepath.Join(checkout, dir), os.DirFS(filepath.Join("..", "..", dir))); err != nil {
			t.Fatal(err)
		}
	}
	// Those of a build in this repository.
	if err := os.RemoveAll(filepath.Join(checkout, "selfhost", ".aster-cache")); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(checkout, "selfhost", "embedded", "files.c")); err != nil {
		t.Fatal(err)
	}
	return checkout
}

// buildUnpack builds selfhost/unpack of the checkout with the compiler bin, and returns the program, alone in a folder.
func buildUnpack(t *testing.T, bin, checkout, cache string) string {
	t.Helper()
	program := filepath.Join(t.TempDir(), "unpack")
	cmd := asterCmd("/bin/sh", t.TempDir(), cache, filepath.Join(checkout, "selfhost", "build.sh"), "unpack", program)
	// The std of the compiler that builds is another one, and broken. It must not be used.
	old := t.TempDir()
	writeFile(t, filepath.Join(old, "std", "core", "core.aster"), "not Aster")
	writeFile(t, filepath.Join(old, "runtime", "runtime.h"), "not C")
	cmd.Env = append(cmd.Env, "ASTER="+bin, "ASTER_HOME="+old)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build.sh: %v\n%s", err, out)
	}
	return program
}

// unpackInto runs the program in an empty folder and returns where it says that it put std/ and runtime/.
func unpackInto(t *testing.T, program, parent string) string {
	t.Helper()
	cmd := exec.Command(program, parent)
	cmd.Dir = t.TempDir()
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("unpack: %v\n%s", err, out)
	}
	return strings.TrimSpace(string(out))
}

func readFiles(t *testing.T, root string) map[string][]byte {
	t.Helper()
	files := map[string][]byte{}
	err := fs.WalkDir(os.DirFS(root), ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		files[path], err = os.ReadFile(filepath.Join(root, path))
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

// A program written in Aster carries std/ and runtime/ without go:embed. It unpacks the same files as this compiler, under
// the same name, and carries those of the checkout it was built in.
func TestSelfhostEmbedsToolchain(t *testing.T) {
	needCC(t)
	bin, checkout, cache := standaloneAster(t), selfhostCheckout(t), t.TempDir()
	first := buildUnpack(t, bin, checkout, cache)

	edited := filepath.Join(checkout, "std", "json", "json.aster")
	text, err := os.ReadFile(edited)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, edited, string(text)+"// An edit.\n")
	writeFile(t, filepath.Join(checkout, "std", "json", "empty.c"), "")
	writeFile(t, filepath.Join(checkout, "std", "json", ".hidden"), "x")
	writeFile(t, filepath.Join(checkout, "std", "_old", "old.aster"), "x")
	second := buildUnpack(t, bin, checkout, cache)

	// The programs have to work without the checkout.
	if err := os.RemoveAll(checkout); err != nil {
		t.Fatal(err)
	}

	goCache := t.TempDir()
	out, err := asterCmd(bin, t.TempDir(), goCache, "env").Output()
	if err != nil {
		t.Fatalf("aster env: %v\n%s", err, out)
	}
	unpacked, err := filepath.Glob(filepath.Join(goCache, "toolchain", "*"))
	if err != nil || len(unpacked) != 1 {
		t.Fatalf("want one toolchain that aster unpacked, got %v, %v", unpacked, err)
	}
	want := readFiles(t, unpacked[0])

	parent := filepath.Join(t.TempDir(), "new", "toolchain")
	compare := func(dir string) {
		t.Helper()
		got := readFiles(t, dir)
		for name, data := range want {
			if !bytes.Equal(got[name], data) {
				t.Errorf("%s: %s differs", dir, name)
			}
		}
		for name := range got {
			if _, ok := want[name]; !ok {
				t.Errorf("%s: %s should not be there", dir, name)
			}
		}
	}
	dir := unpackInto(t, first, parent)
	if filepath.Base(dir) != filepath.Base(unpacked[0]) {
		t.Errorf("unpacked to %s, but aster to %s", dir, unpacked[0])
	}
	compare(dir)

	want["std/json/json.aster"] = append(text, "// An edit.\n"...)
	want["std/json/empty.c"] = nil
	dir2 := unpackInto(t, second, parent)
	if dir2 == dir {
		t.Error("an edit to std does not change the hash")
	}
	compare(dir2)
}

// The tests that the packages of selfhost/ have themselves.
func TestSelfhostPackages(t *testing.T) {
	needCC(t)
	dir := filepath.Join(selfhostCheckout(t), "selfhost")
	if out, err := asterCmd(standaloneAster(t), dir, t.TempDir(), "test", "./...").CombinedOutput(); err != nil {
		t.Fatalf("aster test: %v\n%s", err, out)
	}
	if out, err := asterCmd(standaloneAster(t), dir, t.TempDir(), "fmt", "--check", "./...").CombinedOutput(); err != nil {
		t.Fatalf("aster fmt: %v\n%s", err, out)
	}
}
