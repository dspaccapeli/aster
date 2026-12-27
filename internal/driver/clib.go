package driver

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"aster-lang/internal/pkg"
)

// cLib holds the flags that compiling against and linking a C library need on this machine.
type cLib struct {
	cflags, ldflags []string
	// undescribed is the library's name if neither pkg-config nor a .pc file knows it. The linker may still find it, as
	// it does libm.
	undescribed string
}

// cLibs has the libraries of a build by cLibKey.
type cLibs map[string]cLib

// cLibKey identifies a library that p names. Two dependencies can constrain the same installed library differently, and
// each may bring libraries of its own.
func cLibKey(p *pkg.Package, lib pkg.CLibrary) string {
	if lib.Path != "" {
		return filepath.Join(p.ManifestDir, filepath.FromSlash(lib.Path), "lib"+lib.Name+".a")
	}
	return lib.Requirement()
}

func (c cLibs) cflags(p *pkg.Package) ([]string, error) {
	var out []string
	for _, need := range p.Link {
		key := cLibKey(p, need)
		lib, ok := c[key]
		if !ok {
			var err error
			if need.Path != "" {
				lib, err = bundledCLib(filepath.Join(p.ManifestDir, filepath.FromSlash(need.Path)), need)
			} else {
				lib, err = resolveCLib(need)
			}
			if err != nil {
				return nil, fmt.Errorf("package %q: %w", p.ImportPath, err)
			}
			c[key] = lib
		}
		out = append(out, lib.cflags...)
	}
	return out, nil
}

// bundledCLib finds the file for this platform of a library that comes with a package, in dir.
func bundledCLib(dir string, lib pkg.CLibrary) (cLib, error) {
	platform, name := runtime.GOOS+"-"+runtime.GOARCH, "lib"+lib.Name+".a"
	file, err := filepath.Abs(filepath.Join(dir, platform, name))
	if err != nil {
		return cLib{}, err
	}
	if fileExists(file) {
		return cLib{ldflags: []string{file}}, nil
	}
	var others []string
	entries, _ := os.ReadDir(dir) // a missing directory has none
	for _, e := range entries {
		if fileExists(filepath.Join(dir, e.Name(), name)) {
			others = append(others, e.Name())
		}
	}
	if len(others) == 0 {
		return cLib{}, fmt.Errorf("the C library %s should come with the package, but there is no %s", lib.Name, file)
	}
	return cLib{}, fmt.Errorf("the C library %s comes with the package ready-built for %s, but not for %s", lib.Name, strings.Join(others, ", "), platform)
}

// pkgConfigTool is the program that knows the installed C libraries. A test changes it to one that does not exist.
var pkgConfigTool = "pkg-config"

// resolveCLib finds an installed library. pkg-config knows where they are, and without it, their .pc files say so. Only
// an unknown, unconstrained library can fall back to -l.
func resolveCLib(lib pkg.CLibrary) (cLib, error) {
	name, req := lib.Name, lib.Requirement()
	if req == "c++" { // the C++ runtime, whose name depends on the platform
		if runtime.GOOS == "linux" {
			name = "stdc++"
		}
		return cLib{ldflags: []string{"-l" + name}, undescribed: name}, nil
	}
	fallback := cLib{ldflags: []string{"-l" + name}, undescribed: name}
	// It expects the name before each comparison, e.g. "openssl >= 3, openssl < 4".
	query := strings.Replace(req, ", ", ", "+name+" ", 1)
	cflags, err := pkgConfig("--cflags", query)
	if errors.Is(err, exec.ErrNotFound) {
		dirs := pcDirs()
		found, err := readPC(lib, dirs)
		if !errors.Is(err, errNoPC) {
			return found, err
		}
		if req == name {
			return fallback, nil
		}
		return cLib{}, fmt.Errorf("the C library %s is needed, but its version is unknown: pkg-config is not installed, and there is no %s.pc in %s",
			req, name, strings.Join(dirs, ", "))
	}
	if err == nil {
		ldflags, err := pkgConfig("--libs", query)
		if err != nil {
			return cLib{}, fmt.Errorf("pkg-config --libs %s: %w", req, err)
		}
		return cLib{cflags: cflags, ldflags: ldflags}, nil
	}
	if found, err := pkgConfig("--modversion", name); err == nil && len(found) > 0 {
		return cLib{}, fmt.Errorf("C library %s is needed, found %s: pkg-config could not resolve its flags", req, found[0])
	}
	if req == name {
		return fallback, nil
	}
	return cLib{}, fmt.Errorf("C library %s is needed, but pkg-config does not know %s", req, name)
}

