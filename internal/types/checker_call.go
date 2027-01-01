package types

import (
	"fmt"
	"strings"

	"aster-lang/internal/ast"
	"aster-lang/internal/diag"
	"aster-lang/internal/pkg"
)

func (c *Checker) checkCall(eid ast.ExprID, e ast.Expr, expected *Type) *Type {
	callee := c.file.Exprs[e.LHS]

	// Built-in `panic(msg: str) -> unit`.
	if callee.Kind == ast.ExprIdent && callee.Text == "panic" {
		c.rejectArgNames(e, "panic")
		if len(e.Args) != 1 {
			c.diags.Add(e.Span, "panic expects 1 argument (str), got %d", len(e.Args)).WithCode(diag.ArgumentCount)
			return Unit
		}
		c.checkArgMode(e.Args[0], 0, argMode(e, 0), ast.ModeLet, "panic")
		at := c.checkExpr(e.Args[0], Str)
		if at != Invalid && at != Str {
			c.diags.Add(c.file.Exprs[e.Args[0]].Span, "panic expects str, got %s", at).WithCode(diag.TypeMismatch)
		}
		return Unit
	}

	if c.isTodoCall(eid) {
		c.rejectArgNames(e, "todo")
		return c.checkTodo(eid, e, expected)
	}

	// Built-in `ptr_mut(inout x)`: the pointer to a place.
	if callee.Kind == ast.ExprIdent && callee.Text == "ptr_mut" {
		if _, user := c.lookupFn(callee.Text); !user {
			c.rejectArgNames(e, "ptr_mut")
			return c.checkPtrMut(eid, e, callee)
		}
	}

	if callee.Kind == ast.ExprField {
		return c.checkFieldCall(eid, e, callee, expected)
	}
	return c.checkFreeCall(eid, e, callee)
}

// isTodoCall reports whether eid calls the built-in todo, and not a function or variable of the program with that name.
func (c *Checker) isTodoCall(eid ast.ExprID) bool {
	if eid == ast.NoExpr || c.file.Exprs[eid].Kind != ast.ExprCall {
		return false
	}
	callee := c.file.Exprs[c.file.Exprs[eid].LHS]
	if callee.Kind != ast.ExprIdent || callee.Text != "todo" {
		return false
	}
	_, _, local := c.resolveLocal(callee.Text)
	_, user := c.lookupFn(callee.Text)
	return !local && !user
}

// checkTodo checks the built-in `todo()` or `todo(msg: str)`, code that is still to be written. It has whatever type is
// expected, and panics when it is reached. It is a warning, and an error in a release build (see CheckedFile.Todos).
func (c *Checker) checkTodo(eid ast.ExprID, e ast.Expr, expected *Type) *Type {
	c.checked.BuiltinMethods[eid] = "todo"
	if len(e.Args) > 1 {
		c.diags.Add(e.Span, "todo expects at most 1 argument (str), got %d", len(e.Args)).WithCode(diag.ArgumentCount)
		return Invalid
	}
	if len(e.Args) == 1 {
		c.checkArgMode(e.Args[0], 0, argMode(e, 0), ast.ModeLet, "todo")
		if at := c.checkExpr(e.Args[0], Str); at != Invalid && at != Str {
			c.diags.Add(c.file.Exprs[e.Args[0]].Span, "todo expects str, got %s", at).WithCode(diag.TypeMismatch)
		}
	}
	if expected == nil {
		c.diags.Add(e.Span, "cannot tell which type this todo() stands for: use it where the type is known, as in `let x: i64 = todo()`").WithCode(diag.CannotInfer)
		return Invalid
	}
	todo := Todo{Span: e.Span, Type: expected}
	c.checked.Todos = append(c.checked.Todos, todo)
	c.diags.Warn(e.Span, "not yet implemented: %s", todo.Missing()).WithCode(diag.Todo)
	return expected
}

