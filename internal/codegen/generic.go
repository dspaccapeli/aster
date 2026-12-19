package codegen

import (
	"fmt"
	"strings"

	"aster-lang/internal/ast"
	"aster-lang/internal/types"
)

// Generic code is compiled once (D3). It knows a value of type T, or of a type whose layout depends on T
// such as Option<T>, only through a descriptor: such a value is bytes, reached through a pointer, and its size,
// drop and the offsets of its parts come from the descriptor.

// opaque reports whether generic code knows t only through a descriptor.
func opaque(t *types.Type) bool {
	if t == nil {
		return false
	}
	if t.Kind == types.KindTypeParam {
		return true
	}
	return (t.Kind == types.KindEnum || t.Kind == types.KindStruct) && types.ContainsTypeParam(t)
}

// descriptors are the descriptors a function computes on entry, for the types depending on its type parameters
// that it uses. They are collected while the body is emitted and put in front of it afterwards.
type descriptors struct {
	names map[string]string
	code  strings.Builder
}

// typeInfoExpr is a pointer to t's descriptor.
func (e *Emitter) typeInfoExpr(t *types.Type) string {
	switch {
	case t.Kind == types.KindTypeParam:
		return "ti_" + t.Name
	case opaque(t):
		return e.localDescriptor(t)
	default:
		return e.needTI(t, true)
	}
}

// localDescriptor computes the descriptor of t, a struct or enum whose parts depend on a type parameter, on entry to the
// function being emitted, and names it.
func (e *Emitter) localDescriptor(t *types.Type) string {
	if e.descs == nil {
		panic("codegen: a descriptor is needed outside a function")
	}
	key := t.String()
	if name, ok := e.descs.names[key]; ok {
		return name
	}
	if t.Kind == types.KindStruct {
		return e.structDescriptor(t)
	}
	if t.Kind != types.KindEnum {
		panic(fmt.Sprintf("codegen: values of %s in generic code are not supported yet", t))
	}
	parts := make([]string, len(t.Variants))
	for i, v := range t.Variants {
		parts[i] = "NULL"
		if v.Payload != nil && v.Payload != types.Void {
			parts[i] = e.typeInfoExpr(v.Payload) // computed first, if it is itself local
		}
	}
	drop := "aster_drop_enum"
	if t.DropFn != nil {
		// Its own Drop needs the type arguments: they follow the payloads, which aster_drop_enum indexes by tag.
		drop = dropGName(t.OriginPkg, t.BaseName)
		for _, a := range t.InstArgs {
			parts = append(parts, e.typeInfoExpr(a))
		}
	}
	n := len(e.descs.names)
	name := fmt.Sprintf("ti_g%d", n)
	c := &e.descs.code
	if len(parts) == 0 {
		fmt.Fprintf(c, "const AsterTypeInfo* _gp%d[1] = { NULL };\n", n)
	} else {
		fmt.Fprintf(c, "const AsterTypeInfo* _gp%d[%d] = { %s };\n", n, len(parts), strings.Join(parts, ", "))
	}
	fmt.Fprintf(c, "size_t _go%d[1];\n", n)
	fmt.Fprintf(c, "AsterLayout _gl%d = { %d, _go%d, _gp%d, 1, %d, false };\n", n, len(t.Variants), n, n, len(parts))
	fmt.Fprintf(c, "AsterTypeInfo _gt%d = { 0, 0, %s, &_gl%d };\n", n, drop, n)
	fmt.Fprintf(c, "_gt%d.size = aster_layout_enum(_gp%d, %d, &_go%d[0], &_gt%d.align);\n", n, n, len(t.Variants), n, n)
	fmt.Fprintf(c, "const AsterTypeInfo* %s = &_gt%d;\n", name, n)
	e.descs.names[key] = name
	return name
}

// withDescriptors emits a function body through emit, then puts the descriptors it needed at mark, where the body
// starts in e.sb, indented like the body.
func (e *Emitter) withDescriptors(mark int, emit func()) {
	saved := e.descs
	e.descs = &descriptors{names: map[string]string{}}
	emit()
	d := e.descs
	e.descs = saved
	if d.code.Len() == 0 {
		return
	}
	var pro strings.Builder
	for _, l := range strings.Split(strings.TrimSuffix(d.code.String(), "\n"), "\n") {
		pro.WriteString(strings.Repeat("    ", e.indent+1))
		pro.WriteString(l)
		pro.WriteByte('\n')
	}
	text := e.sb.String()
	e.sb.Reset()
	e.sb.WriteString(text[:mark])
	e.sb.WriteString(pro.String())
	e.sb.WriteString(text[mark:])
}

// payloadOffset is where an enum value's payload starts, for an enum known through descriptor ti.
func payloadOffset(ti string) string {
	return ti + "->layout->off[0]"
}

