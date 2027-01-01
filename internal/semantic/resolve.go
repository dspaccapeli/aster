// Package semantic answers questions about the names in checked source: what a name refers to, where that is used, and how
// a declaration reads. The language server and `aster query` share it, and each has its own output.
package semantic

import (
	"slices"

	"aster-lang/internal/ast"
	"aster-lang/internal/diag"
	"aster-lang/internal/driver"
	"aster-lang/internal/lexer"
	"aster-lang/internal/pkg"
	"aster-lang/internal/types"
)

// Location is a place in the source files of some package.
type Location struct {
	Files *diag.FileSet
	Span  diag.Span
}

// Same reports whether two locations start at the same place, also if their packages were read separately.
func (l Location) Same(other Location) bool {
	a, b := l.Files.Range(l.Span), other.Files.Range(other.Span)
	return a.File == b.File && a.Start == b.Start
}

// Resolver finds what the names in a checked package refer to. The checker keeps the results of calls and variants, but not
// of every name, so the Resolver follows the same rules of scope for the others.
type Resolver struct {
	res   *driver.AnalysisResult
	parse func(path string) (*diag.FileSet, *ast.File)
	toks  []lexer.Token
	calls map[ast.ExprID]ast.ExprID // callee -> its call
}

// NewResolver returns a Resolver for an analysis that has Checked. parse reads the files of other packages, to find their
// declarations.
func NewResolver(res *driver.AnalysisResult, parse func(path string) (*diag.FileSet, *ast.File)) *Resolver {
	r := &Resolver{res: res, parse: parse, calls: make(map[ast.ExprID]ast.ExprID)}
	file := res.Checked.File
	if f := res.FileSet.File(file.FileID); f != nil {
		r.toks = lexer.Scan(f, &diag.Bag{})
	}
	for i, e := range file.Exprs {
		if e.Kind == ast.ExprCall {
			r.calls[e.LHS] = ast.ExprID(i)
		}
	}
	return r
}

// tokenAt returns the index of the token that covers off, or -1.
func (r *Resolver) tokenAt(off int) int {
	i, found := slices.BinarySearchFunc(r.toks, off, func(t lexer.Token, off int) int {
		switch {
		case t.Span.End <= off:
			return -1
		case t.Span.Start > off:
			return 1
		}
		return 0
	})
	if !found {
		return -1
	}
	return i
}

// IdentAt returns the identifier that covers off or ends there.
func (r *Resolver) IdentAt(off int) (string, diag.Span, bool) {
	for _, at := range []int{off, off - 1} {
		if i := r.tokenAt(at); i >= 0 && r.toks[i].Kind == lexer.Ident {
			return r.toks[i].Text, r.toks[i].Span, true
		}
	}
	return "", diag.Span{}, false
}

// qualifier returns the name before the dot that token i follows, or "".
func (r *Resolver) qualifier(i int) string {
	if i >= 2 && r.toks[i-1].Kind == lexer.Dot && r.toks[i-2].Kind == lexer.Ident {
		return r.toks[i-2].Text
	}
	return ""
}

// importPath returns the path of the package that alias stands for, or "". The imports of all files of a package count for
// each of them, and the syntax tree has only those of the first.
func (r *Resolver) importPath(alias string) string {
	if iface := r.res.Imports[alias]; iface != nil && alias != types.PreludeAlias {
		return iface.PkgPath
	}
	for _, imp := range r.res.Checked.File.Imports {
		if imp.Alias == alias {
			return imp.Path
		}
	}
	return ""
}

// here is a location in the package itself.
func (r *Resolver) here(sp diag.Span) (Location, bool) {
	return Location{r.res.FileSet, sp}, true
}

