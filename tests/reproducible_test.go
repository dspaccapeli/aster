package tests

import (
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

// TestReproducibleOutput builds one program several times, each into an empty cache, and expects the same generated
// files every time. Output that follows Go's random map order differs between builds. It does not need the C compiled, which
// would take most of the time.
func TestReproducibleOutput(t *testing.T) {
	t.Parallel()
	src := filepath.Join(writeProject(t, map[string]string{"main.aster": channelProgram}), "main.aster")
	cache := filepath.Join(t.TempDir(), "cache") // always the same, as #line directives lead to the copy of std in it
	cc := filepath.Join(t.TempDir(), "cc")       // makes empty files
	script := `#!/bin/sh
while [ $# -gt 0 ]; do
    if [ "$1" = -o ]; then : > "$2" && chmod +x "$2"; fi
    shift
done
`
	if err := os.WriteFile(cc, []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	for _, release := range []bool{false, true} {
		first := generatedFiles(t, src, cache, cc, release)
		for _, ext := range []string{".c", ".h", ".iface"} {
			if !hasExt(first, ext) {
				t.Fatalf("the build generated no %s file", ext)
			}
		}
		for i := 2; i <= 6; i++ {
			next := generatedFiles(t, src, cache, cc, release)
			if len(next) != len(first) {
				t.Errorf("release %v: build %d generated %d files, build 1 generated %d", release, i, len(next), len(first))
			}
			for name, content := range first {
				if next[name] != content {
					t.Errorf("release %v: build %d generated a different %s", release, i, name)
				}
			}
		}
	}
}

// generatedFiles empties cache, builds src with it and returns the contents of the .c, .h and .iface files generated for
// it and the packages it imports, by path in the cache.
func generatedFiles(t *testing.T, src, cache, cc string, release bool) map[string]string {
	t.Helper()
	if err := os.RemoveAll(cache); err != nil {
		t.Fatal(err)
	}
	opts := options{}
	opts.Release, opts.CacheDir, opts.CC = release, cache, cc
	opts.Output = filepath.Join(t.TempDir(), "app")
	if err := buildFile(t, src, opts); err != nil {
		t.Fatalf("BuildFile failed:\n%v", err)
	}
	files := make(map[string]string)
	err := filepath.WalkDir(cache, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		switch filepath.Ext(path) {
		case ".c", ".h", ".iface":
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			name, err := filepath.Rel(cache, path)
			files[name] = string(data)
			return err
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func hasExt(files map[string]string, ext string) bool {
	for name := range files {
		if filepath.Ext(name) == ext {
			return true
		}
	}
	return false
}
