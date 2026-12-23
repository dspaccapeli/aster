package types

import (
	"fmt"

	"aster-lang/internal/ast"
	"aster-lang/internal/diag"
)

func (c *Checker) checkCall(eid ast.ExprID, e ast.Expr, expected *Type) *Type {
	callee := c.file.Exprs[e.LHS]

	// Built-in `panic(msg: str) -> unit`.
	if callee.Kind == ast.ExprIdent && callee.Text == "panic" {
		if len(e.Args) != 1 {
			c.diags.Add(e.Span, "panic expects 1 argument (str), got %d", len(e.Args))
			return Unit
		}
		at := c.checkExpr(e.Args[0], Str)
		if at != Invalid && at != Str {
			c.diags.Add(c.file.Exprs[e.Args[0]].Span, "panic expects str, got %s", at)
		}
		return Unit
	}

	// Built-in `ptr_mut(inout x)`: the pointer to a place.
	if callee.Kind == ast.ExprIdent && callee.Text == "ptr_mut" {
		if _, user := c.lookupFn(callee.Text); !user {
			return c.checkPtrMut(eid, e, callee)
		}
	}

	// Static method call: Type.f(...) or Generic<Args>.f(...), a method declared without `self`.
	if callee.Kind == ast.ExprField {
		if t := c.staticCallTarget(c.file.Exprs[callee.LHS], callee.Text, expected); t != nil {
			if t == Invalid {
				for _, a := range e.Args {
					c.checkExpr(a, nil)
				}
				return Invalid
			}
			if t.Kind == KindPtr {
				return c.checkPtrStatic(eid, e, callee, t)
			}
			sig := t.Methods[callee.Text]
			if sig == nil {
				c.noMethod(t, "function", callee)
				return Invalid
			}
			if len(sig.Params) > 0 && sig.Params[0].IsSelf {
				c.diags.Add(callee.Span, "method %q takes self; call it on a value, as in value.%s(...)", callee.Text, callee.Text)
				return Invalid
			}
			c.checked.PkgFnCalls[eid] = sig
			c.checkMethodVisible(t, sig, callee.Span)
			c.requireUnsafe(sig, callee.Span)
			c.checkCallArgs(e, sig, 0)
			return sig.Return
		}
	}

	// Enum payload constructor OR cross-package function call (e.g. math.dot(a, b)).
	if callee.Kind == ast.ExprField {
		if recvIdent := c.file.Exprs[callee.LHS]; recvIdent.Kind == ast.ExprIdent {
			if _, _, isLocal := c.resolveLocal(recvIdent.Text); !isLocal {
				if ip, isPkg := c.lookupImport(recvIdent.Text); isPkg {
					sig, ok := ip.fns[callee.Text]
					if !ok {
						c.diags.Add(callee.Span, "function %q is not exported by package %q", callee.Text, recvIdent.Text)
						return Invalid
					}
					c.checked.PkgFnCalls[eid] = sig
					c.requireUnsafe(sig, callee.Span)
					if len(sig.TypeParams) > 0 {
						return c.checkGenericCall(eid, e, sig, 0)
					}
					c.checkCallArgs(e, sig, 0)
					return sig.Return
				}
			}
		}
		if enumT := c.resolveEnumQualifier(c.file.Exprs[callee.LHS], expected); enumT != nil {
			var checked ast.ExprID = ast.NoExpr // a payload already checked, to infer the enum's arguments
			if enumT == inferEnum {
				if len(e.Args) == 1 {
					checked = e.Args[0]
				}
				tm, _ := c.enumNamed(c.file.Exprs[callee.LHS])
				enumT = c.inferVariant(tm, callee.Text, checked, e.Span)
			}
			if enumT == Invalid {
				return Invalid
			}
			v, vIdx := enumT.VariantByName(callee.Text)
			if v == nil {
				c.diags.Add(callee.Span, "enum %s has no variant %q", enumT, callee.Text)
				return Invalid
			}
			if v.Payload == nil {
				c.diags.Add(e.Span, "unit variant %s.%s takes no payload", enumT, v.Name)
				return Invalid
			}
			if len(e.Args) != 1 {
				c.diags.Add(e.Span, "variant %s.%s expects 1 payload argument, got %d", enumT, v.Name, len(e.Args))
				return Invalid
			}
			pt := v.Payload
			if checked == ast.NoExpr {
				pt = c.checkExpr(e.Args[0], v.Payload)
			}
			if pt != Invalid && pt != v.Payload {
				c.diags.Add(c.file.Exprs[e.Args[0]].Span, "variant %s.%s payload expects %s, got %s", enumT, v.Name, v.Payload, pt)
			}
			c.checked.VariantExprs[eid] = VariantRef{Enum: enumT, VariantIdx: vIdx}
			return enumT
		}

		// Built-in `.len()` method on Slice<T> and str.
		recvT := c.checkExpr(callee.LHS, nil)
		if (recvT.Kind == KindSlice || recvT == Str) && callee.Text == "len" {
			if len(e.Args) != 0 {
				c.diags.Add(e.Span, "len() takes no arguments, got %d", len(e.Args))
			}
			c.checked.BuiltinMethods[eid] = "len"
			return Usize
		}
		// `s.as_ptr()`: the pointer to a slice's first element, for library code such as core.split_at.
		if recvT.Kind == KindSlice && callee.Text == "as_ptr" {
			if len(e.Args) != 0 {
				c.diags.Add(e.Span, "as_ptr() takes no arguments, got %d", len(e.Args))
			}
			c.requireUnsafeOp(recvT.String()+".as_ptr()", callee.Span)
			c.checked.BuiltinMethods[eid] = "slice.as_ptr"
			return c.checked.InternPtr(recvT.Elem)
		}
		// `s.get(i)`: bounds-checked element access returning Option<T> (requires T: Clone).
		if recvT.Kind == KindSlice && callee.Text == "get" {
			var sig *FnSig
			if c.prelude != nil {
				sig = c.prelude.fns["slice_get"]
			} else {
				sig = c.checked.Fns["slice_get"]
			}
			if sig == nil {
				c.diags.Add(callee.Span, "Slice.get is unavailable (prelude slice_get not found)")
				return Invalid
			}
			if len(e.Args) != 1 {
				c.diags.Add(e.Span, "get() expects 1 argument, got %d", len(e.Args))
				for _, a := range e.Args {
					c.checkExpr(a, nil)
				}
				return Invalid
			}
			arg := e.Args[0]
			argSpan := c.file.Exprs[arg].Span
			if len(e.ArgModes) > 0 && e.ArgModes[0] != ast.ModeLet {
				c.diags.Add(argSpan, "argument 1 to \"get\" is a plain (read-only) parameter, cannot pass %s", e.ArgModes[0])
			}
			if at := c.checkExpr(arg, Usize); at != Invalid && at != Usize {
				c.diags.Add(argSpan, "argument 1 to \"get\" has type %s, expected usize", at)
			}
			elem := recvT.Elem
			if elem == Invalid {
				return Invalid
			}
			for _, b := range sig.TypeParams[0].Bounds {
				if !c.satisfies(elem, b) {
					c.diags.Add(callee.Span, "type %s does not implement trait %q required by \"get\"", elem, b.Name)
				}
			}
			bindings := []*Type{elem}
			c.checked.MethodCalls[eid] = sig
			c.checked.GenericCalls[eid] = bindings
			return c.checked.Substitute(sig.Return, bindings)
		}
		// Operations on a typed pointer.
		if recvT != nil && recvT.Kind == KindPtr {
			return c.checkPtrMethod(eid, e, callee, recvT)
		}
		// Method call on a generic type parameter `T: Trait`.
		if recvT != nil && recvT.Kind == KindTypeParam {
			if len(recvT.Bounds) == 0 {
				c.diags.Add(callee.Span, "type parameter %s has no trait bound for method %q", recvT.Name, callee.Text)
				return Invalid
			}
			var mSig *FnSig
			var trait *TraitInfo
			for _, b := range recvT.Bounds {
				if m := b.MethodByName(callee.Text); m != nil {
					if mSig != nil {
						c.diags.Add(callee.Span, "method %q of %s is in both %s and %s", callee.Text, recvT.Name, trait.Name, b.Name)
						return Invalid
					}
					mSig, trait = m, b
				}
			}
			if mSig == nil {
				if len(recvT.Bounds) == 1 {
					c.diags.Add(callee.Span, "trait %s has no method %q", recvT.Bounds[0].Name, callee.Text)
				} else {
					c.diags.Add(callee.Span, "none of the traits bounding %s has a method %q", recvT.Name, callee.Text)
				}
				return Invalid
			}
			c.checked.TraitMethodCalls[eid] = TraitMethodRef{
				TypeParam: recvT,
				Trait:     trait,
				Method:    mSig,
			}
			if mSig.Params[0].Mode == ast.ModeInout {
				c.checkAssignable(callee.LHS)
			}
			// Build a substituted signature with Self -> recvT for argument checking.
			subSig := c.substituteSelf(mSig, recvT)
			c.checkCallArgs(e, subSig, 1)
			return subSig.Return
		}
		// Inherent method call on user struct/enum.
		if recvT != nil && recvT.Methods != nil {
			if mSig, ok := recvT.Methods[callee.Text]; ok {
				c.checked.MethodCalls[eid] = mSig
				c.checkMethodVisible(recvT, mSig, callee.Span)
				c.requireUnsafe(mSig, callee.Span)
				if len(mSig.Params) == 0 || !mSig.Params[0].IsSelf {
					c.diags.Add(callee.Span, "method %q does not take self", callee.Text)
					return Invalid
				}
				if mSig.Params[0].Mode == ast.ModeInout && !mSig.View {
					c.checkAssignable(callee.LHS)
				}
				if len(mSig.TypeParams) > 0 && (mSig.Generic == nil || len(mSig.Generic.TypeParams) > len(mSig.TypeArgs)) {
					return c.checkGenericCall(eid, e, mSig, 1) // a method with type parameters of its own
				}
				c.checkCallArgs(e, mSig, 1)
				return mSig.Return
			}
		}
		// Concrete trait method call (e.g. score.cmp(other), score.eq(other), score.clone()).
		if recvT != nil && recvT != Invalid {
			for _, impl := range c.checked.TraitImplOrder {
				if impl.Target == recvT {
					if mSig, ok := impl.Methods[callee.Text]; ok {
						c.checked.MethodCalls[eid] = mSig
						c.requireUnsafe(mSig, callee.Span)
						if mSig.Params[0].Mode == ast.ModeInout {
							c.checkAssignable(callee.LHS)
						}
						c.checkCallArgs(e, mSig, 1)
						return mSig.Return
					}
				}
			}
		}
		if recvT != nil && recvT.Kind == KindStruct {
			for _, fld := range recvT.Fields {
				if fld.Name == callee.Text && (fld.Type.Kind == KindCFn || fld.Type.Kind == KindFnValue) {
					return c.checkValueCall(eid, e, callee.Text)
				}
			}
		}
		c.noMethod(recvT, "method", callee)
		return Invalid
	}

	if callee.Kind != ast.ExprIdent {
		// Any other expression that gives a function can be called too, as in fs[i](x) or choose()(x).
		return c.checkValueCall(eid, e, "the value")
	}
	if v, _, isLocal := c.resolveLocal(callee.Text); isLocal && (v.typ.Kind == KindCFn || v.typ.isCallable()) {
		return c.checkValueCall(eid, e, callee.Text)
	}
	sig, ok := c.lookupFn(callee.Text)
	if ok && c.home != nil {
		c.checked.PkgFnCalls[eid] = sig
	}
	if !ok {
		switch callee.Text {
		case "println", "print", "eprintln", "eprint":
			c.diags.Add(callee.Span, "undefined function %q; did you mean io.%s? Add: import \"std/io\"", callee.Text, callee.Text)
		case "ptr_alloc", "ptr_null":
			ptr := "Ptr<T>"
			if expected != nil && expected.Kind == KindPtr {
				ptr = expected.String()
			}
			now := map[string]string{"ptr_alloc": "alloc(n)", "ptr_null": "null()"}[callee.Text]
			c.diags.Add(callee.Span, "undefined function %q: it is now written %s.%s", callee.Text, ptr, now)
		default:
			c.diags.Add(callee.Span, "undefined function %q", callee.Text)
		}
		for _, a := range e.Args {
			c.checkExpr(a, nil)
		}
		return Invalid
	}
	c.requireUnsafe(sig, callee.Span)
	if len(sig.TypeParams) > 0 {
		return c.checkGenericCall(eid, e, sig, 0)
	}
	c.checkCallArgs(e, sig, 0)
	return sig.Return
}

