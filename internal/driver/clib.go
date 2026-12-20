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

// Cache by the full requirement. Two dependencies can constrain the same library differently.
type cLibs map[pkg.CLibrary]cLib

func (c cLibs) cflags(p *pkg.Package) ([]string, error) {
	var out []string
	for _, req := range p.Link {
		lib, ok := c[req]
		if !ok {
			var err error
			lib, err = resolveCLib(req)
			if err != nil {
				return nil, fmt.Errorf("package %q: %w", p.ImportPath, err)
			}
			c[req] = lib
		}
		out = append(out, lib.cflags...)
	}
	return out, nil
}

// Ask pkg-config for flags subject to both bounds. It expects the name before each comparison,
// e.g. "openssl >= 3, openssl < 4". Only an unknown, unconstrained library can fall back to -l.
func resolveCLib(req pkg.CLibrary) (cLib, error) {
	query := strings.Replace(req.String(), ", ", ", "+req.Name+" ", 1)
	cflags, err := pkgConfig("--cflags", query)
	if err == nil {
		ldflags, err := pkgConfig("--libs", query)
		if err != nil {
			return cLib{}, fmt.Errorf("pkg-config --libs %s: %w", req, err)
		}
		return cLib{cflags: cflags, ldflags: ldflags}, nil
	}
	if found, err := pkgConfig("--modversion", req.Name); err == nil && len(found) > 0 {
		return cLib{}, fmt.Errorf("C library %s is needed, found %s: pkg-config could not resolve its flags", req, found[0])
	}
	if req.MinVersion == "" && req.BelowVersion == "" {
		return cLib{ldflags: []string{"-l" + req.Name}}, nil
	}
	if errors.Is(err, exec.ErrNotFound) {
		return cLib{}, fmt.Errorf("C library %s is needed, but pkg-config is not installed", req)
	}
	return cLib{}, fmt.Errorf("C library %s is needed, but pkg-config does not know %s", req, req.Name)
}

// linkFlags returns the flags for every library that pkgs, listed dependencies first, link. A library follows
// whatever uses it, since a linker may search a static library only for what it already knows is missing: so those of
// dependents come first, and one named several times goes where it is named last.
func (c cLibs) linkFlags(pkgs []*pkg.Package) []string {
	var order []pkg.CLibrary // in reverse
	seen := make(map[string]bool)
	for _, p := range pkgs {
		for _, lib := range slices.Backward(p.Link) {
			if !seen[lib.Name] {
				seen[lib.Name] = true
				order = append(order, lib)
			}
		}
	}
	var out []string
	for _, req := range slices.Backward(order) {
		out = append(out, c[req].ldflags...)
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
