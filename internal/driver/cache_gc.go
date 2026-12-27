package driver

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"aster-lang/internal/pkg"
	"aster-lang/internal/version"
)

const (
	gcStampFile = ".last-gc"
	gcInterval  = 24 * time.Hour
	gcMaxAge    = 14 * 24 * time.Hour
)

// CleanOptions configures cache cleanup for `aster clean`.
type CleanOptions struct {
	Dir    string // project directory or subdirectory (defaults to ".")
	Global bool   // also remove the machine-wide global cache directory
}

// CleanResult reports which cache directories were removed.
type CleanResult struct {
	LocalDir      string
	LocalRemoved  bool
	GlobalDir     string
	GlobalRemoved bool
}

// CleanLocalCacheDir returns the .aster-cache path for dir: <project-root>/.aster-cache
// when dir is inside an aster.pkg project, or <dir>/.aster-cache otherwise.
func CleanLocalCacheDir(dir string) (string, error) {
	if dir == "" {
		dir = "."
	}
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	if info, err := os.Stat(absDir); err == nil && !info.IsDir() {
		absDir = filepath.Dir(absDir)
	}
	if root, ok := pkg.FindProjectRoot(absDir); ok {
		return filepath.Join(root, ".aster-cache"), nil
	}
	return filepath.Join(absDir, ".aster-cache"), nil
}

// Clean removes the local project's .aster-cache/ directory and, when opts.Global is true,
// also removes the global cache directory (pkg.GlobalCacheDir(), respecting ASTER_CACHE_DIR).
// Missing cache directories succeed cleanly without error.
func Clean(opts CleanOptions) (CleanResult, error) {
	var res CleanResult
	localDir, err := CleanLocalCacheDir(opts.Dir)
	if err != nil {
		return res, err
	}
	res.LocalDir = localDir
	res.LocalRemoved, err = removeCacheDir(localDir)
	if err != nil {
		return res, err
	}

	if opts.Global {
		globalDir, err := pkg.GlobalCacheDir()
		if err != nil {
			return res, err
		}
		res.GlobalDir = globalDir
		if globalDir != localDir {
			res.GlobalRemoved, err = removeCacheDir(globalDir)
			if err != nil {
				return res, err
			}
		}
	}
	return res, nil
}

func removeCacheDir(path string) (bool, error) {
	if _, err := os.Stat(path); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	if err := os.RemoveAll(path); err != nil {
		return false, err
	}
	return true, nil
}

// maybeGCCache performs silent, throttled, best-effort pruning of stale build artifacts
// inside a local .aster-cache/ directory. It is called only from write/build commands.
func maybeGCCache(cacheDir string) {
	gcCache(cacheDir, version.Number, time.Now())
}

func gcCache(cacheDir, curVersion string, now time.Time) {
	if cacheDir == "" {
		return
	}
	info, err := os.Stat(cacheDir)
	if err != nil || !info.IsDir() {
		return
	}

	stampPath := filepath.Join(cacheDir, gcStampFile)
	stampInfo, statErr := os.Stat(stampPath)
	if statErr == nil {
		data, readErr := os.ReadFile(stampPath)
		if readErr == nil && strings.TrimSpace(string(data)) != curVersion {
			pruneVersionArtifacts(cacheDir)
			removeEmptySubdirs(cacheDir)
			writeGCStamp(stampPath, curVersion, now)
			return
		}
		if now.Sub(stampInfo.ModTime()) < gcInterval {
			return
		}
	}

	pruneExpiredFiles(cacheDir, now.Add(-gcMaxAge))
	removeEmptySubdirs(cacheDir)
	writeGCStamp(stampPath, curVersion, now)
}

func writeGCStamp(stampPath, curVersion string, now time.Time) {
	if err := pkg.WriteFileAtomic(stampPath, []byte(curVersion+"\n"), 0644); err != nil {
		return
	}
	_ = os.Chtimes(stampPath, now, now)
}

func isStaleArtifactExt(name string) bool {
	switch filepath.Ext(name) {
	case ".o", ".c", ".h", ".iface", ".a":
		return true
	default:
		return false
	}
}

func isProtectedCacheDir(cacheDir, path string) bool {
	return path == filepath.Join(cacheDir, "toolchain") || path == filepath.Join(cacheDir, "src")
}

func pruneVersionArtifacts(cacheDir string) {
	_ = filepath.WalkDir(cacheDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if isProtectedCacheDir(cacheDir, path) {
				return filepath.SkipDir
			}
			return nil
		}
		name := d.Name()
		if name == gcStampFile || strings.HasPrefix(name, ".tmp-") {
			return nil
		}
		if isStaleArtifactExt(name) {
			_ = os.Remove(path)
		}
		return nil
	})
}

func pruneExpiredFiles(cacheDir string, cutoff time.Time) {
	_ = filepath.WalkDir(cacheDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if isProtectedCacheDir(cacheDir, path) {
				return filepath.SkipDir
			}
			return nil
		}
		name := d.Name()
		if name == gcStampFile || strings.HasPrefix(name, ".tmp-") {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		if info.ModTime().Before(cutoff) {
			_ = os.Remove(path)
		}
		return nil
	})
}

func removeEmptySubdirs(cacheDir string) {
	var dirs []string
	_ = filepath.WalkDir(cacheDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() {
			return nil
		}
		if path == cacheDir {
			return nil
		}
		if isProtectedCacheDir(cacheDir, path) {
			return filepath.SkipDir
		}
		dirs = append(dirs, path)
		return nil
	})
	for i := len(dirs) - 1; i >= 0; i-- {
		_ = os.Remove(dirs[i]) // only succeeds if directory is empty
	}
}
