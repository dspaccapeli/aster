package types

import (
	"aster-lang/internal/ast"
	"aster-lang/internal/diag"
)

// A slice is a borrowed view of elements that some block owns, so it follows the same rule as a closure
// value: it can be used and passed to a call, but not copied, stored or returned. A slice variable is
// therefore always a literal (whose elements it owns) or a parameter, two names never refer to the same
// elements unless both are read-only parameters, and no slice can outlive its elements.

// noSlice reports a slice type in a position that would let a view escape, returning Invalid for it.
func (c *Checker) noSlice(t *Type, span diag.Span, where string) *Type {
	if t == nil || t.Kind != KindSlice {
		return t
	}
	c.diags.Add(span, "%s cannot %s: a slice is a borrowed view, which can only be used or passed to a call", t, where)
	return Invalid
}

// checkSliceInit checks the initializer of a variable of slice type.
func (c *Checker) checkSliceInit(s ast.Stmt, t *Type) {
	if t != nil && t.Kind == KindSlice && c.file.Exprs[s.Expr].Kind != ast.ExprSliceLit {
		c.diags.Add(c.file.Exprs[s.Expr].Span, "a slice cannot be copied into another variable; use the original or pass it to a function")
	}
}

// checkSliceLit checks a literal's elements for ownership: they live in the enclosing block, and a
// variable initialized with the literal drops them.
func (c *Checker) checkSliceLit(eid ast.ExprID, e ast.Expr, elem *Type) *Type {
	switch {
	case elem.Kind == KindTypeParam:
		c.diags.Add(e.Span, "a slice literal of type parameter %s is not supported yet", elem)
		return Invalid
	case ContainsTypeParam(elem):
		c.diags.Add(e.Span, "a slice literal of generic element type %s is not supported yet", elem)
		return Invalid
	case len(e.Args) > 0 && elem.NeedsDrop() && !c.sliceInit[eid] && !c.allConst(e.Args):
		c.diags.Add(e.Span, "bind this slice to a variable first: its %s elements must be dropped", elem)
		return Invalid
	}
	if elem = c.noSlice(elem, e.Span, "be a slice element"); elem == Invalid {
		return Invalid
	}
	return c.checked.InternSlice(elem)
}

// allConst reports whether every expression is a constant, such as a text literal, which needs no drop.
func (c *Checker) allConst(ids []ast.ExprID) bool {
	for _, id := range ids {
		if c.checked.ConstExprs[id] == nil && c.file.Exprs[id].Kind != ast.ExprStrLit {
			return false
		}
	}
	return true
}
