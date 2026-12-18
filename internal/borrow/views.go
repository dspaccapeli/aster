package borrow

import (
	"aster-lang/internal/ast"
	"aster-lang/internal/types"
)

func (c *checker) defineParam(p types.ParamInfo) {
	c.define(p.Name, p.Type, p.Mode == ast.ModeSink, p.Mode == ast.ModeInout)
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
	}
	return false
}

// isSelfPlace reports whether eid is a field or element reached from self, such as self.items[i].value.
func (c *checker) isSelfPlace(eid ast.ExprID) bool {
	e := c.file.Exprs[eid]
	switch e.Kind {
	case ast.ExprField:
		if _, isVariant := c.checked.VariantExprs[eid]; isVariant {
			return false
		}
	case ast.ExprIndex:
	default:
		return false
	}
	if lhs := c.file.Exprs[e.LHS]; lhs.Kind == ast.ExprIdent && lhs.Text == "self" {
		return true
	}
	return c.isSelfPlace(e.LHS)
}

// checkViewResult checks what a view accessor returns: something that lives as long as self does.
func (c *checker) checkViewResult(eid ast.ExprID) {
	if c.checked.BuiltinMethods[eid] == "ptr.as_slice" {
		c.checkRead(eid)
		return
	}
	if sig := c.checked.MethodCalls[eid]; sig != nil && sig.View && extractPath(c.checked, eid, ast.ModeLet).root == "self" {
		c.checkRead(eid)
		return
	}
	if t := c.checked.ExprTypes[eid]; t != nil && t.Kind == types.KindSlice {
		c.diags.Add(c.file.Exprs[eid].Span, "a borrow accessor must return a view of self")
		return
	}
	c.checkValueUse(eid)
}
