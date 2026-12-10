package types

import (
	"aster-lang/internal/ast"
)

// Closures (SPEC slice 08): `|a, b| expr` or `|a| { stmts }`. A closure may only appear as a direct
// call argument whose parameter has a Fn(...) -> R type. It borrows the variables it uses from the
// enclosing scopes ("captures") for the duration of that one call, so it cannot be stored, returned
// or copied, and no lifetimes are needed.

type lambdaCtx struct {
	base   int // scopes[:base] are outside this lambda
	info   *LambdaInfo
	byName map[string]*Capture
}

func (c *Checker) resolveLocal(name string) (localVar, int, bool) {
	for i := len(c.scopes) - 1; i >= 0; i-- {
		if v, ok := c.scopes[i][name]; ok {
			return v, i, true
		}
	}
	return localVar{}, -1, false
}

// noteCapture records a use of the variable `name`, declared in scope idx, as a capture of every
// enclosing lambda it is declared outside of. It reports whether the innermost lambda captures it.
func (c *Checker) noteCapture(name string, v localVar, idx int, write bool) bool {
	captured := false
	for li := len(c.lambdas) - 1; li >= 0; li-- {
		ctx := c.lambdas[li]
		if idx >= ctx.base {
			break
		}
		cp := ctx.byName[name]
		if cp == nil {
			cp = &Capture{
				Name:             name,
				Type:             v.typ,
				FromOuterCapture: li > 0 && idx < c.lambdas[li-1].base,
			}
			ctx.byName[name] = cp
			ctx.info.Captures = append(ctx.info.Captures, cp)
		}
		if write {
			cp.Written = true
		}
		if li == len(c.lambdas)-1 {
			captured = true
		}
	}
	return captured
}

func (c *Checker) checkClosureParamMode(p ast.Param, t *Type) {
	if t != nil && t.Kind == KindClosure && p.Mode != ast.ModeLet {
		c.diags.Add(p.Span, "closure parameter %q must be a plain 'let' parameter", p.Name)
	}
}

func (c *Checker) checkLambda(eid ast.ExprID, e ast.Expr, expected *Type) *Type {
	if !c.argOK[eid] {
		c.diags.Add(e.Span, "a closure can only be passed directly as a function argument; it cannot be stored, returned or bound to a variable")
		return Invalid
	}
	if c.curFn != nil && len(c.curFn.TypeParams) > 0 {
		c.diags.Add(e.Span, "closures inside generic functions are not supported yet")
		return Invalid
	}
	if expected == nil || expected.Kind != KindClosure {
		c.diags.Add(e.Span, "a closure can only be passed where a parameter has a Fn(...) type")
		return Invalid
	}
	if len(e.LParams) != len(expected.FnParams) {
		c.diags.Add(e.Span, "closure takes %d parameter(s), but the expected type %s has %d", len(e.LParams), expected, len(expected.FnParams))
		return Invalid
	}
	ret := expected.FnReturn

	info := &LambdaInfo{Type: expected}
	ctx := &lambdaCtx{base: len(c.scopes), info: info, byName: make(map[string]*Capture)}
	c.lambdas = append(c.lambdas, ctx)
	savedFn, savedLoop := c.curFn, c.loopDepth
	c.curFn = &FnSig{Name: "<closure>", Params: expected.FnParams, Return: ret}
	c.loopDepth = 0
	c.pushScope()

	for i, lp := range e.LParams {
		want := expected.FnParams[i]
		if lp.Type != ast.NoType {
			if got := c.resolveType(lp.Type); got != Invalid && got != want.Type {
				c.diags.Add(lp.Span, "closure parameter %q has type %s, but the expected type %s has %s", lp.Name, got, expected, want.Type)
			}
		}
		info.Params = append(info.Params, ParamInfo{Mode: want.Mode, Name: lp.Name, Type: want.Type, Span: lp.Span})
		c.defineVar(lp.Name, localVar{typ: want.Type, mutable: want.Mode == ast.ModeInout, span: lp.Span})
	}

	if e.IsBlock {
		c.checkStmt(e.Body)
	} else {
		bt := c.checkExpr(e.RHS, ret)
		if ret != Void && ret != Invalid && bt != Invalid && bt != ret {
			c.diags.Add(c.file.Exprs[e.RHS].Span, "closure body has type %s, but the expected type %s returns %s", bt, expected, ret)
		}
	}

	c.popScope()
	c.curFn, c.loopDepth = savedFn, savedLoop
	c.lambdas = c.lambdas[:len(c.lambdas)-1]
	c.checked.Lambdas[eid] = info
	return expected
}
