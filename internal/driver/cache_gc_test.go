package driver

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"aster-lang/internal/pkg"
	"aster-lang/internal/version"
)

func writeTestFile(t *testing.T, path, content string, mtime time.Time) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
	if !mtime.IsZero() {
		if err := os.Chtimes(path, mtime, mtime); err != nil {
			t.Fatalf("chtimes %s: %v", path, err)
		}
	}
}

func TestCacheGCThrottledWhenStampRecent(t *testing.T) {
	t.Parallel()
	cacheDir := t.TempDir()
	now := time.Now().Truncate(time.Second)

	// Recent stamp (< 24h) matching current version.
	stampPath := filepath.Join(cacheDir, gcStampFile)
	writeTestFile(t, stampPath, version.Number+"\n", now.Add(-2*time.Hour))

	// Old file (> 14d) that would be evicted if GC ran.
	oldFile := filepath.Join(cacheDir, "abcd1234", "stale.o")
	writeTestFile(t, oldFile, "old obj", now.Add(-20*24*time.Hour))

	gcCache(cacheDir, now)

	if !fileExists(oldFile) {
		t.Fatalf("expected %s to remain when GC is throttled by recent %s", oldFile, gcStampFile)
	}
}

func TestCacheGCTTLEvictionAndEmptyDirCleanup(t *testing.T) {
	t.Parallel()
	cacheDir := t.TempDir()
	now := time.Now().Truncate(time.Second)

	// Stamp older than 24h with matching version triggers TTL sweep.
	stampPath := filepath.Join(cacheDir, gcStampFile)
	writeTestFile(t, stampPath, version.Number+"\n", now.Add(-25*time.Hour))

	// Stale files (> 14d) inside nested subdirs that should become empty and be removed.
	oldObj := filepath.Join(cacheDir, "oldhash", "include", "mod.h")
	oldIface := filepath.Join(cacheDir, "oldhash", "mod.iface")
	writeTestFile(t, oldObj, "old header", now.Add(-15*24*time.Hour))
	writeTestFile(t, oldIface, "old iface", now.Add(-30*24*time.Hour))

	// Fresh file (< 14d) that must be kept.
	freshObj := filepath.Join(cacheDir, "curhash", "main.o")
	writeTestFile(t, freshObj, "fresh obj", now.Add(-2*24*time.Hour))

	// Protected toolchain file (> 14d) must not be touched.
	toolchainFile := filepath.Join(cacheDir, "toolchain", "deadbeef", "runtime", "runtime.h")
	writeTestFile(t, toolchainFile, "runtime header", now.Add(-60*24*time.Hour))

	gcCache(cacheDir, now)

	if fileExists(oldObj) {
		t.Errorf("expected expired file %s to be removed", oldObj)
	}
	if fileExists(oldIface) {
		t.Errorf("expected expired file %s to be removed", oldIface)
	}
	if fileExists(filepath.Join(cacheDir, "oldhash")) {
		t.Errorf("expected now-empty subdir oldhash/ to be removed")
	}
	if !fileExists(freshObj) {
		t.Errorf("expected fresh file %s to be kept", freshObj)
	}
	if !fileExists(toolchainFile) {
		t.Errorf("expected protected toolchain file %s to be kept", toolchainFile)
	}
	if !fileExists(stampPath) {
		t.Fatalf("expected %s to be updated", stampPath)
	}
	got, err := os.ReadFile(stampPath)
	if err != nil {
		t.Fatalf("read stamp: %v", err)
	}
	if strings.TrimSpace(string(got)) != version.Number {
		t.Errorf("stamp version = %q, want %q", strings.TrimSpace(string(got)), version.Number)
	}
}

