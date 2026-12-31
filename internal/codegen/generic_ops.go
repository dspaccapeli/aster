package codegen

import (
	"fmt"
	"strings"

	"aster-lang/internal/ast"
	"aster-lang/internal/types"
)

// The methods of a generic struct are compiled once, in the package that declares it (D3). Inside generic code an
// instance whose arguments mention type parameters, such as Vec<T>, is opaque: a pointer to its bytes. If its layout
// does not depend on them, as Vec<T>'s does not (a pointer and two sizes), the code reads its fields through a C struct
// with the type parameters erased; otherwise through the offsets in its descriptor. Concrete code calls a method of a
// concrete instance, such as Vec<i32>.push, through a small wrapper with the instance's C types, which passes the
// arguments' descriptors and witness tables to the one compiled body.

// fieldPlace renders field f of the opaque struct value at base (a pointer): a pointer to it if the field is opaque
// too, else the field as a C lvalue.
func (e *Emitter) fieldPlace(st *types.Type, base, name string) string {
	f, idx := st.FieldByName(name)
	var at string
	if fixed(st) && !opaque(f.Type) {
		return fmt.Sprintf("(((%s*)(%s))->%s)", e.cType(st, false), base, mangleField(name))
	}
	if fixed(st) {
		at = fmt.Sprintf("(&((%s*)(%s))->%s)", e.cType(st, false), base, mangleField(name))
	} else {
		at = fmt.Sprintf("((uint8_t*)(%s) + %s->layout->off[%d])", base, e.typeInfoExpr(st), idx)
	}
	if opaque(f.Type) {
		return "((void*)" + at + ")"
	}
	return fmt.Sprintf("(*(%s*)%s)", e.cType(f.Type, false), at)
}

// copyOutOf declares name, of type t, holding the bytes at src: an opaque value gets storage of its descriptor's size.
func (e *Emitter) copyOutOf(t *types.Type, name, src string) string {
	if opaque(t) {
		return fmt.Sprintf("%s memcpy(%s, %s, %s->size);", e.opaqueStorage(t, name), name, src, e.typeInfoExpr(t))
	}
	ct := e.cType(t, false)
	return fmt.Sprintf("%s %s; memcpy(&%s, %s, sizeof(%s));", ct, name, name, src, ct)
}

// renderOpaqueStructLit builds a struct value whose layout depends on a type parameter, in storage of its descriptor's
// size, and returns a pointer to it.
func (e *Emitter) renderOpaqueStructLit(eid ast.ExprID, ex ast.Expr) string {
	st := e.checked.ExprTypes[eid]
	ids := make([]ast.ExprID, len(ex.Fields))
	for i, fi := range ex.Fields {
		ids[i] = fi.Expr
	}
	vals := e.renderOrdered(ids, func(i int) (string, string) {
		return e.renderExpr(ids[i]), e.valCType(e.checked.ExprTypes[ids[i]])
	})
	buf := e.freshTmp("sl")
	e.preStmts = append(e.preStmts, e.opaqueStorage(st, buf))
	for i, fi := range ex.Fields {
		f, _ := st.FieldByName(fi.Name)
		place := e.fieldPlace(st, buf, fi.Name)
		if opaque(f.Type) {
			e.preStmts = append(e.preStmts, fmt.Sprintf("memcpy(%s, %s, %s->size);", place, vals[i], e.typeInfoExpr(f.Type)))
		} else {
			e.preStmts = append(e.preStmts, fmt.Sprintf("%s = %s;", place, vals[i]))
		}
	}
	for _, d := range e.checked.Defaulted[eid] {
		place, value := e.fieldPlace(st, buf, d.Name), e.renderConst(d.Type, d.Value)
		if opaque(d.Type) {
			e.preStmts = append(e.preStmts, fmt.Sprintf("memcpy(%s, &%s, %s->size);", place, value, e.typeInfoExpr(d.Type)))
		} else {
			e.preStmts = append(e.preStmts, fmt.Sprintf("%s = %s;", place, value))
		}
	}
	return buf
}

