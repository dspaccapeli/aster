package driver

import (
	"errors"
	"fmt"
	"os/exec"
	"slices"
	"strings"

	"aster-lang/internal/pkg"
)

// cLib holds the flags that compiling against and linking an installed C library need on this machine.
type cLib struct {
	cflags, ldflags []string
}

// cLibs remembers the libraries named by `link` in aster.pkg files that a build has already looked up.
type cLibs map[string]cLib

// find asks pkg-config for a library's flags. Without pkg-config, or for a library it does not know (libm has no
// entry, for one), the name is what follows -l, and the library must be where the C compiler looks by default.
func (c cLibs) find(name string) cLib {
	if lib, ok := c[name]; ok {
		return lib
	}
	lib := cLib{ldflags: []string{"-l" + name}}
	if cflags, err := pkgConfig("--cflags", name); err == nil {
		if ldflags, err := pkgConfig("--libs", name); err == nil {
			lib = cLib{cflags: cflags, ldflags: ldflags}
		}
	}
	c[name] = lib
	return lib
}

// cflags returns the compiler flags for the libraries p links, once it has checked their versions.
func (c cLibs) cflags(p *pkg.Package) ([]string, error) {
	var out []string
	for _, lib := range p.Link {
		if err := checkVersion(lib); err != nil {
			return nil, fmt.Errorf("package %q: %w", p.ImportPath, err)
		}
		out = append(out, c.find(lib.Name).cflags...)
	}
	return out, nil
}

// checkVersion reports an error unless the installed library's version is within the limits asked for. Only pkg-config
// knows which version is installed, so limits cannot be met without it.
func checkVersion(lib pkg.CLibrary) error {
	if lib.MinVersion == "" && lib.BelowVersion == "" {
		return nil
	}
	found, err := pkgConfig("--modversion", lib.Name)
	if errors.Is(err, exec.ErrNotFound) {
		return fmt.Errorf("C library %s is needed, but pkg-config, which tells the installed version, is not installed", lib)
	}
	if err != nil || len(found) == 0 {
		return fmt.Errorf("C library %s is needed, but pkg-config does not know %s; is it installed, with its development files?", lib, lib.Name)
	}
	atLeast := func(version string) bool {
		_, err := pkgConfig("--atleast-version="+version, lib.Name)
		return err == nil
	}
	if (lib.MinVersion != "" && !atLeast(lib.MinVersion)) || (lib.BelowVersion != "" && atLeast(lib.BelowVersion)) {
		return fmt.Errorf("C library %s is needed, found %s", lib, found[0])
	}
	return nil
}

// linkFlags returns the flags for every library that pkgs, listed dependencies first, link. A library follows
// whatever uses it, since a linker may search a static library only for what it already knows is missing: so those of
// dependents come first, and one named several times goes where it is named last.
func (c cLibs) linkFlags(pkgs []*pkg.Package) []string {
	var names []string // in reverse
	for _, p := range pkgs {
		for _, lib := range slices.Backward(p.Link) {
			if !slices.Contains(names, lib.Name) {
				names = append(names, lib.Name)
			}
		}
	}
	var out []string
	for _, name := range slices.Backward(names) {
		out = append(out, c.find(name).ldflags...)
	}
	return out
}

func pkgConfig(query, name string) ([]string, error) {
	out, err := exec.Command("pkg-config", query, name).Output()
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
