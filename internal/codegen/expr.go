package codegen

import (
	"fmt"
	"strings"

	"aster-lang/internal/ast"
	"aster-lang/internal/lexer"
	"aster-lang/internal/types"
)

// narrow casts an arithmetic result back to a type smaller than int. C computes those in int, so without
// the cast `a + b` would not wrap until it was stored.
func (e *Emitter) narrow(t *types.Type, expr string) string {
	switch t {
	case types.I8, types.I16, types.U8, types.U16:
		return fmt.Sprintf("((%s)%s)", e.cType(t, false), expr)
	}
	return expr
}

// panicLoc renders the file and line arguments of a runtime check for expression eid. The file is given by its name (see
// pkg.Package.SourceName), while #line directives have its path, for debuggers and the C compiler's errors. The line is given
// outright because a statement can become several C lines, which would make __LINE__ drift. An accessor that
// gives a place is the body of `v[i]` or `v.name()`, so it blames the place that says so, which its callers pass along.
func (e *Emitter) panicLoc(eid ast.ExprID) string {
	if e.curFn != nil && e.curFn.Borrow {
		return "_file, _line"
	}
	return e.lineOf(eid)
}

// callLine is what a call at eid of sig passes after its arguments: the line it is at, if sig's panics name it.
func (e *Emitter) callLine(sig *types.FnSig, eid ast.ExprID) []string {
	if sig == nil || !sig.CallLine() {
		return nil
	}
	return []string{e.panicLoc(eid)}
}

// noCallLine is what a call that is not at a line of Aster passes instead, such as that of a function used as a value.
func noCallLine(sig *types.FnSig) []string {
	if !sig.CallLine() {
		return nil
	}
	return []string{"NULL, 0"}
}

// lineOf renders the file and line that expression eid is at, as panicLoc says.
func (e *Emitter) lineOf(eid ast.ExprID) string {
	if e.fs != nil {
		if pos := e.fs.Position(e.file.Exprs[eid].Span); pos.Line > 0 {
			name := pos.File
			if e.sourceName != nil {
				name = e.sourceName(name)
			}
			return fmt.Sprintf("%s, %d", quoteCString(name), pos.Line)
		}
	}
	return "__FILE__, __LINE__"
}

// renderDivision renders a / b or a % b through a checked helper, unless the divisor is a literal (the
// type checker has rejected a literal zero).
func (e *Emitter) renderDivision(op lexer.Kind, t *types.Type, a, b string, divisor ast.ExprID) string {
	if e.file.Exprs[divisor].Kind == ast.ExprIntLit { // cannot be -1
		return fmt.Sprintf("(%s %s %s)", a, op.String(), b)
	}
	name := "div"
	if op == lexer.Percent {
		name = "rem"
	}
	return fmt.Sprintf("aster_%s_%s(%s, %s, %s)", name, t.Name, a, b, e.panicLoc(divisor))
}

// renderGenericValueArg renders an argument for a parameter of type T: a pointer to the value. That of a @copy value
// points at a copy, as other functions get one, since the call or a later argument may change where it came from.
func (e *Emitter) renderGenericValueArg(arg ast.ExprID, p types.ParamInfo) string {
	aStr := e.renderExpr(arg)
	at := e.checked.ExprTypes[arg]
	if opaque(at) {
		return aStr // a T value is already a pointer to its storage
	}
	if p.Mode == ast.ModeInout || (p.Mode == ast.ModeLet && !at.IsCopy && e.isPlace(arg)) {
		return fmt.Sprintf("&(%s)", aStr)
	}
	garg := e.freshTmp("garg")
	e.preStmts = append(e.preStmts, fmt.Sprintf("%s %s = %s;", e.cType(at, false), garg, aStr))
	return "&" + garg
}

// renderGenericSliceArg passes a slice to a generic Slice parameter p. Every slice is a {pointer, length} pair, so a
// slice of another element type is passed as one with the parameter's (erased) element type.
func (e *Emitter) renderGenericSliceArg(arg ast.ExprID, p types.ParamInfo) string {
	at := e.checked.ExprTypes[arg]
	srcCT, want := e.cType(at, false), e.cType(p.Type, false)
	if srcCT == want {
		return e.renderCallArg(arg, p, false)
	}
	aStr := e.renderExpr(arg)
	if p.Mode == ast.ModeInout {
		if !e.isPlace(arg) {
			// A view such as `inout v.as_slice()`: its elements are the caller's, the slice itself a temporary.
			tmp := e.freshTmp("gsl")
			e.preStmts = append(e.preStmts, fmt.Sprintf("%s %s = %s;", srcCT, tmp, aStr))
			aStr = tmp
		}
		return fmt.Sprintf("((%s*)&(%s))", want, aStr)
	}
	return e.retypeSliceExpr(srcCT, want, aStr)
}

func (e *Emitter) renderCallArg(arg ast.ExprID, param types.ParamInfo, isExtern bool) string {
	aStr := e.renderExpr(arg)
	if isExtern && param.Type == types.Str {
		return fmt.Sprintf("aster_str_ptr(%s)", e.addressOf(arg, param.Type, aStr))
	}
	if e.paramIsPtr(param, isExtern) {
		return e.addressOf(arg, param.Type, aStr)
	}
	return aStr
}

