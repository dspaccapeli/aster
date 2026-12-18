package types

import (
	"aster-lang/internal/ast"
	"aster-lang/internal/diag"
)

// Closures (SPEC §3.5): `|a, b| expr` or `|a| { stmts }`. A closure may only appear as a direct
// call argument whose parameter has a borrow fn(...) -> R type. It borrows the variables it uses from the
// enclosing scopes ("captures") for the duration of that one call, so it cannot be stored, returned
// or copied, and no lifetimes are needed.

type lambdaCtx struct {
	base     int // scopes[:base] are outside this lambda
	info     *LambdaInfo
	byName   map[string]*Capture
	returned *Type // with an inferred return type: what the first `return` gave
}

// inferReturn stands for the return type of a closure that a call infers from the closure's body, as in
// `m.lock(|c| c.len())` for `lock<R>(self, f: borrow fn(inout T) -> R) -> R`.
var inferReturn = &Type{Kind: KindInvalid, Name: "<inferred>"}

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

// noGenericOwned reports t, the type of a parameter, result, field or payload, if it holds an owned fn or once fn that
// mentions a type parameter, returning Invalid for it. Generic code calls such a closure by another C convention than
// code that knows the types (a T travels as a pointer), so one must not cross between them as a value. A parameter may
// be one itself: a closure written as its argument is compiled for the generic convention (LambdaInfo.ABI).
func (c *Checker) noGenericOwned(t *Type, span diag.Span, param bool) *Type {
	bad := holdsGenericOwned(t)
	if param && bad && (t.Kind == KindOwnedFn || t.Kind == KindClosure || t.Kind == KindFn) {
		bad = holdsGenericOwned(t.FnReturn)
		for _, p := range t.FnParams {
			bad = bad || holdsGenericOwned(p.Type)
		}
	}
	if !bad {
		return t
	}
	c.diags.Add(span, "%s cannot be used here yet: an owned fn or once fn type that mentions a type parameter can only be the type of a parameter or of a variable in generic code", t)
	return Invalid
}

func holdsGenericOwned(t *Type) bool {
	return hasPart(t, func(p *Type) bool { return p.Kind == KindOwnedFn && ContainsTypeParam(p) })
}

// noOwnedSelf reports t, the type of a trait method's parameter or result, if it holds an owned fn or once fn that
// mentions Self: the trait's callers know Self as a type parameter, and its implementations as a concrete type.
func (c *Checker) noOwnedSelf(t *Type, span diag.Span) *Type {
	isSelf := func(p *Type) bool { return p == SelfType }
	if !hasPart(t, func(p *Type) bool { return p.Kind == KindOwnedFn && hasPart(p, isSelf) }) {
		return t
	}
	c.diags.Add(span, "%s cannot be used here yet: a trait method cannot take or return an owned fn or once fn type that mentions Self", t)
	return Invalid
}

// hasPart reports whether is holds for t or any type that t is built from.
func hasPart(t *Type, is func(*Type) bool) bool {
	if t == nil {
		return false
	}
	if is(t) || hasPart(t.Elem, is) || hasPart(t.FnReturn, is) {
		return true
	}
	for _, a := range t.InstArgs {
		if hasPart(a, is) {
			return true
		}
	}
	for _, p := range t.FnParams {
		if hasPart(p.Type, is) {
			return true
		}
	}
	return false
}

func (c *Checker) checkLambda(eid ast.ExprID, e ast.Expr, expected *Type) *Type {
	if e.Owned || (expected != nil && expected.Kind == KindOwnedFn) {
		return c.checkOwnedLambda(eid, e, expected)
	}
	if !c.argOK[eid] {
		c.diags.Add(e.Span, "a closure can only be passed directly as a function argument; it cannot be stored, returned or bound to a variable")
		return Invalid
	}
	if expected == nil || expected.Kind != KindClosure {
		c.diags.Add(e.Span, "a closure can only be passed where a parameter has a borrow fn(...) type")
		return Invalid
	}
	info := c.checkLambdaBody(eid, e, expected)
	if info == nil {
		return Invalid
	}
	return info.Type
}

