package driver

import (
	"os"
	"path/filepath"
	"testing"

	"aster-lang/internal/pkg"
)

// The interfaces of std are kept, and made again when the package, or one that it imports, changes.
func TestLoadInterfaceCache(t *testing.T) {
	std, cache := t.TempDir(), t.TempDir()
	write := func(name, text string) {
		t.Helper()
		file := filepath.Join(std, name, name+".aster")
		if err := os.MkdirAll(filepath.Dir(file), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(text), 0644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(std, pkg.ManifestFile), []byte("name = \"std\"\n"), 0644); err != nil {
		t.Fatal(err)
	}
	write("core", "pub enum Option<T> { Some(T), None }\npub enum Result<T, E> { Ok(T), Err(E) }\n")
	write("low", "pub const N: i32 = 1\n")
	write("high", "import \"std/low\"\npub const M: i32 = low.N\n")
	value := func() string {
		t.Helper()
		iface, _, err := LoadInterface("std/high", Options{StdDir: std, GlobalCacheDir: cache})
		if err != nil {
			t.Fatal(err)
		}
		return iface.Consts[0].Value
	}
	if v := value(); v != "1" {
		t.Fatalf("M is %s", v)
	}
	files, _ := filepath.Glob(filepath.Join(cache, "iface", "*high*.iface"))
	if len(files) != 1 {
		t.Fatalf("cached: %v", files)
	}
	before, err := os.Stat(files[0])
	if err != nil {
		t.Fatal(err)
	}
	value()
	if after, err := os.Stat(files[0]); err != nil || !os.SameFile(before, after) {
		t.Error("an unchanged package was checked again")
	}

	write("low", "pub const N: i32 = 2\n")
	if v := value(); v != "2" {
		t.Errorf("after a change in an import, M is %s", v)
	}
	if err := os.WriteFile(files[0], []byte("{"), 0644); err != nil {
		t.Fatal(err)
	}
	if v := value(); v != "2" {
		t.Errorf("with a damaged cache, M is %s", v)
	}

	// Without a cache that can be written, it works all the same.
	blocked := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(blocked, nil, 0644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := LoadInterface("std/high", Options{StdDir: std, GlobalCacheDir: blocked}); err != nil {
		t.Error(err)
	}
}
