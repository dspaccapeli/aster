package driver

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"testing/fstest"

	aster "aster-lang"
)

// The binary carries every file of std/ and runtime/, as they are in the repository.
func TestEmbeddedToolchainMatchesRepository(t *testing.T) {
	files, err := embeddedFiles(aster.Toolchain)
	if err != nil {
		t.Fatal(err)
	}
	embedded := map[string]bool{}
	for _, f := range files {
		embedded[f] = true
	}
	for _, want := range []string{"std/core/core.aster", "std/io/io.aster", "std/vec/vec.aster", "runtime/runtime.h", "runtime/core.c"} {
		if !embedded[want] {
			t.Errorf("%s is not embedded", want)
		}
	}
	for _, dir := range []string{"std", "runtime"} {
		err := filepath.WalkDir(filepath.Join("..", "..", dir), func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			rel, err := filepath.Rel(filepath.Join("..", ".."), path)
			if err != nil {
				return err
			}
			name := filepath.ToSlash(rel)
			onDisk, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			inBinary, err := fs.ReadFile(aster.Toolchain, name)
			if err != nil {
				t.Errorf("%s is not embedded", name)
				return nil
			}
			if !bytes.Equal(onDisk, inBinary) {
				t.Errorf("the embedded %s differs from the file", name)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestEmbeddedHashFollowsContents(t *testing.T) {
	hash := func(fsys fs.FS) string {
		t.Helper()
		h, err := embeddedHash(fsys)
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

// Processes that unpack at the same time all get a complete copy, and leave nothing else behind. Goroutines stand in
// for processes: unpackToolchain shares no state between calls.
func TestUnpackToolchainConcurrently(t *testing.T) {
	parent := filepath.Join(t.TempDir(), "cache", "toolchain")
	const n = 16
	dirs := make([]string, n)
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			dirs[i], errs[i] = unpackToolchain(aster.Toolchain, parent)
		}()
	}
	wg.Wait()
	for i := range n {
		if errs[i] != nil {
			t.Fatalf("unpack %d: %v", i, errs[i])
		}
		if dirs[i] != dirs[0] {
			t.Fatalf("unpack %d gave %s, unpack 0 gave %s", i, dirs[i], dirs[0])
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
		t.Fatalf("want only the unpacked toolchain in %s, found %v", parent, names)
	}
	checkUnpacked(t, dirs[0])
}

// checkUnpacked checks that dir holds every embedded file, unchanged.
func checkUnpacked(t *testing.T, dir string) {
	t.Helper()
	files, err := embeddedFiles(aster.Toolchain)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		want, _ := fs.ReadFile(aster.Toolchain, f)
		got, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(f)))
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, want) {
			t.Fatalf("unpacked %s differs from the embedded one", f)
		}
	}
}

// A copy that lost a file is unpacked again.
func TestUnpackToolchainRepairsIncompleteCopy(t *testing.T) {
	parent := t.TempDir()
	dir, err := unpackToolchain(aster.Toolchain, parent)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, "std", "io", "io.aster")); err != nil {
		t.Fatal(err)
	}
	again, err := unpackToolchain(aster.Toolchain, parent)
	if err != nil {
		t.Fatal(err)
	}
	if again != dir {
		t.Fatalf("got %s, then %s", dir, again)
	}
	checkUnpacked(t, dir)
	if entries, _ := os.ReadDir(parent); len(entries) != 1 {
		t.Fatalf("want only the unpacked toolchain in %s, found %d entries", parent, len(entries))
	}
}

// With no std on disk the lookup unpacks the embedded copy into the cache, once per process.
func TestFindToolchainSubdirFallsBackToEmbedded(t *testing.T) {
	t.Setenv("ASTER_HOME", "")
	work := t.TempDir()
	t.Chdir(work) // outside the repository, whose std the lookup would find first
	src := filepath.Join(work, "main.aster")
	cache := t.TempDir()
	opts := Options{GlobalCacheDir: cache}

	hash, err := embeddedHash(aster.Toolchain)
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(cache, "toolchain", hash)
	stdDir, err := findStdDir(src, opts)
	if err != nil {
		t.Fatal(err)
	}
	runtimeDir, err := findRuntimeDir(src, opts)
	if err != nil {
		t.Fatal(err)
	}
	if stdDir != filepath.Join(want, "std") || runtimeDir != filepath.Join(want, "runtime") {
		t.Fatalf("got std %s and runtime %s, want them in %s", stdDir, runtimeDir, want)
	}
	checkUnpacked(t, want)

	// The process does not look at the cache again.
	if err := os.RemoveAll(want); err != nil {
		t.Fatal(err)
	}
	if again, err := findStdDir(src, opts); err != nil || again != stdDir {
		t.Fatalf("second lookup: %s, %v", again, err)
	}
	if fileExists(want) {
		t.Fatal("the toolchain was unpacked twice in one process")
	}
}

// When the cache cannot be written, the error names the folder and ASTER_CACHE_DIR, and is not "package not found".
func TestUnwritableCache(t *testing.T) {
	t.Setenv("ASTER_HOME", "")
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
		if !strings.Contains(msg, filepath.Join(cache, "toolchain")) || !strings.Contains(msg, "ASTER_CACHE_DIR") {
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