// noMethod reports a method that t lacks, with the reason if an impl would have had it.
func (c *Checker) noMethod(t *Type, what string, callee ast.Expr) {
	if t == Invalid {
		return // already reported
	}
	if t != nil && t.Unmet[callee.Text] != "" {
		c.diags.Add(callee.Span, "type %s has no %s %q because %s", t, what, callee.Text, t.Unmet[callee.Text])
		return
	}
	c.diags.Add(callee.Span, "type %s has no %s %q", t, what, callee.Text)
}

// checkMethodVisible reports the use of a private method of another package's generic struct. The private
// methods of its other types are not in its interface at all.
func (c *Checker) checkMethodVisible(t *Type, sig *FnSig, span diag.Span) {
	if sig.Pub || sig.TraitName != "" || t.InstArgs == nil || t.OriginPkg == c.sourcePkg() {
		return
	}
	name := sig.Name
	if sig.Borrow {
		name = "borrow [i]"
	}
	c.diags.Add(span, "%q of %s.%s is private", name, t.OriginPkg, t.BaseName)
}

// checkValueCall checks a call of anything but a function's own name: a variable, a field, or another expression that
// gives a callable or a C function pointer. To call an inout fn is to change it, and to call a sink fn is to move it,
// which package borrow checks.
func (c *Checker) checkValueCall(eid ast.ExprID, e ast.Expr, name string) *Type {
	c.argOK[e.LHS] = true
	ft := c.checkExpr(e.LHS, nil)
	switch {
	case ft == nil || ft == Invalid:
		return Invalid
	case ft.Kind == KindCFn:
		if c.unsafeDepth == 0 {
			c.diags.Add(c.file.Exprs[e.LHS].Span, "call through a C function pointer is unsafe: wrap it in an `unsafe { }` block or call it from an `unsafe fn`")
		}
		c.checked.CFnCalls[eid] = ft
	case ft.isCallable():
		c.checked.CallableCalls[eid] = ft
		if ft.Invoke == ast.ModeInout {
			c.checkExclusive(e.LHS)
		}
	default:
		c.diags.Add(c.file.Exprs[e.LHS].Span, "callee must be a function, not a value of type %s", ft)
		return Invalid
	}
	c.checkCallArgs(e, &FnSig{Name: name, Params: ft.FnParams, Return: ft.FnReturn}, 0)
	return ft.FnReturn
}