// addressOf points to the value of eid, of type t, which is rendered as c. One that is not in a place is put in a
// variable of its own, before the statement.
func (e *Emitter) addressOf(eid ast.ExprID, t *types.Type, c string) string {
	if e.isPlace(eid) {
		return fmt.Sprintf("&(%s)", c)
	}
	tmp := e.freshTmp("arg")
	e.preStmts = append(e.preStmts, fmt.Sprintf("%s %s = %s;", e.cType(t, false), tmp, c))
	return "&" + tmp
}

// renderEffect renders eid where its value is not used, so that a void call can stay the C call it is.
func (e *Emitter) renderEffect(eid ast.ExprID) string {
	if e.isVoidCall(eid) {
		return e.renderValue(eid, false)
	}
	return e.renderExpr(eid)
}

// isVoidCall reports whether eid is a call that returns nothing, which has no value in C.
func (e *Emitter) isVoidCall(eid ast.ExprID) bool {
	return e.file.Exprs[eid].Kind == ast.ExprCall && e.checked.ExprTypes[eid] == types.Unit && e.checked.PlaceCall(eid) == nil
}

func (e *Emitter) renderExpr(eid ast.ExprID) string {
	return e.renderExprWith(eid, false)
}

func (e *Emitter) renderExprWith(eid ast.ExprID, consumed bool) string {
	val := e.renderValue(eid, consumed)
	if e.isVoidCall(eid) {
		return fmt.Sprintf("((void)(%s), (AsterUnit)0)", val)
	}
	if e.drops.Copies[eid] {
		val = fmt.Sprintf("aster_str_retain(%s)", val)
	}
	lent := e.checked.Lent[eid]
	if name, ok := e.drops.Temps[eid]; ok {
		// The value needs an owner until its statement is done: keep it in a hidden variable.
		ct := e.valCType(e.checked.ExprTypes[eid])
		if info := e.checked.Lambdas[eid]; info != nil && info.Type.Kind == types.KindFnLent {
			ct, lent = "AsterOwnedClosure", true // a lent closure that owns some of its captures (see renderLambda)
		}
		e.preStmts = append(e.preStmts, fmt.Sprintf("%s %s = %s;", ct, mangleLocal(name), val))
		val = mangleLocal(name)
	}
	if lent {
		// Lent for the call: evaluate once before reading both .fn and .env.
		if e.file.Exprs[eid].Kind != ast.ExprIdent && e.drops.Temps[eid] == "" {
			tmp := e.freshTmp("ow")
			e.preStmts = append(e.preStmts, fmt.Sprintf("AsterOwnedClosure %s = %s;", tmp, val))
			val = tmp
		}
		val = fmt.Sprintf("((AsterClosure){ (%s).fn, (%s).env })", val, val)
	}
	return val
}