func (c *Checker) checkFieldCall(eid ast.ExprID, e, callee ast.Expr, expected *Type) *Type {
	// Static method call: Type.f(...) or Generic<Args>.f(...), a method declared without `self`.
	if t := c.staticCallTarget(c.file.Exprs[callee.LHS], callee.Text, expected); t != nil {
		return c.checkStaticCall(eid, e, callee, t)
	}

	// Cross-package function call (e.g. math.dot(a, b)).
	if recvIdent := c.file.Exprs[callee.LHS]; recvIdent.Kind == ast.ExprIdent {
		if _, _, isLocal := c.resolveLocal(recvIdent.Text); !isLocal {
			if ip, isPkg := c.lookupImport(recvIdent.Text); isPkg {
				sig, ok := c.importedFn(ip, callee.Text)
				if !ok {
					c.diags.Add(callee.Span, "function %q is not exported by package %q", callee.Text, recvIdent.Text).WithCode(diag.NotExported)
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

	// Enum payload constructor.
	if enumT, infer := c.resolveEnumQualifier(c.file.Exprs[callee.LHS], expected); enumT != nil || infer {
		return c.checkEnumPayloadCall(eid, e, callee, enumT, infer)
	}

	// Method call on a receiver value.
	recvT := c.checkExpr(callee.LHS, nil)
	if res, ok := c.checkBuiltinMethodCall(eid, e, callee, recvT); ok {
		return res
	}
	if recvT != nil && recvT.Kind == KindTypeParam {
		return c.checkTraitParamMethodCall(eid, e, callee, recvT)
	}
	return c.checkReceiverMethodCall(eid, e, callee, recvT)
}

func (c *Checker) checkStaticCall(eid ast.ExprID, e, callee ast.Expr, t *Type) *Type {
	if t == Invalid {
		for _, a := range e.Args {
			c.checkExpr(a, nil)
		}
		return Invalid
	}
	if t.Kind == KindPtr {
		return c.checkPtrStatic(eid, e, callee, t)
	}
	if t.Kind == KindTypeParam {
		return c.checkTraitParamStaticCall(eid, e, callee, t)
	}
	// Inherent static method takes precedence over trait static methods (SPEC §6.1).
	if sig := t.Methods[callee.Text]; sig != nil {
		if sig.HasSelf() {
			c.diags.Add(callee.Span, "method %q takes self; call it on a value, as in value.%s(...)", callee.Text, callee.Text)
			return Invalid
		}
		c.checked.PkgFnCalls[eid] = sig
		c.checkMethodVisible(t, sig, callee.Span)
		c.requireUnsafe(sig, callee.Span)
		c.checkCallArgs(e, sig, 0)
		return sig.Return
	}
	// Concrete static trait method call (e.g. Point.default(), i32.default()).
	var unseen, impl *TraitImpl
	for _, other := range c.checked.implsOf[t] {
		if c.checked.Methods(other)[callee.Text] == nil {
			continue
		}
		if !c.implInSight(other) {
			unseen = other
			continue
		}
		if impl != nil {
			c.diags.Add(callee.Span, "method %q of %s is in both %s and %s", callee.Text, t, c.traitLabel(impl.Trait), c.traitLabel(other.Trait))
			return Invalid
		}
		impl = other
	}
	if impl != nil {
		mSig := c.checked.Methods(impl)[callee.Text]
		if mSig.HasSelf() {
			c.diags.Add(callee.Span, "method %q takes self; call it on a value, as in value.%s(...)", callee.Text, callee.Text)
			return Invalid
		}
		c.checked.PkgFnCalls[eid] = mSig
		c.requireUnsafe(mSig, callee.Span)
		c.checkCallArgs(e, mSig, 0)
		return mSig.Return
	}
	if unseen != nil {
		c.diags.Add(callee.Span, "type %s has no function %q here: its impl of %s is in a package that is not imported. Add: import %q", t, callee.Text, c.traitLabel(unseen.Trait), unseen.PkgPath).WithCode(diag.NoSuchMember)
		return Invalid
	}
	c.noMethod(t, "function", callee)
	return Invalid
}

func (c *Checker) checkTraitParamStaticCall(eid ast.ExprID, e, callee ast.Expr, tp *Type) *Type {
	if len(tp.Bounds) == 0 {
		c.diags.Add(callee.Span, "type parameter %s has no trait bound for method %q", tp.Name, callee.Text).WithCode(diag.NoSuchMember)
		return Invalid
	}
	var mSig *FnSig
	var trait *TraitInfo
	for _, b := range tp.Bounds {
		if m := b.MethodByName(callee.Text); m != nil {
			if mSig != nil {
				c.diags.Add(callee.Span, "method %q of %s is in both %s and %s", callee.Text, tp.Name, c.traitLabel(trait), c.traitLabel(b))
				return Invalid
			}
			mSig, trait = m, b
		}
	}
	if mSig == nil {
		if len(tp.Bounds) == 1 {
			c.diags.Add(callee.Span, "trait %s has no method %q", tp.Bounds[0].Name, callee.Text).WithCode(diag.NoSuchMember)
		} else {
			c.diags.Add(callee.Span, "none of the traits bounding %s has a method %q", tp.Name, callee.Text).WithCode(diag.NoSuchMember)
		}
		return Invalid
	}
	if mSig.HasSelf() {
		c.diags.Add(callee.Span, "method %q takes self; call it on a value, as in value.%s(...)", callee.Text, callee.Text)
		return Invalid
	}
	c.checked.TraitMethodCalls[eid] = TraitMethodRef{
		TypeParam: tp,
		Trait:     trait,
		Method:    mSig,
	}
	subSig := c.substituteSelf(mSig, tp)
	c.checkCallArgs(e, subSig, 0)
	return subSig.Return
}

func (c *Checker) checkEnumPayloadCall(eid ast.ExprID, e, callee ast.Expr, enumT *Type, infer bool) *Type {
	checked := ast.NoExpr // a payload already checked, to infer the enum's arguments
	if infer {
		if len(e.Args) == 1 {
			checked = e.Args[0]
		}
		tm, _ := c.enumNamed(c.file.Exprs[callee.LHS])
		enumT = c.inferVariant(tm, callee.Text, eid, checked, e.Span)
	}
	if enumT == Invalid {
		return Invalid
	}
	if !c.ensureMembers(enumT) {
		c.diags.Add(callee.Span, "cannot use enum %s while resolving its variants", enumT)
		return Invalid
	}
	v, vIdx := enumT.VariantByName(callee.Text)
	if v == nil {
		c.diags.Add(callee.Span, "enum %s has no variant %q", enumT, callee.Text).WithCode(diag.NoSuchMember)
		return Invalid
	}
	if v.Payload == nil {
		c.diags.Add(e.Span, "unit variant %s.%s takes no payload", enumT, v.Name).WithCode(diag.ArgumentCount)
		return Invalid
	}
	if len(e.Args) != 1 {
		c.diags.Add(e.Span, "variant %s.%s expects 1 payload argument, got %d", enumT, v.Name, len(e.Args)).WithCode(diag.ArgumentCount)
		return Invalid
	}
	c.rejectArgNames(e, enumT.String()+"."+v.Name)
	if mode := argMode(e, 0); mode != ast.ModeLet {
		c.diags.Add(c.file.Exprs[e.Args[0]].Span, "%s.%s takes its payload as a struct literal takes a field: write it without '%s'", enumT, v.Name, mode).WithCode(diag.ArgumentMode)
	}
	pt := v.Payload
	if checked == ast.NoExpr {
		pt = c.checkExpr(e.Args[0], v.Payload)
	}
	if pt != Invalid && pt != v.Payload {
		c.diags.Add(c.file.Exprs[e.Args[0]].Span, "variant %s.%s payload expects %s, got %s", enumT, v.Name, v.Payload, pt).WithCode(diag.TypeMismatch)
	}
	c.checked.VariantExprs[eid] = VariantRef{Enum: enumT, VariantIdx: vIdx}
	return enumT
}

func (c *Checker) checkBuiltinMethodCall(eid ast.ExprID, e, callee ast.Expr, recvT *Type) (*Type, bool) {
	// Built-in `.len()` method on Slice<T>, [T; N], and str.
	if (recvT.Kind == KindSlice || recvT.Kind == KindArray || recvT == Str) && callee.Text == "len" {
		if len(e.Args) != 0 {
			c.diags.Add(e.Span, "len() takes no arguments, got %d", len(e.Args)).WithCode(diag.ArgumentCount)
		}
		c.checked.BuiltinMethods[eid] = "len"
		return Usize, true
	}
	// Built-in `.as_slice()` method on [T; N], returning a borrowed Slice<T> view.
	if recvT.Kind == KindArray && callee.Text == "as_slice" {
		if len(e.Args) != 0 {
			c.diags.Add(e.Span, "as_slice() takes no arguments, got %d", len(e.Args)).WithCode(diag.ArgumentCount)
		}
		c.checked.BuiltinMethods[eid] = "array.as_slice"
		return c.checked.InternSlice(recvT.Elem), true
	}
	// `a.wrapping_add(b)` and `a.checked_add(b)`, also for sub and mul.
	if recvT.IsInt() {
		kind, op, _ := strings.Cut(callee.Text, "_")
		if (kind == "wrapping" || kind == "checked") && (op == "add" || op == "sub" || op == "mul") {
			if len(e.Args) != 1 {
				c.diags.Add(e.Span, "%s() expects 1 argument, got %d", callee.Text, len(e.Args)).WithCode(diag.ArgumentCount)
				return Invalid, true
			}
			c.rejectArgNames(e, callee.Text)
			c.checkArgMode(e.Args[0], 0, argMode(e, 0), ast.ModeLet, callee.Text)
			if at := c.checkExpr(e.Args[0], recvT); at != Invalid && at != recvT {
				c.diags.Add(c.file.Exprs[e.Args[0]].Span, "argument 1 to %q has type %s, expected %s", callee.Text, at, recvT).WithCode(diag.TypeMismatch)
			}
			c.checked.BuiltinMethods[eid] = "int." + callee.Text
			if kind == "checked" {
				tm := c.templates["Option"]
				if tm == nil && c.prelude != nil {
					tm = c.prelude.templates["Option"]
				}
				if tm == nil {
					return Invalid, true
				}
				return c.instantiate(tm, []*Type{recvT}, e.Span), true
			}
			return recvT, true
		}
	}
	// `s.as_ptr()`: the pointer to a slice's first element, for library code such as core.split_at.
	if recvT.Kind == KindSlice && callee.Text == "as_ptr" {
		if len(e.Args) != 0 {
			c.diags.Add(e.Span, "as_ptr() takes no arguments, got %d", len(e.Args)).WithCode(diag.ArgumentCount)
		}
		c.requireUnsafeOp(recvT.String()+".as_ptr()", callee.Span)
		c.checked.BuiltinMethods[eid] = "slice.as_ptr"
		return c.checked.InternPtr(recvT.Elem), true
	}
	// `s.get(i)`: bounds-checked element access returning Option<T> (requires T: Clone).
	if recvT.Kind == KindSlice && callee.Text == "get" {
		var sig *FnSig
		if c.prelude != nil {
			sig, _ = c.importedFn(c.prelude, "slice_get")
		} else {
			sig = c.checked.Fns["slice_get"]
		}
		if sig == nil {
			c.diags.Add(callee.Span, "Slice.get is unavailable (prelude slice_get not found)")
			return Invalid, true
		}
		if len(e.Args) != 1 {
			c.diags.Add(e.Span, "get() expects 1 argument, got %d", len(e.Args)).WithCode(diag.ArgumentCount)
			for _, a := range e.Args {
				c.checkExpr(a, nil)
			}
			return Invalid, true
		}
		c.rejectArgNames(e, "get")
		arg := e.Args[0]
		argSpan := c.file.Exprs[arg].Span
		if len(e.ArgModes) > 0 && e.ArgModes[0] != ast.ModeLet {
			c.diags.Add(argSpan, "argument 1 to \"get\" is a plain (read-only) parameter, cannot pass %s", e.ArgModes[0]).WithCode(diag.ArgumentMode)
		}
		if at := c.checkExpr(arg, Usize); at != Invalid && at != Usize {
			c.diags.Add(argSpan, "argument 1 to \"get\" has type %s, expected usize", at).WithCode(diag.TypeMismatch)
		}
		elem := recvT.Elem
		if elem == Invalid {
			return Invalid, true
		}
		if elem.Linear {
			c.rejectLinearArg(elem, "T", `"get"`, callee.Span)
		}
		for _, b := range sig.TypeParams[0].Bounds {
			if ok, why := c.has(elem, b); !ok {
				c.diags.Add(callee.Span, "type %s does not implement trait %q required by \"get\"%s", elem, b.Name, because(why)).WithCode(diag.NotImplemented)
			}
		}
		bindings := []*Type{elem}
		c.checked.MethodCalls[eid] = sig
		c.checked.GenericCalls[eid] = bindings
		return c.checked.Substitute(sig.Return, bindings), true
	}
	// Operations on a typed pointer.
	if recvT != nil && recvT.Kind == KindPtr {
		return c.checkPtrMethod(eid, e, callee, recvT), true
	}
	return nil, false
}

func (c *Checker) checkTraitParamMethodCall(eid ast.ExprID, e, callee ast.Expr, recvT *Type) *Type {
	if len(recvT.Bounds) == 0 {
		c.diags.Add(callee.Span, "type parameter %s has no trait bound for method %q", recvT.Name, callee.Text).WithCode(diag.NoSuchMember)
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
			c.diags.Add(callee.Span, "trait %s has no method %q", recvT.Bounds[0].Name, callee.Text).WithCode(diag.NoSuchMember)
		} else {
			c.diags.Add(callee.Span, "none of the traits bounding %s has a method %q", recvT.Name, callee.Text).WithCode(diag.NoSuchMember)
		}
		return Invalid
	}
	if !mSig.HasSelf() {
		c.diags.Add(callee.Span, "method %q does not take self; call it on the type, as in %s.%s(...)", callee.Text, recvT.Name, callee.Text)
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

func (c *Checker) checkReceiverMethodCall(eid ast.ExprID, e, callee ast.Expr, recvT *Type) *Type {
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
			if mSig.Borrow {
				return mSig.PlaceType
			}
			return mSig.Return
		}
	}
	var unseen *TraitImpl
	// Concrete trait method call (e.g. score.cmp(other), score.eq(other), score.clone()).
	if recvT != nil && recvT != Invalid {
		if recvT.Kind == KindArray {
			for _, tr := range c.structural {
				if tr.MethodByName(callee.Text) != nil {
					c.has(recvT, tr)
				}
			}
			if enc := c.preludeTrait("Encode"); enc != nil && enc.MethodByName(callee.Text) != nil {
				c.has(recvT, enc)
			}
		}
		var impl *TraitImpl
		for _, other := range c.checked.implsOf[recvT] {
			if c.checked.Methods(other)[callee.Text] == nil {
				continue
			}
			if !c.implInSight(other) {
				unseen = other
				continue
			}
			if impl != nil {
				c.diags.Add(callee.Span, "method %q of %s is in both %s and %s", callee.Text, recvT, c.traitLabel(impl.Trait), c.traitLabel(other.Trait))
				return Invalid
			}
			impl = other
		}
		if impl != nil {
			mSig := c.checked.Methods(impl)[callee.Text]
			if !mSig.HasSelf() {
				c.diags.Add(callee.Span, "method %q does not take self; call it on the type, as in %s.%s(...)", callee.Text, recvT, callee.Text)
				return Invalid
			}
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
			if fld.Name == callee.Text && (fld.Type.Kind == KindCFn || fld.Type.Kind == KindFnOwned) {
				return c.checkValueCall(eid, e, callee.Text)
			}
		}
	}
	if unseen != nil {
		c.diags.Add(callee.Span, "type %s has no method %q here: its impl of %s is in a package that is not imported. Add: import %q", recvT, callee.Text, c.traitLabel(unseen.Trait), unseen.PkgPath).WithCode(diag.NoSuchMember)
		return Invalid
	}
	c.noMethod(recvT, "method", callee)
	return Invalid
}

func (c *Checker) checkFreeCall(eid ast.ExprID, e, callee ast.Expr) *Type {
	if callee.Kind != ast.ExprIdent {
		// Any other expression that gives a function can be called too, as in fs[i](x) or choose()(x).
		return c.checkValueCall(eid, e, "the value")
	}
	if v, _, isLocal := c.resolveLocal(callee.Text); isLocal && v.fnSig == nil && (v.typ.Kind == KindCFn || v.typ.isCallable()) {
		return c.checkValueCall(eid, e, callee.Text)
	}
	sig, ok := c.lookupFn(callee.Text)
	if ok && (c.home != nil || sig.LocalID > 0) {
		c.checked.PkgFnCalls[eid] = sig
	}
	if !ok {
		c.recordUndefined(callee.Text)
		switch callee.Text {
		case "println", "print", "eprintln", "eprint":
			c.diags.Add(callee.Span, "undefined function %q; did you mean io.%s? Add: import \"std/io\"", callee.Text, callee.Text).WithCode(diag.UndefinedName)
		default:
			c.diags.Add(callee.Span, "undefined function %q%s", callee.Text, c.valueHint(callee.Text)).WithCode(diag.UndefinedName)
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
	if t == Invalid {
		return // already reported
	}
	if t != nil && t.Unmet[callee.Text] != "" {
		c.diags.Add(callee.Span, "type %s has no %s %q because %s", t, what, callee.Text, t.Unmet[callee.Text]).WithCode(diag.NoSuchMember)
		return
	}
	for _, tr := range c.structural {
		if tr.MethodByName(callee.Text) != nil {
			if ok, why := c.has(t, tr); !ok && why != "" {
				c.diags.Add(callee.Span, "type %s has no %s %q because it does not implement %s: %s", t, what, callee.Text, tr.Name, why).WithCode(diag.NoSuchMember)
				return
			}
		}
	}
	c.diags.Add(callee.Span, "type %s has no %s %q", t, what, callee.Text).WithCode(diag.NoSuchMember)
}

// implInSight reports whether the methods of impl can be called on a value of its type: if this package, the type's own or
// the prelude has the impl, or a package that this one imports. The impl that a trait's package has for a type of another
// can be loaded without that, since an interface mentions it, but what other packages mention must not decide what compiles.
func (c *Checker) implInSight(impl *TraitImpl) bool {
	if !impl.Imported || impl.PkgPath == impl.Target.PkgPath || impl.PkgPath == pkg.Prelude {
		return true
	}
	for alias, ip := range c.imported {
		if ip.path == impl.PkgPath {
			if c.home == nil {
				c.usedImports[alias] = true
			}
			return true
		}
	}
	return false
}

// checkMethodVisible reports the use of a private method of another package's generic struct. The private
// methods of its other types are not in its interface at all.
func (c *Checker) checkMethodVisible(t *Type, sig *FnSig, span diag.Span) {
	if sig.Pub || sig.TraitName != "" || t.InstArgs == nil || t.OriginPkg == c.sourcePkg() {
		return
	}
	name := sig.Name
	if name == "borrow[]" {
		name = "borrow [i]"
	}
	c.diags.Add(span, "%q of %s.%s is private", name, t.OriginPkg, t.BaseName).WithCode(diag.NotExported)
}

// checkValueCall checks a call of anything but a function's own name: a variable, a field, or another expression that
// gives a callable or a C function pointer. To call an inout fn is to change it, and to call a sink fn is to move it,
// which package borrow checks.
func (c *Checker) checkValueCall(eid ast.ExprID, e ast.Expr, name string) *Type {
	ft := c.checkExprWith(e.LHS, nil, exprOpts{lentOK: true})
	switch {
	case ft == nil || ft == Invalid:
		return Invalid
	case ft.Kind == KindCFn:
		if c.unsafeDepth == 0 {
			c.diags.Add(c.file.Exprs[e.LHS].Span, "call through a C function pointer is unsafe: wrap it in an `unsafe { }` block or call it from an `unsafe fn`").WithCode(diag.NeedsUnsafe)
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
		c.diags.Add(span, "call to extern function %q is unsafe: wrap it in an `unsafe { }` block or call it from an `unsafe fn`", sig.Name).WithCode(diag.NeedsUnsafe)
	case sig.Unsafe:
		c.diags.Add(span, "call to unsafe function %q requires an `unsafe { }` block or an enclosing `unsafe fn`", sig.Name).WithCode(diag.NeedsUnsafe)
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
		c.diags.Add(e.Span, "function %q expects %d argument(s), got %d", sig.Name, len(sig.Params)-paramOffset, len(e.Args)).WithCode(diag.ArgumentCount)
		return Invalid
	}
	c.checkArgNames(e, sig, paramOffset)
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
			want = newFnType(p.Type.Kind, p.Type.Calling(), params, nil)
			want.returnHint = c.hintOf(c.checked.Substitute(p.Type.FnReturn, bindings), func(_ int, arg *Type) bool { return !hasUnbound(arg, bindings) })
		} else if isLambda && p.Type.isCallable() {
			c.diags.Add(c.file.Exprs[a].Span, "cannot infer the closure's parameter types in call to %q: pass the argument that fixes the type parameter before the closure", sig.Name).WithCode(diag.CannotInfer)
			c.checkExpr(a, Invalid)
			return Invalid
		}
		if want == nil && p.Type.isCallable() {
			// A named function gives the type parameters that its type fixes; resolve before checking so that it is
			// checked against the type it is used as.
			if fnSig := c.lookupNamedFnExpr(a); fnSig != nil {
				as := newFnType(p.Type.Kind, p.Type.Calling(), fnSig.Params, fnSig.Return)
				if c.unify(p.Type, as, bindings) {
					want = c.checked.Substitute(p.Type, bindings)
				}
			}
		}
		got := c.checkArg(e, i, p, want, sig.Name)
		reported = reported || got == Invalid
		if want == nil && p.Mode != ast.ModeInout && got.weakensTo(p.Type) {
			// It still has type parameters to give.
			got = c.checked.InternFn(got.Kind, p.Type.Calling(), got.FnParams, got.FnReturn)
		}
		if !c.unify(p.Type, got, bindings) {
			c.diags.Add(c.file.Exprs[a].Span, "argument %d to %q has type %s, expected %s", i+1, sig.Name, got, c.checked.Substitute(p.Type, bindings)).WithCode(diag.TypeMismatch)
		}
	}

	// Verify all type params were inferred and satisfy their trait bounds.
	for _, tp := range sig.TypeParams {
		concrete := bindings[tp.TypeParamIndex]
		if (concrete == nil || concrete == Invalid) && reported {
			return Invalid
		}
		if concrete == nil || concrete == Invalid {
			c.diags.Add(e.Span, "cannot infer type parameter %s in call to %q", tp.Name, sig.Name).WithCode(diag.CannotInfer)
			return Invalid
		}
		if c.noSlice(concrete, e.Span, fmt.Sprintf("be passed for the type parameter %s of %q", tp.Name, sig.Name)) == Invalid {
			return Invalid
		}
		if concrete.Linear && !tp.Linear {
			c.diags.Add(e.Span, "%s, but %q may drop its %s; %s", WhyLinear(concrete), sig.Name, tp.Name, HowToConsume(concrete, c.sourcePkg())).WithCode(diag.NotConsumed)
		}
		if tp.Sendable {
			c.requireSendable(concrete, e.Span, fmt.Sprintf("%q may use its %s on another thread", sig.Name, tp.Name))
		}
		for _, b := range tp.Bounds {
			if ok, why := c.has(concrete, b); !ok {
				c.diags.Add(e.Span, "type %s does not implement trait %q required by %q%s", concrete, b.Name, sig.Name, because(why)).WithCode(diag.NotImplemented)
			}
		}
	}

	c.checked.GenericCalls[eid] = bindings
	return c.checked.Substitute(sig.Return, bindings)
}

// hasUnbound reports whether declared type t mentions a type parameter that has no binding yet.
func hasUnbound(t *Type, bindings []*Type) bool {
	return anyType(t, func(x *Type) bool {
		return x.Kind == KindTypeParam && (x.TypeParamIndex >= len(bindings) || bindings[x.TypeParamIndex] == nil)
	})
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
	case KindArray:
		return got.Kind == KindArray && pt.ArrayLen == got.ArrayLen && c.unify(pt.Elem, got.Elem, bindings)
	case KindPtr:
		return got.Kind == KindPtr && c.unify(pt.Elem, got.Elem, bindings)
	case KindStruct, KindEnum:
		if pt.InstArgs != nil && ContainsTypeParam(pt) {
			if got.InstArgs == nil || got.BaseName != pt.BaseName || got.OriginPkg != pt.OriginPkg || got.OriginLocalID != pt.OriginLocalID {
				return false
			}
			for i, a := range pt.InstArgs {
				if !c.unify(a, got.InstArgs[i], bindings) {
					return false
				}
			}
			return true
		}
	case KindFnLent, KindFnOwned, KindCFn:
		if got.Kind != pt.Kind || pt.Calling() != got.Calling() || len(pt.FnParams) != len(got.FnParams) {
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
		c.diags.Add(e.Span, "function %q expects %d argument(s), got %d", sig.Name, expectedCount, len(e.Args)).WithCode(diag.ArgumentCount)
	}
	c.checkArgNames(e, sig, paramOffset)
	for i, a := range e.Args {
		if i+paramOffset >= len(sig.Params) {
			c.checkExpr(a, nil)
			continue
		}
		p := sig.Params[i+paramOffset]
		got := c.checkArg(e, i, p, p.Type, sig.Name)
		if p.Type != nil && p.Type != Invalid && got != Invalid && got != p.Type {
			c.diags.Add(c.file.Exprs[a].Span, "argument %d to %q has type %s, expected %s", i+1, sig.Name, got, p.Type).WithCode(diag.TypeMismatch)
		}
	}
}

// checkArg checks argument i of call e of fnName, for parameter p, whose type is want as far as the call has fixed it
// yet, or nil. It returns the argument's type, for the caller to compare.
func (c *Checker) checkArg(e ast.Expr, i int, p ParamInfo, want *Type, fnName string) *Type {
	a := e.Args[i]
	got := c.checkExprWith(a, want, exprOpts{
		lentOK: p.Type.Kind == KindFnLent,
		exact:  p.Mode == ast.ModeInout,
	})
	if got == nil {
		got = Invalid
	}
	mode := argMode(e, i)
	if p.Type.Kind != KindFnLent {
		c.checkArgMode(a, i, mode, p.Mode, fnName)
	} else if got.isCallable() {
		return c.lend(a, i, mode, got, p.Type, fnName)
	}
	return got
}

// argMode returns the mode that call e writes before argument i, or ModeLet if it writes none.
func argMode(e ast.Expr, i int) ast.ParamMode {
	if i < len(e.ArgModes) {
		return e.ArgModes[i]
	}
	return ast.ModeLet
}

// checkArgMode checks that argument i, at a, is written with a keyword that its parameter's mode allows: `inout` for an
// inout parameter, which must be a place that can change, and none for a plain one. Whether a sink parameter's argument
// needs `sink` depends on what it moves, so package borrow checks that. See lend for a lent callable.
func (c *Checker) checkArgMode(a ast.ExprID, i int, callMode, mode ast.ParamMode, fnName string) {
	arg := c.file.Exprs[a]
	switch mode {
	case ast.ModeInout:
		if callMode != ast.ModeInout {
			c.diags.Add(arg.Span, "argument %d to %q requires 'inout' at call site", i+1, fnName).WithCode(diag.ArgumentMode)
		}
		c.checkAssignable(a)
	case ast.ModeSink:
		if callMode == ast.ModeInout {
			c.diags.Add(arg.Span, "argument %d to %q is a sink parameter, cannot pass inout: write it without 'inout'", i+1, fnName).WithCode(diag.ArgumentMode)
		}
	case ast.ModeLet:
		if callMode != ast.ModeLet {
			c.diags.Add(arg.Span, "argument %d to %q is a plain (read-only) parameter, cannot pass %s", i+1, fnName, callMode).WithCode(diag.ArgumentMode)
		}
	}
}

// lookupNamedFnExpr returns the signature if eid is a non-generic named function (f or pkg.f), without emitting diagnostics.
func (c *Checker) lookupNamedFnExpr(eid ast.ExprID) *FnSig {
	e := c.file.Exprs[eid]
	switch e.Kind {
	case ast.ExprIdent:
		if v, _, ok := c.resolveLocal(e.Text); ok {
			if v.fnSig != nil && len(v.fnSig.TypeParams) == 0 {
				return v.fnSig
			}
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
					if sig, ok := c.importedFn(ip, e.Text); ok && len(sig.TypeParams) == 0 {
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
