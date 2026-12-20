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
	"syscall"

	aster "aster-lang"
	"aster-lang/internal/pkg"
)

// The aster binary carries std/ and runtime/ (see aster.Toolchain). When the lookup in findToolchainSubdir finds no copy
// on disk, they are unpacked into <cache>/toolchain/<hash>/, where the C compiler can read them, and so can people.
// <hash> changes with their contents, so a compiler with a different std never uses another one's copy. Cached objects
// do not depend on where std is: packages are keyed by their sources and the build by the runtime's contents (see
// toolchainKey).

// Only the embedded copy is immutable. The cache can be cleared or damaged while the language server runs.
var toolchainHash = sync.OnceValues(func() (string, error) {
	return embeddedHash(aster.Toolchain)
})

// embeddedFiles lists the files in the embedded or unpacked toolchain, sorted by path.
func embeddedFiles(fsys fs.FS) ([]string, error) {
	var files []string
	err := fs.WalkDir(fsys, ".", func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			if !d.Type().IsRegular() {
				return fmt.Errorf("unexpected file type in toolchain: %s", path)
			}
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

// embeddedToolchainDir reuses the cached std/ and runtime/ while they match the binary.
func embeddedToolchainDir(opts Options) (string, error) {
	base, err := sharedCacheDir(opts)
	if err != nil {
		return "", err
	}
	if abs, err := filepath.Abs(base); err == nil {
		base = abs
	}
	return unpackToolchain(filepath.Join(base, "toolchain"))
}

// unpackToolchain writes the embedded files to parent/<hash> unless they are there already, and returns that folder.
// Other processes may unpack at the same time: each writes a temporary folder beside the target and renames it into
// place, and one that finds the target already there uses it and deletes its own.
func unpackToolchain(parent string) (string, error) {
	hash, err := toolchainHash()
	if err != nil {
		return "", fmt.Errorf("read the embedded standard library: %w", err)
	}
	target := filepath.Join(parent, hash)
	complete := func() bool {
		got, err := embeddedHash(os.DirFS(target))
		return err == nil && got == hash
	}
	if complete() {
		return target, nil
	}
	cannot := func(err error) error {
		return fmt.Errorf("cannot unpack the standard library and runtime into %s: %v\n"+
			"Set ASTER_CACHE_DIR to a directory you can write to", target, err)
	}
	if err := os.MkdirAll(parent, 0755); err != nil {
		return "", cannot(err)
	}
	// Serialize repair across processes so a second repair cannot move aside a freshly restored copy.
	// Lock the directory itself, without leaving a lock file in the cache (Linux and macOS).
	lock, err := os.Open(parent)
	if err != nil {
		return "", cannot(err)
	}
	defer lock.Close()
	for {
		err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX)
		if !errors.Is(err, syscall.EINTR) {
			break
		}
	}
	if err != nil {
		return "", cannot(err)
	}
	if complete() {
		return target, nil
	}

	tmp, err := os.MkdirTemp(parent, ".tmp-"+hash+"-*")
	if err != nil {
		return "", cannot(err)
	}
	defer os.RemoveAll(tmp) // does nothing once it is renamed
	if err := os.Chmod(tmp, 0755); err != nil {
		return "", cannot(err)
	}
	if err := os.CopyFS(tmp, aster.Toolchain); err != nil {
		return "", cannot(err)
	}
	// Only move a damaged copy aside once its replacement is ready.
	if _, err := os.Lstat(target); err == nil {
		old, err := os.MkdirTemp(parent, ".old-"+hash+"-*")
		if err != nil {
			return "", cannot(err)
		}
		defer os.RemoveAll(old)
		if err := os.Rename(target, filepath.Join(old, "x")); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return "", cannot(err)
		}
	}
	if err := os.Rename(tmp, target); err != nil {
		// Another process got there first.
		if complete() {
			return target, nil
		}
		return "", cannot(err)
	}
	return target, nil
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