func (e *Emitter) renderValue(eid ast.ExprID, consumed bool) string {
	ex := e.file.Exprs[eid]
	if v := e.checked.ConstExprs[eid]; v != nil {
		t := e.checked.ExprTypes[eid]
		value := e.renderConst(t, v)
		if opaque(t) {
			return "&" + value // a const struct in generic code has a fixed layout
		}
		return value
	}

	// Enum unit or payload variant constructor.
	if vref, ok := e.checked.VariantExprs[eid]; ok && opaque(e.checked.ExprTypes[eid]) {
		return e.renderOpaqueVariantAt(eid, ex, vref, "")
	}
	if vref, ok := e.checked.VariantExprs[eid]; ok {
		v := vref.Enum.Variants[vref.VariantIdx]
		ct := e.cType(vref.Enum, false)
		if ex.Kind == ast.ExprField || v.Payload == nil {
			return fmt.Sprintf("((%s){ .tag = %d })", ct, vref.VariantIdx)
		}
		payloadStr := e.renderExpr(ex.Args[0])
		return fmt.Sprintf("((%s){ .tag = %d, .%s = %s })", ct, vref.VariantIdx, mangleField(v.Name), payloadStr)
	}

	switch ex.Kind {
	case ast.ExprIntLit, ast.ExprFloatLit:
		return e.renderNumber(eid, false)

	case ast.ExprBoolLit:
		if ex.BoolVal {
			return "true"
		}
		return "false"

	case ast.ExprStrLit:
		return fmt.Sprintf("aster_str_lit(%s, %d)", quoteCString(ex.Text), len(ex.Text))

	case ast.ExprIdent:
		if e.checked.UnitValues[eid] {
			return "((AsterUnit)0)"
		}
		if cp := e.checked.CaptureIdents[eid]; cp != nil {
			return e.capturedPlace(cp)
		}
		if fnSig, ok := e.checked.NamedCallables[eid]; ok {
			return e.renderNamedFn(fnSig, e.checked.ExprTypes[eid])
		}
		if fnSig, ok := e.checked.CFnPointers[eid]; ok {
			return e.cFnPointer(fnSig)
		}
		if e.ptrParams[ex.Text] {
			return fmt.Sprintf("(*%s)", mangleLocal(ex.Text))
		}
		return mangleLocal(ex.Text)

	case ast.ExprStructLit:
		st := e.checked.ExprTypes[eid]
		if opaque(st) {
			return e.renderOpaqueStructLit(eid, ex)
		}
		var parts []string
		ids := make([]ast.ExprID, len(ex.Fields))
		for i, fi := range ex.Fields {
			ids[i] = fi.Expr
		}
		vals := e.renderOrdered(ids, func(i int) (string, string) {
			return e.renderExpr(ids[i]), e.valCType(e.checked.ExprTypes[ids[i]])
		})
		for i, fi := range ex.Fields {
			if ft := e.checked.ExprTypes[fi.Expr]; opaque(ft) {
				vals[i] = fmt.Sprintf("*(%s*)%s", e.cType(ft, false), vals[i]) // a fixed struct, as in Map<K, V>
			}
			parts = append(parts, fmt.Sprintf(".%s = %s", mangleField(fi.Name), vals[i]))
		}
		for _, d := range e.checked.Defaulted[eid] {
			parts = append(parts, fmt.Sprintf(".%s = %s", mangleField(d.Name), e.renderConst(d.Type, d.Value)))
		}
		if len(parts) == 0 {
			return fmt.Sprintf("((%s){ 0 })", e.cType(st, false))
		}
		return fmt.Sprintf("((%s){ %s })", e.cType(st, false), strings.Join(parts, ", "))

	case ast.ExprSliceLit:
		slT := e.checked.ExprTypes[eid]
		if slT.Kind == types.KindArray {
			if slT.ArrayLen == 0 {
				if opaque(slT) {
					buf := e.freshTmp("arr")
					e.preStmts = append(e.preStmts, e.opaqueStorage(slT, buf))
					return buf
				}
				return fmt.Sprintf("((%s){ 0 })", e.cType(slT, false))
			}
			if opaque(slT) {
				ti := e.typeInfoExpr(slT.Elem)
				elemCT := e.valCType(slT.Elem)
				elems := e.renderOrdered(ex.Args, func(i int) (string, string) { return e.renderExpr(ex.Args[i]), elemCT })
				buf := e.freshTmp("arr")
				e.preStmts = append(e.preStmts, e.opaqueStorage(slT, buf))
				for i, el := range elems {
					src := el
					if !opaque(slT.Elem) {
						src = fmt.Sprintf("&(%s){ %s }", elemCT, el)
					}
					e.preStmts = append(e.preStmts, fmt.Sprintf("memcpy(%s + %d * %s->size, %s, %s->size);", buf, i, ti, src, ti))
				}
				return buf
			}
			ct := e.cType(slT, false)
			elemCT := e.cType(slT.Elem, false)
			elems := e.renderOrdered(ex.Args, func(i int) (string, string) { return e.renderExpr(ex.Args[i]), elemCT })
			return fmt.Sprintf("((%s){ .data = { %s } })", ct, strings.Join(elems, ", "))
		}
		ct := e.cType(slT, false)
		if len(ex.Args) == 0 {
			return fmt.Sprintf("((%s){ .ptr = NULL, .len = 0 })", ct)
		}
		if opaque(slT.Elem) {
			ti := e.typeInfoExpr(slT.Elem)
			elems := e.renderOrdered(ex.Args, func(i int) (string, string) { return e.renderExpr(ex.Args[i]), "void*" })
			buf := e.freshTmp("sbuf")
			e.preStmts = append(e.preStmts, fmt.Sprintf("_Alignas(max_align_t) uint8_t %s[%d * %s->size];", buf, len(elems), ti))
			for i, el := range elems {
				e.preStmts = append(e.preStmts, fmt.Sprintf("memcpy(%s + %d * %s->size, %s, %s->size);", buf, i, ti, el, ti))
			}
			return fmt.Sprintf("((%s){ .ptr = %s, .len = %d })", ct, buf, len(elems))
		}
		elemCT := e.cType(slT.Elem, false)
		elems := e.renderOrdered(ex.Args, func(i int) (string, string) { return e.renderExpr(ex.Args[i]), elemCT })
		return fmt.Sprintf("((%s){ .ptr = (%s[]){ %s }, .len = %d })", ct, elemCT, strings.Join(elems, ", "), len(elems))

	case ast.ExprArrayRepeat:
		arrT := e.checked.ExprTypes[eid]
		if arrT.ArrayLen == 0 {
			val := e.renderExpr(ex.LHS)
			e.preStmts = append(e.preStmts, fmt.Sprintf("(void)(%s);", val))
			if opaque(arrT) {
				buf := e.freshTmp("arr")
				e.preStmts = append(e.preStmts, e.opaqueStorage(arrT, buf))
				return buf
			}
			return fmt.Sprintf("((%s){ 0 })", e.cType(arrT, false))
		}
		if opaque(arrT) {
			ti := e.typeInfoExpr(arrT.Elem)
			val := e.renderExpr(ex.LHS)
			buf := e.freshTmp("arr")
			e.preStmts = append(e.preStmts, e.opaqueStorage(arrT, buf))
			var src string
			if opaque(arrT.Elem) {
				rep := e.freshTmp("rep")
				e.preStmts = append(e.preStmts, fmt.Sprintf("const void* %s = %s;", rep, val))
				src = rep
			} else {
				rep := e.freshTmp("rep")
				e.preStmts = append(e.preStmts, fmt.Sprintf("%s %s = %s;", e.cType(arrT.Elem, false), rep, val))
				src = "&" + rep
			}
			if arrT.ArrayLen == 1 {
				e.preStmts = append(e.preStmts, fmt.Sprintf("memcpy(%s, %s, %s->size);", buf, src, ti))
			} else {
				idx := e.freshTmp("i")
				e.preStmts = append(e.preStmts, fmt.Sprintf("for (size_t %s = 0; %s < %dULL; %s++) { memcpy(%s + %s * %s->size, %s, %s->size); }", idx, idx, arrT.ArrayLen, idx, buf, idx, ti, src, ti))
			}
			return buf
		}
		ct := e.cType(arrT, false)
		elemCT := e.cType(arrT.Elem, false)
		val := e.renderExpr(ex.LHS)
		if arrT.ArrayLen == 1 {
			return fmt.Sprintf("((%s){ .data = { %s } })", ct, val)
		}
		rep := e.freshTmp("rep")
		tmp := e.freshTmp("arr")
		idx := e.freshTmp("i")
		e.preStmts = append(e.preStmts,
			fmt.Sprintf("%s %s = %s;", elemCT, rep, val),
			fmt.Sprintf("%s %s;", ct, tmp),
		)
		if arrT.Elem == types.Str {
			e.preStmts = append(e.preStmts,
				fmt.Sprintf("%s.data[0] = %s;", tmp, rep),
				fmt.Sprintf("for (size_t %s = 1; %s < %d; %s++) { %s.data[%s] = aster_str_retain(%s); }", idx, idx, arrT.ArrayLen, idx, tmp, idx, rep),
			)
		} else {
			e.preStmts = append(e.preStmts,
				fmt.Sprintf("for (size_t %s = 0; %s < %d; %s++) { %s.data[%s] = %s; }", idx, idx, arrT.ArrayLen, idx, tmp, idx, rep),
			)
		}
		return tmp

	case ast.ExprField:
		if fnSig, ok := e.checked.NamedCallables[eid]; ok {
			return e.renderNamedFn(fnSig, e.checked.ExprTypes[eid]) // pkg.name used as a value
		}
		if fnSig, ok := e.checked.CFnPointers[eid]; ok {
			return e.cFnPointer(fnSig)
		}
		if bt := e.checked.ExprTypes[ex.LHS]; opaque(bt) {
			return e.fieldPlace(bt, e.renderExpr(ex.LHS), ex.Text)
		}
		return fmt.Sprintf("(%s).%s", e.renderExpr(ex.LHS), mangleField(ex.Text))

	case ast.ExprIndex:
		if sig := e.checked.BorrowIndex[eid]; sig != nil {
			return e.renderPlace(eid, sig, []ast.ExprID{ex.LHS, ex.RHS})
		}
		recvT := e.checked.ExprTypes[ex.LHS]
		if recvT == types.Str && e.file.Exprs[ex.RHS].Kind == ast.ExprRange {
			rng := e.file.Exprs[ex.RHS]
			ids := []ast.ExprID{ex.LHS, rng.LHS, rng.RHS}
			args := e.renderOrdered(ids, func(i int) (string, string) {
				if i == 0 {
					return e.renderExpr(ex.LHS), "AsterStr"
				}
				return e.renderExpr(ids[i]), e.cType(e.checked.ExprTypes[ids[i]], false)
			})
			return fmt.Sprintf("aster_str_slice(%s, (size_t)(%s), (size_t)(%s), %s)", args[0], args[1], args[2], e.panicLoc(eid))
		}
		if recvT.Kind == types.KindSlice && e.file.Exprs[ex.RHS].Kind == ast.ExprRange {
			rng := e.file.Exprs[ex.RHS]
			ids := []ast.ExprID{ex.LHS, rng.LHS, rng.RHS}
			sliceCT := e.cType(recvT, false)
			args := e.renderOrdered(ids, func(i int) (string, string) {
				if i == 0 {
					return e.renderExpr(ex.LHS), sliceCT
				}
				return e.renderExpr(ids[i]), e.cType(e.checked.ExprTypes[ids[i]], false)
			})
			slTmp := e.freshTmp("sl")
			loTmp := e.freshTmp("lo")
			hiTmp := e.freshTmp("hi")
			lenTmp := e.freshTmp("len")
			e.preStmts = append(e.preStmts,
				fmt.Sprintf("%s %s = %s;", sliceCT, slTmp, args[0]),
				fmt.Sprintf("size_t %s = (size_t)(%s);", loTmp, args[1]),
				fmt.Sprintf("size_t %s = (size_t)(%s);", hiTmp, args[2]),
				fmt.Sprintf("size_t %s = aster_slice_range_check(%s, %s, %s.len, %s);", lenTmp, loTmp, hiTmp, slTmp, e.panicLoc(eid)),
			)
			ptrExpr := fmt.Sprintf("(%s == 0 ? %s.ptr : %s.ptr + %s)", loTmp, slTmp, slTmp, loTmp)
			if opaque(recvT.Elem) {
				ptrExpr = fmt.Sprintf("(%s == 0 ? %s.ptr : (void*)((char*)%s.ptr + %s * %s->size))", loTmp, slTmp, slTmp, loTmp, e.typeInfoExpr(recvT.Elem))
			}
			return fmt.Sprintf("((%s){ .ptr = %s, .len = %s })", sliceCT, ptrExpr, lenTmp)
		}
		if recvT.Kind == types.KindArray && e.file.Exprs[ex.RHS].Kind == ast.ExprRange {
			rng := e.file.Exprs[ex.RHS]
			sliceCT := e.cType(e.checked.ExprTypes[eid], false)
			recvStr := e.renderExpr(ex.LHS)
			loStr := e.renderExpr(rng.LHS)
			hiStr := e.renderExpr(rng.RHS)
			loTmp := e.freshTmp("lo")
			hiTmp := e.freshTmp("hi")
			lenTmp := e.freshTmp("len")
			if recvT.ArrayLen == 0 {
				e.preStmts = append(e.preStmts,
					fmt.Sprintf("(void)(%s);", recvStr),
					fmt.Sprintf("size_t %s = (size_t)(%s);", loTmp, loStr),
					fmt.Sprintf("size_t %s = (size_t)(%s);", hiTmp, hiStr),
					fmt.Sprintf("size_t %s = aster_slice_range_check(%s, %s, 0, %s);", lenTmp, loTmp, hiTmp, e.panicLoc(eid)),
				)
				return fmt.Sprintf("((%s){ .ptr = NULL, .len = %s })", sliceCT, lenTmp)
			}
			if opaque(recvT) {
				arrTmp := e.freshTmp("arr")
				e.preStmts = append(e.preStmts,
					fmt.Sprintf("void* %s = %s;", arrTmp, recvStr),
					fmt.Sprintf("size_t %s = (size_t)(%s);", loTmp, loStr),
					fmt.Sprintf("size_t %s = (size_t)(%s);", hiTmp, hiStr),
					fmt.Sprintf("size_t %s = aster_slice_range_check(%s, %s, %dULL, %s);", lenTmp, loTmp, hiTmp, recvT.ArrayLen, e.panicLoc(eid)),
				)
				ptrExpr := fmt.Sprintf("(%s == 0 ? %s : (void*)((char*)%s + %s * %s->size))", loTmp, arrTmp, arrTmp, loTmp, e.typeInfoExpr(recvT.Elem))
				return fmt.Sprintf("((%s){ .ptr = %s, .len = %s })", sliceCT, ptrExpr, lenTmp)
			}
			arrPtr := e.addressOf(ex.LHS, recvT, recvStr)
			arrTmp := e.freshTmp("arr")
			e.preStmts = append(e.preStmts,
				fmt.Sprintf("%s* %s = (%s*)(%s);", e.cType(recvT, false), arrTmp, e.cType(recvT, false), arrPtr),
				fmt.Sprintf("size_t %s = (size_t)(%s);", loTmp, loStr),
				fmt.Sprintf("size_t %s = (size_t)(%s);", hiTmp, hiStr),
				fmt.Sprintf("size_t %s = aster_slice_range_check(%s, %s, %dULL, %s);", lenTmp, loTmp, hiTmp, recvT.ArrayLen, e.panicLoc(eid)),
			)
			ptrExpr := fmt.Sprintf("(%s == 0 ? %s->data : %s->data + %s)", loTmp, arrTmp, arrTmp, loTmp)
			return fmt.Sprintf("((%s){ .ptr = %s, .len = %s })", sliceCT, ptrExpr, lenTmp)
		}
		recvStr := e.renderExpr(ex.LHS)
		if recvT.Kind == types.KindArray {
			idxStr := e.renderExpr(ex.RHS)
			if recvT.ArrayLen == 0 {
				checked := fmt.Sprintf("aster_bounds_check((size_t)(%s), 0, %s)", idxStr, e.panicLoc(eid))
				// The check always panics. Dereference outside the comma expression
				// so the result is still an lvalue for assignments and inout.
				ptr := fmt.Sprintf("((void)(%s), (void)%s, (void*)NULL)", recvStr, checked)
				if opaque(recvT.Elem) {
					return ptr
				}
				return fmt.Sprintf("(*(%s*)%s)", e.cType(recvT.Elem, false), ptr)
			}
			checked := fmt.Sprintf("aster_bounds_check((size_t)(%s), %dULL, %s)", idxStr, recvT.ArrayLen, e.panicLoc(eid))
			if opaque(recvT) {
				ptr := fmt.Sprintf("((void*)((char*)(%s) + %s * %s->size))", recvStr, checked, e.typeInfoExpr(recvT.Elem))
				if opaque(recvT.Elem) {
					return ptr
				}
				return fmt.Sprintf("(*(%s*)%s)", e.cType(recvT.Elem, false), ptr)
			}
			if !e.isPlace(ex.LHS) {
				tmp := e.freshTmp("recv")
				e.preStmts = append(e.preStmts, fmt.Sprintf("%s %s = %s;", e.cType(recvT, false), tmp, recvStr))
				recvStr = tmp
			}
			return fmt.Sprintf("((%s).data[%s])", recvStr, checked)
		}
		if recvT == types.Str {
			// The text can be in the str itself, so this reads it where it is.
			ptr := e.addressOf(ex.LHS, recvT, recvStr)
			if e.file.Exprs[ex.LHS].Kind != ast.ExprIdent {
				tmp := e.freshTmp("recv")
				e.preStmts = append(e.preStmts, fmt.Sprintf("const AsterStr* %s = %s;", tmp, ptr))
				ptr = tmp
			}
			return fmt.Sprintf("aster_str_at(%s, (size_t)(%s), %s)", ptr, e.renderExpr(ex.RHS), e.panicLoc(eid))
		}
		if e.file.Exprs[ex.LHS].Kind != ast.ExprIdent {
			// recvStr is used twice below, so evaluate anything but a variable once, here.
			tmp := e.freshTmp("recv")
			e.preStmts = append(e.preStmts, fmt.Sprintf("%s %s = %s;", e.cType(recvT, false), tmp, recvStr))
			recvStr = tmp
		}
		checked := fmt.Sprintf("aster_bounds_check((size_t)(%s), (%s).len, %s)", e.renderExpr(ex.RHS), recvStr, e.panicLoc(eid))
		if recvT.Kind == types.KindSlice && opaque(recvT.Elem) {
			// Element of a generic slice: a pointer to the element, like every other T value.
			return fmt.Sprintf("((void*)((char*)(%s).ptr + %s * %s->size))",
				recvStr, checked, e.typeInfoExpr(recvT.Elem))
		}
		return fmt.Sprintf("((%s).ptr[%s])", recvStr, checked)

	case ast.ExprTry:
		return e.renderTry(eid, ex)

	case ast.ExprCast:
		dstT := e.checked.ExprTypes[eid]
		if srcT := e.checked.ExprTypes[ex.LHS]; srcT.Kind == types.KindEnum {
			if opaque(srcT) {
				return fmt.Sprintf("((%s)*(const uint32_t*)(%s))", e.cType(dstT, false), e.renderExpr(ex.LHS))
			}
			return fmt.Sprintf("((%s)(%s).tag)", e.cType(dstT, false), e.renderExpr(ex.LHS))
		}
		if dstT.IsInt() && e.checked.ExprTypes[ex.LHS].IsFloat() {
			return fmt.Sprintf("aster_f2i_%s(%s)", dstT.Name, e.renderExpr(ex.LHS))
		}
		return fmt.Sprintf("((%s)(%s))", e.cType(dstT, false), e.renderExpr(ex.LHS))

	case ast.ExprUnary:
		op := ex.Op.String()
		switch {
		case ex.Op == lexer.Minus && e.file.Exprs[ex.LHS].Kind == ast.ExprIntLit:
			return e.renderNumber(ex.LHS, true)
		case ex.Op == lexer.Caret:
			op = "~"
		case ex.Op == lexer.Minus && e.checked.ExprTypes[eid].IsInt():
			return e.renderArith(lexer.Minus, e.checked.ExprTypes[eid], "0", e.renderExpr(ex.LHS), ex.LHS)
		}
		return e.narrow(e.checked.ExprTypes[eid], fmt.Sprintf("(%s%s)", op, e.renderExpr(ex.LHS)))

	case ast.ExprBinary:
		if tmRef, ok := e.checked.TraitMethodCalls[eid]; ok {
			wName := witnessName(tmRef.TypeParam, tmRef.Trait)
			ids := []ast.ExprID{ex.LHS, ex.RHS}
			args := append([]string{wName}, e.renderOrdered(ids, func(i int) (string, string) {
				return e.renderExpr(ids[i]), "void*"
			})...)
			call := fmt.Sprintf("%s->m_%s(%s)", wName, tmRef.Method.Name, strings.Join(args, ", "))
			return comparison(ex.Op, call)
		}
		if mSig, ok := e.checked.MethodCalls[eid]; ok {
			ids := []ast.ExprID{ex.LHS, ex.RHS}
			var call string
			if e.callsGeneric(mSig) {
				call = e.genericCall(mSig.Generic, mSig.TypeArgs, ids)
			} else {
				args := e.renderOrdered(ids, func(i int) (string, string) {
					p := sigParam(mSig, i)
					return e.renderCallArg(ids[i], p, false), e.cParamType(p, false)
				})
				call = fmt.Sprintf("%s(%s)", e.fnCSymbol(mSig), strings.Join(args, ", "))
			}
			return comparison(ex.Op, call)
		}
		op := ex.Op.String()
		if op != "&&" && op != "||" {
			ids := []ast.ExprID{ex.LHS, ex.RHS}
			parts := e.renderOrdered(ids, func(i int) (string, string) {
				return e.renderExpr(ids[i]), e.cType(e.checked.ExprTypes[ids[i]], false)
			})
			return e.renderArith(ex.Op, e.checked.ExprTypes[eid], parts[0], parts[1], ex.RHS)
		}
		lhs := e.renderExpr(ex.LHS)
		mark := len(e.preStmts)
		rhs := e.renderExpr(ex.RHS)
		if len(e.preStmts) > mark {
			// The right side needs statements of its own; run them only if the left side does not decide.
			rhsStmts := append([]string(nil), e.preStmts[mark:]...)
			tmp := e.freshTmp("cond")
			test := tmp
			if op == "||" {
				test = "!" + tmp
			}
			e.preStmts = append(e.preStmts[:mark], fmt.Sprintf("bool %s = %s;", tmp, lhs), fmt.Sprintf("if (%s) {", test))
			e.preStmts = append(e.preStmts, rhsStmts...)
			e.preStmts = append(e.preStmts, fmt.Sprintf("%s = %s;", tmp, rhs))
			for _, op := range e.drops.LazyDrops[eid] {
				e.preStmts = append(e.preStmts, e.dropCallStmt(op))
			}
			e.preStmts = append(e.preStmts, "}")
			return tmp
		}
		return fmt.Sprintf("(%s %s %s)", lhs, op, rhs)

	case ast.ExprLambda:
		return e.renderLambda(eid, ex)

	case ast.ExprCall:
		call := e.renderCall(eid, ex, consumed)
		drops := e.drops.CallDrops[eid]
		if len(drops) == 0 {
			return call
		}
		// The environments of closures lent to this call end with it.
		out := "(void)0"
		if t := e.checked.ExprTypes[eid]; e.isVoidCall(eid) {
			if strings.Contains(call, "(") {
				e.preStmts = append(e.preStmts, call+";")
			} else {
				e.preStmts = append(e.preStmts, "(void)("+call+");")
			}
		} else if e.checked.PlaceCall(eid) != nil && !opaque(t) {
			at := e.freshTmp("at")
			e.preStmts = append(e.preStmts, fmt.Sprintf("%s* %s = &%s;", e.cType(t, false), at, call))
			out = "(*" + at + ")"
		} else {
			out = e.freshTmp("out")
			e.preStmts = append(e.preStmts, fmt.Sprintf("%s %s = %s;", e.valCType(t), out, call))
		}
		for _, op := range drops {
			e.preStmts = append(e.preStmts, e.dropCallStmt(op))
		}
		return out
	}
	return "0"
}