func TestCacheGCVersionChangePrunesArtifactsImmediately(t *testing.T) {
	t.Parallel()
	cacheDir := t.TempDir()
	now := time.Now().Truncate(time.Second)

	// Recent stamp (< 24h) but with an older compiler version.
	stampPath := filepath.Join(cacheDir, gcStampFile)
	writeTestFile(t, stampPath, "0.0.9\n", now.Add(-5*time.Minute))

	// Freshly timestamped artifacts from the previous compiler version.
	artifacts := []string{
		filepath.Join(cacheDir, "oldhash", "main.o"),
		filepath.Join(cacheDir, "oldhash", "main.c"),
		filepath.Join(cacheDir, "oldhash", "include", "main.h"),
		filepath.Join(cacheDir, "oldhash", "main.iface"),
		filepath.Join(cacheDir, "oldhash", "libfoo.a"),
	}
	for _, p := range artifacts {
		writeTestFile(t, p, "artifact", now.Add(-1*time.Minute))
	}

	// Protected toolchain header must not be removed.
	toolchainHeader := filepath.Join(cacheDir, "toolchain", "abc", "runtime", "runtime.h")
	writeTestFile(t, toolchainHeader, "runtime", now.Add(-1*time.Minute))

	gcCache(cacheDir, now)

	for _, p := range artifacts {
		if fileExists(p) {
			t.Errorf("expected version-stale artifact %s to be pruned", p)
		}
	}
	if fileExists(filepath.Join(cacheDir, "oldhash")) {
		t.Errorf("expected empty subdir oldhash/ to be removed after version prune")
	}
	if !fileExists(toolchainHeader) {
		t.Errorf("expected protected toolchain file %s to remain", toolchainHeader)
	}
	got, err := os.ReadFile(stampPath)
	if err != nil {
		t.Fatalf("read stamp: %v", err)
	}
	if strings.TrimSpace(string(got)) != version.Number {
		t.Errorf("stamp version = %q, want %q", strings.TrimSpace(string(got)), version.Number)
	}
}

func TestCacheGCConcurrentSafe(t *testing.T) {
	t.Parallel()
	cacheDir := t.TempDir()
	now := time.Now().Truncate(time.Second)

	for i := 0; i < 8; i++ {
		p := filepath.Join(cacheDir, "sub", "stale_"+string(rune('a'+i))+".o")
		writeTestFile(t, p, "data", now.Add(-20*24*time.Hour))
	}

	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			gcCache(cacheDir, now)
		}()
	}
	wg.Wait()

	if !fileExists(filepath.Join(cacheDir, gcStampFile)) {
		t.Fatalf("expected %s to exist after concurrent GC", gcStampFile)
	}
}

// A build may have just made a directory, or be about to link an object, that another build would prune.
func TestCacheGCWaitsForOtherBuilds(t *testing.T) {
	t.Parallel()
	cacheDir := t.TempDir()
	unlockFirst := lockCache(cacheDir)
	unlockSecond := lockCache(cacheDir) // builds do not wait for each other

	empty := filepath.Join(cacheDir, "abcd1234", "include")
	if err := os.MkdirAll(empty, 0755); err != nil {
		t.Fatal(err)
	}
	obj := filepath.Join(cacheDir, "abcd1234", "main.o")
	writeTestFile(t, obj, "obj", time.Time{})
	writeTestFile(t, filepath.Join(cacheDir, gcStampFile), "0.0.1\n", time.Time{})

	unlockFirst()
	lockCache(cacheDir)()
	if !fileExists(empty) || !fileExists(obj) {
		t.Fatal("pruned the cache while a build was using it")
	}

	unlockSecond()
	lockCache(cacheDir)()
	if fileExists(empty) || fileExists(obj) {
		t.Fatal("did not prune the cache once no build was using it")
	}
}

