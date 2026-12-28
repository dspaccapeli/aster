package types

import (
	"aster-lang/internal/ast"
	"aster-lang/internal/diag"
)

// Typed pointers (Ptr<T>) are the unchecked primitive that library types such as vectors are built
// from. They are plain copyable values with no ownership or lifetime: whoever holds one is
// responsible for allocating, initialising, dropping and freeing what it points at. Every
// operation except null and is_null therefore requires an unsafe context.
//
// Ptr<unit> is C's void*: a pointer to something whose type is not known. Although a unit value takes a byte, there is
// no element to allocate, move or count, so code that writes the type Ptr<unit> can only make a null one, test it,
// compare it and pass it on. Generic code on a Ptr<T> does not know that its T is unit, and handles unit values.

// isOpaquePtr reports whether t is Ptr<unit>.
func (t *Type) isOpaquePtr() bool { return t.Kind == KindPtr && t.Elem.Kind == KindUnit }

func (c *Checker) noElements(op string, span diag.Span) *Type {
	c.diags.Add(span, "%s is not available on Ptr<unit>, an opaque pointer: nothing is known about what it points at or how that was allocated", op)
	return Invalid
}

func (c *Checker) requireUnsafeOp(what string, span diag.Span) {
	if c.unsafeDepth == 0 {
		c.diags.Add(span, "%s is unsafe: wrap it in an `unsafe { }` block or call it from an `unsafe fn`", what).WithCode(diag.NeedsUnsafe)
	}
}

// checkPtrMut checks ptr_mut(inout x), whose element type is that of the place x.
func (c *Checker) checkPtrMut(eid ast.ExprID, e ast.Expr, callee ast.Expr) *Type {
	if len(e.Args) != 1 {
		c.diags.Add(e.Span, "ptr_mut expects 1 argument, got %d", len(e.Args)).WithCode(diag.ArgumentCount)
		return Invalid
	}
	c.requireUnsafeOp("ptr_mut", callee.Span)
	arg := e.Args[0]
	argSpan := c.file.Exprs[arg].Span
	if len(e.ArgModes) == 0 || e.ArgModes[0] != ast.ModeInout {
		c.diags.Add(argSpan, "argument 1 to \"ptr_mut\" requires 'inout' at call site").WithCode(diag.ArgumentMode)
	}
	c.checkAssignable(arg)
	at := c.checkExpr(arg, nil)
	if at == Invalid {
		return Invalid
	}
	if c.noSlice(at, argSpan, "be pointed to by Ptr") == Invalid {
		return Invalid
	}
	c.checked.BuiltinMethods[eid] = "ptr_mut"
	return c.checked.InternPtr(at)
}

// checkPtrStatic checks Ptr<T>.alloc(n) and Ptr<T>.null(), where pt is the Ptr<T>.
func (c *Checker) checkPtrStatic(eid ast.ExprID, e ast.Expr, callee ast.Expr, pt *Type) *Type {
	var params []ParamInfo
	switch callee.Text {
	case "alloc":
		if pt.isOpaquePtr() {
			return c.noElements("alloc()", callee.Span)
		}
		c.requireUnsafeOp(pt.String()+".alloc()", callee.Span)
		params = []ParamInfo{{Mode: ast.ModeLet, Type: Usize}}
	case "null":
	default:
		c.noMethod(pt, "function", callee)
		return Invalid
	}
	c.checked.BuiltinMethods[eid] = "Ptr." + callee.Text
	c.checkCallArgs(e, &FnSig{Name: callee.Text, Params: params, Return: pt}, 0)
	return pt
}

func (c *Checker) checkPtrMethod(eid ast.ExprID, e ast.Expr, callee ast.Expr, pt *Type) *Type {
	elem := pt.Elem
	let := func(t *Type) ParamInfo { return ParamInfo{Mode: ast.ModeLet, Type: t} }
	var params []ParamInfo
	ret := Unit
	safe := false
	switch callee.Text {
	case "add":
		params, ret = []ParamInfo{let(Usize)}, pt
	case "read":
		if elem.Kind == KindTypeParam || !elem.IsCopy {
			c.diags.Add(callee.Span, "Ptr<%s>.read() copies the value out, which is only allowed for @copy element types; use take() to move it out", elem)
			return Invalid
		}
		ret = elem
	case "take":
		ret = elem
	case "write":
		params = []ParamInfo{{Mode: ast.ModeSink, Type: elem}}
	case "drop_in_place", "free":
	case "realloc":
		params, ret = []ParamInfo{let(Usize)}, pt
	case "copy_from":
		params = []ParamInfo{let(pt), let(Usize)}
	case "is_null":
		ret, safe = Bool, true
	case "as_slice":
		params, ret = []ParamInfo{let(Usize)}, c.checked.InternSlice(elem)
	case "as_str":
		if elem != U8 {
			c.diags.Add(callee.Span, "only a Ptr<u8> can be viewed as a str, not a %s", pt)
			return Invalid
		}
		params, ret = []ParamInfo{let(Usize)}, Str
	case "as_raw":
		if !c.curSameThread {
			c.requireSendableForC(elem, callee.Span, pt.String()+".as_raw()")
		}
		ret = c.checked.InternPtr(Unit)
	case "type_info":
		ret = c.checked.InternPtr(Unit)
	default:
		c.diags.Add(callee.Span, "type %s has no method %q", pt, callee.Text).WithCode(diag.NoSuchMember)
		return Invalid
	}
	if pt.isOpaquePtr() && callee.Text != "is_null" {
		return c.noElements(callee.Text+"()", callee.Span)
	}
	if !safe {
		c.requireUnsafeOp(pt.String()+"."+callee.Text+"()", callee.Span)
	}
	c.checked.BuiltinMethods[eid] = "ptr." + callee.Text
	c.checkCallArgs(e, &FnSig{Name: callee.Text, Params: params, Return: ret}, 0)
	return ret
}