// comparison is the value of a comparison operator, from the call of Eq.eq or Ord.cmp that it stands for.
func comparison(op lexer.Kind, call string) string {
	switch op {
	case lexer.NotEq:
		return fmt.Sprintf("(!(%s))", call)
	case lexer.Lt, lexer.LtEq, lexer.Gt, lexer.GtEq:
		return fmt.Sprintf("(%s %s 0)", call, op)
	}
	return call
}

// renderPlace renders the place that accessor sig gives for args, self first: what the pointer it returns points at. A
// place of opaque type is that pointer.
func (e *Emitter) renderPlace(eid ast.ExprID, sig *types.FnSig, args []ast.ExprID) string {
	var p string
	if e.callsGeneric(sig) {
		p = e.genericCall(sig.Generic, sig.TypeArgs, args, e.panicLoc(eid))
	} else {
		parts := e.renderOrdered(args, func(i int) (string, string) {
			p := sigParam(sig, i)
			return e.renderCallArg(args[i], p, false), e.cParamType(p, false)
		})
		p = fmt.Sprintf("%s(%s, %s)", e.fnCSymbol(sig), strings.Join(parts, ", "), e.panicLoc(eid))
	}
	if opaque(sig.PlaceType) {
		return p
	}
	return fmt.Sprintf("(*(%s*)%s)", e.cType(sig.PlaceType, false), p)
}

