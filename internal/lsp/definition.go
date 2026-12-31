package lsp

import (
	"aster-lang/internal/ast"
	"aster-lang/internal/diag"
	"aster-lang/internal/driver"
	"aster-lang/internal/semantic"
)

// newResolver returns the resolver for an analysis, or nil if the analysis has not come far enough to have names.
func newResolver(res *driver.AnalysisResult, overlays map[string][]byte, cache semantic.ASTCache) *semantic.Resolver {
	if res == nil || res.Checked == nil || res.Checked.File == nil || res.FileSet == nil {
		return nil
	}
	return semantic.NewResolver(res, func(path string) (*diag.FileSet, *ast.File) { return cache.Parse(path, overlays) })
}

func computeDefinition(res *driver.AnalysisResult, targetPath string, pos Position, overlays map[string][]byte, cache semantic.ASTCache) *Location {
	r := newResolver(res, overlays, cache)
	if r == nil {
		return nil
	}
	off, ok := positionToOffset(res.FileSet, res.Checked.File.FileID, targetPath, pos)
	if !ok {
		return nil
	}
	def, ok := r.Definition(off)
	if !ok {
		return nil
	}
	return spanToLSPLocation(def.Files, def.Span)
}

func spanToLSPLocation(fs *diag.FileSet, sp diag.Span) *Location {
	fpath, rng := spanToLocation(fs, sp)
	if fpath == "" || fpath == "<unknown>" {
		return nil
	}
	return &Location{
		URI:   pathToURI(fpath),
		Range: rng,
	}
}
