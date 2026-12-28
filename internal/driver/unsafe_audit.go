package driver

import (
	"fmt"
	"path/filepath"

	"aster-lang/internal/ast"
	"aster-lang/internal/diag"
	"aster-lang/internal/pkg"
)

// detectUnsafe reports whether package p uses any unsafe capability (ready-built libraries, companion .c files, linked C libraries,
// extern "C" declarations, unsafe impl, unsafe fn, or unsafe blocks) and returns a human-readable reason.
func detectUnsafe(p *pkg.Package, astFile *ast.File, fs *diag.FileSet) (bool, string) {
	for _, lib := range p.Link { // first, since nobody can read what it does
		if lib.Path != "" {
			return true, fmt.Sprintf("contains the ready-built library %q", lib.Name)
		}
	}
	if len(p.CFiles) > 0 {
		return true, fmt.Sprintf("companion C file %s", filepath.Base(p.CFiles[0]))
	}
	if len(p.Link) > 0 {
		return true, fmt.Sprintf("links C library %q", p.Link[0].Name)
	}
	if astFile == nil {
		return false, ""
	}
	for _, d := range astFile.Decls {
		if d.Kind == ast.DeclExternFn {
			return true, fmt.Sprintf("%s: extern %q declaration %q", formatPos(fs, d.Span), d.ABI, d.Name)
		}
		if d.Kind == ast.DeclImpl && d.Unsafe {
			reason := ""
			for _, attr := range d.Attrs {
				if attr.Name == "because" {
					reason = fmt.Sprintf(", because %q", attr.Text)
				}
			}
			return true, fmt.Sprintf("%s: unsafe impl %s for %s%s", formatPos(fs, d.Span), d.TraitName, d.Name, reason)
		}
		if d.Unsafe {
			return true, fmt.Sprintf("%s: unsafe fn %q", formatPos(fs, d.Span), d.Name)
		}
	}
	for _, s := range astFile.Stmts {
		if s.Unsafe {
			return true, fmt.Sprintf("%s: unsafe block", formatPos(fs, s.Span))
		}
	}
	return false, ""
}

func formatPos(fs *diag.FileSet, span diag.Span) string {
	if fs == nil {
		return "<unknown>"
	}
	pos := fs.Position(span)
	return fmt.Sprintf("%s:%d:%d", filepath.Base(pos.File), pos.Line, pos.Col)
}

// checkAllowUnsafe verifies that an external dependency using unsafe is explicitly listed in the
// root aster.pkg's allow_unsafe list (dependency-level "@org/pkg" covers subpackages too).
func checkAllowUnsafe(p *pkg.Package, usesUnsafe bool, reason string, allowed map[string]bool) error {
	if p.DepName == "" || !usesUnsafe {
		return nil
	}
	if allowed[p.DepName] {
		return nil
	}
	return diag.WithCode(diag.UnsafeNotAllowed, fmt.Errorf("external package %q (from %s) uses unsafe (%s), which is not allowed; add %q to allow_unsafe in %s",
		p.ImportPath, p.DepName, reason, p.DepName, pkg.ManifestFile))
}
