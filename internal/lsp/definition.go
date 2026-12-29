package lsp

import (
	"os"
	"path/filepath"
	"time"

	"aster-lang/internal/ast"
	"aster-lang/internal/diag"
	"aster-lang/internal/driver"
	"aster-lang/internal/lexer"
	"aster-lang/internal/parser"
	"aster-lang/internal/pkg"
	"aster-lang/internal/types"
)

type cachedDepAST struct {
	modTime time.Time
	size    int64
	fs      *diag.FileSet
	file    *ast.File
}

// depASTCache caches parsed ASTs of dependency files keyed by clean path, invalidated by mtime/size.
type depASTCache map[string]cachedDepAST

func (c depASTCache) parseFile(fpath string, overlays map[string][]byte) (*diag.FileSet, *ast.File) {
	clean := filepath.Clean(fpath)
	if overlays != nil {
		if data, ok := overlays[clean]; ok {
			fs := diag.NewFileSet()
			f := fs.AddFile(fpath, data)
			return fs, parser.Parse(f.ID, lexer.Scan(f, &diag.Bag{}), &diag.Bag{})
		}
	}
	info, err := os.Stat(fpath)
	if err != nil {
		return nil, nil
	}
	if c != nil {
		if hit, ok := c[clean]; ok && hit.modTime.Equal(info.ModTime()) && hit.size == info.Size() {
			return hit.fs, hit.file
		}
	}
	src, err := os.ReadFile(fpath)
	if err != nil {
		return nil, nil
	}
	fs := diag.NewFileSet()
	f := fs.AddFile(fpath, src)
	astFile := parser.Parse(f.ID, lexer.Scan(f, &diag.Bag{}), &diag.Bag{})
	if c != nil {
		c[clean] = cachedDepAST{modTime: info.ModTime(), size: info.Size(), fs: fs, file: astFile}
	}
	return fs, astFile
}

type defResolver struct {
	res      *driver.AnalysisResult
	overlays map[string][]byte
	cache    depASTCache
}

func computeDefinition(res *driver.AnalysisResult, targetPath string, pos Position, overlays map[string][]byte, cache depASTCache) *Location {
	if res == nil || res.Checked == nil || res.Checked.File == nil || res.FileSet == nil {
		return nil
	}
	r := &defResolver{res: res, overlays: overlays, cache: cache}
	file := res.Checked.File
	off, ok := positionToOffset(res.FileSet, file.FileID, targetPath, pos)
	if !ok {
		return nil
	}

	// 1. Expression under cursor.
	if eid := innermostExpr(file, off); eid != ast.NoExpr {
		if loc := r.defForExpr(eid, off); loc != nil {
			return loc
		}
	}

	// 2. Type expression under cursor.
	if tid := innermostType(file, off); tid != ast.NoType {
		if loc := r.defForTypeExpr(tid); loc != nil {
			return loc
		}
	}

	// 3. Impl target or trait name.
	for _, did := range file.Top {
		d := file.Decls[did]
		if d.Kind != ast.DeclImpl || !spanContains(d.Span, off) {
			continue
		}
		if d.TraitName != "" {
			if sp := findIdentSpanIn(res.FileSet, d.Span, d.TraitName); spanContains(sp, off) {
				if loc := r.defForTypeOrTraitName("", d.TraitName, off); loc != nil {
					return loc
				}
			}
		}
		if sp := findIdentSpanIn(res.FileSet, d.Span, d.Name); spanContains(sp, off) {
			if loc := r.defForTypeOrTraitName("", d.Name, off); loc != nil {
				return loc
			}
		}
	}

	return nil
}

