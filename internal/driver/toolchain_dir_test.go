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
	if got, want := findRuntimeDir("/nonexistent/app"), filepath.Join(home, "runtime"); got != want {
		t.Fatalf("findRuntimeDir: got %q, want %q", got, want)
	}
	if got, want := findStdDir("/nonexistent/app"), filepath.Join(home, "std"); got != want {
		t.Fatalf("findStdDir: got %q, want %q", got, want)
	}
}