// copyOutOf declares name, of type t, holding the bytes at src: an opaque value gets storage of its descriptor's size.
func (e *Emitter) copyOutOf(t *types.Type, name, src string) string {
	if opaque(t) {
		return fmt.Sprintf("%s memcpy(%s, %s, %s->size);", e.opaqueStorage(t, name), name, src, e.typeInfoExpr(t))
	}
	ct := e.cType(t, false)
	return fmt.Sprintf("%s %s; memcpy(&%s, %s, sizeof(%s));", ct, name, name, src, ct)
}

// renderOpaqueVariant builds an enum value whose layout depends on a type parameter, such as Option<T>.Some(x), in
// storage of its descriptor's size, and returns a pointer to it.
func (e *Emitter) renderOpaqueVariant(eid ast.ExprID, ex ast.Expr, vref types.VariantRef) string {
	return e.renderOpaqueVariantAt(eid, ex, vref, "")
}

// renderOpaqueVariantAt builds the variant at dst, storage the caller provides (out_ret, when the variant is what a
// function returns), or, if dst is empty, in storage of its own, and returns where it is. The payload is evaluated
// before anything is written to dst.
func (e *Emitter) renderOpaqueVariantAt(eid ast.ExprID, ex ast.Expr, vref types.VariantRef, dst string) string {
	t := e.checked.ExprTypes[eid]
	ti := e.typeInfoExpr(t)
	v := t.Variants[vref.VariantIdx]
	var val string
	hasPayload := ex.Kind != ast.ExprField && v.Payload != nil && v.Payload != types.Void
	if hasPayload {
		val = e.renderExpr(ex.Args[0])
	}
	buf := dst
	if buf == "" {
		buf = e.freshTmp("var")
		e.preStmts = append(e.preStmts, e.opaqueStorage(t, buf))
	}
	e.preStmts = append(e.preStmts, fmt.Sprintf("*(uint32_t*)%s = %d;", buf, vref.VariantIdx))
	if hasPayload {
		at := fmt.Sprintf("(uint8_t*)%s + %s", buf, payloadOffset(ti))
		if opaque(v.Payload) {
			e.preStmts = append(e.preStmts, fmt.Sprintf("memcpy(%s, %s, %s->size);", at, val, e.typeInfoExpr(v.Payload)))
		} else {
			ct := e.cType(v.Payload, false)
			tmp := e.freshTmp("pl")
			e.preStmts = append(e.preStmts, fmt.Sprintf("%s %s = %s;", ct, tmp, val), fmt.Sprintf("memcpy(%s, &%s, sizeof(%s));", at, tmp, ct))
		}
	}
	return buf
}

// returnsVariantInPlace reports whether `return x` can build x at out_ret: x constructs a variant of the function's
// own result type, an enum whose layout depends on a type parameter.
func (e *Emitter) returnsVariantInPlace(x ast.ExprID) (types.VariantRef, bool) {
	vref, ok := e.checked.VariantExprs[x]
	if !ok || e.checked.ConstExprs[x] != nil {
		return vref, false
	}
	t := e.checked.ExprTypes[x]
	return vref, opaque(t) && t.String() == e.curFn.Return.String()
}