// requireUnsafe reports a call to an extern or `unsafe fn` function made outside an unsafe context.
// The compiler cannot check what foreign code does with the pointers it is handed, so the caller must
// say, with an `unsafe` block or by being an `unsafe fn` itself, that it takes responsibility.
func (c *Checker) requireUnsafe(sig *FnSig, span diag.Span) {
	if sig == nil || c.unsafeDepth > 0 {
		return
	}
	switch {
	case sig.IsExtern:
		c.diags.Add(span, "call to extern function %q is unsafe: wrap it in an `unsafe { }` block or call it from an `unsafe fn`", sig.Name)
	case sig.Unsafe:
		c.diags.Add(span, "call to unsafe function %q requires an `unsafe { }` block or an enclosing `unsafe fn`", sig.Name)
	}
}

func (c *Checker) substituteSelf(sig *FnSig, target *Type) *FnSig {
	params := make([]ParamInfo, len(sig.Params))
	for i, p := range sig.Params {
		p.Type = c.checked.SubstituteSelf(p.Type, target)
		params[i] = p
	}
	return &FnSig{
		Name:      sig.Name,
		TraitName: sig.TraitName,
		Params:    params,
		Return:    c.checked.SubstituteSelf(sig.Return, target),
		Span:      sig.Span,
	}
}