// renderIntMethod renders a.wrapping_add(b) and the like, whose result wraps, and a.checked_add(b), which gives None if
// the result does not fit.
func (e *Emitter) renderIntMethod(eid, a, b ast.ExprID, method string) string {
	t := e.checked.ExprTypes[a]
	ct := e.cType(t, false)
	v := e.renderOrdered([]ast.ExprID{a, b}, func(i int) (string, string) { return e.renderExpr([]ast.ExprID{a, b}[i]), ct })
	kind, op, _ := strings.Cut(method, "_")
	if kind == "wrapping" {
		// Computed without a sign, since C makes u16 * u16 an int, which can overflow.
		return fmt.Sprintf("((%s)((uint64_t)%s %s (uint64_t)%s))", ct, v[0], map[string]string{"add": "+", "sub": "-", "mul": "*"}[op], v[1])
	}
	x, y, r, bad, oct := e.freshTmp("x"), e.freshTmp("y"), e.freshTmp("r"), e.freshTmp("bad"), e.cType(e.checked.ExprTypes[eid], false)
	e.preStmts = append(e.preStmts, fmt.Sprintf("%s %s = %s, %s = %s, %s; bool %s = ASTER_OVERFLOWS_%s(%s, %s, %s, &%s);",
		ct, x, v[0], y, v[1], r, bad, op, ct, x, y, r))
	return fmt.Sprintf("(%s ? (%s){ .tag = 1 } : (%s){ .tag = 0, .%s = %s })", bad, oct, oct, mangleField("Some"), r)
}

