package types

import (
	"slices"
	"strconv"
	"strings"

	"aster-lang/internal/ast"
	"aster-lang/internal/diag"
)

// Callables (SPEC §3.5). A closure, `[a, sink b] |x| expr`, lists every variable it uses from around it. One that is
// lent to a call may borrow them: the environment lives on the caller's stack for that call, and no lifetimes are needed
// because a lent callable cannot be stored, returned or copied. One that is owned must own them all, and is then a value
// like any other. How the callable is called, Type.Invoke, says what its body may do
// with its captures, as the mode of self does for a method: read them, change them, or use them up.

type lambdaCtx struct {
	base    int // scopes[:base] are outside this closure
	info    *LambdaInfo
	byName  map[string]*Capture
	missing []*Capture // what the body uses without listing it, taken as borrowed so that the rest can be checked

	// With an inferred return type:
	returned *Type      // what the first `return` gave
	failed   bool       // a value it returns has an error, which has been reported
	hint     *enumHint  // what is known of the type before that
	value    ast.ExprID // the returned expression being checked
	tries    []tryUse   // the uses of `?`, to check once the type is known
}

// tryUse is a `?` on a value of type operand.
type tryUse struct {
	operand *Type
	span    diag.Span
}

// returnHint is what is known of the type that expression eid must have, if eid is what a closure with an inferred return
// type returns.
func (c *Checker) returnHint(eid ast.ExprID) *enumHint {
	if len(c.lambdas) == 0 || !c.curFn.InferReturn {
		return nil
	}
	if ctx := c.lambdas[len(c.lambdas)-1]; ctx.value == eid {
		return ctx.hint
	}
	return nil
}

// checkReturned checks x, a value returned by a closure whose return type is inferred.
func (c *Checker) checkReturned(ctx *lambdaCtx, x ast.ExprID) *Type {
	saved := ctx.value
	ctx.value = x
	t := c.checkExpr(x, ctx.returned)
	ctx.value = saved
	ctx.failed = ctx.failed || t == Invalid
	return t
}

func (c *Checker) resolveLocal(name string) (localVar, int, bool) {
	for i := len(c.scopes) - 1; i >= 0; i-- {
		if v, ok := c.scopes[i][name]; ok {
			v.used = true
			return *v, i, true
		}
	}
	return localVar{}, -1, false
}

// noteCapture records that the code being checked uses variable v, declared as `name` in scope idx, with every enclosing
// closure that it is declared outside of. A nil use only requires them to list it. The result is the capture through
// which this code reaches v, or nil if v is a variable of its own.
func (c *Checker) noteCapture(name string, v localVar, idx int, use *CaptureUse, span diag.Span) *Capture {
	reached := v.owned
	if reached != nil && use != nil && use.Written {
		reached.noteWrite(span)
	}
	for li := len(c.lambdas) - 1; li >= 0; li-- {
		ctx := c.lambdas[li]
		if idx >= ctx.base {
			break
		}
		cp := ctx.byName[name]
		if cp == nil {
			cp = &Capture{Name: name, Type: v.typ, Span: span}
			ctx.byName[name] = cp
			ctx.missing = append(ctx.missing, cp)
		}
		if use != nil {
			cp.noteUse(use.Fields, use.Written)
			if use.Written {
				cp.noteWrite(span)
			}
		}
		if li == len(c.lambdas)-1 {
			reached = cp
		}
	}
	return reached
}