// checkGenericCall checks a call of generic function sig. Its arguments are e.Args for the parameters from paramOffset
// on: 1 for a method, whose receiver is not among them.
func (c *Checker) checkGenericCall(eid ast.ExprID, e ast.Expr, sig *FnSig, paramOffset int) *Type {
	if len(e.Args) != len(sig.Params)-paramOffset {
		c.diags.Add(e.Span, "function %q expects %d argument(s), got %d", sig.Name, len(sig.Params)-paramOffset, len(e.Args))
		return Invalid
	}
	// A method of a generic type's instance has the type's arguments already; its own parameters follow them.
	bindings := make([]*Type, len(sig.TypeArgs)+len(sig.TypeParams))
	copy(bindings, sig.TypeArgs)
	reported := false // an argument is wrong, so what it would have bound is not worth a mention
	for i, a := range e.Args {
		p := sig.Params[i+paramOffset]
		isLambda := c.file.Exprs[a].Kind == ast.ExprLambda
		var want *Type
		if !hasUnbound(p.Type, bindings) {
			want = c.checked.Substitute(p.Type, bindings)
		} else if isLambda && p.Type.isCallable() && onlyReturnUnbound(p.Type, bindings) {
			// The closure's body gives its return type, and with it the type parameter: `m.lock(|c| c.len())`, `thread.spawn(|| 42)`.
			params := make([]ParamInfo, len(p.Type.FnParams))
			for j, fp := range p.Type.FnParams {
				fp.Type = c.checked.Substitute(fp.Type, bindings)
				params[j] = fp
			}
			want = newFnType(p.Type.Kind, p.Type.Invoke, p.Type.Sendable, params, inferReturn)
		} else if isLambda && p.Type.isCallable() {
			c.diags.Add(c.file.Exprs[a].Span, "cannot infer the closure's parameter types in call to %q: pass the argument that fixes the type parameter before the closure", sig.Name)
			c.checkExpr(a, Invalid)
			return Invalid
		}
		if want == nil && p.Type.isCallable() {
			// A named function gives the type parameters that its type fixes; resolve before checking so that it is
			// checked against the type it is used as.
			if fnSig := c.lookupNamedFnExpr(a); fnSig != nil {
				as := newFnType(p.Type.Kind, p.Type.Invoke, p.Type.Sendable, fnSig.Params, fnSig.Return)
				if c.unify(p.Type, as, bindings) {
					want = c.checked.Substitute(p.Type, bindings)
				}
			}
		}
		got := c.checkArg(a, p, want)
		reported = reported || got == Invalid
		if want == nil && p.Mode != ast.ModeInout && got.weakensTo(p.Type) {
			// It still has type parameters to give.
			got = c.checked.InternFn(got.Kind, p.Type.Invoke, p.Type.Sendable, got.FnParams, got.FnReturn)
		}
		if !c.unify(p.Type, got, bindings) {
			c.argMismatch(a, i, sig.Name, p.Mode, got, c.checked.Substitute(p.Type, bindings))
		}
		c.checkArgMode(e, i, p, sig.Name)
	}

	// Verify all type params were inferred and satisfy their trait bounds.
	for _, tp := range sig.TypeParams {
		concrete := bindings[tp.TypeParamIndex]
		if (concrete == nil || concrete == Invalid) && reported {
			return Invalid
		}
		if concrete == nil || concrete == Invalid {
			c.diags.Add(e.Span, "cannot infer type parameter %s in call to %q", tp.Name, sig.Name)
			return Invalid
		}
		if c.noSlice(concrete, e.Span, fmt.Sprintf("be passed for the type parameter %s of %q", tp.Name, sig.Name)) == Invalid {
			return Invalid
		}
		if tp.Sendable {
			c.requireSendable(concrete, e.Span, fmt.Sprintf("%q may use its %s on another thread", sig.Name, tp.Name))
		}
		for _, b := range tp.Bounds {
			if !c.satisfies(concrete, b) {
				c.diags.Add(e.Span, "type %s does not implement trait %q required by %q", concrete, b.Name, sig.Name)
			}
		}
	}

	c.checked.GenericCalls[eid] = bindings
	return c.checked.Substitute(sig.Return, bindings)
}

