package lsp

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"aster-lang/internal/ast"
	"aster-lang/internal/diag"
	"aster-lang/internal/driver"
	"aster-lang/internal/lexer"
	"aster-lang/internal/semantic"
)

// computeDocumentSymbols returns the hierarchical outline of declarations in targetPath.
func computeDocumentSymbols(res *driver.AnalysisResult, targetPath string) []DocumentSymbol {
	if res == nil || res.AST == nil || res.FileSet == nil {
		return []DocumentSymbol{}
	}
	file := res.AST
	targetClean := filepath.Clean(targetPath)
	out := make([]DocumentSymbol, 0, len(file.Top))

	for _, did := range file.Top {
		d := file.Decls[did]
		fpath, rng := spanToLocation(res.FileSet, d.Span)
		if filepath.Clean(fpath) != targetClean {
			continue
		}
		sym := declToDocumentSymbol(res, d, rng)
		if sym.Name != "" {
			out = append(out, sym)
		}
	}
	return out
}

func declToDocumentSymbol(res *driver.AnalysisResult, d ast.Decl, rng Range) DocumentSymbol {
	fs := res.FileSet
	selSpan := semantic.IdentSpan(fs, d.Span, d.Name)
	_, selRng := spanToLocation(fs, selSpan)

	switch d.Kind {
	case ast.DeclFn, ast.DeclExternFn:
		return DocumentSymbol{
			Name:           d.Name,
			Kind:           SymbolKindFunction,
			Range:          rng,
			SelectionRange: selRng,
		}
	case ast.DeclConst:
		return DocumentSymbol{
			Name:           d.Name,
			Kind:           SymbolKindConstant,
			Range:          rng,
			SelectionRange: selRng,
		}
	case ast.DeclStruct:
		var children []DocumentSymbol
		for _, f := range d.Fields {
			_, fr := spanToLocation(fs, f.Span)
			_, fsel := spanToLocation(fs, semantic.IdentSpan(fs, f.Span, f.Name))
			children = append(children, DocumentSymbol{
				Name:           f.Name,
				Kind:           SymbolKindField,
				Range:          fr,
				SelectionRange: fsel,
			})
		}
		return DocumentSymbol{
			Name:           d.Name,
			Kind:           SymbolKindStruct,
			Range:          rng,
			SelectionRange: selRng,
			Children:       children,
		}
	case ast.DeclEnum:
		var children []DocumentSymbol
		for _, v := range d.Variants {
			_, vr := spanToLocation(fs, v.Span)
			_, vsel := spanToLocation(fs, semantic.IdentSpan(fs, v.Span, v.Name))
			children = append(children, DocumentSymbol{
				Name:           v.Name,
				Kind:           SymbolKindEnumMember,
				Range:          vr,
				SelectionRange: vsel,
			})
		}
		return DocumentSymbol{
			Name:           d.Name,
			Kind:           SymbolKindEnum,
			Range:          rng,
			SelectionRange: selRng,
			Children:       children,
		}
	case ast.DeclTrait:
		var children []DocumentSymbol
		for _, mid := range d.Methods {
			m := res.AST.Decls[mid]
			_, mr := spanToLocation(fs, m.Span)
			_, msel := spanToLocation(fs, semantic.IdentSpan(fs, m.Span, m.Name))
			children = append(children, DocumentSymbol{
				Name:           m.Name,
				Kind:           SymbolKindMethod,
				Range:          mr,
				SelectionRange: msel,
			})
		}
		return DocumentSymbol{
			Name:           d.Name,
			Kind:           SymbolKindInterface,
			Range:          rng,
			SelectionRange: selRng,
			Children:       children,
		}
	case ast.DeclImpl:
		name := "impl " + d.Name
		if d.TraitName != "" {
			name = fmt.Sprintf("impl %s for %s", d.TraitName, d.Name)
		}
		var children []DocumentSymbol
		for _, mid := range d.Methods {
			m := res.AST.Decls[mid]
			if m.Written {
				continue
			}
			_, mr := spanToLocation(fs, m.Span)
			_, msel := spanToLocation(fs, semantic.IdentSpan(fs, m.Span, m.Name))
			children = append(children, DocumentSymbol{
				Name:           m.Name,
				Kind:           SymbolKindMethod,
				Range:          mr,
				SelectionRange: msel,
			})
		}
		return DocumentSymbol{
			Name:           name,
			Kind:           SymbolKindClass,
			Range:          rng,
			SelectionRange: selRng,
			Children:       children,
		}
	}
	return DocumentSymbol{}
}

