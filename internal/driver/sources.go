package driver

import (
	"cmp"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"aster-lang/internal/pkg"
)

// std/*, the runtime and locked dependencies are compiled once per machine, and every project uses the objects. So the
// objects say nothing about the directory that their sources happened to be in: the next build may find the same sources
// elsewhere, and the first directory may be gone.
//
// Panics, #line directives and the C compiler's messages name these files by package: std/vec/vec.aster,
// runtime/runtime.h, @org/pkg/file.aster. Debug information has to lead to a file that exists and that still is what was
// compiled, so it names copies in the cache, in directories that are named after their contents:
//
//	<cache>/toolchain/<hash>/std, .../runtime   where the embedded toolchain is unpacked, too
//	<cache>/src/<sha256>                        a locked dependency, as `aster fetch` put it there
//
// The C compiler runs in the first of them, so there std/vec/vec.aster is the name of the file, and debug information
// records the directory next to the name. Names in a locked dependency are mapped to the second by options.

// sharedSources is the std and runtime that a build uses.
type sharedSources struct {
	dirs toolchainFS
	// dir returns the directory in the cache that holds their copy. It makes the copy when first called, so a build that
	// compiles nothing does not read them.
	dir func() (string, error)
}

// toolchainFS is a std/ and a runtime/ as one tree like aster.Toolchain, by the directory that each is in.
type toolchainFS map[string]string

func (t toolchainFS) Open(name string) (fs.File, error) {
	top, rest, _ := strings.Cut(name, "/")
	dir := t[top]
	if dir == "" {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
	}
	return os.DirFS(dir).Open(cmp.Or(rest, "."))
}

// newSharedSources takes std from pkgs, the packages of the build, and keeps copies in cacheDir, the machine-wide cache.
func newSharedSources(pkgs []*pkg.Package, runtimeDir, cacheDir string) *sharedSources {
	dirs := toolchainFS{"runtime": runtimeDir}
	for _, p := range pkgs {
		if p.SourceRoot != "" && p.DepName == "" {
			dirs["std"] = p.SourceRoot
			break
		}
	}
	return &sharedSources{dirs: dirs, dir: sync.OnceValues(func() (string, error) {
		parent, err := filepath.Abs(filepath.Join(cacheDir, "toolchain"))
		if err != nil {
			return "", err
		}
		// The embedded toolchain has just been unpacked, and checked, there.
		if home := filepath.Dir(runtimeDir); filepath.Dir(home) == parent && dirs["std"] == filepath.Join(home, "std") {
			return home, nil
		}
		tree, err := readSourceTree(dirs)
		if err != nil {
			return "", err
		}
		return storeSourceTree(parent, tree.hash(), func() (sourceTree, error) { return tree, nil })
	})}
}

// hash returns the hash of the contents that a file of std or the runtime, named like std/core/core.c, has in this build.
func (s *sharedSources) hash(name string) (string, bool) {
	data, err := fs.ReadFile(s.dirs, path.Clean(name))
	if err != nil {
		return "", false
	}
	return pkg.HashBytes(data), true
}

// fromSharedDir returns a package of std or a locked dependency with the paths that lead to its files from the directory
// of sharedSources, where the C compiler runs: std/core for std's, and absolute ones for a dependency's.
func fromSharedDir(p *pkg.Package) (*pkg.Package, error) {
	out := *p
	out.CFiles, out.HFiles = slices.Clone(p.CFiles), slices.Clone(p.HFiles)
	paths := []*string{&out.Dir, &out.SourceRoot}
	for _, files := range [][]string{out.CFiles, out.HFiles} {
		for i := range files {
			paths = append(paths, &files[i])
		}
	}
	for _, path := range paths {
		abs, err := filepath.Abs(*path)
		if err != nil {
			return nil, err
		}
		*path = abs
	}
	if p.DepName == "" {
		root := out.SourceRoot
		for _, path := range paths {
			*path = "std" + strings.TrimPrefix(*path, root)
		}
	}
	return &out, nil
}

// lockedNameFlags returns the C compiler's options for the names of files in p if it is a locked dependency: what the
// compiler reads from the cache is called @org/pkg/... in __FILE__, and what a #line directive calls @org/pkg/... is a
// file in the cache for a debugger.
func lockedNameFlags(cfg CCConfig, p *pkg.Package) []string {
	if p.DepName == "" || isTCC(cfg.Compiler) {
		return nil
	}
	flags := []string{"-fdebug-prefix-map=" + p.DepName + "/=" + p.SourceRoot + "/"}
	if !strings.Contains(p.SourceRoot, "=") { // an "=" would end the old name; without the option, __FILE__ is the path in the cache
		flags = append(flags, "-fmacro-prefix-map="+p.SourceRoot+"/="+p.DepName+"/")
	}
	return flags
}

// absIncludeFlags makes the relative directories that include options name absolute, for a C compiler that runs elsewhere.
// pkg-config prints such options when PKG_CONFIG_PATH is relative.
func absIncludeFlags(flags []string) []string {
	out := slices.Clone(flags)
	for i, flag := range out {
		for _, opt := range []string{"-I", "-isystem", "-iquote", "-idirafter"} {
			dir, ok := strings.CutPrefix(flag, opt)
			if i > 0 && out[i-1] == opt {
				dir, opt, ok = flag, "", true
			}
			if !ok || dir == "" || filepath.IsAbs(dir) {
				continue
			}
			if info, err := os.Stat(dir); err != nil || !info.IsDir() {
				continue // such as "=/include", which is below the sysroot
			}
			if abs, err := filepath.Abs(dir); err == nil {
				out[i] = opt + abs
			}
			break
		}
	}
	return out
}