// checkLambda checks a closure expression against the callable type expected where it is written.
func (c *Checker) checkLambda(eid ast.ExprID, e ast.Expr, expected *Type) *Type {
	switch {
	case expected == Invalid:
		return Invalid
	case expected == nil || expected.Kind == KindTypeParam:
		c.diags.Add(e.Span, "the type of this closure is not known here: pass it where a parameter has a callable type, or write the type, as in `let f: fn(i32) -> i32 = ...`").WithCode(diag.CannotInfer)
		return Invalid
	case expected.Kind == KindCFn:
		c.diags.Add(e.Span, "%s is a bare C function pointer, which a closure cannot become: pass the name of a function", expected)
		return Invalid
	case !expected.isCallable():
		c.diags.Add(e.Span, "a %s is expected here, not a closure", expected).WithCode(diag.TypeMismatch)
		return Invalid
	case len(e.LParams) != len(expected.FnParams):
		c.diags.Add(e.Span, "closure takes %d parameter(s), but the expected type %s has %d", len(e.LParams), expected, len(expected.FnParams)).WithCode(diag.ArgumentCount)
		return Invalid
	}

	info := &LambdaInfo{Type: expected}
	ctx := &lambdaCtx{base: len(c.scopes), info: info, byName: make(map[string]*Capture)}
	valid := true
	for _, lc := range e.Captures {
		v, idx, found := c.resolveLocal(lc.Name)
		if !found || v.isConst || v.fnSig != nil {
			c.unknownCapture(lc)
			valid = false
			continue
		}
		if idx < c.fnScopeBase {
			c.reportOuterCapture(lc.Name, lc.Span)
			valid = false
			continue
		}
		if ctx.byName[lc.Name] != nil {
			c.diags.Add(lc.Span, "%q is listed twice", lc.Name).WithCode(diag.DuplicateName)
			valid = false
			continue
		}
		if !c.checkCapture(lc, v.typ, expected) {
			valid = false
		}
		cp := &Capture{Name: lc.Name, Type: v.typ, Sink: lc.Sink, Span: lc.Span}
		var use *CaptureUse
		if lc.Sink {
			use = &CaptureUse{} // the closure takes it, or a copy of it, as it is made
		}
		cp.Outer = c.noteCapture(lc.Name, v, idx, use, lc.Span)
		ctx.byName[lc.Name] = cp
		info.Captures = append(info.Captures, cp)
	}

	valid = c.checkLambdaBody(e, expected, ctx) && valid

	for _, cp := range info.Captures {
		if !cp.Sink && len(cp.Uses) == 0 {
			// Listed but not used: it is borrowed all the same.
			cp.noteUse(nil, false)
			v, idx, _ := c.resolveLocal(cp.Name)
			c.noteCapture(cp.Name, v, idx, &CaptureUse{}, cp.Span)
		}
		if cp.Written && expected.Invoke == ast.ModeLet {
			c.diags.Add(cp.WrittenAt, "this closure is called as a `fn`, which only reads what it captured, but here it changes %q; only an `inout fn` can", cp.Name).WithCode(diag.Immutable)
			valid = false
		}
		if expected.Sendable {
			c.requireSendableCapture(cp)
		}
	}
	if len(ctx.missing) > 0 {
		c.missingCaptures(e, expected, ctx)
		valid = false
	}
	if !valid {
		return Invalid
	}
	c.checked.Lambdas[eid] = info
	return info.Type
}

func (c *Checker) unknownCapture(lc ast.LambdaCapture) {
	_, isFn := c.lookupFn(lc.Name)
	v, _, isLocal := c.resolveLocal(lc.Name)
	if _, isConst := c.lookupConst(lc.Name, lc.Span); isFn || isConst || (isLocal && (v.isConst || v.fnSig != nil)) {
		c.diags.Add(lc.Span, "%q is not a variable, so a closure uses it without capturing it: leave it out of the list", lc.Name)
		return
	}
	c.diags.Add(lc.Span, "undefined variable %q in capture list", lc.Name).WithCode(diag.UndefinedName)
}

// checkCapture reports a variable of type t that a closure of type `as` cannot capture the way lc says.
func (c *Checker) checkCapture(lc ast.LambdaCapture, t, as *Type) bool {
	owner := as.Kind == KindFnOwned
	switch {
	case t.Kind == KindSlice && (owner || lc.Sink):
		c.diags.Add(lc.Span, "a closure cannot own the slice %q: a slice only borrows its elements", lc.Name).WithCode(diag.BorrowEscapes)
	case t.Kind == KindFnLent && (owner || lc.Sink):
		c.diags.Add(lc.Span, "a closure cannot own %q: it is only lent to this function, for the call", lc.Name).WithCode(diag.BorrowEscapes)
	case owner && !lc.Sink:
		c.diags.Add(lc.Span, "`[%s]` only borrows %q, but this closure is kept as %s and must own what it captures: write `[sink %s]`", lc.Name, lc.Name, as, lc.Name).WithCode(diag.BorrowEscapes)
	case lc.Sink && t.Linear && !as.Linear:
		c.diags.Add(lc.Span, "a closure of type %s may never be called, and would then drop %q: %s, so only an `@linear sink fn` can take it", as, lc.Name, WhyLinear(t)).WithCode(diag.NotConsumed)
	default:
		return true
	}
	return false
}