func (r *defResolver) defForExpr(eid ast.ExprID, off int) *Location {
	res := r.res
	cf := res.Checked
	file := cf.File
	e := file.Exprs[eid]

	// Check if this expression is a call callee.
	if callID := findParentCall(file, eid); callID != ast.NoExpr {
		if sig := cf.MethodCalls[callID]; sig != nil {
			return r.locationForFnSig(sig)
		}
		if sig := cf.PkgFnCalls[callID]; sig != nil {
			return r.locationForFnSig(sig)
		}
		if tm, ok := cf.TraitMethodCalls[callID]; ok && tm.Method != nil {
			if loc := r.locationForFnSig(tm.Method); loc != nil {
				return loc
			}
		}
	}

	switch e.Kind {
	case ast.ExprIdent:
		// 1. Local variable / parameter / lambda param / match binding in lexical scope.
		if sp, found := findLocalBinding(res.FileSet, file, e.Text, off); found {
			return spanToLSPLocation(res.FileSet, sp)
		}
		// 2. Top-level function in current package.
		if sig := cf.Fns[e.Text]; sig != nil {
			return r.locationForFnSig(sig)
		}
		// 3. Top-level constant in current package.
		if sp, found := findLocalDecl(res.FileSet, file, ast.DeclConst, e.Text); found {
			return spanToLSPLocation(res.FileSet, sp)
		}
		// 4. Local or top-level struct/enum/trait (e.g., enum qualifier `Color.Red`).
		if loc := r.defForTypeOrTraitName("", e.Text, off); loc != nil {
			return loc
		}

	case ast.ExprField:
		// Enum variant (e.g. Color.Red or Option.Some).
		if vr, ok := cf.VariantExprs[eid]; ok && vr.Enum != nil && vr.VariantIdx >= 0 && vr.VariantIdx < len(vr.Enum.Variants) {
			v := vr.Enum.Variants[vr.VariantIdx]
			if v.Span.End > v.Span.Start && res.FileSet.File(v.Span.File) != nil {
				return spanToLSPLocation(res.FileSet, findIdentSpanIn(res.FileSet, v.Span, v.Name))
			}
			if vr.Enum.PkgPath != "" && vr.Enum.PkgPath != res.PkgPath {
				return r.findCrossPkgSymbol(vr.Enum.PkgPath, "", vr.Enum.BaseName)
			}
		}
		// Struct field access.
		if lhsType := exprType(cf, e.LHS); lhsType != nil {
			if fi, _ := lhsType.FieldByName(e.Text); fi != nil {
				if fi.Span.End > fi.Span.Start && res.FileSet.File(fi.Span.File) != nil {
					return spanToLSPLocation(res.FileSet, findIdentSpanIn(res.FileSet, fi.Span, fi.Name))
				}
				if lhsType.PkgPath != "" && lhsType.PkgPath != res.PkgPath {
					return r.findCrossPkgSymbol(lhsType.PkgPath, "", lhsType.BaseName)
				}
			}
		}
		// Cross-package symbol (pkgAlias.symbol).
		if lhs := file.Exprs[e.LHS]; lhs.Kind == ast.ExprIdent {
			if impPath := resolveImportAlias(file, lhs.Text); impPath != "" {
				return r.findCrossPkgSymbol(impPath, "", e.Text)
			}
		}

	case ast.ExprStructLit:
		// Field initializer name inside struct literal.
		if st := exprType(cf, eid); st != nil {
			for _, fi := range e.Fields {
				if nameSp := findIdentSpanIn(res.FileSet, fi.Span, fi.Name); spanContains(nameSp, off) {
					if f, _ := st.FieldByName(fi.Name); f != nil && f.Span.End > f.Span.Start && res.FileSet.File(f.Span.File) != nil {
						return spanToLSPLocation(res.FileSet, findIdentSpanIn(res.FileSet, f.Span, f.Name))
					}
				}
			}
		}
		return r.defForTypeOrTraitName(e.Pkg, e.Text, off)

	case ast.ExprLambda:
		for _, lc := range e.Captures {
			if spanContains(lc.Span, off) {
				if sp, found := findLocalBinding(res.FileSet, file, lc.Name, off); found {
					return spanToLSPLocation(res.FileSet, sp)
				}
			}
		}
	}

	return nil
}

func (r *defResolver) defForTypeExpr(tid ast.TypeID) *Location {
	te := r.res.Checked.File.Types[tid]
	if te.Kind != ast.TypeNamed {
		return nil
	}
	return r.defForTypeOrTraitName(te.Pkg, te.Name, te.Span.Start)
}