// renderTodo renders todo(), which never returns. C still needs a value where one is expected: a variable that is never
// read, since the panic comes before it.
func (e *Emitter) renderTodo(eid ast.ExprID, ex ast.Expr) string {
	msg := `aster_str_lit("", 0)`
	if len(ex.Args) == 1 {
		msg = e.renderExpr(ex.Args[0])
	}
	call := fmt.Sprintf("aster_todo(%s, %s)", msg, e.lineOf(eid))
	t := e.checked.ExprTypes[eid]
	if t == types.Unit {
		return call
	}
	tmp := e.freshTmp("todo")
	decl := fmt.Sprintf("%s %s;", e.valCType(t), tmp)
	if opaque(t) {
		decl = e.opaqueStorage(t, tmp)
	}
	e.preStmts = append(e.preStmts, call+";", decl)
	return tmp
}

func (e *Emitter) renderCall(eid ast.ExprID, ex ast.Expr, consumed bool) string {
	callee := e.file.Exprs[ex.LHS]
	if sig := e.checked.PlaceCall(eid); sig != nil {
		return e.renderPlace(eid, sig, append([]ast.ExprID{callee.LHS}, ex.Args...))
	}
	if ct, ok := e.checked.CallableCalls[eid]; ok {
		return e.renderClosureCall(ex, ct)
	}
	if ft, ok := e.checked.CFnCalls[eid]; ok {
		ids := append([]ast.ExprID{ex.LHS}, ex.Args...)
		parts := e.renderOrdered(ids, func(i int) (string, string) {
			if i == 0 {
				return e.renderExpr(ex.LHS), e.cType(ft, false)
			}
			return e.renderCallArg(ids[i], ft.FnParams[i-1], false), e.cParamType(ft.FnParams[i-1], false)
		})
		return fmt.Sprintf("(%s)(%s)", parts[0], strings.Join(parts[1:], ", "))
	}
	if callee.Kind == ast.ExprIdent && callee.Text == "panic" {
		argStr := e.renderExpr(ex.Args[0])
		if e.curFn != nil && e.curFn.Panics && !e.curFn.Borrow {
			return fmt.Sprintf("aster_panic_in(%s, _file, _line, %s)", argStr, e.lineOf(eid))
		}
		return fmt.Sprintf("aster_panic_str(%s, %s)", argStr, e.panicLoc(eid))
	}
	if e.checked.BuiltinMethods[eid] == "todo" {
		return e.renderTodo(eid, ex)
	}
	if method, ok := strings.CutPrefix(e.checked.BuiltinMethods[eid], "int."); ok {
		return e.renderIntMethod(eid, callee.LHS, ex.Args[0], method)
	}
	if method, ok := e.checked.BuiltinMethods[eid]; ok && method == "len" {
		if rt := e.checked.ExprTypes[callee.LHS]; rt == types.Str {
			return fmt.Sprintf("ASTER_STR_LEN(%s)", e.renderExpr(callee.LHS))
		} else if rt.Kind == types.KindArray {
			return fmt.Sprintf("((void)(%s), (size_t)%dULL)", e.renderExpr(callee.LHS), rt.ArrayLen)
		}
		return fmt.Sprintf("(%s).len", e.renderExpr(callee.LHS))
	} else if ok && method == "array.as_slice" {
		arrT := e.checked.ExprTypes[callee.LHS]
		slCT := e.cType(e.checked.ExprTypes[eid], false)
		recvStr := e.renderExpr(callee.LHS)
		if arrT.ArrayLen == 0 {
			return fmt.Sprintf("((void)(%s), (%s){ .ptr = NULL, .len = 0 })", recvStr, slCT)
		}
		if opaque(arrT) {
			return fmt.Sprintf("((%s){ .ptr = %s, .len = %dULL })", slCT, recvStr, arrT.ArrayLen)
		}
		ptr := e.addressOf(callee.LHS, arrT, recvStr)
		return fmt.Sprintf("((%s){ .ptr = ((%s*)(%s))->data, .len = %dULL })", slCT, e.cType(arrT, false), ptr, arrT.ArrayLen)
	} else if ok && method == "slice.as_ptr" {
		return fmt.Sprintf("(%s).ptr", e.renderExpr(callee.LHS))
	} else if ok {
		return e.renderPtrOp(eid, ex, callee, method, consumed)
	}
	if tmRef, ok := e.checked.TraitMethodCalls[eid]; ok {
		wName := witnessName(tmRef.TypeParam, tmRef.Trait)
		args := []string{wName}
		retTmp := ""
		if witnessOpaque(tmRef.Method.Return) {
			retTmp = e.freshTmp("tm")
			e.preStmts = append(e.preStmts, e.opaqueStorage(e.checked.ExprTypes[eid], retTmp))
			args = append(args, retTmp)
		}
		var ids []ast.ExprID
		if tmRef.Method.HasSelf() {
			ids = append([]ast.ExprID{callee.LHS}, ex.Args...)
		} else {
			ids = ex.Args
		}
		args = append(args, e.renderOrdered(ids, func(i int) (string, string) {
			p := tmRef.Method.Params[i]
			if witnessOpaque(p.Type) {
				return e.renderExpr(ids[i]), "void*"
			}
			if p.Type.Kind == types.KindSlice && types.ContainsSelf(p.Type) {
				argP := types.ParamInfo{Mode: p.Mode, Type: e.checked.ExprTypes[ids[i]]}
				return e.renderCallArg(ids[i], argP, false), e.cParamType(argP, false)
			}
			return e.renderCallArg(ids[i], p, false), e.cParamType(p, false)
		})...)
		call := fmt.Sprintf("%s->m_%s(%s)", wName, tmRef.Method.Name, strings.Join(args, ", "))
		if retTmp != "" {
			e.preStmts = append(e.preStmts, call+";")
			return retTmp
		}
		return call
	}
	if mSig, ok := e.checked.MethodCalls[eid]; ok && e.checked.GenericCalls[eid] != nil {
		g := mSig // a method with type parameters of its own: called with all of them, its type's first
		if mSig.Generic != nil {
			g = mSig.Generic
		}
		return e.genericCall(g, e.checked.GenericCalls[eid], append([]ast.ExprID{callee.LHS}, ex.Args...), e.callLine(g, eid)...)
	}
	if mSig, ok := e.checked.MethodCalls[eid]; ok && e.callsGeneric(mSig) {
		return e.genericCall(mSig.Generic, mSig.TypeArgs, append([]ast.ExprID{callee.LHS}, ex.Args...), e.callLine(mSig, eid)...)
	}
	if mSig, ok := e.checked.MethodCalls[eid]; ok {
		ids := append([]ast.ExprID{callee.LHS}, ex.Args...)
		args := e.renderOrdered(ids, func(i int) (string, string) {
			p := sigParam(mSig, i)
			return e.renderCallArg(ids[i], p, false), e.cParamType(p, false)
		})
		return fmt.Sprintf("%s(%s)", e.fnCSymbol(mSig), strings.Join(append(args, e.callLine(mSig, eid)...), ", "))
	}
	sig := e.checked.PkgFnCalls[eid]
	if sig == nil {
		sig = e.checked.Fns[callee.Text]
	}
	if targs, isGen := e.checked.GenericCalls[eid]; isGen {
		return e.genericCall(sig, targs, ex.Args, e.callLine(sig, eid)...)
	}
	if e.callsGeneric(sig) {
		return e.genericCall(sig.Generic, sig.TypeArgs, ex.Args, e.callLine(sig, eid)...) // a static method, such as Vec<T>.new()
	}
	ext := isForeign(sig)
	args := e.renderOrdered(ex.Args, func(i int) (string, string) {
		return e.renderCallArg(ex.Args[i], sig.Params[i], ext), e.cParamType(sig.Params[i], ext)
	})
	return fmt.Sprintf("%s(%s)", e.fnCSymbol(sig), strings.Join(append(args, e.callLine(sig, eid)...), ", "))
}