// checkLambdaBody checks a closure's parameters and body against its expected type, recording its captures.
func (c *Checker) checkLambdaBody(eid ast.ExprID, e ast.Expr, expected *Type) *LambdaInfo {
	if len(e.LParams) != len(expected.FnParams) {
		c.diags.Add(e.Span, "closure takes %d parameter(s), but the expected type %s has %d", len(e.LParams), expected, len(expected.FnParams))
		return nil
	}
	ret := expected.FnReturn

	info := &LambdaInfo{Type: expected}
	ctx := &lambdaCtx{base: len(c.scopes), info: info, byName: make(map[string]*Capture)}
	c.lambdas = append(c.lambdas, ctx)
	savedFn, savedLoop, savedUnsafe := c.curFn, c.loopDepth, c.unsafeDepth
	c.curFn = &FnSig{Name: "<closure>", Params: expected.FnParams, Return: ret}
	if savedFn != nil {
		c.curFn.TypeParams = savedFn.TypeParams
	}
	c.loopDepth = 0
	if expected.Kind == KindOwnedFn {
		// An owned/once closure can escape the unsafe block that created it, so its body must declare its own unsafe.
		c.unsafeDepth = 0
	}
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
		if ret == inferReturn {
			ret = ctx.returned
			if ret == nil {
				ret = Void
			}
			c.curFn.Return = ret
		}
		if ret != Void && ret != Invalid && !c.cannotFallThrough(e.Body) {
			c.diags.Add(e.Span, "closure returns %s, but it can reach its end without returning: add a `return` or `panic`", ret)
		}
	} else if ret == inferReturn {
		ret = c.checkExpr(e.RHS, nil)
	} else {
		bt := c.checkExpr(e.RHS, ret)
		if ret != Void && ret != Invalid && bt != Invalid && bt != ret {
			c.diags.Add(c.file.Exprs[e.RHS].Span, "closure body has type %s, but the expected type %s returns %s", bt, expected, ret)
		}
	}
	if expected.FnReturn == inferReturn {
		if ret == Invalid {
			c.popScope()
			c.curFn, c.loopDepth, c.unsafeDepth = savedFn, savedLoop, savedUnsafe
			c.lambdas = c.lambdas[:len(c.lambdas)-1]
			return nil
		}
		if expected.Kind == KindOwnedFn {
			info.Type = c.checked.InternOwned(expected.FnParams, ret, expected.Once)
		} else {
			info.Type = c.checked.InternClosure(expected.FnParams, ret)
		}
	}

	c.popScope()
	c.curFn, c.loopDepth, c.unsafeDepth = savedFn, savedLoop, savedUnsafe
	c.lambdas = c.lambdas[:len(c.lambdas)-1]
	c.checked.Lambdas[eid] = info
	return info
}

