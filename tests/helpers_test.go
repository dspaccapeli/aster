package tests

import (
	"os"
	"os/exec"
	"path/filepath"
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

func writeFile(tb testing.TB, path, content string) {
	tb.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		tb.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		tb.Fatal(err)
	}
}

func packageOptions(t *testing.T) driver.Options {
	t.Helper()
	dir := func(name string) string {
		abs, err := filepath.Abs(filepath.Join("..", name))
		if err != nil {
			t.Fatal(err)
		}
		return abs
	}
	return driver.Options{StdDir: dir("std"), RuntimeDir: dir("runtime")}
}

func buildAndRun(t *testing.T, src string) (int, string) {
	t.Helper()
	tmpDir := t.TempDir()
	srcPath := filepath.Join(tmpDir, "test.aster")
	if err := os.WriteFile(srcPath, []byte(src), 0644); err != nil {
		t.Fatalf("write source: %v", err)
	}
	binPath := filepath.Join(tmpDir, "app")
	rtDir, err := filepath.Abs("../runtime")
	if err != nil {
		t.Fatalf("abs runtime: %v", err)
	}
	if _, err := driver.BuildFile(srcPath, driver.Options{
		RuntimeDir: rtDir,
		Output:     binPath,
	}); err != nil {
		t.Fatalf("BuildFile failed:\n%v", err)
	}

	cmd := exec.Command(binPath)
	out, err := cmd.CombinedOutput()
	code := 0
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			code = exitErr.ExitCode()
		} else {
			t.Fatalf("run binary: %v", err)
		}
	}
	return code, string(out)
}