// linkFlags returns the flags for every library that pkgs, listed dependencies first, link. A library follows
// whatever uses it, since a linker may search a static library only for what it already knows is missing: so those of
// dependents come first, and one named several times goes where it is named last.
func (c cLibs) linkFlags(pkgs []*pkg.Package) ([]string, error) {
	type use struct {
		p   *pkg.Package
		lib pkg.CLibrary
	}
	var order []use // in reverse
	seen := make(map[string]use)
	for _, p := range pkgs {
		for _, lib := range slices.Backward(p.Link) {
			first, dup := seen[lib.Name]
			if !dup {
				seen[lib.Name] = use{p, lib}
				order = append(order, use{p, lib})
				continue
			}
			// The linker would take each function from whichever copy comes first.
			if (lib.Path != "" || first.lib.Path != "") && cLibKey(p, lib) != cLibKey(first.p, first.lib) {
				return nil, fmt.Errorf("packages %q and %q each use a C library %s of their own, and a program can only have one", first.p.ImportPath, p.ImportPath, lib.Name)
			}
		}
	}
	var out []string
	for _, u := range slices.Backward(order) {
		out = append(out, c[cLibKey(u.p, u.lib)].ldflags...)
	}
	return out, nil
}

// withInstallHint adds to a C compiler's or linker's error which of the build's libraries are not installed. If they all
// are, otherwise says more about the error.
func (c cLibs) withInstallHint(cfg CCConfig, err error, otherwise func(error) error) error {
	var missing []string
	for _, lib := range c {
		if lib.undescribed != "" && !canLink(cfg, lib.undescribed) {
			missing = append(missing, lib.undescribed)
		}
	}
	if len(missing) == 0 {
		return otherwise(err)
	}
	slices.Sort(missing)
	name := missing[0]
	how := fmt.Sprintf("sudo apt install lib%s-dev", strings.TrimPrefix(name, "lib"))
	if runtime.GOOS == "darwin" {
		how = "brew install " + name
	}
	how = fmt.Sprintf("Install it with its headers, for example: %s (the package may have a slightly different name)", how)
	if _, lookErr := exec.LookPath(pkgConfigTool); lookErr != nil {
		how += ". If it is installed, install pkg-config too, which knows where"
	}
	return fmt.Errorf("%s\nnote: the C library %s was not found on this machine. %s", strings.TrimRight(err.Error(), "\n"), strings.Join(missing, ", "), how)
}

// canLink reports whether the linker finds an installed library by its name alone.
func canLink(cfg CCConfig, name string) bool {
	dir, err := os.MkdirTemp("", "aster-lib-*")
	if err != nil {
		return true // unknown, so say nothing
	}
	defer os.RemoveAll(dir)
	src := filepath.Join(dir, "main.c")
	if err := os.WriteFile(src, []byte("int main(void) { return 0; }\n"), 0644); err != nil {
		return true
	}
	return cfg.run("linking", append(cfg.linkFlags(), src, "-l"+name, "-o", filepath.Join(dir, "main"))) == nil
}

func pkgConfig(query, name string) ([]string, error) {
	out, err := exec.Command(pkgConfigTool, query, name).Output()
	if err != nil {
		return nil, err
	}
	return splitFlags(string(out)), nil
}

// splitFlags splits pkg-config's output at spaces, except those it escapes with a backslash.
func splitFlags(s string) []string {
	var out []string
	var cur strings.Builder
	for i := 0; i < len(s); i++ {
		switch ch := s[i]; {
		case ch == '\\' && i+1 < len(s):
			i++
			cur.WriteByte(s[i])
		case ch == ' ' || ch == '\t' || ch == '\r' || ch == '\n':
			if cur.Len() > 0 {
				out = append(out, cur.String())
				cur.Reset()
			}
		default:
			cur.WriteByte(ch)
		}
	}
	if cur.Len() > 0 {
		out = append(out, cur.String())
	}
	return out
}

// withLinkHint says how to name a C library when linking failed because a symbol has no definition.
func withLinkHint(err error) error {
	if !strings.Contains(strings.ToLower(err.Error()), "undefined") {
		return err
	}
	return fmt.Errorf("%s\nnote: if a missing symbol belongs to an installed C library, name the library in %s: link = [\"sqlite3\"]",
		strings.TrimRight(err.Error(), "\n"), pkg.ManifestFile)
}
