package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"aster-lang/internal/pkg"
)

func TestCLICleanHelpAndFlags(t *testing.T) {
	t.Parallel()
	var out, errBuf bytes.Buffer
	if code := run([]string{"clean", "--help"}, &out, &errBuf); code != 0 {
		t.Fatalf("clean --help: exit %d, stderr %q", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "aster clean") {
		t.Fatalf("expected aster clean in usage, got %q", out.String())
	}

	out.Reset()
	errBuf.Reset()
	if code := run([]string{"clean", "--bogus"}, &out, &errBuf); code != 2 {
		t.Fatalf("clean --bogus: expected exit 2, got %d", code)
	}

	out.Reset()
	errBuf.Reset()
	if code := run([]string{"clean", "dir1", "dir2"}, &out, &errBuf); code != 2 {
		t.Fatalf("clean extra arg: expected exit 2, got %d", code)
	}
}

func TestCLICleanRemovesLocalCache(t *testing.T) {
	t.Parallel()
	projRoot := t.TempDir()
	if err := os.WriteFile(filepath.Join(projRoot, pkg.ManifestFile), []byte("name = \"app\"\n"), 0644); err != nil {
		t.Fatalf("write manifest: %v", err)
	}
	subDir := filepath.Join(projRoot, "pkg")
	if err := os.MkdirAll(subDir, 0755); err != nil {
		t.Fatalf("mkdir %s: %v", subDir, err)
	}

	// Succeeds cleanly when .aster-cache/ does not exist.
	var out, errBuf bytes.Buffer
	if code := run([]string{"clean", subDir}, &out, &errBuf); code != 0 {
		t.Fatalf("clean missing cache: exit %d, stderr %q", code, errBuf.String())
	}

	cacheDir := filepath.Join(projRoot, ".aster-cache")
	if err := os.MkdirAll(filepath.Join(cacheDir, "abc"), 0755); err != nil {
		t.Fatalf("mkdir cache: %v", err)
	}
	if err := os.WriteFile(filepath.Join(cacheDir, "abc", "main.o"), []byte("obj"), 0644); err != nil {
		t.Fatalf("write cache file: %v", err)
	}

	out.Reset()
	errBuf.Reset()
	if code := run([]string{"clean", subDir}, &out, &errBuf); code != 0 {
		t.Fatalf("clean existing cache: exit %d, stderr %q", code, errBuf.String())
	}
	if _, err := os.Stat(cacheDir); !os.IsNotExist(err) {
		t.Fatalf("expected %s to be removed, stat err = %v", cacheDir, err)
	}
	if !strings.Contains(out.String(), cacheDir) {
		t.Errorf("expected stdout to mention %s, got %q", cacheDir, out.String())
	}
}

func TestCLICleanGlobalRemovesAsterCacheDir(t *testing.T) {
	localDir := t.TempDir()
	globalDir := filepath.Join(t.TempDir(), "global-cache")
	t.Setenv("ASTER_CACHE_DIR", globalDir)

	localCache := filepath.Join(localDir, ".aster-cache")
	if err := os.MkdirAll(localCache, 0755); err != nil {
		t.Fatalf("mkdir local cache: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(globalDir, "build"), 0755); err != nil {
		t.Fatalf("mkdir global cache: %v", err)
	}

	var out, errBuf bytes.Buffer
	if code := run([]string{"clean", "--global", localDir}, &out, &errBuf); code != 0 {
		t.Fatalf("clean --global: exit %d, stderr %q", code, errBuf.String())
	}
	if _, err := os.Stat(localCache); !os.IsNotExist(err) {
		t.Errorf("expected local cache %s to be removed, stat err = %v", localCache, err)
	}
	if _, err := os.Stat(globalDir); !os.IsNotExist(err) {
		t.Errorf("expected global cache %s to be removed, stat err = %v", globalDir, err)
	}
}
