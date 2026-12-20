package driver

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"sync"

	aster "aster-lang"
	"aster-lang/internal/pkg"
)

// The aster binary carries std/ and runtime/ (see aster.Toolchain). When the lookup in findToolchainSubdir finds no copy
// on disk, they are unpacked into <cache>/toolchain/<hash>/, where the C compiler can read them, and so can people.
// <hash> changes with their contents, so a compiler with a different std never uses another one's copy. Cached objects
// do not depend on where std is: packages are keyed by their sources and the build by the runtime's contents (see
// toolchainKey).

// embeddedFS is what is unpacked. Tests replace it.
var embeddedFS fs.FS = aster.Toolchain

// embeddedFiles lists the embedded files, sorted by path.
func embeddedFiles(fsys fs.FS) ([]string, error) {
	var files []string
	err := fs.WalkDir(fsys, ".", func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			files = append(files, path)
		}
		return err
	})
	sort.Strings(files)
	return files, err
}

// embeddedHash is the SHA-256 of every embedded path and its contents, in sorted order, shortened to 16 characters.
func embeddedHash(fsys fs.FS) (string, error) {
	files, err := embeddedFiles(fsys)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	for _, path := range files {
		data, err := fs.ReadFile(fsys, path)
		if err != nil {
			return "", err
		}
		fmt.Fprintf(h, "%s\x00%d\x00", path, len(data))
		h.Write(data)
	}
	return hex.EncodeToString(h.Sum(nil))[:16], nil
}

// sharedCacheDir is the machine-wide cache of a build: Options.GlobalCacheDir, or Options.CacheDir when only that is
// set, or else pkg.GlobalCacheDir ($ASTER_CACHE_DIR, ~/Library/Caches/aster on macOS, ~/.cache/aster on Linux).
func sharedCacheDir(opts Options) (string, error) {
	if opts.GlobalCacheDir != "" {
		return opts.GlobalCacheDir, nil
	}
	if opts.CacheDir != "" {
		return opts.CacheDir, nil
	}
	dir, err := pkg.GlobalCacheDir()
	if err != nil {
		return "", fmt.Errorf("%w\nSet ASTER_CACHE_DIR to a directory Aster can write to", err)
	}
	return dir, nil
}

var (
	unpackMu sync.Mutex
	unpacked = map[string]string{} // cache directory -> its unpacked toolchain
)

// embeddedToolchainDir returns the folder holding the unpacked std/ and runtime/ in the cache of opts, unpacking them
// the first time a process asks for that cache. A failure is not remembered, so a long-running language server can
// succeed once the cache is fixed.
func embeddedToolchainDir(opts Options) (string, error) {
	base, err := sharedCacheDir(opts)
	if err != nil {
		return "", err
	}
	if abs, err := filepath.Abs(base); err == nil {
		base = abs
	}
	unpackMu.Lock()
	defer unpackMu.Unlock()
	if dir, ok := unpacked[base]; ok {
		return dir, nil
	}
	dir, err := unpackToolchain(embeddedFS, filepath.Join(base, "toolchain"))
	if err != nil {
		return "", err
	}
	unpacked[base] = dir
	return dir, nil
}

// unpackToolchain writes the files of fsys to parent/<hash> unless they are there already, and returns that folder.
// Other processes may unpack at the same time: each writes a temporary folder beside the target and renames it into
// place, and one that finds the target already there uses it and deletes its own.
func unpackToolchain(fsys fs.FS, parent string) (string, error) {
	hash, err := embeddedHash(fsys)
	if err != nil {
		return "", fmt.Errorf("read the embedded standard library: %w", err)
	}
	files, err := embeddedFiles(fsys)
	if err != nil {
		return "", fmt.Errorf("read the embedded standard library: %w", err)
	}
	target := filepath.Join(parent, hash)
	if complete(target, files) {
		return target, nil
	}
	cannot := func(err error) error {
		return fmt.Errorf("cannot unpack the standard library and runtime into %s: %v\n"+
			"Set ASTER_CACHE_DIR to a directory you can write to", target, err)
	}
	if err := os.MkdirAll(parent, 0755); err != nil {
		return "", cannot(err)
	}
	if _, err := os.Lstat(target); err == nil && !complete(target, files) {
		// Something is there, but not all of it, as when a file was deleted by hand: move it aside, which other
		// processes cannot see half done, then unpack again.
		old, err := os.MkdirTemp(parent, ".old-"+hash+"-*")
		if err != nil {
			return "", cannot(err)
		}
		if err := os.Rename(target, filepath.Join(old, "x")); err != nil && !errors.Is(err, fs.ErrNotExist) {
			os.RemoveAll(old)
			return "", cannot(err)
		}
		os.RemoveAll(old)
	}

	tmp, err := os.MkdirTemp(parent, ".tmp-"+hash+"-*")
	if err != nil {
		return "", cannot(err)
	}
	defer os.RemoveAll(tmp) // does nothing once it is renamed
	if err := os.Chmod(tmp, 0755); err != nil {
		return "", cannot(err)
	}
	for _, path := range files {
		data, err := fs.ReadFile(fsys, path)
		if err != nil {
			return "", fmt.Errorf("read the embedded standard library: %w", err)
		}
		dst := filepath.Join(tmp, filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(dst), 0755); err != nil {
			return "", cannot(err)
		}
		if err := os.WriteFile(dst, data, 0644); err != nil {
			return "", cannot(err)
		}
	}
	if err := os.Rename(tmp, target); err != nil {
		// Another process got there first.
		if complete(target, files) {
			return target, nil
		}
		return "", cannot(err)
	}
	return target, nil
}

// complete reports whether every one of files is in dir.
func complete(dir string, files []string) bool {
	for _, path := range files {
		if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(path))); err != nil {
			return false
		}
	}
	return true
}

// Environment is where the toolchain is, as `aster env` prints it.
type Environment struct {
	StdDir     string
	RuntimeDir string
	CacheDir   string // the machine-wide cache
	CC         string // the C compiler, a full path when it is on PATH
}

// Env finds the toolchain that a build in the working directory would use. Fields it cannot find are empty, and the
// error says why.
func Env(opts Options) (Environment, error) {
	var env Environment
	var firstErr error
	keep := func(err error) {
		if firstErr == nil {
			firstErr = err
		}
	}
	var err error
	if env.StdDir, err = stdDirFor(opts, ""); err != nil {
		keep(err)
	}
	if env.RuntimeDir, err = runtimeDirFor(opts, ""); err != nil {
		keep(err)
	}
	if env.CacheDir, err = sharedCacheDir(opts); err != nil {
		keep(err)
	} else if abs, err := filepath.Abs(env.CacheDir); err == nil {
		env.CacheDir = abs
	}
	env.CC = ResolveCC(opts.CC).Compiler
	if path, err := exec.LookPath(env.CC); err == nil {
		env.CC = path
	}
	return env, firstErr
}
