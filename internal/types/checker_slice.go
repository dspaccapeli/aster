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

// sliceLitType is the type of the slice literal e with elements of type elem.
func (c *Checker) sliceLitType(e ast.Expr, elem *Type) *Type {
	if elem = c.noSlice(elem, e.Span, "be a slice element"); elem == Invalid {
		return Invalid
	}
	return c.checked.InternSlice(elem)
}
