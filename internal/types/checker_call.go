package types

import (
	"fmt"

	"aster-lang/internal/ast"
	"aster-lang/internal/diag"
)

func (c *Checker) checkCall(eid ast.ExprID, e ast.Expr, expected *Type) *Type {
	callee := c.file.Exprs[e.LHS]

	// Built-in `panic(msg: str) -> void`.
	if callee.Kind == ast.ExprIdent && callee.Text == "panic" {
		if len(e.Args) != 1 {
			c.diags.Add(e.Span, "panic expects 1 argument (str), got %d", len(e.Args))
			return Void
		}
		at := c.checkExpr(e.Args[0], Str)
		if at != Invalid && at != Str {
			c.diags.Add(c.file.Exprs[e.Args[0]].Span, "panic expects str, got %s", at)
		}
		return Void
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
				if ok, why := c.has(elem, b); !ok {
					c.diags.Add(callee.Span, "type %s does not implement trait %q required by \"get\"%s", elem, b.Name, because(why))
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
						c.diags.Add(callee.Span, "method %q of %s is in both %s and %s", callee.Text, recvT.Name, c.traitLabel(trait), c.traitLabel(b))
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
			var impl *TraitImpl
			for _, other := range c.checked.implsOf[recvT] {
				if other.Methods[callee.Text] == nil {
					continue
				}
				if impl != nil {
					c.diags.Add(callee.Span, "method %q of %s is in both %s and %s", callee.Text, recvT, c.traitLabel(impl.Trait), c.traitLabel(other.Trait))
					return Invalid
				}
				impl = other
			}
			if impl != nil {
				mSig := impl.Methods[callee.Text]
				c.checked.MethodCalls[eid] = mSig
				c.requireUnsafe(mSig, callee.Span)
				if mSig.Params[0].Mode == ast.ModeInout {
					c.checkAssignable(callee.LHS)
				}
				c.checkCallArgs(e, mSig, 1)
				return mSig.Return
			}
		}
		if recvT != nil && recvT.Kind == KindStruct {
			for _, fld := range recvT.Fields {
				if fld.Name == callee.Text && (fld.Type.Kind == KindFn || fld.Type.Kind == KindOwnedFn) {
					return c.checkFnPtrCall(eid, e, callee.Text)
				}
			}
		}
		c.noMethod(recvT, "method", callee)
		return Invalid
	}

	if callee.Kind != ast.ExprIdent {
		// Any other expression of fn type can be called too, as in fs[i](x) or choose()(x).
		if ft := c.checkExpr(e.LHS, nil); ft != nil && (ft.Kind == KindFn || ft.Kind == KindOwnedFn) {
			return c.checkFnPtrCall(eid, e, "the value")
		} else if ft == Invalid {
			return Invalid
		}
		c.diags.Add(callee.Span, "callee must be a function name")
		return Invalid
	}
	// Call of a closure-typed parameter (or capture): f(args).
	if v, _, isLocal := c.resolveLocal(callee.Text); isLocal && v.typ != nil && v.typ.Kind == KindClosure {
		c.argOK[e.LHS] = true
		ct := c.checkExpr(e.LHS, nil)
		c.checked.ClosureCalls[eid] = ct
		c.checkCallArgs(e, &FnSig{Name: callee.Text, Params: ct.FnParams, Return: ct.FnReturn}, 0)
		return ct.FnReturn
	}
	// Call of a fn value held in a local or parameter.
	if v, _, isLocal := c.resolveLocal(callee.Text); isLocal && v.typ != nil && (v.typ.Kind == KindFn || v.typ.Kind == KindOwnedFn) {
		return c.checkFnPtrCall(eid, e, callee.Text)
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

// traitLabel names tr as this package sees it, telling apart traits of one name.
func (c *Checker) traitLabel(tr *TraitInfo) string {
	if tr.PkgPath == c.pkgPath {
		return tr.Name
	}
	return tr.Key()
}

// noMethod reports a method that t lacks, with the reason if an impl would have had it.
func (c *Checker) noMethod(t *Type, what string, callee ast.Expr) {
	if t != nil && t.Unmet[callee.Text] != "" {
		c.diags.Add(callee.Span, "type %s has no %s %q because %s", t, what, callee.Text, t.Unmet[callee.Text])
		return
	}
	if callee.Text == "debug_print" {
		c.diags.Add(callee.Span, "type %s has no %s %q: %s", t, what, callee.Text, debugRemoved)
		return
	}
	for _, tr := range c.structural {
		if tr.MethodByName(callee.Text) != nil {
			if ok, why := c.has(t, tr); !ok && why != "" {
				c.diags.Add(callee.Span, "type %s has no %s %q because it does not implement %s: %s", t, what, callee.Text, tr.Name, why)
				return
			}
		}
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

// checkFnPtrCall checks a call whose callee is an expression of fn type.
func (c *Checker) checkFnPtrCall(eid ast.ExprID, e ast.Expr, name string) *Type {
	ft := c.checkExpr(e.LHS, nil)
	if ft != nil && ft.Kind == KindOwnedFn {
		// Called like a borrow fn: through its function and environment. A once fn is used up (see borrow).
		c.checked.ClosureCalls[eid] = ft
		c.checkCallArgs(e, &FnSig{Name: name, Params: ft.FnParams, Return: ft.FnReturn}, 0)
		return ft.FnReturn
	}
	if ft == nil || ft.Kind != KindFn {
		return Invalid
	}
	if ContainsTypeParam(ft) {
		c.diags.Add(e.Span, "%q cannot be called here: its type %s mentions a type parameter, so how it is called depends on the type; use a borrow fn, owned fn or once fn", name, ft)
		return Invalid
	}
	c.checked.FnPtrCalls[eid] = ft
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
	for i, a := range e.Args {
		p := sig.Params[i+paramOffset]
		isLambda := c.file.Exprs[a].Kind == ast.ExprLambda
		var want *Type
		if !hasUnbound(p.Type, bindings) {
			want = c.checked.Substitute(p.Type, bindings)
		} else if isLambda && (p.Type.Kind == KindClosure || p.Type.Kind == KindOwnedFn) && onlyReturnUnbound(p.Type, bindings) {
			// The closure's body gives its return type, and with it the type parameter: `m.lock(|c| c.len())`, `thread.spawn(|| 42)`.
			params := make([]ParamInfo, len(p.Type.FnParams))
			for j, fp := range p.Type.FnParams {
				fp.Type = c.checked.Substitute(fp.Type, bindings)
				params[j] = fp
			}
			want = &Type{Kind: p.Type.Kind, Once: p.Type.Once, Sendable: p.Type.Sendable, FnParams: params, FnReturn: inferReturn}
		} else if isLambda {
			c.diags.Add(c.file.Exprs[a].Span, "cannot infer the closure's parameter types in call to %q: pass the argument that fixes the type parameter before the closure", sig.Name)
			c.checkExpr(a, nil)
			return Invalid
		}
		c.argOK[a] = true
		c.exactType[a] = p.Mode == ast.ModeInout
		if want == nil && (p.Type.Kind == KindClosure || p.Type.Kind == KindOwnedFn) {
			// A named function gives the type parameters that its type fixes; resolve before checking so it is
			// checked once as a closure rather than first as a plain fn value.
			if fnSig := c.lookupNamedFnExpr(a); fnSig != nil {
				as := &Type{Kind: p.Type.Kind, Once: p.Type.Once, Sendable: p.Type.Sendable, FnParams: fnSig.Params, FnReturn: fnSig.Return}
				if c.unify(p.Type, as, bindings) {
					want = c.checked.Substitute(p.Type, bindings)
				}
			}
		}
		got := c.checkExpr(a, want)
		if want == nil && got != nil && got.Kind == KindOwnedFn && p.Type.Kind == KindClosure {
			// An owned fn lent as a borrow fn gives the type parameters that its type fixes.
			as := &Type{Kind: KindClosure, Sendable: p.Type.Sendable, FnParams: got.FnParams, FnReturn: got.FnReturn}
			if c.unify(p.Type, as, bindings) {
				want = c.checked.Substitute(p.Type, bindings)
			}
		}
		argSpan := c.file.Exprs[a].Span
		if got != nil && got.Kind == KindOwnedFn && want != nil && want.Kind == KindClosure {
			got = c.ownedAsScoped(a, got, want, argSpan)
		}
		if got != nil && got.Kind == KindClosure && p.Type.Kind == KindTypeParam {
			// Binding T to a closure type would let a non-escaping closure be stored by generic code.
			c.diags.Add(argSpan, "a closure cannot be passed for the type parameter %s", p.Type.Name)
			got = Invalid
		}
		if got != nil && got.isClosure() && got.Sendable && !p.Type.Sendable && got.Kind == p.Type.Kind && p.Mode != ast.ModeInout {
			// An @sendable closure whose plain kind still has type parameters to give.
			got = c.checked.internClosureKind(got.FnParams, got.FnReturn, got.Kind, got.Once, false)
		}
		if got != nil && got != Invalid {
			if !c.unify(p.Type, got, bindings) {
				exp := c.checked.Substitute(p.Type, bindings)
				c.diags.Add(argSpan, "argument %d to %q has type %s, expected %s", i+1, sig.Name, got, exp)
			}
		}

		c.checkArgMode(e, i, p.Mode, sig.Name)
	}

	// Verify all type params were inferred and satisfy their trait bounds.
	for _, tp := range sig.TypeParams {
		concrete := bindings[tp.TypeParamIndex]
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
			if ok, why := c.has(concrete, b); !ok {
				c.diags.Add(e.Span, "type %s does not implement trait %q required by %q%s", concrete, b.Name, sig.Name, because(why))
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
	case KindClosure, KindFn, KindOwnedFn:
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
	case KindClosure, KindFn, KindOwnedFn:
		if got.Kind != pt.Kind || pt.Once != got.Once || pt.Sendable != got.Sendable || len(pt.FnParams) != len(got.FnParams) {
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
		var want *Type
		if i+paramOffset < len(sig.Params) {
			want = sig.Params[i+paramOffset].Type
			c.exactType[a] = sig.Params[i+paramOffset].Mode == ast.ModeInout
		}
		c.argOK[a] = true
		got := c.checkExpr(a, want)
		argSpan := c.file.Exprs[a].Span
		if got != nil && got.Kind == KindOwnedFn && want != nil && want.Kind == KindClosure {
			got = c.ownedAsScoped(a, got, want, argSpan)
		}
		if want != nil && want != Invalid && got != Invalid && got != want {
			c.diags.Add(argSpan, "argument %d to %q has type %s, expected %s", i+1, sig.Name, got, want)
		}
		if i+paramOffset < len(sig.Params) {
			c.checkArgMode(e, i, sig.Params[i+paramOffset].Mode, sig.Name)
		}
	}
}

// checkArgMode checks that argument i of call e is written with the keyword that its parameter's mode asks for: `inout`
// for an inout parameter, which must be a place that can change, and none for the others.
func (c *Checker) checkArgMode(e ast.Expr, i int, mode ast.ParamMode, fnName string) {
	a := e.Args[i]
	arg := c.file.Exprs[a]
	var callMode ast.ParamMode
	if i < len(e.ArgModes) {
		callMode = e.ArgModes[i]
	}
	switch mode {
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
