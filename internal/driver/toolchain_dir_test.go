package driver

import (
	"os"
	"path/filepath"
	"testing"
)

func TestFindToolchainSubdirUsesAsterHome(t *testing.T) {
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, "runtime"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "runtime", "runtime.h"), nil, 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(home, "std", "core"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "std", "core", "core.aster"), nil, 0644); err != nil {
		t.Fatal(err)
	}

	t.Setenv("ASTER_HOME", home)
	opts := Options{GlobalCacheDir: t.TempDir()}
	if got, err := findRuntimeDir("/nonexistent/app", opts); err != nil || got != filepath.Join(home, "runtime") {
		t.Fatalf("findRuntimeDir: got %q, %v, want %q", got, err, filepath.Join(home, "runtime"))
	}
	if got, err := findStdDir("/nonexistent/app", opts); err != nil || got != filepath.Join(home, "std") {
		t.Fatalf("findStdDir: got %q, %v, want %q", got, err, filepath.Join(home, "std"))
	}
	if entries, _ := os.ReadDir(opts.GlobalCacheDir); len(entries) > 0 {
		t.Fatalf("the lookup found std and the runtime in ASTER_HOME, yet it wrote to the cache: %v", entries)
	}
}