// checkOwnedLambda checks a closure that owns its captures, `[sink a, b] |x| body`, against an owned fn or once fn
// type. Its capture list says how each variable it uses gets into it: moved with `sink`, or copied. It can then be
// stored, returned and moved like any other value. A closure that captures nothing may leave the list out.
func (c *Checker) checkOwnedLambda(eid ast.ExprID, e ast.Expr, expected *Type) *Type {
	if expected == nil || expected.Kind != KindOwnedFn {
		if expected != nil && expected.Kind == KindClosure {
			c.diags.Add(e.Span, "a closure with a capture list owns its captures, but a %s is expected here: leave the list out", expected)
		} else {
			c.diags.Add(e.Span, "a closure with a capture list needs a known owned fn or once fn type here, such as `let f: owned fn(i32) -> i32 = ...`")
		}
		return Invalid
	}
	type listed struct {
		cap  ast.LambdaCapture
		v    localVar
		used bool
	}
	byName := map[string]*listed{}
	var list []OwnedCapture
	for _, lc := range e.Captures {
		v, idx, ok := c.resolveLocal(lc.Name)
		switch {
		case !ok:
			c.diags.Add(lc.Span, "undefined variable %q in capture list", lc.Name)
			return Invalid
		case byName[lc.Name] != nil:
			c.diags.Add(lc.Span, "%q is listed twice", lc.Name)
			return Invalid
		case len(c.lambdas) > 0 && idx < c.lambdas[len(c.lambdas)-1].base:
			c.diags.Add(lc.Span, "an owned closure cannot capture %q, which the enclosing closure only borrows", lc.Name)
			return Invalid
		case v.typ.Kind == KindSlice:
			c.diags.Add(lc.Span, "an owned closure cannot capture the slice %q: a slice only borrows its elements", lc.Name)
			return Invalid
		case v.typ.Kind == KindClosure:
			c.diags.Add(lc.Span, "an owned closure cannot capture %q: a borrow fn is only borrowed for the call it is passed to", lc.Name)
			return Invalid
		case !lc.Sink && !v.typ.IsCopy && v.typ.Kind != KindStr:
			c.diags.Add(lc.Span, "%q is not @copy: write `sink %s` to move it into the closure", lc.Name, lc.Name)
			return Invalid
		}
		byName[lc.Name] = &listed{cap: lc, v: v}
		list = append(list, OwnedCapture{Name: lc.Name, Type: v.typ, Sink: lc.Sink})
	}
	info := c.checkLambdaBody(eid, e, expected)
	if info == nil {
		return Invalid
	}
	info.Owned, info.List = true, list
	for _, cp := range info.Captures {
		if byName[cp.Name] == nil {
			if e.Owned {
				c.diags.Add(e.Span, "the closure uses %q: add it to its capture list, as `%s` to copy it or `sink %s` to move it", cp.Name, cp.Name, cp.Name)
			} else {
				c.diags.Add(e.Span, "this closure is kept as %s, so it must say how it captures %q: write `[sink %s] |...|`, or `[%s]` to copy it", expected, cp.Name, cp.Name, cp.Name)
			}
			continue
		}
		if cp.Written && !expected.Once {
			c.diags.Add(e.Span, "an owned fn cannot change what it captured (%q): its next call would see the change; use a once fn", cp.Name)
		}
	}
	return info.Type
}

// checkNamedFnAsClosure accepts the name of a plain function where a borrow fn(...) -> R parameter is
// expected. The function must have exactly the parameter modes, types and return type of the borrow fn type.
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

// ownedAsScoped accepts an owned fn where a borrow fn of the same signature is expected: the callee borrows it for
// the call. A once fn cannot be, since the callee may call it more than once.
func (c *Checker) ownedAsScoped(a ast.ExprID, got, want *Type, span diag.Span) *Type {
	if got.Once {
		c.diags.Add(span, "a once fn cannot be passed as a %s, which may be called more than once", want)
		return Invalid
	}
	if ContainsTypeParam(want) {
		c.diags.Add(span, "an owned fn cannot be passed to the generic closure parameter %s yet; write a closure expression instead", want)
		return Invalid
	}
	if c.checked.InternClosure(got.FnParams, got.FnReturn) != want {
		return got // reported as a type mismatch
	}
	c.checked.OwnedAsScoped[a] = true
	return want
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
// accessed through it, so a capture of `s` can be narrowed to `s.a.b`. Fields past an index or
// borrow view belong to the element rather than the container, so the chain stops before them.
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
			rev = rev[:0]
			cur = e.LHS
			continue
		case ast.ExprCall:
			if sig := c.checked.MethodCalls[cur]; sig != nil && sig.View {
				rev = rev[:0]
				cur = c.file.Exprs[e.LHS].LHS
				continue
			}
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

// inferReturn checks a `return` in a closure whose return type comes from its body: the first `return` decides it, and
// the others must agree.
func (c *Checker) inferReturn(s ast.Stmt) {
	got := Void
	if s.Expr != ast.NoExpr {
		got = c.checkExpr(s.Expr, nil)
	}
	ctx := c.lambdas[len(c.lambdas)-1]
	switch {
	case got == Invalid:
	case ctx.returned == nil:
		ctx.returned = got
	case ctx.returned != got && ctx.returned != Invalid:
		c.diags.Add(s.Span, "this return gives %s, but an earlier one in the closure gives %s", got, ctx.returned)
	}
}