// hasUnbound reports whether declared type t mentions a type parameter that has no binding yet.
func hasUnbound(t *Type, bindings []*Type) bool {
	if t == nil {
		return false
	}
	switch t.Kind {
	case KindTypeParam:
		return t.TypeParamIndex >= len(bindings) || bindings[t.TypeParamIndex] == nil
	case KindSlice, KindPtr:
		return hasUnbound(t.Elem, bindings)
	case KindEnum, KindStruct:
		for _, a := range append([]*Type{t.Elem, t.ErrType}, t.InstArgs...) {
			if hasUnbound(a, bindings) {
				return true
			}
		}
		return false
	case KindFnView, KindFnValue, KindCFn:
		for _, p := range t.FnParams {
			if hasUnbound(p.Type, bindings) {
				return true
			}
		}
		return hasUnbound(t.FnReturn, bindings)
	}
	return false
}

// unify matches the declared parameter type pt (which may mention the callee's type parameters)
// against the argument type got, recording new bindings. It reports whether they are compatible.
func (c *Checker) unify(pt, got *Type, bindings []*Type) bool {
	if pt == nil || got == nil || got == Invalid || pt == Invalid {
		return true
	}
	switch pt.Kind {
	case KindTypeParam:
		idx := pt.TypeParamIndex
		if bindings[idx] == nil {
			bindings[idx] = got
			return true
		}
		return bindings[idx] == Invalid || bindings[idx] == got
	case KindSlice:
		return got.Kind == KindSlice && c.unify(pt.Elem, got.Elem, bindings)
	case KindPtr:
		return got.Kind == KindPtr && c.unify(pt.Elem, got.Elem, bindings)
	case KindStruct, KindEnum:
		if pt.InstArgs != nil && ContainsTypeParam(pt) {
			if got.InstArgs == nil || got.BaseName != pt.BaseName || got.OriginPkg != pt.OriginPkg {
				return false
			}
			for i, a := range pt.InstArgs {
				if !c.unify(a, got.InstArgs[i], bindings) {
					return false
				}
			}
			return true
		}
	case KindFnView, KindFnValue, KindCFn:
		if got.Kind != pt.Kind || pt.Invoke != got.Invoke || pt.Sendable != got.Sendable || len(pt.FnParams) != len(got.FnParams) {
			return false
		}
		for i, p := range pt.FnParams {
			if p.Mode != got.FnParams[i].Mode || !c.unify(p.Type, got.FnParams[i].Type, bindings) {
				return false
			}
		}
		return c.unify(pt.FnReturn, got.FnReturn, bindings)
	}
	return pt == got
}