// renderOpaqueVariantAt builds an enum value whose layout depends on a type parameter, such as Option<T>.Some(x), at
// dst, storage the caller provides (out_ret, when the variant is what a function or closure returns), or, if dst is
// empty, in storage of its own, and returns where it is. The payload is evaluated, and held in a temporary if its type
// is concrete, before anything is written to dst.
func (e *Emitter) renderOpaqueVariantAt(eid ast.ExprID, ex ast.Expr, vref types.VariantRef, dst string) string {
	t := e.checked.ExprTypes[eid]
	v := t.Variants[vref.VariantIdx]
	var copyIn string
	if ex.Kind != ast.ExprField && v.Payload != nil {
		val := e.renderConsumed(ex.Args[0]) // copied into the payload before anything else runs
		if opaque(v.Payload) {
			copyIn = fmt.Sprintf("%s, %s->size", val, e.typeInfoExpr(v.Payload))
		} else {
			ct := e.cType(v.Payload, false)
			tmp := e.freshTmp("pl")
			e.preStmts = append(e.preStmts, fmt.Sprintf("%s %s = %s;", ct, tmp, val))
			copyIn = fmt.Sprintf("&%s, sizeof(%s)", tmp, ct)
		}
	}
	buf := dst
	if buf == "" {
		buf = e.freshTmp("var")
		e.preStmts = append(e.preStmts, e.opaqueStorage(t, buf))
	}
	e.preStmts = append(e.preStmts, fmt.Sprintf("*(uint32_t*)%s = %d;", buf, vref.VariantIdx))
	if copyIn != "" {
		e.preStmts = append(e.preStmts, fmt.Sprintf("memcpy((uint8_t*)%s + %s, %s);", buf, payloadOffset(e.typeInfoExpr(t)), copyIn))
	}
	return buf
}

// returnsVariantInPlace reports whether x, the value a function or closure returns as ret, can be built at out_ret:
// x constructs a variant of ret, an enum whose layout depends on a type parameter.
func (e *Emitter) returnsVariantInPlace(x ast.ExprID, ret *types.Type) (types.VariantRef, bool) {
	vref, ok := e.checked.VariantExprs[x]
	t := e.checked.ExprTypes[x]
	return vref, ok && t == ret && opaque(t)
}

// renderTry renders `x?` for both concrete and generic Option/Result operands and return types.
// On None or Err it drops what TryDrops lists and returns None or the same Err; otherwise its value is
// the payload, moved out.
func (e *Emitter) renderTry(eid ast.ExprID, ex ast.Expr) string {
	opT := e.checked.ExprTypes[ex.LHS]
	retT := e.curFn.Return
	opOpaque, retOpaque := opaque(opT), opaque(retT)

	val := e.renderConsumed(ex.LHS)
	tmp := e.freshTmp("try")
	var tag, payload string
	if opOpaque {
		ti := e.typeInfoExpr(opT)
		e.preStmts = append(e.preStmts, e.opaqueStorage(opT, tmp), fmt.Sprintf("memcpy(%s, %s, %s->size);", tmp, val, ti))
		tag, payload = fmt.Sprintf("*(uint32_t*)%s", tmp), fmt.Sprintf("%s + %s", tmp, payloadOffset(ti))
	} else {
		e.preStmts = append(e.preStmts, fmt.Sprintf("%s %s = %s;", e.cType(opT, false), tmp, val))
		tag = tmp + ".tag"
	}

	var fail strings.Builder
	for _, op := range e.drops.TryDrops[eid] {
		fail.WriteString(e.dropCallStmt(op))
		fail.WriteByte(' ')
	}
	switch {
	case retOpaque:
		rti := e.typeInfoExpr(retT)
		fail.WriteString("*(uint32_t*)out_ret = 1; ")
		if opT.IsResult {
			errAt := payload // Ok and Err share the payload's place
			if !opOpaque {
				errAt = fmt.Sprintf("(uint8_t*)&%s.%s", tmp, mangleField("Err"))
			}
			fmt.Fprintf(&fail, "memcpy((uint8_t*)out_ret + %s, %s, %s->size); ", payloadOffset(rti), errAt, e.typeInfoExpr(retT.ErrType))
		}
		fail.WriteString("return;")
	case opOpaque && opT.IsResult:
		rct := e.cType(retT, false)
		errF := mangleField("Err")
		if e.lamRetOut {
			fmt.Fprintf(&fail, "%s _r = { .tag = 1 }; memcpy(&_r.%s, %s, sizeof(_r.%s)); memcpy(out_ret, &_r, sizeof(_r)); return;", rct, errF, payload, errF)
		} else {
			fmt.Fprintf(&fail, "%s _r = { .tag = 1 }; memcpy(&_r.%s, %s, sizeof(_r.%s)); return _r;", rct, errF, payload, errF)
		}
	default:
		rct := e.cType(retT, false)
		init := ".tag = 1"
		if opT.IsResult {
			errF := mangleField("Err")
			init = fmt.Sprintf(".tag = 1, .%s = %s.%s", errF, tmp, errF)
		}
		if e.lamRetOut {
			fmt.Fprintf(&fail, "%s _r = { %s }; memcpy(out_ret, &_r, sizeof(_r)); return;", rct, init)
		} else {
			fmt.Fprintf(&fail, "return (%s){ %s };", rct, init)
		}
	}
	e.preStmts = append(e.preStmts, fmt.Sprintf("if (%s == 1) { %s }", tag, fail.String()))

	if !opOpaque {
		if opT.IsOption {
			return fmt.Sprintf("%s.%s", tmp, mangleField("Some"))
		}
		return fmt.Sprintf("%s.%s", tmp, mangleField("Ok"))
	}
	out := e.freshTmp("ok")
	e.preStmts = append(e.preStmts, e.copyOutOf(opT.Elem, out, payload))
	return out
}

