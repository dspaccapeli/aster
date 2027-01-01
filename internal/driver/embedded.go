package driver

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"

	aster "aster-lang"
	"aster-lang/internal/pkg"
)

// The aster binary carries std/ and runtime/ (see aster.Toolchain). When the lookup in findToolchainSubdir finds no copy
// on disk, they are unpacked into <cache>/toolchain/<hash>/, where the C compiler can read them, and so can people.
// <hash> changes with their contents, so a compiler with a different std never uses another one's copy. A std/ and
// runtime/ found on disk are copied there too before anything is compiled with them (see toolchainSources).
//
// selfhost/tree does the same in Aster, and has to leave out the same files and get the same hash.

// Only the embedded copy is immutable. The cache can be cleared or damaged while the language server runs.
var toolchainHash = sync.OnceValues(func() (string, error) {
	return embeddedHash(aster.Toolchain)
})

// sourceTree holds the files of a std/ and a runtime/ by path, as std/vec/vec.aster.
type sourceTree map[string][]byte

// readSourceTree reads std/ and runtime/ in fsys, without the files that go:embed leaves out: those whose names start
// with "." or "_". So a checkout and the copy embedded in a compiler built from it are the same tree.
func readSourceTree(fsys fs.FS) (sourceTree, error) {
	tree := make(sourceTree)
	var walk func(dir string) error
	walk = func(dir string) error {
		entries, err := fs.ReadDir(fsys, dir)
		if err != nil {
			return err
		}
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), ".") || strings.HasPrefix(e.Name(), "_") {
				continue
			}
			name := path.Join(dir, e.Name())
			info, err := fs.Stat(fsys, name) // follows a symbolic link, as reading the package does
			if errors.Is(err, fs.ErrNotExist) {
				continue // the link leads nowhere
			}
			if err != nil {
				return err
			}
			switch {
			case info.IsDir():
				err = walk(name)
			case info.Mode().IsRegular():
				tree[name], err = fs.ReadFile(fsys, name)
			}
			if err != nil {
				return err
			}
		}
		return nil
	}
	for _, dir := range []string{"std", "runtime"} {
		if _, err := fs.Stat(fsys, dir); errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err := walk(dir); err != nil {
			return nil, err
		}
	}
	return tree, nil
}

// hash is the SHA-256 of every path and its contents, in sorted order, shortened to 16 characters.
func (t sourceTree) hash() string {
	h := sha256.New()
	for _, name := range slices.Sorted(maps.Keys(t)) {
		fmt.Fprintf(h, "%s\x00%d\x00", name, len(t[name]))
		h.Write(t[name])
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

// write writes the files below dir.
func (t sourceTree) write(dir string) error {
	for name, data := range t {
		file := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(file), 0755); err != nil {
			return err
		}
		if err := os.WriteFile(file, data, 0644); err != nil {
			return err
		}
	}
	return nil
}

// embeddedHash is the hash of the tree in fsys, embedded or unpacked.
func embeddedHash(fsys fs.FS) (string, error) {
	tree, err := readSourceTree(fsys)
	if err != nil {
		return "", err
	}
	return tree.hash(), nil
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
func unpackToolchain(parent string) (string, error) {
	hash, err := toolchainHash()
	if err != nil {
		return "", fmt.Errorf("read the embedded standard library: %w", err)
	}
	return storeSourceTree(parent, hash, func() (sourceTree, error) { return readSourceTree(aster.Toolchain) })
}

// storeSourceTree writes the tree with the given hash to parent/<hash> unless it is there already, and returns that
// folder. read is called only when there is something to write. Other processes may write the same tree at the same time:
// each writes a temporary folder beside the target and renames it into place, and one that finds the target already
// there uses it and deletes its own.
func storeSourceTree(parent, hash string, read func() (sourceTree, error)) (string, error) {
	target := filepath.Join(parent, hash)
	complete := func() bool {
		got, err := embeddedHash(os.DirFS(target))
		return err == nil && got == hash
	}
	if complete() {
		return target, nil
	}
	cannot := func(err error) error {
		return fmt.Errorf("cannot write the standard library and runtime to %s: %v\n"+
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
	if err := flock(lock, syscall.LOCK_EX); err != nil {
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
	tree, err := read()
	if err != nil {
		return "", cannot(err)
	}
	if err := tree.write(tmp); err != nil {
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
