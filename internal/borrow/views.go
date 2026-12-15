package borrow

import (
	"aster-lang/internal/ast"
	"aster-lang/internal/types"
)

// A str is a pointer to text that something else owns: the program itself, for a literal, or a String. Text of
// the first kind lives forever, and only a str that points at such text may be kept. So a str is borrowed, and
// may only be read and passed on, if it is
//
//   - a plain parameter, for which the caller may pass any text (a `sink` one takes only text that lasts), or
//   - the result of a view accessor such as `name.as_str()`.
//
// Since nothing borrowed is ever stored or returned, a str read from a variable, a field, an element or the
// result of a function can be kept.

func (c *checker) defineParam(p types.ParamInfo) {
	c.define(p.Name, p.Type, p.Mode == ast.ModeSink, p.Mode == ast.ModeInout)
	slots := c.scopes[len(c.scopes)-1].slots
	slots[len(slots)-1].text = p.Type == types.Str && p.Mode == ast.ModeLet
}

// borrowedText returns the expression that a borrowed str comes from, the parameter or the accessor call, or
// NoExpr if the value is not a borrowed str.
func (c *checker) borrowedText(eid ast.ExprID) ast.ExprID {
	if c.checked.ExprTypes[eid] != types.Str || c.checked.ConstExprs[eid] != nil {
		return ast.NoExpr
	}
	switch e := c.file.Exprs[eid]; e.Kind {
	case ast.ExprIdent:
		if sl, _ := c.lookup(e.Text); sl != nil && sl.text {
			return eid
		}
	case ast.ExprCall:
		if c.checked.BuiltinMethods[eid] == "ptr.as_str" {
			return eid
		}
		if sig := c.checked.MethodCalls[eid]; sig != nil {
			if sig.View {
				return eid
			}
			if sig.TraitName == "Clone" && sig.OwnerType == types.Str {
				return c.borrowedText(c.file.Exprs[e.LHS].LHS) // a copy of the pointer, not of the text
			}
		}
	}
	return ast.NoExpr
}

func (c *checker) reportKeptText(eid, from ast.ExprID) {
	span, src := c.file.Exprs[eid].Span, c.file.Exprs[from]
	if src.Kind == ast.ExprIdent {
		if src.Text == "self" {
			c.diags.Add(span, "cannot keep `self`: this text is only borrowed for the call")
			return
		}
		c.diags.Add(span, "cannot keep %q: its text is only borrowed for the call. Declare it as `sink %s: str` to accept only text that lasts, or copy it into a String", src.Text, src.Text)
		return
	}
	c.diags.Add(span, "cannot keep the result of %s(): it refers to text that can change or be freed. Use it directly, or copy it into a String", c.file.Exprs[src.LHS].Text)
}

// checkTextClone checks an argument for a parameter of type T: Clone. The function could keep a clone, which
// for a str is another pointer to the same text.
func (c *checker) checkTextClone(arg ast.ExprID, param *types.Type, fn string) {
	if param == nil || param.Kind != types.KindTypeParam || param.Bound == nil || param.Bound.Key() != "Clone" {
		return
	}
	if c.borrowedText(arg) != ast.NoExpr {
		c.diags.Add(c.file.Exprs[arg].Span, "cannot pass borrowed text to %q: it can clone its argument, and a cloned str refers to the same text", fn)
	}
}

// checkViewResult checks what a view accessor returns: something that lives as long as self does.
func (c *checker) checkViewResult(eid ast.ExprID) {
	if c.checked.BuiltinMethods[eid] == "ptr.as_str" || c.checked.BuiltinMethods[eid] == "ptr.as_slice" {
		c.checkRead(eid)
		return
	}
	if sig := c.checked.MethodCalls[eid]; sig != nil && sig.View && extractPath(c.checked, eid, ast.ModeLet).root == "self" {
		c.checkRead(eid)
		return
	}
	if t := c.checked.ExprTypes[eid]; t != nil && t.Kind == types.KindSlice || c.borrowedText(eid) != ast.NoExpr {
		c.diags.Add(c.file.Exprs[eid].Span, "a borrow accessor must return a view of self")
		return
	}
	c.checkValueUse(eid)
}