func (r *defResolver) defForTypeOrTraitName(pkgAlias, name string, off int) *Location {
	res := r.res
	file := res.Checked.File
	if pkgAlias != "" {
		if impPath := resolveImportAlias(file, pkgAlias); impPath != "" {
			return r.findCrossPkgSymbol(impPath, "", name)
		}
		return nil
	}
	if did, ok := findLocalTypeDeclID(file, name, off); ok {
		d := file.Decls[did]
		return spanToLSPLocation(res.FileSet, findIdentSpanIn(res.FileSet, d.Span, d.Name))
	}
	for _, kind := range []ast.DeclKind{ast.DeclStruct, ast.DeclEnum, ast.DeclTrait} {
		if sp, found := findLocalDecl(res.FileSet, file, kind, name); found {
			return spanToLSPLocation(res.FileSet, sp)
		}
	}
	// Check prelude (e.g. Option, Result) if available.
	if res.Packages != nil {
		if _, ok := res.Packages[pkg.Prelude]; ok {
			if loc := r.findCrossPkgSymbol(pkg.Prelude, "", name); loc != nil {
				return loc
			}
		}
	}
	return nil
}

func (r *defResolver) locationForFnSig(sig *types.FnSig) *Location {
	res := r.res
	if sig == nil {
		return nil
	}
	if sig.Generic != nil {
		sig = sig.Generic
	}
	if (sig.PkgPath == "" || sig.PkgPath == res.PkgPath) && sig.Span.End > sig.Span.Start && res.FileSet.File(sig.Span.File) != nil {
		return spanToLSPLocation(res.FileSet, findIdentSpanIn(res.FileSet, sig.Span, sig.Name))
	}
	if sig.PkgPath != "" {
		owner := ""
		if sig.OwnerType != nil {
			owner = sig.OwnerType.BaseName
			if owner == "" {
				owner = sig.OwnerType.Name
			}
		}
		return r.findCrossPkgSymbol(sig.PkgPath, owner, sig.Name)
	}
	return nil
}

func findLocalDecl(fs *diag.FileSet, file *ast.File, kind ast.DeclKind, name string) (diag.Span, bool) {
	for _, did := range file.Top {
		d := file.Decls[did]
		if d.Kind == kind && d.Name == name {
			return findIdentSpanIn(fs, d.Span, d.Name), true
		}
	}
	return diag.Span{}, false
}