// retypeSlice re-wraps slice variable srcVar as a slice of C type wantCT (all slices share {ptr, len}).
func retypeSlice(wantCT, srcVar string) string {
	return fmt.Sprintf("((%s){ .ptr = %s.ptr, .len = %s.len })", wantCT, srcVar, srcVar)
}

// retypeSliceExpr evaluates srcExpr of C type srcCT once into a temporary and re-wraps it as wantCT.
func (e *Emitter) retypeSliceExpr(srcCT, wantCT, srcExpr string) string {
	tmp := e.freshTmp("gsl")
	e.preStmts = append(e.preStmts, fmt.Sprintf("%s %s = %s;", srcCT, tmp, srcExpr))
	return retypeSlice(wantCT, tmp)
}

// instanceFn names the C function for method s of a concrete instance, emitting it on first use: a wrapper with the
// instance's C types that calls the generic method compiled once.
func (e *Emitter) instanceFn(s *types.FnSig) string {
	name := "aster_IW_" + sanitizeIdent(e.cType(s.OwnerType, false)) + "_" + traitSym(s.PkgPath, s.TraitPkg, s.TraitName) + "_" + sanitizeIdent(s.Name)
	if e.wrappers[name] {
		return name
	}
	e.wrappers[name] = true
	g := s.Generic
	proto := "static " + e.fnProtoString(s, name, false)
	fmt.Fprintf(&e.wrapProtos, "%s;\n", proto)

	var args []string
	args = append(args, e.hiddenArgs(g.TypeParams, s.TypeArgs)...)
	var pre, post []string
	ret := ""
	switch {
	case opaque(g.Return):
		pre = append(pre, fmt.Sprintf("%s r;", e.cType(s.Return, false)))
		args = append(args, "&r")
		if s.Return != types.Unit {
			post = append(post, "return r;")
		}
	case g.Return.Kind == types.KindSlice && e.cType(g.Return, false) != e.cType(s.Return, false):
		ret = fmt.Sprintf("%s s = ", e.cType(g.Return, false))
		post = append(post, fmt.Sprintf("return %s;", retypeSlice(e.cType(s.Return, false), "s")))
	case genericPtr(g.Return):
		ret = fmt.Sprintf("return (%s)", e.cType(s.Return, false))
	case g.Return != types.Unit:
		ret = "return "
	}
	for i := range s.Params {
		p := sigParam(s, i)
		gp := sigParam(g, i)
		v := mangleLocal(p.Name)
		switch {
		case opaque(gp.Type):
			if !e.paramIsPtr(p, false) {
				v = "&" + v
			}
		case gp.Type.Kind == types.KindSlice && e.cType(gp.Type, false) != e.cType(p.Type, false):
			gct := e.cType(gp.Type, false)
			if p.Mode == ast.ModeInout {
				v = fmt.Sprintf("(%s*)%s", gct, v)
			} else {
				v = retypeSlice(gct, v)
			}
		}
		if genericPtr(gp.Type) {
			v = fmt.Sprintf("(%s)%s", e.cParamType(gp, false), v)
		}
		args = append(args, v)
	}
	if s.CallLine() {
		args = append(args, "_file", "_line")
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "%s {\n", proto)
	for _, l := range pre {
		fmt.Fprintf(&sb, "    %s\n", l)
	}
	fmt.Fprintf(&sb, "    %s%s(%s);\n", ret, e.concreteFn(g, s.TypeArgs), strings.Join(args, ", "))
	for _, l := range post {
		fmt.Fprintf(&sb, "    %s\n", l)
	}
	sb.WriteString("}\n\n")
	e.wrapDefs.WriteString(sb.String())
	return name
}