func (c *Checker) checkCallArgs(e ast.Expr, sig *FnSig, paramOffset int) {
	expectedCount := len(sig.Params) - paramOffset
	if len(e.Args) != expectedCount {
		c.diags.Add(e.Span, "function %q expects %d argument(s), got %d", sig.Name, expectedCount, len(e.Args))
	}
	for i, a := range e.Args {
		if i+paramOffset >= len(sig.Params) {
			c.checkExpr(a, nil)
			continue
		}
		p := sig.Params[i+paramOffset]
		got := c.checkArg(a, p, p.Type)
		if p.Type != nil && p.Type != Invalid && got != Invalid && got != p.Type {
			c.argMismatch(a, i, sig.Name, p.Mode, got, p.Type)
		}
		c.checkArgMode(e, i, p, sig.Name)
	}
}

// checkArg checks an argument for parameter p, whose type is want as far as the call has fixed it yet, or nil.
func (c *Checker) checkArg(a ast.ExprID, p ParamInfo, want *Type) *Type {
	c.argOK[a] = p.Type.Kind == KindFnView
	c.exactType[a] = p.Mode == ast.ModeInout
	got := c.checkExpr(a, want)
	if got == nil {
		return Invalid
	}
	if p.Type.Kind == KindFnView && got.isCallable() {
		return c.lend(a, got, p.Type)
	}
	return got
}

// argMismatch reports argument i of a call of fnName, which has type got where a parameter of this mode wants want.
func (c *Checker) argMismatch(a ast.ExprID, i int, fnName string, mode ast.ParamMode, got, want *Type) {
	hint := ""
	if got.Kind == KindFnValue && want.Kind == KindFnValue && got.Invoke != ast.ModeSink && want.Invoke == ast.ModeSink && mode == ast.ModeSink {
		hint = "; to use it as one, wrap it in a closure that owns it, as in `[sink f] || f()`"
	}
	c.diags.Add(c.file.Exprs[a].Span, "argument %d to %q has type %s, expected %s%s", i+1, fnName, got, want, hint)
}