// Definition returns the declaration of the name at a byte offset. There is none for a name that is being declared there,
// or that belongs to the language.
func (r *Resolver) Definition(off int) (Location, bool) {
	res := r.res
	file := res.Checked.File
	i := r.tokenAt(off)
	if i >= 0 && r.toks[i].Kind == lexer.Ident && r.isPackageName(i, off) {
		return Location{}, false
	}
	if i >= 0 && r.toks[i].Kind == lexer.Ident {
		if loc, found, inPattern := r.inPattern(i); inPattern {
			return loc, found
		}
		if loc, found, inUnpack := r.inUnpack(i); inUnpack {
			return loc, found
		}
		if r.inHeader(i) {
			return r.typeOrTrait(r.qualifier(i), r.toks[i].Text, off)
		}
	}

	// The type arguments in an expression are inside its span, and so is the length in an array type.
	eid, tid := InnermostExpr(file, off), InnermostType(file, off)
	size := func(sp diag.Span) int { return sp.End - sp.Start }
	typeFirst := eid != ast.NoExpr && tid != ast.NoType && size(file.Types[tid].Span) < size(file.Exprs[eid].Span)
	if eid != ast.NoExpr && !typeFirst {
		if loc, ok := r.expr(eid, off); ok {
			return loc, true
		}
	}
	if tid != ast.NoType {
		if te := file.Types[tid]; te.Kind == ast.TypeNamed {
			return r.typeOrTrait(te.Pkg, te.Name, off)
		}
	}
	return Location{}, false
}

// isPackageName reports whether token i is the package in `pkg.name`.
func (r *Resolver) isPackageName(i, off int) bool {
	if i+1 >= len(r.toks) || r.toks[i+1].Kind != lexer.Dot || i > 0 && r.toks[i-1].Kind == lexer.Dot {
		return false
	}
	if r.importPath(r.toks[i].Text) == "" {
		return false
	}
	_, local := LocalBinding(r.res.FileSet, r.res.Checked.File, r.toks[i].Text, off)
	return !local
}

// inHeader reports whether token i names a trait or type in the head of an impl block, or in the bounds of a type parameter.
// Neither is an expression or a type expression.
func (r *Resolver) inHeader(i int) bool {
	file, off := r.res.Checked.File, r.toks[i].Span.Start
	for _, d := range file.Decls {
		if !Contains(d.Span, off) {
			continue
		}
		for _, tp := range d.TypeParams {
			if Contains(tp.Span, off) {
				return off > tp.Span.Start
			}
		}
		if d.Kind != ast.DeclImpl {
			continue
		}
		for j := i; j >= 0 && r.toks[j].Span.Start >= d.Span.Start; j-- {
			if r.toks[j].Kind == lexer.LBrace {
				break
			}
			if r.toks[j].Kind == lexer.KwImpl {
				return true
			}
		}
	}
	return false
}

// inPattern resolves token i if it is in a pattern of a match.
func (r *Resolver) inPattern(i int) (loc Location, found, inPattern bool) {
	cf, off := r.res.Checked, r.toks[i].Span.Start
	for sid, s := range cf.File.Stmts {
		if s.Kind != ast.StmtMatch || !Contains(s.Span, off) {
			continue
		}
		for ai, arm := range s.Arms {
			for pi, p := range arm.Patterns {
				if p.Kind != ast.PatVariant || !Contains(p.Span, off) {
					continue // the `_` of a `let ... else` covers its whole else block
				}
				part := 0 // which of the names in `pkg.Enum.Variant(binding)` it is
				for j := i - 1; j >= 0 && r.toks[j].Span.Start >= p.Span.Start; j-- {
					if r.toks[j].Kind == lexer.Ident {
						part++
					}
				}
				variant := -1
				if matched := cf.ArmPatterns[ast.StmtID(sid)]; ai < len(matched) && pi < len(matched[ai]) {
					variant = matched[ai][pi].Variant
				}
				switch {
				case part < len(p.Qualifier):
					loc, found = r.typeOrTrait(r.qualifier(i), r.toks[i].Text, off)
				case part > len(p.Qualifier): // the binding
				case variant >= 0:
					if t := ExprType(cf, s.Expr); t != nil {
						loc, found = r.member(t, p.Name)
					}
				case len(p.Qualifier) == 0:
					loc, found = r.value(p.Name, off)
				default:
					loc, found = r.elsewhere(r.importPath(p.Qualifier[0]), "", "", p.Name, false)
				}
				return loc, found, true
			}
		}
	}
	return Location{}, false, false
}

