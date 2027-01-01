package driver

import (
	"bytes"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
)

// repositoryTree reads the std/ and runtime/ of this repository.
func repositoryTree(t *testing.T) sourceTree {
	t.Helper()
	tree, err := readSourceTree(os.DirFS("../.."))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"std/core/core.aster", "std/io/io.aster", "runtime/runtime.h", "runtime/core.c"} {
		if tree[want] == nil {
			t.Fatalf("%s is missing", want)
		}
	}
	return tree
}

func storeTree(parent string, tree sourceTree) (string, error) {
	return storeSourceTree(parent, tree.hash(), func() (sourceTree, error) { return tree, nil })
}

func TestSourceTreeHashFollowsContents(t *testing.T) {
	hash := func(fsys fs.FS) string {
		t.Helper()
		h, err := hashSourceTree(fsys)
		if err != nil {
			t.Fatal(err)
		}
		if len(h) != 16 {
			t.Fatalf("hash %q is not 16 characters", h)
		}
		return h
	}
	a := fstest.MapFS{"std/a.aster": {Data: []byte("x")}, "runtime/runtime.h": {Data: []byte("y")}}
	same := fstest.MapFS{"runtime/runtime.h": {Data: []byte("y")}, "std/a.aster": {Data: []byte("x")}}
	edited := fstest.MapFS{"std/a.aster": {Data: []byte("x2")}, "runtime/runtime.h": {Data: []byte("y")}}
	renamed := fstest.MapFS{"std/b.aster": {Data: []byte("x")}, "runtime/runtime.h": {Data: []byte("y")}}
	if hash(a) != hash(same) {
		t.Error("the same files hash differently")
	}
	if hash(a) == hash(edited) {
		t.Error("an edited file does not change the hash")
	}
	if hash(a) == hash(renamed) {
		t.Error("a renamed file does not change the hash")
	}
}

// A std/ and runtime/ are the same tree whatever editors and file managers leave in them, and whether their files are
// symbolic links or not.
func TestSourceTreeLeavesOutHiddenFiles(t *testing.T) {
	want := repositoryTree(t).hash()
	stdDir, err := filepath.Abs("../../std")
	if err != nil {
		t.Fatal(err)
	}
	runtimeDir := filepath.Join(t.TempDir(), "other name")
	if err := os.CopyFS(runtimeDir, os.DirFS("../../runtime")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(runtimeDir, ".DS_Store"), []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("nowhere", filepath.Join(runtimeDir, ".#runtime.h")); err != nil {
		t.Fatal(err)
	}
	linked := t.TempDir()
	packages, err := os.ReadDir(stdDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range packages {
		if err := os.Symlink(filepath.Join(stdDir, p.Name()), filepath.Join(linked, p.Name())); err != nil {
			t.Fatal(err)
		}
	}
	for _, std := range []string{stdDir, linked} {
		tree, err := readSourceTree(toolchainDirs{"std": std, "runtime": runtimeDir})
		if err != nil {
			t.Fatal(err)
		}
		if got := tree.hash(); got != want {
			t.Errorf("%s has hash %s, want %s", std, got, want)
		}
	}
}

// Processes that store the same tree at the same time all get a complete copy, and leave nothing else behind. Goroutines stand in
// for processes. Both the first copy and concurrent repair must be safe.
func TestStoreSourceTreeConcurrently(t *testing.T) {
	parent := filepath.Join(t.TempDir(), "cache", "toolchain")
	tree := repositoryTree(t)
	testConcurrentStore(t, parent, tree)
	if err := os.Truncate(filepath.Join(parent, tree.hash(), "std", "io", "io.aster"), 0); err != nil {
		t.Fatal(err)
	}
	testConcurrentStore(t, parent, tree)
}

func testConcurrentStore(t *testing.T, parent string, tree sourceTree) {
	t.Helper()
	want := tree.hash()
	const n = 16
	dirs := make([]string, n)
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			dirs[i], errs[i] = storeTree(parent, tree)
			if errs[i] == nil {
				got, err := hashSourceTree(os.DirFS(dirs[i]))
				if got != want || err != nil {
					errs[i] = fmt.Errorf("stored tree has hash %q, want %q (%v)", got, want, err)
				}
			}
		}()
	}
	wg.Wait()
	for i := range n {
		if errs[i] != nil {
			t.Fatalf("store %d: %v", i, errs[i])
		}
		if dirs[i] != dirs[0] {
			t.Fatalf("store %d gave %s, store 0 gave %s", i, dirs[i], dirs[0])
		}
	}
	entries, err := os.ReadDir(parent)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		var names []string
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Fatalf("want only the stored tree in %s, found %v", parent, names)
	}
	checkStored(t, dirs[0], tree)
}

