package borrow

import (
	"aster-lang/internal/ast"
	"aster-lang/internal/types"
)

func (c *checker) defineParam(p types.ParamInfo) {
	// A slice is a view, which the caller owns the elements of even if the parameter is a sink one.
	c.define(p.Name, p.Type, p.Mode == ast.ModeSink && p.Type.Kind != types.KindSlice, p.Mode == ast.ModeInout)
}

// isTextPlace reports whether eid reads a str from a variable, field or element. Where such a value is kept,
// it is copied, and the copy counts the text once more, so the place keeps its own.
func (c *checker) isTextPlace(eid ast.ExprID) bool {
	if c.checked.ExprTypes[eid] != types.Str || c.checked.ConstExprs[eid] != nil {
		return false
	}
	switch e := c.file.Exprs[eid]; e.Kind {
	case ast.ExprIdent:
		return true
	case ast.ExprIndex:
		return c.file.Exprs[e.RHS].Kind != ast.ExprRange
	case ast.ExprField:
		_, isVariant := c.checked.VariantExprs[eid]
		return !isVariant
	case ast.ExprCall:
		return c.checked.PlaceCall(eid) != nil
	}
	return false
}

// isSelfPlace reports whether eid is a place reached from self, such as self.items[i].value. A byte or a part of a str
// is a value, not a place, and so is a view, though its elements are places.
func (c *checker) isSelfPlace(eid ast.ExprID) bool {
	switch e := c.file.Exprs[eid]; e.Kind {
	case ast.ExprIndex:
		if c.file.Exprs[e.RHS].Kind == ast.ExprRange || c.checked.ExprTypes[e.LHS] == types.Str {
			return false
		}
	case ast.ExprCall:
		if c.checked.PlaceCall(eid) == nil {
			return false
		}
	}
	return c.isInSelf(eid)
}

// isInSelf reports whether eid is self, or reached from it through fields, elements, accessors and the payloads that a match
// binds.
func (c *checker) isInSelf(eid ast.ExprID) bool {
	e := c.file.Exprs[eid]
	base := e.LHS
	switch e.Kind {
	case ast.ExprIdent:
		sl, _ := c.lookup(e.Text)
		return e.Text == "self" || sl != nil && sl.inSelf
	case ast.ExprField:
		if _, isVariant := c.checked.VariantExprs[eid]; isVariant {
			return false
		}
	case ast.ExprIndex:
	case ast.ExprCall:
		if sig := c.checked.MethodCalls[eid]; sig == nil || !sig.View {
			return false
		}
		base = c.file.Exprs[e.LHS].LHS
	default:
		return false
	}
	return c.isInSelf(base)
}

// checkViewResult checks what a view accessor returns: something that lives as long as self does.
func (c *checker) checkViewResult(eid ast.ExprID) {
	if c.checked.BuiltinMethods[eid] == "ptr.as_slice" {
		c.checkRead(eid)
		return
	}
	if sig := c.checked.MethodCalls[eid]; sig != nil && sig.View && !sig.Borrow && extractPath(c.checked, eid, ast.ModeLet).root == "self" {
		c.checkRead(eid)
		return
	}
	if t := c.checked.ExprTypes[eid]; t != nil && t.Kind == types.KindSlice {
		c.diags.Add(c.file.Exprs[eid].Span, "a borrow accessor must return a view of self")
		return
	}
	c.checkValueUse(eid)
}
