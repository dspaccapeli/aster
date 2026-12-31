package driver

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"aster-lang/internal/codegen"
	"aster-lang/internal/diag"
	"aster-lang/internal/pkg"
	"aster-lang/internal/version"
)

// LoadInterface returns the interface of a package, with those that it mentions in Deps, and the package's name. path is what
// an import in the project of the working directory says, or a directory that starts with a dot or slash.
//
// The interfaces of std and of locked dependencies are kept in the machine-wide cache, apart from those of builds: to find
// one of a build takes the hash of the compiler, which alone takes longer than all of this. The project's own packages
// change, so they are checked each time and nothing of them is written.
func LoadInterface(path string, opts Options) (*pkg.Interface, string, error) {
	pkgs, name, err := discoverNamed(path, opts)
	if err != nil {
		return nil, "", err
	}
	cache := newIfaceCache(opts)
	ifaces := make(map[string]*pkg.Interface)
	keys := make(map[string]string)
	for _, p := range pkgs {
		src, err := readPackage(p)
		if err != nil {
			return nil, "", err
		}
		iface, key := cache.load(p, src.hash, keys)
		if iface == nil {
			cp, err := checkPackage(p, src, ifaces)
			if err != nil {
				return nil, "", err
			}
			iface = cp.iface
			cache.store(p, key, iface)
		}
		setDeps(iface, ifaces)
		ifaces[p.ImportPath], keys[p.ImportPath] = iface, key
	}
	return ifaces[pkgs[len(pkgs)-1].ImportPath], name, nil
}

// discoverNamed finds the package that LoadInterface is asked for, last, after all that it needs.
func discoverNamed(path string, opts Options) (pkgs []*pkg.Package, name string, err error) {
	root, err := filepath.Abs(".")
	if err != nil {
		return nil, "", err
	}
	if project, ok := pkg.FindProjectRoot(root); ok {
		root = project
	}
	if filepath.IsAbs(path) || path == "." || path == ".." || strings.HasPrefix(path, "./") || strings.HasPrefix(path, "../") {
		dir, err := filepath.Abs(path)
		if err != nil {
			return nil, "", err
		}
		stdDir, err := stdDirFor(opts, dir)
		if err != nil {
			return nil, "", err
		}
		entry := stdImportPath(stdDir, dir)
		if entry != "" {
			pkgs, _, _, err = discover(root, opts, pkg.DiscoverOptions{RootDir: root, StdDir: stdDir, EntryPkg: entry})
			return pkgs, entry, err
		}
		if project, ok := pkg.FindProjectRoot(dir); ok {
			root = project
		}
		entry, err = filepath.Rel(root, dir)
		if err != nil || !filepath.IsLocal(entry) {
			root, entry = filepath.Dir(dir), filepath.Base(dir)
		}
		entry = filepath.ToSlash(entry)
		pkgs, _, _, err = discover(dir, opts, pkg.DiscoverOptions{RootDir: root, StdDir: stdDir, EntryPkg: entry, EntryDir: dir})
		if err != nil {
			return nil, "", err
		}
		return pkgs, (&Workspace{base: root}).nameOf(pkgs[len(pkgs)-1], false), nil
	}
	stdDir, err := stdDirFor(opts, root)
	if err != nil {
		return nil, "", err
	}
	pkgs, _, _, err = discover(root, opts, pkg.DiscoverOptions{RootDir: root, StdDir: stdDir, EntryPkg: path})
	if err != nil {
		var missing *pkg.EntryPackageError
		if errors.As(err, &missing) && dirExists(filepath.Join(stdDir, path)) {
			suggestion := fmt.Errorf("package %q not found; did you mean std/%s?", path, path)
			err = diag.WithCode(diag.Import, &pkg.EntryPackageError{Err: suggestion})
		}
		return nil, "", err
	}
	return pkgs, path, nil
}

func dirExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// ifaceCache keeps the interfaces of packages that do not change, one file for each package directory.
type ifaceCache struct {
	dir      string // "" if there is no cache
	compiler string // tells apart compilers, which may write interfaces differently
}

type cachedIface struct {
	Key   string         `json:"key"`
	Iface *pkg.Interface `json:"iface"`
}

func newIfaceCache(opts Options) ifaceCache {
	base := resolveGlobalCacheDir(opts)
	id, err := compilerStamp()
	if base == "" || err != nil {
		return ifaceCache{}
	}
	return ifaceCache{dir: filepath.Join(base, "iface"), compiler: id}
}

// compilerStamp identifies the compiler like compilerHash, but by the size and time of its file, without reading it.
func compilerStamp() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	info, err := os.Stat(exe)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%s %s %d %d", version.Number, exe, info.Size(), info.ModTime().UnixNano()), nil
}

func (c ifaceCache) file(p *pkg.Package) string {
	return filepath.Join(c.dir, codegen.SanitizePkgName(p.ImportPath)+"-"+pkg.HashBytes([]byte(absPath(p.Dir)))[:16]+".iface")
}

// load returns the interface of p, or nil if it is not there or was made from something else, and the key to store it with.
// hash is that of its files, and keys has the keys of its imports.
func (c ifaceCache) load(p *pkg.Package, hash string, keys map[string]string) (*pkg.Interface, string) {
	var id strings.Builder
	fmt.Fprintf(&id, "%q %q %q %s", c.compiler, p.ImportPath, absPath(p.Dir), hash)
	for _, dep := range p.Imports {
		fmt.Fprintf(&id, " %q %s", dep, keys[dep])
	}
	key := pkg.HashBytes([]byte(id.String()))
	if c.dir == "" || !p.Immutable {
		return nil, key
	}
	data, err := os.ReadFile(c.file(p))
	if err != nil {
		return nil, key
	}
	var have cachedIface
	if json.Unmarshal(data, &have) != nil || have.Key != key {
		return nil, key
	}
	return have.Iface, key
}

// store keeps an interface for the next time. If that fails, it is only made again then.
func (c ifaceCache) store(p *pkg.Package, key string, iface *pkg.Interface) {
	if c.dir == "" || !p.Immutable {
		return
	}
	data, err := json.Marshal(cachedIface{Key: key, Iface: iface})
	if err = errors.Join(err, os.MkdirAll(c.dir, 0755)); err == nil {
		_ = pkg.WriteFileAtomic(c.file(p), data, 0644)
	}
}
