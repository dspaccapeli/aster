package semantic

import (
	"fmt"

	"aster-lang/internal/ast"
	"aster-lang/internal/diag"
	"aster-lang/internal/types"
)

// CallSig returns the signature of the function or method that the call eid names, or nil if it calls anything else.
func CallSig(cf *types.CheckedFile, eid ast.ExprID) *types.FnSig {
	if sig := cf.MethodCalls[eid]; sig != nil {
		return sig
	}
	if sig := cf.PkgFnCalls[eid]; sig != nil {
		return sig
	}
	if tm, ok := cf.TraitMethodCalls[eid]; ok && tm.Method != nil {
		return tm.Method
	}
	if callee := cf.File.Exprs[cf.File.Exprs[eid].LHS]; callee.Kind == ast.ExprIdent {
		return cf.Fns[callee.Text]
	}
	return nil
}

// NamedParam returns the parameter that the call eid names at off, as in `copy(from: a)`, and where the name is.
func NamedParam(cf *types.CheckedFile, eid ast.ExprID, off int) (*types.ParamInfo, diag.Span) {
	for _, name := range cf.File.Exprs[eid].ArgNames {
		if name.Name == "" || !Contains(name.Span, off) {
			continue
		}
		if sig := CallSig(cf, eid); sig != nil {
			for i := range sig.Params {
				if p := &sig.Params[i]; !p.IsSelf && p.SourceName() == name.Name {
					return p, name.Span
				}
			}
		}
	}
	return nil, diag.Span{}
}

// param resolves the name that the call eid writes before an argument at off.
func (r *Resolver) param(eid ast.ExprID, off int) (Location, bool) {
	cf := r.res.Checked
	p, _ := NamedParam(cf, eid, off)
	if p == nil {
		return Location{}, false
	}
	var fn Location
	var ok bool
	if tm, trait := cf.TraitMethodCalls[eid]; trait {
		fn, ok = r.traitMethod(tm.Trait, tm.Method)
	} else {
		fn, ok = r.function(CallSig(cf, eid))
	}
	if !ok {
		return Location{}, false
	}
	file := cf.File
	if fn.Files != r.res.FileSet {
		if _, file = r.parse(fn.Files.File(fn.Span.File).Name); file == nil {
			return Location{}, false
		}
	}
	// The declaration whose name is at fn is the innermost one there, if it is a function inside another.
	var decl *ast.Decl
	for i := range file.Decls {
		d := &file.Decls[i]
		if (d.Kind == ast.DeclFn || d.Kind == ast.DeclExternFn) && Contains(d.Span, fn.Span.Start) && (decl == nil || d.Span.Start >= decl.Span.Start) {
			decl = d
		}
	}
	if decl != nil {
		for _, dp := range decl.Params {
			if dp.Name == p.Name {
				return Location{fn.Files, IdentSpan(fn.Files, dp.Span, dp.Name)}, true
			}
		}
	}
	return Location{}, false
}

// RelatedTraitParams returns the other declarations that must be renamed along with a trait parameter.
// Renames are package-scoped, so a parameter tied to a trait from outside the package cannot be renamed here.
func (r *Resolver) RelatedTraitParams(decl diag.Span, name string) ([]diag.Span, error) {
	if name == "_" {
		return nil, nil
	}
	cf, fs := r.res.Checked, r.res.FileSet
	index := func(sig *types.FnSig) int {
		for i, p := range sig.Params {
			if p.Name == name && Contains(p.Span, decl.Start) && IdentSpan(fs, p.Span, name) == decl {
				return i
			}
		}
		return -1
	}
	var method *types.FnSig
	var trait *types.TraitInfo
	var slot int
	for id, sig := range cf.DeclSigs {
		if sig.TraitName == "" || cf.File.Decls[id].Written {
			continue
		}
		i := index(sig)
		if i < 0 {
			continue
		}
		trait = cf.Traits[sig.TraitName]
		if trait == nil || sig.TraitPkg != cf.PkgPath || trait.PkgPath != cf.PkgPath {
			return nil, fmt.Errorf("cannot rename a parameter required by trait %s from this package", sig.TraitName)
		}
		method, slot = trait.MethodByName(sig.Name), i
		break
	}
	if method == nil {
		for _, tr := range cf.TraitOrder {
			if tr.PkgPath != cf.PkgPath {
				continue
			}
			for _, m := range tr.Methods {
				if i := index(m); i >= 0 {
					trait, method, slot = tr, m, i
					break
				}
			}
			if method != nil {
				break
			}
		}
	}
	if method == nil {
		return nil, nil
	}

	var related []diag.Span
	add := func(sig *types.FnSig) {
		if slot < len(sig.Params) && sig.Params[slot].Name == name {
			if sp := IdentSpan(fs, sig.Params[slot].Span, name); sp != decl {
				related = append(related, sp)
			}
		}
	}
	add(method)
	for id := range cf.File.Decls {
		sig := cf.DeclSigs[ast.DeclID(id)]
		if sig != nil && !cf.File.Decls[id].Written && sig.TraitName == trait.Name && sig.TraitPkg == trait.PkgPath && sig.Name == method.Name {
			add(sig)
		}
	}
	return related, nil
}