func TestCleanLocalMissingAndExisting(t *testing.T) {
	t.Parallel()
	projRoot := t.TempDir()
	writeTestFile(t, filepath.Join(projRoot, pkg.ManifestFile), "name = \"demo\"\n", time.Time{})
	subDir := filepath.Join(projRoot, "src", "app")
	if err := os.MkdirAll(subDir, 0755); err != nil {
		t.Fatalf("mkdir %s: %v", subDir, err)
	}

	// Missing .aster-cache/ is a clean no-op.
	res, err := Clean(CleanOptions{Dir: subDir})
	if err != nil {
		t.Fatalf("Clean on missing cache failed: %v", err)
	}
	wantCache := filepath.Join(projRoot, ".aster-cache")
	if res.LocalDir != wantCache {
		t.Fatalf("LocalDir = %q, want %q", res.LocalDir, wantCache)
	}
	if res.LocalRemoved {
		t.Fatalf("expected LocalRemoved=false when cache did not exist")
	}

	// Create .aster-cache/ at project root and clean from nested subdirectory.
	cachedFile := filepath.Join(wantCache, "abc", "main.o")
	writeTestFile(t, cachedFile, "obj", time.Time{})

	res, err = Clean(CleanOptions{Dir: subDir})
	if err != nil {
		t.Fatalf("Clean on existing cache failed: %v", err)
	}
	if !res.LocalRemoved {
		t.Fatalf("expected LocalRemoved=true")
	}
	if fileExists(wantCache) {
		t.Fatalf("expected %s to be removed", wantCache)
	}
}

func TestCleanGlobalRemovesAsterCacheDir(t *testing.T) {
	localDir := t.TempDir()
	globalDir := filepath.Join(t.TempDir(), "global-cache")
	t.Setenv("ASTER_CACHE_DIR", globalDir)

	localCache := filepath.Join(localDir, ".aster-cache")
	writeTestFile(t, filepath.Join(localCache, "x.o"), "local", time.Time{})
	writeTestFile(t, filepath.Join(globalDir, "build", "std.o"), "global", time.Time{})

	res, err := Clean(CleanOptions{Dir: localDir, Global: true})
	if err != nil {
		t.Fatalf("Clean --global failed: %v", err)
	}
	if !res.LocalRemoved || !res.GlobalRemoved {
		t.Fatalf("expected both local and global removed, got %+v", res)
	}
	if fileExists(localCache) {
		t.Errorf("expected local cache %s to be removed", localCache)
	}
	if fileExists(globalDir) {
		t.Errorf("expected global cache %s to be removed", globalDir)
	}
}

func TestCheckDoesNotTriggerCacheGC(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	srcPath := filepath.Join(dir, "main.aster")
	writeTestFile(t, srcPath, "fn main() {\n}\n", time.Time{})

	// Put a stale file in .aster-cache/ with an old version stamp.
	cacheDir := filepath.Join(dir, ".aster-cache")
	staleObj := filepath.Join(cacheDir, "old", "main.o")
	writeTestFile(t, filepath.Join(cacheDir, gcStampFile), "0.0.1\n", time.Now().Add(-48*time.Hour))
	writeTestFile(t, staleObj, "stale", time.Now().Add(-30*24*time.Hour))

	if err := CheckFile(srcPath, Options{}); err != nil {
		t.Fatalf("CheckFile failed: %v", err)
	}
	if !fileExists(staleObj) {
		t.Fatalf("CheckFile must not prune %s", staleObj)
	}
}

func TestBuildFileTriggersCacheGC(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	srcPath := filepath.Join(dir, "main.aster")
	writeTestFile(t, srcPath, "fn main() {\n}\n", time.Time{})

	cacheDir := filepath.Join(dir, ".aster-cache")
	staleObj := filepath.Join(cacheDir, "oldtoolchain", "stale.o")
	writeTestFile(t, filepath.Join(cacheDir, gcStampFile), "0.0.1\n", time.Now().Add(-1*time.Hour))
	writeTestFile(t, staleObj, "stale", time.Now().Add(-1*time.Minute))

	if _, err := BuildFile(srcPath, Options{Output: filepath.Join(dir, "main")}); err != nil {
		t.Fatalf("BuildFile failed: %v", err)
	}
	if fileExists(staleObj) {
		t.Errorf("expected BuildFile to prune stale artifact %s", staleObj)
	}
	got, err := os.ReadFile(filepath.Join(cacheDir, gcStampFile))
	if err != nil {
		t.Fatalf("read %s: %v", gcStampFile, err)
	}
	if strings.TrimSpace(string(got)) != version.Number {
		t.Errorf("stamp version = %q, want %q", strings.TrimSpace(string(got)), version.Number)
	}
}