// genericCall renders a call of g, a function or method compiled once, with targs for its type parameters. args are the
// expressions for its parameters in order, a method's receiver first, and tail is passed after them.
func (e *Emitter) genericCall(g *types.FnSig, targs []*types.Type, args []ast.ExprID, tail ...string) string {
	cargs := e.hiddenArgs(g.TypeParams, targs)
	retTmp := ""
	if opaque(g.Return) {
		retT := e.checked.Substitute(g.Return, targs)
		retTmp = e.freshTmp("gret")
		if opaque(retT) {
			e.preStmts = append(e.preStmts, e.opaqueStorage(retT, retTmp))
			cargs = append(cargs, retTmp)
		} else {
			e.preStmts = append(e.preStmts, fmt.Sprintf("%s %s;", e.cType(retT, false), retTmp))
			cargs = append(cargs, "&"+retTmp)
		}
	}
	cargs = append(cargs, e.renderOrdered(args, func(i int) (string, string) {
		arg, p := args[i], sigParam(g, i)
		ct := e.cParamType(p, false)
		switch {
		case opaque(p.Type):
			return e.renderGenericValueArg(arg, p), ct
		case p.Type.Kind == types.KindSlice:
			return e.renderGenericSliceArg(arg, p), ct
		case genericPtr(p.Type):
			// A Ptr mentioning a type parameter (such as Ptr<Holder<T>>, Ptr<Ptr<T>>, or inout Ptr<T>) has an erased
			// pointer type in generic code that differs from the caller's concrete pointer type: C converts it only
			// with an explicit cast.
			return fmt.Sprintf("((%s)%s)", ct, e.renderCallArg(arg, p, false)), ct
		}
		return e.renderCallArg(arg, p, false), ct
	})...)
	cargs = append(cargs, tail...)
	call := fmt.Sprintf("%s(%s)", e.genericFn(g, targs), strings.Join(cargs, ", "))
	if retTmp != "" {
		e.preStmts = append(e.preStmts, call+";")
		return retTmp
	}
	if g.Return.Kind == types.KindSlice {
		if srcCT, want := e.cType(g.Return, false), e.cType(e.checked.Substitute(g.Return, targs), false); want != srcCT {
			return e.retypeSliceExpr(srcCT, want, call)
		}
	}
	if genericPtr(g.Return) {
		return fmt.Sprintf("((%s)%s)", e.cType(e.checked.Substitute(g.Return, targs), false), call)
	}
	return call
}

// genericPtr reports whether t is a Ptr that mentions a type parameter. Its C type in generic code may point to an
// erased struct (such as Holder_void*) or be void** (for Ptr<Ptr<T>> or inout Ptr<T>), differing from the caller's
// concrete pointer type.
func genericPtr(t *types.Type) bool {
	return t.Kind == types.KindPtr && types.ContainsTypeParam(t)
}

// callsGeneric reports whether a call of s, a method of an instance, goes straight to the generic method: when the
// instance's arguments mention type parameters, so that the code making the call is generic itself, or when the call is
// one that the versions of such code make to versions of their own.
func (e *Emitter) callsGeneric(s *types.FnSig) bool {
	if s == nil || s.Generic == nil {
		return false
	}
	for _, a := range s.TypeArgs {
		if types.ContainsTypeParam(a) {
			return true
		}
	}
	return e.passed(s.Generic, s.TypeArgs)
}