// inUnpack resolves token i if it is before the `=` of a let that takes a value apart.
func (r *Resolver) inUnpack(i int) (loc Location, found, inUnpack bool) {
	cf, off := r.res.Checked, r.toks[i].Span.Start
	for _, s := range cf.File.Stmts {
		if s.Kind != ast.StmtUnpack || !Contains(s.Unpack.Span, off) {
			continue
		}
		for _, part := range s.Unpack.Parts {
			if !Contains(part.Span, off) {
				continue
			}
			if t := ExprType(cf, s.Expr); t != nil && (part.Short() || !Contains(part.NameSpan(), off)) {
				loc, found = r.member(t, part.Field)
			}
			return loc, found, true
		}
		loc, found = r.typeOrTrait(r.qualifier(i), r.toks[i].Text, off)
		return loc, found, true
	}
	return Location{}, false, false
}

// NamesField reports whether the name at off is a field and also declares a variable, as `x` in
// `let Point { x, y: _ } = p`. Its definition is the field.
func (r *Resolver) NamesField(off int) bool {
	return slices.ContainsFunc(r.res.Checked.File.Stmts, func(s ast.Stmt) bool {
		return s.Kind == ast.StmtUnpack && slices.ContainsFunc(s.Unpack.Parts, func(part ast.UnpackPart) bool {
			return part.Short() && Contains(part.Span, off)
		})
	})
}

// value resolves a name that stands alone: a variable, a function or a constant.
func (r *Resolver) value(name string, off int) (Location, bool) {
	cf := r.res.Checked
	if sp, ok := LocalBinding(r.res.FileSet, cf.File, name, off); ok {
		return r.here(sp)
	}
	if sig := cf.Fns[name]; sig != nil {
		return r.function(sig)
	}
	if sp, ok := topLevelDecl(r.res.FileSet, cf.File, ast.DeclConst, name); ok {
		return r.here(sp)
	}
	return Location{}, false
}

func (r *Resolver) expr(eid ast.ExprID, off int) (Location, bool) {
	cf := r.res.Checked
	file := cf.File
	e := file.Exprs[eid]
	call, isCallee := r.calls[eid]
	if isCallee {
		if sig := cf.MethodCalls[call]; sig != nil {
			return r.function(sig)
		}
		if sig := cf.PkgFnCalls[call]; sig != nil {
			return r.function(sig)
		}
		if tm, ok := cf.TraitMethodCalls[call]; ok && tm.Method != nil {
			return r.traitMethod(tm.Trait, tm.Method)
		}
	}

	switch e.Kind {
	case ast.ExprIdent:
		if loc, ok := r.value(e.Text, off); ok {
			return loc, true
		}
		return r.typeOrTrait("", e.Text, off) // as in Color.Red

	case ast.ExprField:
		vr, ok := cf.VariantExprs[eid]
		if !ok && isCallee {
			vr, ok = cf.VariantExprs[call] // Option.Some(1)
		}
		if ok && vr.Enum != nil {
			return r.member(vr.Enum, e.Text)
		}
		if t := ExprType(cf, e.LHS); t != nil {
			if f, _ := t.FieldByName(e.Text); f != nil {
				return r.member(t, e.Text)
			}
		}
		if lhs := file.Exprs[e.LHS]; lhs.Kind == ast.ExprIdent {
			if path := r.importPath(lhs.Text); path != "" {
				return r.elsewhere(path, "", "", e.Text, false)
			}
		}

	case ast.ExprCall:
		return r.param(eid, off)

	case ast.ExprStructLit:
		for _, fi := range e.Fields {
			if Contains(IdentSpan(r.res.FileSet, fi.Span, fi.Name), off) {
				if t := ExprType(cf, eid); t != nil {
					return r.member(t, fi.Name)
				}
				return Location{}, false
			}
		}
		return r.typeOrTrait(e.Pkg, e.Text, off)

	case ast.ExprLambda:
		for _, lc := range e.Captures {
			if Contains(lc.Span, off) {
				if sp, ok := LocalBinding(r.res.FileSet, file, lc.Name, e.Span.Start); ok {
					return r.here(sp)
				}
			}
		}
	}
	return Location{}, false
}

