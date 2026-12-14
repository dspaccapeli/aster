package types

import (
	"aster-lang/internal/ast"
)

// Closures (SPEC slice 08): `|a, b| expr` or `|a| { stmts }`. A closure may only appear as a direct
// call argument whose parameter has a scoped fn(...) -> R type. It borrows the variables it uses from the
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
func (c *Checker) noteCapture(name string, v localVar, idx int, write bool, fields []string) bool {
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
		cp.noteUse(fields, write)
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
	if expected == nil || expected.Kind != KindClosure {
		c.diags.Add(e.Span, "a closure can only be passed where a parameter has a scoped fn(...) type")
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
	if savedFn != nil {
		c.curFn.TypeParams = savedFn.TypeParams
	}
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
		if ret != Void && ret != Invalid && !c.cannotFallThrough(e.Body) {
			c.diags.Add(e.Span, "closure returns %s, but it can reach its end without returning: add a `return` or `panic`", ret)
		}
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

// checkNamedFnAsClosure accepts the name of a plain function where a scoped fn(...) -> R parameter is
// expected. The function must have exactly the parameter modes, types and return type of the scoped fn type.
// A named function captures nothing, so it needs no environment.
func (c *Checker) checkNamedFnAsClosure(eid ast.ExprID, e ast.Expr, sig *FnSig, expected *Type) *Type {
	if ContainsTypeParam(expected) {
		c.diags.Add(e.Span, "function %q cannot be passed for the generic closure type %s yet; write a closure expression instead", e.Text, expected)
		return Invalid
	}
	if sig.IsExtern || sig.Unsafe {
		c.diags.Add(e.Span, "unsafe function %q cannot be passed as a closure", e.Text)
		return Invalid
	}
	mismatch := len(sig.Params) != len(expected.FnParams) || sig.Return != expected.FnReturn
	for i := 0; !mismatch && i < len(sig.Params); i++ {
		p, w := sig.Params[i], expected.FnParams[i]
		mismatch = p.Type != w.Type || p.Mode != w.Mode
	}
	if mismatch {
		c.diags.Add(e.Span, "function %q does not match the expected type %s", e.Text, expected)
		return Invalid
	}
	c.checked.FnClosureExprs[eid] = sig
	return expected
}

// noteUse records a use of the capture, merging it with an identical earlier one.
func (cp *Capture) noteUse(fields []string, write bool) {
	for i := range cp.Uses {
		u := &cp.Uses[i]
		if len(u.Fields) == len(fields) {
			same := true
			for j := range fields {
				if u.Fields[j] != fields[j] {
					same = false
				}
			}
			if same {
				u.Written = u.Written || write
				return
			}
		}
	}
	cp.Uses = append(cp.Uses, CaptureUse{Fields: append([]string(nil), fields...), Written: write})
}

// noteFieldChain records, for the root identifier of the field chain e (s.a.b), which fields are
// accessed through it, so a capture of `s` can be narrowed to `s.a.b`. Indexing is transparent.
func (c *Checker) noteFieldChain(eid ast.ExprID) {
	if len(c.lambdas) == 0 {
		return
	}
	var rev []string
	cur := eid
	for {
		e := c.file.Exprs[cur]
		switch e.Kind {
		case ast.ExprField:
			rev = append(rev, e.Text)
			cur = e.LHS
			continue
		case ast.ExprIndex:
			cur = e.LHS
			continue
		case ast.ExprIdent:
			fields := make([]string, len(rev))
			for i, f := range rev {
				fields[len(rev)-1-i] = f
			}
			if c.identFields == nil {
				c.identFields = make(map[ast.ExprID][]string)
			}
			if _, done := c.identFields[cur]; !done {
				c.identFields[cur] = fields // the outermost field access sees the longest chain
			}
		}
		return
	}
}