// computeReferences finds the references in the package to the name at pos, and its declaration if that is in the package.
func computeReferences(res *driver.AnalysisResult, targetPath string, pos Position, overlays map[string][]byte, cache semantic.ASTCache) (r *semantic.Resolver, spans []diag.Span, decl *diag.Span) {
	r = newResolver(res, overlays, cache)
	if r == nil {
		return nil, nil, nil
	}
	off, ok := positionToOffset(res.FileSet, res.Checked.File.FileID, targetPath, pos)
	if !ok {
		return r, nil, nil
	}
	name, at, ok := r.IdentAt(off)
	if !ok {
		return r, nil, nil
	}
	def, ok := r.Definition(off)
	if !ok {
		def = semantic.Location{Files: res.FileSet, Span: at} // the cursor may be on the declaration
	}
	spans, decl = r.References(def, name)
	return r, spans, decl
}

// referenceLocations gives the references to the name at pos, with its declaration if includeDecl.
func referenceLocations(res *driver.AnalysisResult, targetPath string, pos Position, includeDecl bool, overlays map[string][]byte, cache semantic.ASTCache) []Location {
	_, spans, decl := computeReferences(res, targetPath, pos, overlays, cache)
	if includeDecl && decl != nil {
		spans = append(spans, *decl)
		slices.SortFunc(spans, func(a, b diag.Span) int { return a.Start - b.Start })
	}
	var locs []Location
	for _, sp := range spans {
		if loc := spanToLSPLocation(res.FileSet, sp); loc != nil {
			locs = append(locs, *loc)
		}
	}
	return locs
}

// computeRename renames the symbol at pos across all references in the current package.
func computeRename(res *driver.AnalysisResult, targetPath string, pos Position, newName string, overlays map[string][]byte, cache semantic.ASTCache) (*WorkspaceEdit, error) {
	if !isValidIdent(newName) {
		return nil, fmt.Errorf("invalid identifier %q", newName)
	}
	r, spans, decl := computeReferences(res, targetPath, pos, overlays, cache)
	if decl == nil {
		return nil, nil
	}
	name, _, _ := r.IdentAt(decl.Start)
	related, err := r.RelatedTraitParams(*decl, name)
	if err != nil {
		return nil, err
	}
	changes := make(map[string][]TextEdit)
	edit := func(sp diag.Span, format string) {
		loc := spanToLSPLocation(res.FileSet, sp)
		if loc == nil {
			return
		}
		text := newName
		if r.NamesField(sp.Start) { // `x` in `let Point { x } = p` names two things, and one is renamed
			old, _, _ := r.IdentAt(sp.Start)
			text = strings.NewReplacer("OLD", old, "NEW", newName).Replace(format)
		}
		changes[loc.URI] = append(changes[loc.URI], TextEdit{Range: loc.Range, NewText: text})
	}
	edit(*decl, "OLD: NEW")
	for _, sp := range spans {
		edit(sp, "NEW: OLD")
	}
	for _, sp := range related {
		edit(sp, "OLD: NEW")
		uses, _ := r.References(semantic.Location{Files: res.FileSet, Span: sp}, name)
		for _, use := range uses {
			edit(use, "NEW: OLD")
		}
	}
	return &WorkspaceEdit{Changes: changes}, nil
}

func isValidIdent(s string) bool {
	if len(s) == 0 || (s[0] >= '0' && s[0] <= '9') {
		return false
	}
	for i := range len(s) {
		if !isIdentByte(s[i]) {
			return false
		}
	}
	return lexer.LookupKeyword(s) == lexer.Ident
}