// typeOrTrait resolves the name of a type, a type parameter or a trait, in the package that alias stands for if it has one.
func (r *Resolver) typeOrTrait(alias, name string, off int) (Location, bool) {
	res := r.res
	file := res.Checked.File
	if alias != "" {
		return r.elsewhere(r.importPath(alias), "", "", name, false)
	}
	if did, ok := localTypeDecl(file, name, off); ok {
		return r.here(IdentSpan(res.FileSet, file.Decls[did].Span, name))
	}
	for _, d := range file.Decls {
		if Contains(d.Span, off) {
			for _, tp := range d.TypeParams {
				if tp.Name == name {
					return r.here(IdentSpan(res.FileSet, tp.Span, name))
				}
			}
		}
	}
	for _, kind := range []ast.DeclKind{ast.DeclStruct, ast.DeclEnum, ast.DeclTrait} {
		if sp, ok := topLevelDecl(res.FileSet, file, kind, name); ok {
			return r.here(sp)
		}
	}
	if res.PkgPath != pkg.Prelude && (name == "Option" || name == "Result") {
		return r.elsewhere(pkg.Prelude, "", "", name, false)
	}
	return Location{}, false
}

// isOwn reports whether path is the package that is resolved. What belongs to no package has the path "".
func (r *Resolver) isOwn(path string) bool { return path == "" || path == r.res.PkgPath }

// function resolves a function or method that is called.
func (r *Resolver) function(sig *types.FnSig) (Location, bool) {
	if sig.Generic != nil {
		sig = sig.Generic
	}
	if r.isOwn(sig.PkgPath) {
		if sig.Span.End <= sig.Span.Start || r.res.FileSet.File(sig.Span.File) == nil {
			return Location{}, false
		}
		return r.here(IdentSpan(r.res.FileSet, sig.Span, sig.Name))
	}
	owner := ""
	if sig.OwnerType != nil {
		owner = r.sourceName(sig.PkgPath, TypePkg(sig.OwnerType), TypeName(sig.OwnerType))
	}
	trait := r.sourceName(sig.PkgPath, sig.TraitPkg, sig.TraitName)
	return r.elsewhere(sig.PkgPath, owner, trait, sig.Name, true)
}

// sourceName spells a type or trait as seen in the package containing its use.
func (r *Resolver) sourceName(in, path, name string) string {
	if path == "" || path == in {
		return name
	}
	if p := r.res.Packages[in]; p != nil && p.ImplicitPrelude && path == pkg.Prelude {
		return name
	}
	return pkg.ImportAlias(path) + "." + name
}

func (r *Resolver) traitMethod(tr *types.TraitInfo, m *types.FnSig) (Location, bool) {
	switch {
	case tr == nil || tr.PkgPath == "": // Eq, Hash and Clone are not declared anywhere
		return Location{}, false
	case r.isOwn(tr.PkgPath):
		return r.here(IdentSpan(r.res.FileSet, m.Span, m.Name))
	}
	return r.elsewhere(tr.PkgPath, tr.Name, "", m.Name, true)
}

