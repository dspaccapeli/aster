package semantic

import (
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
		if d.Kind == ast.DeclFn && Contains(d.Span, fn.Span.Start) && (decl == nil || d.Span.Start >= decl.Span.Start) {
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