// findLocalBinding finds the innermost local variable, parameter, lambda parameter, or match binding
// named `name` that is in scope at byte offset `off`.
func findLocalBinding(fs *diag.FileSet, file *ast.File, name string, off int) (diag.Span, bool) {
	// Find enclosing function or method declaration.
	var fnDecl *ast.Decl
	for i := range file.Decls {
		d := &file.Decls[i]
		if d.Kind == ast.DeclFn && d.Body != ast.NoStmt && spanContains(d.Span, off) {
			fnDecl = d
			break
		}
	}
	if fnDecl == nil {
		return diag.Span{}, false
	}

	var best diag.Span
	found := false

	// Function parameters are in outermost function scope.
	for _, p := range fnDecl.Params {
		if p.Name == name {
			best = findIdentSpanIn(fs, p.Span, p.Name)
			found = true
		}
	}

	// Walk statements enclosing `off` from outermost to innermost so shadowing resolves to innermost.
	var walkStmt func(sid ast.StmtID)
	var walkExpr func(eid ast.ExprID)

	walkExpr = func(eid ast.ExprID) {
		if eid == ast.NoExpr {
			return
		}
		e := file.Exprs[eid]
		if !spanContains(e.Span, off) {
			return
		}
		if e.Kind == ast.ExprLambda {
			for _, lp := range e.LParams {
				if lp.Name == name {
					best = findIdentSpanIn(fs, lp.Span, lp.Name)
					found = true
				}
			}
			if e.IsBlock {
				walkStmt(e.Body)
			} else {
				walkExpr(e.RHS)
			}
			return
		}
		switch e.Kind {
		case ast.ExprBinary, ast.ExprRange, ast.ExprIndex, ast.ExprArrayRepeat:
			walkExpr(e.LHS)
			walkExpr(e.RHS)
		case ast.ExprUnary, ast.ExprTry, ast.ExprCast, ast.ExprField:
			walkExpr(e.LHS)
		case ast.ExprCall:
			walkExpr(e.LHS)
			for _, a := range e.Args {
				walkExpr(a)
			}
		case ast.ExprSliceLit:
			for _, a := range e.Args {
				walkExpr(a)
			}
		case ast.ExprStructLit:
			for _, fi := range e.Fields {
				walkExpr(fi.Expr)
			}
		}
	}

	walkStmt = func(sid ast.StmtID) {
		if sid == ast.NoStmt {
			return
		}
		s := file.Stmts[sid]
		if !spanContains(s.Span, off) {
			return
		}
		switch s.Kind {
		case ast.StmtBlock:
			for _, child := range s.Stmts {
				cs := file.Stmts[child]
				if cs.Span.Start > off {
					break
				}
				if (cs.Kind == ast.StmtLet || cs.Kind == ast.StmtVar || cs.Kind == ast.StmtConst) && cs.Name == name && cs.Span.End <= off {
					best = findIdentSpanIn(fs, cs.Span, cs.Name)
					found = true
				}
				if cs.Kind == ast.StmtDecl {
					d := file.Decls[cs.Decl]
					if d.Kind == ast.DeclFn && d.Name == name {
						best = findIdentSpanIn(fs, d.Span, d.Name)
						found = true
					}
				}
				if spanContains(cs.Span, off) {
					walkStmt(child)
				}
			}
		case ast.StmtDecl:
			d := file.Decls[s.Decl]
			if d.Kind == ast.DeclFn {
				for _, p := range d.Params {
					if p.Name == name {
						best = findIdentSpanIn(fs, p.Span, p.Name)
						found = true
					}
				}
				walkStmt(d.Body)
			}
		case ast.StmtLet, ast.StmtVar, ast.StmtConst:
			walkExpr(s.Expr)
		case ast.StmtAssign:
			walkExpr(s.Target)
			walkExpr(s.Expr)
		case ast.StmtReturn, ast.StmtExpr:
			walkExpr(s.Expr)
		case ast.StmtIf:
			walkExpr(s.Expr)
			walkStmt(s.Body)
			walkStmt(s.ElseBody)
		case ast.StmtWhile:
			walkExpr(s.Expr)
			walkStmt(s.Body)
		case ast.StmtFor:
			walkExpr(s.Expr)
			if spanContains(file.Stmts[s.Body].Span, off) {
				if s.Name == name {
					best = findIdentSpanIn(fs, s.Span, s.Name)
					found = true
				}
				walkStmt(s.Body)
			}
		case ast.StmtMatch:
			walkExpr(s.Expr)
			for _, arm := range s.Arms {
				if spanContains(arm.Span, off) {
					if arm.Binding() == name {
						best = findIdentSpanIn(fs, arm.Patterns[0].Span, name)
						found = true
					}
					walkStmt(arm.Body)
				}
			}
		}
	}

	walkStmt(fnDecl.Body)
	return best, found
}

func resolveImportAlias(file *ast.File, alias string) string {
	for _, imp := range file.Imports {
		if imp.Alias == alias {
			return imp.Path
		}
	}
	return ""
}