// missingCaptures reports the variables that a closure uses but does not list, with the list that it needs.
func (c *Checker) missingCaptures(e ast.Expr, expected *Type, ctx *lambdaCtx) {
	var names, list []string
	for _, lc := range e.Captures {
		if lc.Sink {
			list = append(list, "sink "+lc.Name)
		} else {
			list = append(list, lc.Name)
		}
	}
	for _, cp := range ctx.missing {
		names = append(names, strconv.Quote(cp.Name))
		if expected.Kind == KindFnOwned {
			list = append(list, "sink "+cp.Name)
		} else {
			list = append(list, cp.Name)
		}
	}
	how := "`" + ctx.missing[0].Name + "` borrows it for this call, `sink " + ctx.missing[0].Name + "` takes it"
	if expected.Kind == KindFnOwned {
		how = "it is kept as " + expected.String() + ", so it must own what it uses"
	}
	last := len(names) - 1
	if last > 0 {
		names = []string{strings.Join(names[:last], ", "), names[last]}
	}
	c.diags.Add(e.Span, "this closure uses %s without capturing it: write `[%s] |...|` (%s)", strings.Join(names, " and "), strings.Join(list, ", "), how).WithCode(diag.MissingCapture)
}

// checkLambdaBody checks a closure's parameters and body against the type expected of it, with the captures in ctx, and
// reports whether its type could be told.
func (c *Checker) checkLambdaBody(e ast.Expr, expected *Type, ctx *lambdaCtx) bool {
	info, ret := ctx.info, expected.FnReturn
	inferRet := ret == nil
	ctx.value, ctx.hint = ast.NoExpr, expected.returnHint
	c.lambdas = append(c.lambdas, ctx)
	savedFn, savedLoop, savedUnsafe := c.curFn, c.loopDepth, c.unsafeDepth
	c.curFn = &FnSig{Name: "<closure>", Params: expected.FnParams, Return: ret, InferReturn: inferRet}
	if savedFn != nil {
		c.curFn.TypeParams = savedFn.TypeParams
	}
	c.loopDepth = 0
	if expected.Kind == KindFnOwned {
		// The closure can leave the unsafe block that made it, so its body must declare its own unsafe.
		c.unsafeDepth = 0
	}
	c.pushScope()
	defer func() {
		c.popScope()
		c.curFn, c.loopDepth, c.unsafeDepth = savedFn, savedLoop, savedUnsafe
		c.lambdas = c.lambdas[:len(c.lambdas)-1]
	}()

	// What the closure owns are variables of its own, which can change if a call has the environment to itself.
	for _, cp := range info.Captures {
		if cp.Sink {
			c.defineVar(cp.Name, localVar{typ: cp.Type, mutable: expected.Invoke != ast.ModeLet, span: cp.Span, owned: cp})
		}
	}
	for i, lp := range e.LParams {
		want := expected.FnParams[i]
		if lp.Type != ast.NoType {
			// Written `f: fn()`, f may also be one that the caller owns, for a callback type fn(T) with T = fn().
			if got := c.resolveParamType(lp.Type, want.Mode); got != Invalid && got != c.checked.asParam(want.Mode, want.Type) {
				c.diags.Add(lp.Span, "closure parameter %q has type %s, but the expected type %s has %s", lp.Name, got, expected, want.Type).WithCode(diag.TypeMismatch)
			}
		}
		info.Params = append(info.Params, ParamInfo{Mode: want.Mode, Name: lp.Name, Type: want.Type, Span: lp.Span})
		if ctx.byName[lp.Name] != nil {
			c.diags.Add(lp.Span, "closure parameter %q hides the capture of the same name", lp.Name)
			continue
		}
		c.defineVar(lp.Name, localVar{typ: want.Type, mutable: want.Mode == ast.ModeInout, span: lp.Span})
	}

	if e.IsBlock {
		c.checkStmt(e.Body)
		if inferRet {
			ret = ctx.returned
			if ret == nil {
				ret = Unit
			}
			c.curFn.Return = ret
			c.curFn.InferReturn = false
		}
		if ret != Unit && ret != Invalid && !c.checked.Diverges(e.Body) {
			c.diags.Add(e.Span, "closure returns %s, but it can reach its end without returning: add a `return` or `panic`", ret).WithCode(diag.MissingReturn)
		}
	} else if inferRet {
		ret = c.checkReturned(ctx, e.RHS)
	} else {
		bt := c.checkExpr(e.RHS, ret)
		if ret == Unit {
			c.checkDiscarded(e.RHS, bt)
		}
		if ret != Unit && ret != Invalid && bt != Invalid && bt != ret {
			c.diags.Add(c.file.Exprs[e.RHS].Span, "closure body has type %s, but the expected type %s returns %s", bt, expected, ret).WithCode(diag.TypeMismatch)
		}
	}
	if inferRet {
		if !ctx.failed {
			for _, try := range ctx.tries {
				if !c.checkTryReturn(try.operand, ret, try.span) {
					return false
				}
			}
		}
		if ret == Invalid || !c.checkNoEscape(ret, ctx.base, e.Span) {
			return false
		}
		info.Type = c.checked.internLike(expected, expected.FnParams, ret)
	}
	return true
}