// checkArgMode checks that argument i of call e is written with the keyword that parameter p asks for: `inout` for an
// inout parameter, which must be a place that can change, and none for the others. A callable lent as an inout fn has
// the rule of checkLentMode.
func (c *Checker) checkArgMode(e ast.Expr, i int, p ParamInfo, fnName string) {
	a := e.Args[i]
	arg := c.file.Exprs[a]
	var callMode ast.ParamMode
	if i < len(e.ArgModes) {
		callMode = e.ArgModes[i]
	}
	if p.Type.Kind == KindFnView && p.Type.Invoke == ast.ModeInout {
		c.checkLentMode(a, i, callMode == ast.ModeInout, fnName)
		return
	}
	switch p.Mode {
	case ast.ModeInout:
		if callMode != ast.ModeInout {
			c.diags.Add(arg.Span, "argument %d to %q requires 'inout' at call site", i+1, fnName)
		}
		c.checkAssignable(a)
	case ast.ModeSink:
		// The parameter moves a non-@copy argument and copies a @copy one; the call site names no mode.
		if callMode == ast.ModeInout {
			c.diags.Add(arg.Span, "argument %d to %q is a sink parameter, cannot pass inout: write it without 'inout'", i+1, fnName)
		}
	case ast.ModeLet:
		if callMode != ast.ModeLet {
			c.diags.Add(arg.Span, "argument %d to %q is a plain (read-only) parameter, cannot pass %s", i+1, fnName, callMode)
		}
	}
}

// checkLentMode checks how argument i, at a, is written for a parameter that borrows an inout fn. `inout` says that a
// variable or field of the caller's may change, which only one that holds an inout fn does. A closure or a function
// used by its name is no such place, and calling an fn changes nothing.
func (c *Checker) checkLentMode(a ast.ExprID, i int, marked bool, fnName string) {
	arg, t := c.file.Exprs[a], c.checked.ExprTypes[a]
	what := ""
	switch {
	case arg.Kind == ast.ExprLambda:
		what = "is a closure, not a variable that holds one"
	case t == nil || !t.isCallable():
		return // reported where it was checked
	case c.checked.NamedCallables[a] != nil:
		what = "is a function's name, not a variable"
	case t.Invoke == ast.ModeLet:
		what = "is an fn, whose calls change nothing"
	}
	if what != "" {
		if marked {
			c.diags.Add(arg.Span, "argument %d to %q %s: write it without 'inout'", i+1, fnName, what)
		}
		return
	}
	sig := c.checked.MethodCalls[a]
	temp := arg.Kind == ast.ExprCall && (sig == nil || !sig.View) // reported by lend: it needs a name first
	if t.Invoke == ast.ModeInout && !marked && !temp {
		c.diags.Add(arg.Span, "argument %d to %q requires 'inout' at call site: calling it may change what it captured", i+1, fnName)
	}
}

// satisfies reports whether t may be passed for a type parameter bounded by tr. Inside a generic function, one of its
// own type parameters satisfies the bounds it was declared with.
func (c *Checker) satisfies(t *Type, tr *TraitInfo) bool {
	if t.Kind == KindTypeParam {
		return t.HasBound(tr)
	}
	return c.implements(t, tr)
}

// lookupNamedFnExpr returns the signature if eid is a non-generic named function (f or pkg.f), without emitting diagnostics.
func (c *Checker) lookupNamedFnExpr(eid ast.ExprID) *FnSig {
	e := c.file.Exprs[eid]
	switch e.Kind {
	case ast.ExprIdent:
		if _, _, ok := c.resolveLocal(e.Text); ok {
			return nil
		}
		if (c.home != nil && c.home.consts[e.Text] != nil) || (c.home == nil && c.consts[e.Text] != nil) {
			return nil
		}
		if sig, ok := c.lookupFn(e.Text); ok && len(sig.TypeParams) == 0 {
			return sig
		}
	case ast.ExprField:
		lhs := c.file.Exprs[e.LHS]
		if lhs.Kind == ast.ExprIdent {
			if _, _, ok := c.resolveLocal(lhs.Text); !ok {
				if ip, ok := c.lookupImport(lhs.Text); ok && ip.consts[e.Text] == nil {
					if sig, ok := ip.fns[e.Text]; ok && len(sig.TypeParams) == 0 {
						return sig
					}
				}
			}
		}
	}
	return nil
}

// onlyReturnUnbound reports whether closure type t has every parameter type bound, so that a closure expression can be
// checked against it, with only its return type left for the closure's body to give.
func onlyReturnUnbound(t *Type, bindings []*Type) bool {
	for _, p := range t.FnParams {
		if hasUnbound(p.Type, bindings) {
			return false
		}
	}
	return true
}