// renderOpaqueTry renders `x?` where x or the function's result is an Option or Result whose layout depends on a
// type parameter. On None or Err it drops what TryDrops lists and returns None or the same Err; otherwise its value is
// the payload, moved out.
func (e *Emitter) renderOpaqueTry(eid ast.ExprID, ex ast.Expr) string {
	opT := e.checked.ExprTypes[ex.LHS]
	retT := e.curFn.Return
	val := e.renderExpr(ex.LHS)
	tmp := e.freshTmp("try")
	var tag, payload string
	if opaque(opT) {
		ti := e.typeInfoExpr(opT)
		e.preStmts = append(e.preStmts, e.opaqueStorage(opT, tmp), fmt.Sprintf("memcpy(%s, %s, %s->size);", tmp, val, ti))
		tag, payload = fmt.Sprintf("*(uint32_t*)%s", tmp), fmt.Sprintf("%s + %s", tmp, payloadOffset(ti))
	} else {
		e.preStmts = append(e.preStmts, fmt.Sprintf("%s %s = %s;", e.cType(opT, false), tmp, val))
		tag, payload = tmp+".tag", fmt.Sprintf("(uint8_t*)&%s.%s", tmp, MangleField(opT.Variants[0].Name))
	}
	var fail strings.Builder
	for _, op := range e.drops.TryDrops[eid] {
		fail.WriteString(e.dropCallStmt(op))
		fail.WriteByte(' ')
	}
	errAt := payload // Ok and Err share the payload's place
	if !opaque(opT) {
		errAt = fmt.Sprintf("(uint8_t*)&%s.%s", tmp, MangleField("Err"))
	}
	if opaque(retT) {
		rti := e.typeInfoExpr(retT)
		fail.WriteString("*(uint32_t*)out_ret = 1; ")
		if opT.IsResult {
			fail.WriteString(fmt.Sprintf("memcpy((uint8_t*)out_ret + %s, %s, %s->size); ", payloadOffset(rti), errAt, e.typeInfoExpr(retT.ErrType)))
		}
		fail.WriteString("return;")
	} else {
		rct := e.cType(retT, false)
		if opT.IsResult {
			if e.lamRetOut {
				fail.WriteString(fmt.Sprintf("%s _r = { .tag = 1 }; memcpy(&_r.%s, %s, sizeof(_r.%s)); memcpy(out_ret, &_r, sizeof(_r)); return;", rct, MangleField("Err"), errAt, MangleField("Err")))
			} else {
				fail.WriteString(fmt.Sprintf("%s _r = { .tag = 1 }; memcpy(&_r.%s, %s, sizeof(_r.%s)); return _r;", rct, MangleField("Err"), errAt, MangleField("Err")))
			}
		} else {
			if e.lamRetOut {
				fail.WriteString(fmt.Sprintf("%s _r = { .tag = 1 }; memcpy(out_ret, &_r, sizeof(_r)); return;", rct))
			} else {
				fail.WriteString(fmt.Sprintf("return (%s){ .tag = 1 };", rct))
			}
		}
	}
	e.preStmts = append(e.preStmts, fmt.Sprintf("if (%s == 1) { %s }", tag, fail.String()))
	okT := opT.Elem
	out := e.freshTmp("ok")
	e.preStmts = append(e.preStmts, e.copyOutOf(okT, out, payload))
	return out
}

// structDescriptor computes the descriptor of an instance of a generic struct whose arguments mention type parameters:
// the descriptors of its arguments and the offsets of its fields, which C gives it if its layout does not depend on
// them, and which C's rules give it otherwise.
func (e *Emitter) structDescriptor(t *types.Type) string {
	args := make([]string, len(t.InstArgs))
	for i, a := range t.InstArgs {
		args[i] = e.typeInfoExpr(a)
	}
	var fields []string
	if !fixed(t) {
		for _, f := range t.Fields {
			fields = append(fields, e.typeInfoExpr(f.Type))
		}
	}
	n := len(e.descs.names)
	name := fmt.Sprintf("ti_g%d", n)
	nf := max(len(t.Fields), 1)
	drop := "NULL"
	if t.NeedsDrop() {
		drop = dropGName(t.OriginPkg, t.BaseName)
	}
	c := &e.descs.code
	fmt.Fprintf(c, "const AsterTypeInfo* _gp%d[%d] = { %s };\n", n, max(len(args), 1), strings.Join(append(args, "NULL")[:max(len(args), 1)], ", "))
	if fixed(t) {
		ct := e.cType(t, false)
		offs := []string{"0"}
		if len(t.Fields) > 0 {
			offs = offs[:0]
			for _, f := range t.Fields {
				offs = append(offs, fmt.Sprintf("offsetof(%s, %s)", ct, MangleField(f.Name)))
			}
		}
		fmt.Fprintf(c, "size_t _go%d[%d] = { %s };\n", n, nf, strings.Join(offs, ", "))
		fmt.Fprintf(c, "AsterLayout _gl%d = { %d, _go%d, _gp%d, %d, %d, false };\n", n, len(t.Fields), n, n, len(t.Fields), len(args))
		fmt.Fprintf(c, "AsterTypeInfo _gt%d = { sizeof(%s), _Alignof(%s), %s, &_gl%d };\n", n, ct, ct, drop, n)
	} else {
		fmt.Fprintf(c, "const AsterTypeInfo* _gf%d[%d] = { %s };\n", n, nf, strings.Join(fields, ", "))
		fmt.Fprintf(c, "size_t _go%d[%d];\n", n, nf)
		fmt.Fprintf(c, "AsterLayout _gl%d = { %d, _go%d, _gp%d, %d, %d, false };\n", n, len(t.Fields), n, n, len(t.Fields), len(args))
		fmt.Fprintf(c, "AsterTypeInfo _gt%d = { 0, 0, %s, &_gl%d };\n", n, drop, n)
		fmt.Fprintf(c, "_gt%d.size = aster_layout_struct(_gf%d, %d, _go%d, &_gt%d.align);\n", n, n, len(t.Fields), n, n)
	}
	fmt.Fprintf(c, "const AsterTypeInfo* %s = &_gt%d;\n", name, n)
	e.descs.names[t.String()] = name
	return name
}
