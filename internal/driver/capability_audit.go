package driver

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"aster-lang/internal/ast"
	"aster-lang/internal/diag"
	"aster-lang/internal/lexer"
	"aster-lang/internal/parser"
	"aster-lang/internal/pkg"
)

// An external package may use `unsafe` (pkg.Unsafe) and import restricted packages only if [allow] in the project's aster.pkg
// says so. Which packages are restricted is up to the aster.pkg of std and of each dependency; the compiler names none.

// allowed reports whether [allow] covers all that a package uses. It is asked for each package of a build, also for one that
// the cache has, so it reads no files. notAllowedError says what is missing.
func allowed(p *pkg.Package, usesUnsafe bool, manifest *pkg.Manifest) bool {
	if p.DepName == "" {
		return true
	}
	if usesUnsafe && !manifest.Allows(p.DepName, pkg.Unsafe) {
		return false
	}
	for imp := range p.Restricted {
		if !manifest.Allows(p.DepName, imp) {
			return false
		}
	}
	return true
}

// usesUnsafe reports whether a package needs pkg.Unsafe.
func usesUnsafe(p *pkg.Package, astFile *ast.File) bool {
	native, _ := findNative(p)
	code, _ := findUnsafe(astFile)
	return native != "" || code != ""
}

// findNative says what a package has that is not written in Aster, and names the file to look at. It returns "" for nothing.
func findNative(p *pkg.Package) (what, file string) {
	manifest := filepath.Join(p.ManifestDir, pkg.ManifestFile)
	for _, lib := range p.Link { // first, since nobody can read what it does
		if lib.Path != "" {
			return fmt.Sprintf("contains the ready-built library %q", lib.Name), manifest
		}
	}
	if len(p.CFiles) > 0 {
		return "companion C file " + filepath.Base(p.CFiles[0]), p.CFiles[0]
	}
	if len(p.Link) > 0 {
		return fmt.Sprintf("links C library %q", p.Link[0].Name), manifest
	}
	return "", ""
}

// findUnsafe says what in a package's source needs pkg.Unsafe, and where the first such thing is. It returns "" for nothing.
func findUnsafe(astFile *ast.File) (what string, at diag.Span) {
	for _, d := range astFile.Decls {
		switch {
		case d.Kind == ast.DeclExternFn:
			return fmt.Sprintf("extern %q declaration %q", d.ABI, d.Name), d.Span
		case d.Kind == ast.DeclImpl && d.Unsafe:
			what := fmt.Sprintf("unsafe impl %s for %s", d.TraitName, d.Name)
			for _, attr := range d.Attrs {
				if attr.Name == "because" {
					what += fmt.Sprintf(", because %q", attr.Text)
				}
			}
			return what, d.Span
		case d.Unsafe:
			return fmt.Sprintf("unsafe fn %q", d.Name), d.Span
		}
	}
	for _, s := range astFile.Stmts {
		if s.Unsafe {
			return "unsafe block", s.Span
		}
	}
	return "", diag.Span{}
}

// capabilityUse is a place where a dependency uses something that [allow] is about.
type capabilityUse struct {
	name string // as [allow] would call it: pkg.Unsafe, or the entry of `restricted`
	path string // what [allow] has to cover: pkg.Unsafe, or the import, which can be below that entry
	what string // what needs pkg.Unsafe
	at   diag.Span
}

// findUses finds what an external package uses that [allow] is about, whether or not it is allowed: the first use of
// pkg.Unsafe in each file, and each restricted import. It adds the files that it reads to fs, and their syntax errors to diags.
// In a file with such errors it may miss some.
func findUses(p *pkg.Package, fs *diag.FileSet, diags *diag.Bag) ([]capabilityUse, error) {
	var uses []capabilityUse
	if what, file := findNative(p); what != "" {
		src, err := os.ReadFile(file)
		if err != nil {
			return nil, err
		}
		at := diag.Span{File: fs.AddFile(file, src).ID, End: 1}
		if link := linkLine.FindSubmatchIndex(src); link != nil && filepath.Base(file) == pkg.ManifestFile {
			at.Start, at.End = link[2], link[3]
		}
		uses = append(uses, capabilityUse{pkg.Unsafe, pkg.Unsafe, what, at})
	}
	for _, path := range p.Files {
		src, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		file := fs.AddFile(path, src)
		astFile := parser.Parse(file.ID, lexer.Scan(file, diags), diags)
		for _, imp := range astFile.Imports {
			if entry := p.Restricted[imp.Path]; entry != "" {
				uses = append(uses, capabilityUse{entry, imp.Path, "", imp.Span})
			}
		}
		if what, at := findUnsafe(astFile); what != "" {
			uses = append(uses, capabilityUse{pkg.Unsafe, pkg.Unsafe, what, at})
		}
	}
	return uses, nil
}

// findNotAllowed is findUses for those that [allow] does not cover. Syntax errors come up once what it did find is allowed.
func findNotAllowed(p *pkg.Package, manifest *pkg.Manifest, fs *diag.FileSet) ([]capabilityUse, error) {
	uses, err := findUses(p, fs, &diag.Bag{})
	return slices.DeleteFunc(uses, func(u capabilityUse) bool { return manifest.Allows(p.DepName, u.path) }), err
}

// linkLine finds where an aster.pkg names C libraries.
var linkLine = regexp.MustCompile(`(?m)^[ \t]*(link)[ \t]*=`)

// notAllowedError says what the external packages among pkgs use that [allow] does not cover: one error per dependency, with the
// line that would allow all of it.
func notAllowedError(pkgs []*pkg.Package, manifest *pkg.Manifest) error {
	fs := diag.NewFileSet()
	missing := make(map[string][]capabilityUse)
	for _, p := range pkgs {
		if p.DepName == "" {
			continue
		}
		uses, err := findNotAllowed(p, manifest, fs)
		if err != nil {
			return err
		}
		for _, u := range uses {
			if !slices.ContainsFunc(missing[p.DepName], func(m capabilityUse) bool { return m.name == u.name }) {
				missing[p.DepName] = append(missing[p.DepName], u)
			}
		}
	}
	diags := &diag.Bag{Stage: diag.CapabilityNotAllowed}
	for depName, uses := range missing {
		slices.SortFunc(uses, func(a, b capabilityUse) int { return pkg.CompareCapabilities(a.name, b.name) })
		names, list := make([]string, len(uses)), slices.Clone(manifest.Allow[depName])
		for i, u := range uses {
			names[i] = fmt.Sprintf("%q", u.name)
			if u.what != "" {
				names[i] += " (" + u.what + ")"
			}
			list = append(list, u.name)
		}
		slices.SortFunc(list, pkg.CompareCapabilities)
		d := diags.Add(uses[0].at, "%s does not allow %q to use %s", pkg.ManifestFile, depName, strings.Join(names, ", "))
		for _, u := range uses[1:] {
			d.Label(u.at, "%q is used here", u.name)
		}
		change := "add this line"
		if _, has := manifest.Allow[depName]; has {
			change = "change its line to this"
		}
		d.Note("if you trust it with that, %s under [allow] in %s:\n%s", change, pkg.ManifestFile, allowLine(depName, list))
	}
	return diags.Err(fs)
}

// allowLine is a line of [allow].
func allowLine(depName string, list []string) string {
	quoted := make([]string, len(list))
	for i, name := range list {
		quoted[i] = fmt.Sprintf("%q", name)
	}
	return fmt.Sprintf("%q = [%s]", depName, strings.Join(quoted, ", "))
}
