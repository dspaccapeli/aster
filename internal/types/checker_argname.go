package types

import (
	"aster-lang/internal/ast"
	"aster-lang/internal/diag"
)

// checkArgNames checks the names that call e writes before its arguments, as in `copy(from: a, to: b)`. Each has to be the
// name of the parameter that the argument is for by its position, so a name never changes what a call does.
func (c *Checker) checkArgNames(e ast.Expr, sig *FnSig, paramOffset int) {
	for i, name := range e.ArgNames {
		if name.Name == "" || i+paramOffset >= len(sig.Params) {
			continue // one argument too many is reported as that
		}
		params := sig.Params[paramOffset:]
		want := params[i].SourceName()
		if want == name.Name && want != "_" {
			continue
		}
		if want == "" || want == "_" {
			c.diags.Add(name.Span, "argument %d to %q is for a parameter without a name: leave out `%s:`", i+1, sig.Name, name.Name).WithCode(diag.ArgumentName)
			continue
		}
		known := false
		for _, p := range params {
			known = known || p.SourceName() == name.Name
		}
		if known {
			c.diags.Add(name.Span, "argument %d to %q is for %q, not %q: arguments are in the order of the parameters, also with names", i+1, sig.Name, want, name.Name).WithCode(diag.ArgumentName)
			return // the other half of a swap says nothing new
		}
		c.diags.Add(name.Span, "%q has no parameter %q: argument %d is for %q", sig.Name, name.Name, i+1, want).WithCode(diag.ArgumentName)
	}
}

// rejectArgNames reports the names in call e of what, which is built in or an enum's variant and has no named parameters.
func (c *Checker) rejectArgNames(e ast.Expr, what string) {
	c.checkArgNames(e, &FnSig{Name: what, Params: make([]ParamInfo, len(e.Args))}, 0)
}