// checkStored checks that dir holds every file of the tree, unchanged.
func checkStored(t *testing.T, dir string, tree sourceTree) {
	t.Helper()
	for f, want := range tree {
		got, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(f)))
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, want) {
			t.Fatalf("the stored %s differs", f)
		}
	}
}

// A long-running language server must recover when the cache is damaged or cleared between builds.
func TestStoreSourceTreeRepairs(t *testing.T) {
	cache, tree := t.TempDir(), repositoryTree(t)
	parent := filepath.Join(cache, "toolchain")
	dir, err := storeTree(parent, tree)
	if err != nil {
		t.Fatal(err)
	}
	checkStored(t, dir, tree)
	before, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := storeTree(parent, tree); err != nil {
		t.Fatal(err)
	}
	if after, err := os.Stat(dir); err != nil || !os.SameFile(before, after) {
		t.Fatal("a healthy copy was replaced")
	}

	ioFile := filepath.Join(dir, "std", "io", "io.aster")
	for _, tc := range []struct {
		name   string
		damage func() error
	}{
		{"missing file", func() error { return os.Remove(ioFile) }},
		{"truncated file", func() error { return os.Truncate(ioFile, 0) }},
		{"cleared cache", func() error { return os.RemoveAll(cache) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.damage(); err != nil {
				t.Fatal(err)
			}
			if again, err := storeTree(parent, tree); err != nil || again != dir {
				t.Fatalf("after %s: %s, %v", tc.name, again, err)
			}
			checkStored(t, dir, tree)
			if entries, err := os.ReadDir(parent); err != nil || len(entries) != 1 {
				t.Fatalf("want only the repaired copy, got %v, %v", entries, err)
			}
		})
	}
}

// When the cache cannot be written, the error names the folder and ASTER_CACHE_DIR, and is not "package not found".
func TestUnwritableCache(t *testing.T) {
	checkout, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("ASTER_HOME", checkout)
	work := t.TempDir()
	t.Chdir(work)
	src := filepath.Join(work, "main.aster")
	if err := os.WriteFile(src, []byte("import \"std/io\"\nfn main() -> i32 { io.println(1)\n return 0 }\n"), 0644); err != nil {
		t.Fatal(err)
	}

	check := func(t *testing.T, cache string) {
		t.Helper()
		_, err := BuildFile(src, Options{GlobalCacheDir: cache, Output: filepath.Join(work, "app")})
		if err == nil {
			t.Fatal("the build succeeded")
		}
		msg := err.Error()
		if !strings.Contains(msg, "the cache in "+cache) || !strings.Contains(msg, "ASTER_CACHE_DIR") {
			t.Fatalf("the error does not name the cache and ASTER_CACHE_DIR:\n%s", msg)
		}
		if strings.Contains(msg, "not found") {
			t.Fatalf("the error is about a missing package:\n%s", msg)
		}
	}

	// A path below a file cannot be created by anyone, root included.
	t.Run("below a file", func(t *testing.T) {
		file := filepath.Join(t.TempDir(), "file")
		if err := os.WriteFile(file, nil, 0644); err != nil {
			t.Fatal(err)
		}
		check(t, filepath.Join(file, "cache"))
	})
	t.Run("read-only folder", func(t *testing.T) {
		if runtime.GOOS == "windows" || os.Geteuid() == 0 {
			t.Skip("root, or Windows, can write to a read-only folder")
		}
		ro := t.TempDir()
		if err := os.Chmod(ro, 0555); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.Chmod(ro, 0755) })
		check(t, ro)
	})
}
