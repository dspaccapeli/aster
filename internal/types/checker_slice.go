package types

import (
	"fmt"

	"aster-lang/internal/ast"
	"aster-lang/internal/diag"
)

// A slice is a borrowed view of elements that something else owns, so it follows the same rule as a lent closure: it can
// be used or passed to a call, but not kept, that is, not put in a variable, stored, returned or taken with `sink`. A
// literal is no exception: its elements belong to the statement it is in, which lends them and drops them at its end. So
// a name for a slice is always a parameter, two names never refer to the same elements unless both are read-only
// parameters, and no slice can outlive its elements.

// noSlice reports a slice type in a position that would let a view escape, returning Invalid for it.
func (c *Checker) noSlice(t *Type, span diag.Span, where string) *Type {
	if t == nil || t.Kind != KindSlice {
		return t
	}
	c.diags.Add(span, "%s cannot %s: a slice is a borrowed view, which can only be used or passed to a call", t, where)
	return Invalid
}

// sliceLitType is the type of the slice literal e with elements of type elem.
func (c *Checker) sliceLitType(e ast.Expr, elem *Type) *Type {
	if elem = c.noSlice(elem, e.Span, "be a slice element"); elem == Invalid {
		return Invalid
	}
	return c.checked.InternSlice(elem)
}

// checkNotKept reports a variable that is initialized with value, a slice of type t.
func (c *Checker) checkNotKept(value ast.ExprID, t *Type) {
	if t == nil || t.Kind != KindSlice {
		return
	}
	e := c.file.Exprs[value]
	if e.Kind != ast.ExprSliceLit {
		c.diags.Add(e.Span, "a slice cannot be kept in a variable: it is a borrowed view, which can only be used or passed to a call; use the original, or copy the elements with `vec.from(...)`")
		return
	}
	keep := "write `vec.from([...])`"
	if len(e.Args) == 0 {
		keep = fmt.Sprintf("write `vec.Vec<%s>.new()`", t.Elem)
	} else if ok, _ := c.has(t.Elem, c.builtinTraits["Clone"]); !ok {
		keep = fmt.Sprintf("start with `vec.Vec<%s>.new()` and add each with `.with(x)`", t.Elem)
	}
	c.diags.Add(e.Span, "a slice literal cannot be kept in a variable: it only lends its elements, to the call it is written in; to keep them, %s (std/vec)", keep)
}
