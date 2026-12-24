package driver

import (
	"cmp"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"

	"aster-lang/internal/pkg"
)

// Panics call every file by a name that says nothing about where it is (see pkg.Package.SourceName). Debug information and
// errors have to lead to the file itself, so they have its path.
//
// The objects of std/*, the runtime and locked dependencies are compiled once per machine, and every project uses them.
// The next build may find the same std elsewhere, and the first directory may be gone or changed. So these packages are
// compiled from copies in the cache, in directories that are named after their contents:
//
//	<cache>/toolchain/<hash>/std, .../runtime   where the embedded toolchain is unpacked, too
//	<cache>/src/<sha256>                        a locked dependency, as `aster fetch` put it there
//
// With Options.DebugStd nothing is shared, and std and the runtime are compiled where they are.

// toolchainDirs is a std/ and a runtime/ as one tree like aster.Toolchain, by the directory that each is in.
type toolchainDirs map[string]string

func (t toolchainDirs) Open(name string) (fs.File, error) {
	top, rest, _ := strings.Cut(name, "/")
	dir := t[top]
	if dir == "" {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
	}
	return os.DirFS(dir).Open(cmp.Or(rest, "."))
}

// nameOf returns the name that the file at path has in the tree, such as std/core/core.c, if it is there.
func (t toolchainDirs) nameOf(file string) (string, bool) {
	for top, dir := range t {
		if rest, ok := strings.CutPrefix(filepath.Clean(file), dir+string(filepath.Separator)); ok {
			return path.Join(top, filepath.ToSlash(rest)), true
		}
	}
	return "", false
}

// hash returns the hash of the contents of a file, given by its name in the tree.
func (t toolchainDirs) hash(name string) (string, bool) {
	data, err := fs.ReadFile(t, name)
	if err != nil {
		return "", false
	}
	return pkg.HashBytes(data), true
}

// toolchainSources is the std and runtime of a build.
type toolchainSources struct {
	// found is where they are.
	found toolchainDirs
	// compiled returns where the C compiler reads them: the copies in the cache, which it makes when first called, so that
	// a build that compiles nothing does not read all of std.
	compiled func() (toolchainDirs, error)
}

// newToolchainSources takes std from pkgs, the packages of the build, and keeps copies in cacheDir, the machine-wide
// cache, unless inPlace is set.
func newToolchainSources(pkgs []*pkg.Package, runtimeDir, cacheDir string, inPlace bool) (*toolchainSources, error) {
	found := toolchainDirs{"runtime": runtimeDir}
	for _, p := range pkgs {
		if p.SourceBase == "std" {
			found["std"] = p.SourceRoot
			break
		}
	}
	for top, dir := range found {
		abs, err := filepath.Abs(dir)
		if err != nil {
			return nil, err
		}
		found[top] = abs
	}
	return &toolchainSources{found: found, compiled: sync.OnceValues(func() (toolchainDirs, error) {
		if inPlace {
			return found, nil
		}
		parent, err := filepath.Abs(filepath.Join(cacheDir, "toolchain"))
		if err != nil {
			return nil, err
		}
		// The embedded toolchain has just been unpacked, and checked, there.
		if home := filepath.Dir(found["runtime"]); filepath.Dir(home) == parent && found["std"] == filepath.Join(home, "std") {
			return found, nil
		}
		tree, err := readSourceTree(found)
		if err != nil {
			return nil, err
		}
		dir, err := storeSourceTree(parent, tree.hash(), func() (sourceTree, error) { return tree, nil })
		if err != nil {
			return nil, err
		}
		return toolchainDirs{"std": filepath.Join(dir, "std"), "runtime": filepath.Join(dir, "runtime")}, nil
	})}, nil
}

// packageAt returns p with absolute paths, as if its SourceRoot were root.
func packageAt(p *pkg.Package, root string) (*pkg.Package, error) {
	from, err := filepath.Abs(p.SourceRoot)
	if err != nil {
		return nil, err
	}
	if root, err = filepath.Abs(root); err != nil {
		return nil, err
	}
	move := func(file string) string {
		abs, absErr := filepath.Abs(file)
		if absErr != nil {
			err = absErr
		}
		if rest, ok := strings.CutPrefix(abs, from); ok {
			return root + rest
		}
		return abs
	}
	moveAll := func(files []string) []string {
		out := make([]string, len(files))
		for i, file := range files {
			out[i] = move(file)
		}
		return out
	}
	out := *p
	out.SourceRoot, out.Dir = root, move(p.Dir)
	out.Files, out.CFiles, out.HFiles = moveAll(p.Files), moveAll(p.CFiles), moveAll(p.HFiles)
	return &out, err
}

// cNameFlags returns the C compiler's options that make __FILE__ in the C files of p, which has absolute paths, what
// panics in Aster code call a file. An old compiler has no such option, and an "=" in the path would end it too early for
// some. __FILE__ is the path then.
func cNameFlags(cfg CCConfig, p *pkg.Package) []string {
	if len(p.CFiles)+len(p.HFiles) == 0 || strings.Contains(p.SourceRoot, "=") || !cfg.hasMacroPrefixMap() {
		return nil
	}
	base := p.SourceBase
	if base != "" {
		base += "/"
	}
	return []string{"-fmacro-prefix-map=" + strings.TrimSuffix(p.SourceRoot, "/") + "/=" + base}
}

// errorAt makes a C compiler's error lead to the files in found, which it knows by their copies in compiled.
func errorAt(err error, compiled, found toolchainDirs) error {
	text := err.Error()
	for top, dir := range compiled {
		text = strings.ReplaceAll(text, dir+"/", found[top]+"/")
	}
	return errors.New(text)
}
