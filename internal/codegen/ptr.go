package codegen

import (
	"fmt"

	"aster-lang/internal/ast"
	"aster-lang/internal/types"
)

// renderPtrOp lowers the operations on Ptr<T> (see internal/types/checker_ptr.go). For a concrete
// element type they are ordinary C pointer operations. Inside a generic function the element type is
// only known through its AsterTypeInfo, so offsets use ->size and a T value is, as everywhere in
// generic code, a pointer to its storage.
func (e *Emitter) renderPtrOp(eid ast.ExprID, ex ast.Expr, callee ast.Expr, method string) string {
	consumed := e.consumedNow
	e.consumedNow = false
	switch method {
	case "Ptr.alloc", "Ptr.null":
		pt := e.checked.ExprTypes[eid]
		return e.ptrOp(method, pt, "", eid, e.renderArgs(ex.Args))
	case "ptr_mut":
		pt := e.checked.ExprTypes[eid]
		aStr := e.renderExpr(ex.Args[0])
		if opaque(pt.Elem) {
			return aStr
		}
		return fmt.Sprintf("(&(%s))", aStr)
	}
	pt := e.checked.ExprTypes[callee.LHS]
	op := method[len("ptr."):]
	ids := append([]ast.ExprID{callee.LHS}, ex.Args...)
	args := e.renderOrdered(ids, func(i int) (string, string) {
		ct := e.valCType(e.checked.ExprTypes[ids[i]])
		if op == "write" && i == 1 {
			return e.renderConsumed(ids[i]), ct // copied into the slot right away
		}
		return e.renderExpr(ids[i]), ct
	})
	val := e.ptrOp(op, pt, args[0], eid, args[1:])
	if (op == "read" || op == "take") && opaque(pt.Elem) && !consumed {
		// val points into the slot, which may be freed or overwritten while the value is still in use: the value
		// gets storage of its own. As for every other generic value made in storage, the copy is hoisted with the
		// storage, so it runs before anything rendered after it (renderOrdered hoists earlier operands that call).
		tmp := e.freshTmp("taken")
		e.preStmts = append(e.preStmts,
			e.opaqueStorage(pt.Elem, tmp),
			fmt.Sprintf("memcpy(%s, %s, %s->size);", tmp, val, e.typeInfoExpr(pt.Elem)))
		val = tmp
	}
	return val
}

// renderConsumed renders eid for a consumer that copies its value out before anything else runs (a let's storage,
// out_ret, an enum's payload, a Ptr.write, a `?`'s temporary, a variable assigned to): a generic Ptr.read or Ptr.take there may yield the slot itself, with no copy of its own.
func (e *Emitter) renderConsumed(eid ast.ExprID) string {
	switch e.checked.BuiltinMethods[eid] {
	case "ptr.read", "ptr.take":
		e.consumedNow = true
		defer func() { e.consumedNow = false }()
	}
	return e.renderExpr(eid)
}

func (e *Emitter) renderArgs(args []ast.ExprID) []string {
	out := make([]string, len(args))
	for i, a := range args {
		out[i] = e.renderExpr(a)
	}
	return out
}

func (e *Emitter) ptrOp(op string, pt *types.Type, p string, eid ast.ExprID, args []string) string {
	elem := pt.Elem
	generic := opaque(elem)
	ct := e.cType(elem, false)
	ptr := e.cType(pt, false)
	var size string
	if generic {
		size = e.typeInfoExpr(elem) + "->size"
	} else {
		size = "sizeof(" + ct + ")"
	}
	switch op {
	case "Ptr.null":
		return fmt.Sprintf("((%s)NULL)", ptr)
	case "Ptr.alloc":
		return fmt.Sprintf("((%s)aster_alloc(aster_array_size((size_t)(%s), %s, %s)))", ptr, args[0], size, e.panicLoc(eid))
	case "add":
		if generic {
			return fmt.Sprintf("aster_ptr_add((void*)(%s), (size_t)(%s), %s)", p, args[0], size)
		}
		return fmt.Sprintf("((%s)aster_ptr_add((void*)(%s), (size_t)(%s), %s))", ptr, p, args[0], size)
	case "read", "take":
		if generic {
			return fmt.Sprintf("(%s)", p) // a T value is a pointer to its storage
		}
		return fmt.Sprintf("(*(%s))", p)
	case "write":
		if generic {
			return fmt.Sprintf("(memmove((%s), (%s), %s), (void)0)", p, args[0], size)
		}
		return fmt.Sprintf("((void)(*(%s) = %s))", p, args[0])
	case "drop_in_place":
		switch {
		case generic:
			return fmt.Sprintf("aster_drop_any(%s, (%s))", e.typeInfoExpr(elem), p)
		case elem.NeedsDrop():
			return fmt.Sprintf("%s(%s)", e.dropFn(elem), p)
		}
		return fmt.Sprintf("((void)(%s))", p)
	case "free":
		return fmt.Sprintf("aster_free((void*)(%s))", p)
	case "realloc":
		return fmt.Sprintf("((%s)aster_realloc((void*)(%s), aster_array_size((size_t)(%s), %s, %s)))", ptr, p, args[0], size, e.panicLoc(eid))
	case "copy_from":
		return fmt.Sprintf("aster_ptr_copy_from((void*)(%s), (const void*)(%s), (size_t)(%s), %s)", p, args[0], args[1], size)
	case "as_slice":
		return fmt.Sprintf("((%s){ .ptr = (%s), .len = (size_t)(%s) })", MangleSliceType(ct), p, args[0])
	case "as_str":
		return fmt.Sprintf("((AsterStr){ .ptr = (const char*)(%s), .len = (size_t)(%s) })", p, args[0])
	case "as_raw":
		return fmt.Sprintf("((void*)(%s))", p)
	case "type_info":
		return fmt.Sprintf("((void*)%s)", e.typeInfoExpr(elem))
	case "is_null":
		return fmt.Sprintf("((%s) == NULL)", p)
	}
	return "0"
}