// findCrossPkgSymbol parses the .aster files of an imported package to locate a top-level declaration
// (when ownerType == "") or an impl method on ownerType named `symbol`.
func (r *defResolver) findCrossPkgSymbol(impPath, ownerType, symbol string) *Location {
	if r.res.Packages == nil {
		return nil
	}
	p, ok := r.res.Packages[impPath]
	if !ok {
		return nil
	}
	for _, fpath := range p.Files {
		fs, astFile := r.cache.parseFile(fpath, r.overlays)
		if astFile == nil {
			continue
		}
		for _, did := range astFile.Top {
			d := astFile.Decls[did]
			if ownerType == "" {
				switch d.Kind {
				case ast.DeclFn, ast.DeclExternFn, ast.DeclStruct, ast.DeclEnum, ast.DeclTrait, ast.DeclConst:
					if d.Name == symbol {
						sp := findIdentSpanIn(fs, d.Span, d.Name)
						return spanToLSPLocation(fs, sp)
					}
				}
			} else if d.Kind == ast.DeclImpl && d.Name == ownerType {
				for _, mid := range d.Methods {
					m := astFile.Decls[mid]
					if m.Name == symbol {
						sp := findIdentSpanIn(fs, m.Span, m.Name)
						return spanToLSPLocation(fs, sp)
					}
				}
			}
		}
	}
	return nil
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

func findLocalTypeInScope(cf *types.CheckedFile, name string, off int) *types.Type {
	if did, ok := findLocalTypeDeclID(cf.File, name, off); ok {
		return cf.LocalTypes[did]
	}
	return nil
}

func findLocalTypeDeclID(file *ast.File, name string, off int) (ast.DeclID, bool) {
	best := ast.NoDecl
	var found bool

	var walkStmt func(sid ast.StmtID)
	var walkExpr func(eid ast.ExprID)

	walkExpr = func(eid ast.ExprID) {
		if eid == ast.NoExpr {
			return
		}
		e := file.Exprs[eid]
		if !spanContains(e.Span, off) {
			return
		}
		if e.Kind == ast.ExprLambda {
			if e.IsBlock {
				walkStmt(e.Body)
			} else {
				walkExpr(e.RHS)
			}
			return
		}
		switch e.Kind {
		case ast.ExprBinary, ast.ExprRange, ast.ExprIndex:
			walkExpr(e.LHS)
			walkExpr(e.RHS)
		case ast.ExprUnary, ast.ExprTry, ast.ExprCast, ast.ExprField:
			walkExpr(e.LHS)
		case ast.ExprCall:
			walkExpr(e.LHS)
			for _, a := range e.Args {
				walkExpr(a)
			}
		case ast.ExprSliceLit:
			for _, a := range e.Args {
				walkExpr(a)
			}
		case ast.ExprStructLit:
			for _, fi := range e.Fields {
				walkExpr(fi.Expr)
			}
		}
	}

	walkStmt = func(sid ast.StmtID) {
		if sid == ast.NoStmt {
			return
		}
		s := file.Stmts[sid]
		if !spanContains(s.Span, off) {
			return
		}
		switch s.Kind {
		case ast.StmtBlock:
			for _, child := range s.Stmts {
				cs := file.Stmts[child]
				if cs.Span.Start > off {
					break
				}
				if cs.Kind == ast.StmtDecl {
					d := file.Decls[cs.Decl]
					if (d.Kind == ast.DeclStruct || d.Kind == ast.DeclEnum) && d.Name == name {
						best = cs.Decl
						found = true
					}
				}
				if spanContains(cs.Span, off) {
					walkStmt(child)
				}
			}
		case ast.StmtDecl:
			d := file.Decls[s.Decl]
			if d.Kind == ast.DeclFn {
				walkStmt(d.Body)
			}
		case ast.StmtLet, ast.StmtVar, ast.StmtConst, ast.StmtReturn, ast.StmtExpr:
			walkExpr(s.Expr)
		case ast.StmtAssign:
			walkExpr(s.Target)
			walkExpr(s.Expr)
		case ast.StmtIf:
			walkExpr(s.Expr)
			walkStmt(s.Body)
			walkStmt(s.ElseBody)
		case ast.StmtWhile, ast.StmtFor:
			walkExpr(s.Expr)
			walkStmt(s.Body)
		case ast.StmtMatch:
			walkExpr(s.Expr)
			for _, arm := range s.Arms {
				walkStmt(arm.Body)
			}
		}
	}

	for _, did := range file.Top {
		d := file.Decls[did]
		if !spanContains(d.Span, off) {
			continue
		}
		switch d.Kind {
		case ast.DeclFn:
			walkStmt(d.Body)
		case ast.DeclImpl:
			for _, mid := range d.Methods {
				m := file.Decls[mid]
				if spanContains(m.Span, off) {
					walkStmt(m.Body)
				}
			}
		}
	}
	return best, found
}