// member resolves a field or variant of t.
func (r *Resolver) member(t *types.Type, name string) (Location, bool) {
	if path := TypePkg(t); !r.isOwn(path) {
		return r.elsewhere(path, TypeName(t), "", name, false)
	}
	var sp diag.Span
	if f, _ := t.FieldByName(name); f != nil {
		sp = f.Span
	} else if v, _ := t.VariantByName(name); v != nil {
		sp = v.Span
	}
	if sp.End <= sp.Start || r.res.FileSet.File(sp.File) == nil {
		return Location{}, false
	}
	return r.here(IdentSpan(r.res.FileSet, sp, name))
}

// TypeName is the name in the declaration of t, without type arguments.
func TypeName(t *types.Type) string {
	if t.BaseName != "" {
		return t.BaseName
	}
	return t.Name
}

// TypePkg is the package that declares t, or "" for a type of the language.
func TypePkg(t *types.Type) string {
	if t.InstArgs != nil {
		return t.OriginPkg
	}
	return t.PkgPath
}

// elsewhere finds a declaration of another package: one at the top level if owner is "", or else a method, field or variant of
// the type or trait owner. For a method in the impl of a trait, trait is the name of that one. A type can have a method and a
// field of the same name, so method says which it is.
func (r *Resolver) elsewhere(path, owner, trait, name string, method bool) (Location, bool) {
	p := r.res.Packages[path]
	if p == nil {
		return Location{}, false
	}
	for _, fpath := range p.Files {
		fs, file := r.parse(fpath)
		if file == nil {
			continue
		}
		if sp, ok := findDecl(file, owner, trait, name, method); ok {
			return Location{fs, IdentSpan(fs, sp, name)}, true
		}
	}
	return Location{}, false
}

func findDecl(file *ast.File, owner, trait, name string, method bool) (diag.Span, bool) {
	for _, did := range file.Top {
		d := file.Decls[did]
		if owner == "" {
			if d.Name == name && d.Kind != ast.DeclImpl && d.Kind != ast.DeclConstAssert {
				return d.Span, true
			}
			continue
		}
		if d.Name != owner || d.Kind == ast.DeclImpl && d.TraitName != trait {
			continue
		}
		if method {
			for _, mid := range d.Methods {
				if m := file.Decls[mid]; m.Name == name {
					return m.Span, true
				}
			}
			continue
		}
		for _, f := range d.Fields {
			if f.Name == name {
				return f.Span, true
			}
		}
		for _, v := range d.Variants {
			if v.Name == name {
				return v.Span, true
			}
		}
	}
	return diag.Span{}, false
}

// References returns where the package uses the declaration at def, which is called name, in the order of the source. decl is
// the declaration's own place, if it is in this package.
func (r *Resolver) References(def Location, name string) (uses []diag.Span, decl *diag.Span) {
	if name == IndexAccessor {
		return r.indexUses(def), nil
	}
	for _, tok := range r.toks {
		if tok.Kind != lexer.Ident || tok.Text != name {
			continue
		}
		if def.Same(Location{r.res.FileSet, tok.Span}) {
			decl = &tok.Span
		} else if loc, ok := r.Definition(tok.Span.Start); ok && loc.Same(def) {
			uses = append(uses, tok.Span)
		}
	}
	return uses, decl
}

// IndexAccessor is what the parser calls `borrow [i: I](self) -> T`, which is used without its name, as v[i].
const IndexAccessor = "borrow[]"

func (r *Resolver) indexUses(def Location) []diag.Span {
	var uses []diag.Span
	for i, e := range r.res.Checked.File.Exprs {
		if sig := r.res.Checked.BorrowIndex[ast.ExprID(i)]; sig != nil {
			if loc, ok := r.function(sig); ok && loc.Same(def) {
				uses = append(uses, e.Span)
			}
		}
	}
	slices.SortFunc(uses, func(a, b diag.Span) int { return a.Start - b.Start })
	return uses
}
