package types

import (
	"aster-lang/internal/ast"
	"aster-lang/internal/diag"
)

// Typed pointers (Ptr<T>) are the unchecked primitive that library types such as vectors are built
// from. They are plain copyable values with no ownership or lifetime: whoever holds one is
// responsible for allocating, initialising, dropping and freeing what it points at. Every
// operation except is_null therefore requires an unsafe context.

func (c *Checker) requireUnsafeOp(what string, span diag.Span) {
	if c.unsafeDepth == 0 {
		c.diags.Add(span, "%s is unsafe: wrap it in an `unsafe { }` block or call it from an `unsafe fn`", what)
	}
}

func (c *Checker) checkPtrConstructor(eid ast.ExprID, e ast.Expr, callee ast.Expr, expected *Type) *Type {
	name := callee.Text
	if name == "ptr_mut" {
		if len(e.Args) != 1 {
			c.diags.Add(e.Span, "ptr_mut expects 1 argument, got %d", len(e.Args))
			return Invalid
		}
		c.requireUnsafeOp("ptr_mut", callee.Span)
		arg := e.Args[0]
		argSpan := c.file.Exprs[arg].Span
		if len(e.ArgModes) == 0 || e.ArgModes[0] != ast.ModeInout {
			c.diags.Add(argSpan, "argument 1 to \"ptr_mut\" requires 'inout' at call site")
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
	want := 0
	if name == "ptr_alloc" {
		want = 1
	}
	if len(e.Args) != want {
		c.diags.Add(e.Span, "%s expects %d argument(s), got %d", name, want, len(e.Args))
		return Invalid
	}
	if expected == nil || expected.Kind != KindPtr {
		c.diags.Add(e.Span, "%s needs a known Ptr<T> type: use it where a Ptr<T> is expected (a typed let, a field, an argument or a return)", name)
		return Invalid
	}
	if want == 1 {
		c.requireUnsafeOp("ptr_alloc", callee.Span)
		c.argOK[e.Args[0]] = true
		if at := c.checkExpr(e.Args[0], Usize); at != Invalid && at != Usize {
			c.diags.Add(c.file.Exprs[e.Args[0]].Span, "ptr_alloc expects a usize element count, got %s", at)
		}
		c.checked.BuiltinMethods[eid] = "ptr_alloc"
	} else {
		c.checked.BuiltinMethods[eid] = "ptr_null"
	}
	return expected
}

func (c *Checker) checkPtrMethod(eid ast.ExprID, e ast.Expr, callee ast.Expr, pt *Type) *Type {
	elem := pt.Elem
	let := func(t *Type) ParamInfo { return ParamInfo{Mode: ast.ModeLet, Type: t} }
	var params []ParamInfo
	ret := Void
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
		ret = RawPtr
	case "type_info":
		ret = RawPtr
	default:
		c.diags.Add(callee.Span, "type %s has no method %q", pt, callee.Text)
		return Invalid
	}
	if !safe {
		c.requireUnsafeOp(pt.String()+"."+callee.Text+"()", callee.Span)
	}
	c.checked.BuiltinMethods[eid] = "ptr." + callee.Text
	c.checkCallArgs(e, &FnSig{Name: callee.Text, Params: params, Return: ret}, 0)
	return ret
}