// namedFn is the type of a function used by its name as a value: a callable that captures nothing, or a C function
// pointer where one is expected. The function must have exactly the parameters and result of the expected type.
func (c *Checker) namedFn(eid ast.ExprID, e ast.Expr, sig *FnSig, expected *Type) *Type {
	if sig.IsExtern || sig.Unsafe {
		// It could be called later from safe code, which would lose the marker.
		c.diags.Add(e.Span, "unsafe function %q cannot be used as a value: call it from a function or closure that says why that is safe", e.Text)
		return Invalid
	}
	own := c.checked.InternFn(KindFnOwned, Calling{}, sig.Params, sig.Return)
	if expected == nil || !expected.isCallable() && expected.Kind != KindCFn {
		c.checked.NamedCallables[eid] = sig
		return own
	}
	if c.checked.InternFn(KindFnOwned, Calling{}, expected.FnParams, expected.FnReturn) != own {
		c.diags.Add(e.Span, "function %q is %s, but %s is expected", e.Text, own, expected).WithCode(diag.TypeMismatch)
		return Invalid
	}
	if expected.Kind == KindCFn {
		c.checked.CFnPointers[eid] = sig
	} else {
		c.checked.NamedCallables[eid] = sig
	}
	return expected
}

// lend checks that argument i of a call of fnName, the callable got at a, may be called the way pt is, the type of a
// parameter that is lent one, and returns the lent type with got's signature. Whether that is pt is for the caller to
// compare.
//
// Only lending an inout fn that a variable or field of the caller's holds may change something of the caller's, so that
// alone is written `inout`, and must be a place that can change. A closure or a function used by its name is no such
// place, and calling an fn changes nothing.
func (c *Checker) lend(a ast.ExprID, i int, callMode ast.ParamMode, got, pt *Type, fnName string) *Type {
	arg := c.file.Exprs[a]
	switch {
	case got.Invoke == ast.ModeSink:
		c.diags.Add(arg.Span, "a sink fn is used up by its call, so it cannot be passed as %s, which may be called more than once", pt)
		return Invalid
	case got.Invoke == ast.ModeInout && pt.Invoke == ast.ModeLet:
		c.diags.Add(arg.Span, "an inout fn changes what it captured when it is called, so it cannot be passed as %s, whose calls only read", pt)
		return Invalid
	case pt.Sendable && !got.Sendable:
		return got // reported as a type mismatch
	}
	if got.Kind == KindFnOwned {
		c.checked.Lent[a] = true
	}
	unchanged := ""
	switch {
	case arg.Kind == ast.ExprLambda:
		unchanged = "a closure, not a variable that holds one"
	case c.checked.NamedCallables[a] != nil:
		unchanged = "a function's name, not a variable"
	case got.Invoke == ast.ModeLet:
		unchanged = "an fn, whose calls change nothing"
	}
	if unchanged == "" {
		if c.checkExclusive(a) && callMode != ast.ModeInout {
			c.diags.Add(arg.Span, "argument %d to %q requires 'inout' at call site: calling it may change what it captured", i+1, fnName).WithCode(diag.ArgumentMode)
		}
	} else if callMode == ast.ModeInout {
		c.diags.Add(arg.Span, "argument %d to %q is %s: write it without 'inout'", i+1, fnName, unchanged).WithCode(diag.ArgumentMode)
	} else if callMode == ast.ModeSink {
		c.diags.Add(arg.Span, "argument %d to %q is only lent for the call: write it without 'sink'", i+1, fnName).WithCode(diag.ArgumentMode)
	}
	return c.checked.InternFn(KindFnLent, pt.Calling(), got.FnParams, got.FnReturn)
}

func (cp *Capture) noteWrite(span diag.Span) {
	if !cp.Written {
		cp.Written, cp.WrittenAt = true, span
	}
}

// noteUse records a use of the capture, merging it with an identical earlier one.
func (cp *Capture) noteUse(fields []string, write bool) {
	for i := range cp.Uses {
		u := &cp.Uses[i]
		if slices.Equal(u.Fields, fields) {
			u.Written = u.Written || write
			return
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
	ctx := c.lambdas[len(c.lambdas)-1]
	got := Unit
	if s.Expr != ast.NoExpr {
		got = c.checkReturned(ctx, s.Expr)
	}
	switch {
	case got == Invalid:
	case ctx.returned == nil:
		ctx.returned = got
	case ctx.returned != got && ctx.returned != Invalid:
		c.diags.Add(s.Span, "this return gives %s, but an earlier one in the closure gives %s", got, ctx.returned).WithCode(diag.TypeMismatch)
	}
}
