package codegen

import (
	"fmt"
	"strings"

	"aster-lang/internal/ast"
	"aster-lang/internal/types"
)

// Closures lower to a static C function taking an environment pointer first, plus an environment
// struct holding one pointer per captured variable. The closure value is an AsterClosure
// { fn, env } (see runtime.h); the environment lives on the stack of the function that creates the
// closure, which is sound because closures cannot escape the call they are passed to.

// How the body of the closure being emitted reaches its captures (Emitter.lamMode).
const (
	lamScoped = iota // through pointers in its environment, or not in a closure at all
	lamOwned         // values in its environment, kept for the next call
	lamOnce          // locals the body moved them into
)

func (e *Emitter) renderClosureCall(ex ast.Expr, ct *types.Type) string {
	ptypes := []string{"void*"}
	retTmp := ""
	if opaque(ct.FnReturn) {
		// The result is written to storage the caller provides, as for a generic function.
		retTmp = e.freshTmp("cret")
		e.preStmts = append(e.preStmts, e.opaqueStorage(ct.FnReturn, retTmp))
		ptypes = append(ptypes, "void*")
	}
	first := len(ptypes) // where the parameters' C types start
	for _, p := range ct.FnParams {
		ptypes = append(ptypes, e.cParamType(p, false))
	}
	all := append([]ast.ExprID{ex.LHS}, ex.Args...)
	rendered := e.renderOrdered(all, func(i int) (string, string) {
		if i == 0 {
			return e.renderExpr(ex.LHS), e.cType(ct, false)
		}
		p, a := ct.FnParams[i-1], ex.Args[i-1]
		if opaque(p.Type) {
			return e.renderGenericValueArg(a, p), ptypes[first+i-1]
		} else if p.Type.Kind == types.KindSlice && types.ContainsTypeParam(p.Type) {
			return e.renderGenericSliceArg(a, p), ptypes[first+i-1]
		}
		return e.renderCallArg(a, p, false), ptypes[first+i-1]
	})
	fnVar := rendered[0]
	// Avoid evaluating a non-variable callee twice when reading both .env and .fn.
	if e.file.Exprs[ex.LHS].Kind != ast.ExprIdent && e.drops.Temps[ex.LHS] == "" && !strings.HasPrefix(fnVar, "_op") {
		tmp := e.freshTmp("cl")
		e.preStmts = append(e.preStmts, fmt.Sprintf("%s %s = %s;", e.cType(ct, false), tmp, fnVar))
		fnVar = tmp
	}
	args := []string{fmt.Sprintf("(%s).env", fnVar)}
	if retTmp != "" {
		args = append(args, retTmp)
	}
	args = append(args, rendered[1:]...)
	if retTmp != "" {
		e.preStmts = append(e.preStmts, fmt.Sprintf("((void (*)(%s))(%s).fn)(%s);", strings.Join(ptypes, ", "), fnVar, strings.Join(args, ", ")))
		return retTmp
	}
	return fmt.Sprintf("((%s (*)(%s))(%s).fn)(%s)", e.cType(ct.FnReturn, false), strings.Join(ptypes, ", "), fnVar, strings.Join(args, ", "))
}

// captureRef renders the variable a capture refers to, as seen from the code that creates the closure.
func (e *Emitter) captureRef(cp *types.Capture) string {
	switch {
	case cp.FromOuterCapture && e.lamMode == lamOwned:
		return fmt.Sprintf("(_env->%s)", MangleLocal(cp.Name))
	case cp.FromOuterCapture && e.lamMode == lamOnce:
		return MangleLocal(cp.Name)
	case cp.FromOuterCapture:
		return fmt.Sprintf("(*_env->%s)", MangleLocal(cp.Name))
	case e.ptrParams[cp.Name]:
		return fmt.Sprintf("(*%s)", MangleLocal(cp.Name))
	default:
		return MangleLocal(cp.Name)
	}
}

// captureAddr renders a pointer to the storage of a captured variable, for the environment.
func (e *Emitter) captureAddr(cp *types.Capture) string {
	if opaque(cp.Type) {
		// An opaque value is already represented as a pointer to its storage.
		if cp.FromOuterCapture {
			return fmt.Sprintf("_env->%s", MangleLocal(cp.Name))
		}
		return fmt.Sprintf("(void*)%s", MangleLocal(cp.Name))
	}
	return "&(" + e.captureRef(cp) + ")"
}

func (e *Emitter) renderLambda(eid ast.ExprID, ex ast.Expr) string {
	info := e.checked.Lambdas[eid]
	if info == nil {
		return "((AsterClosure){ 0 })"
	}
	if info.Owned {
		return e.renderOwnedLambda(eid, ex, info)
	}
	id := e.lamID
	e.lamID++
	fnName := fmt.Sprintf("aster_lam_%s_%d", SanitizePkgName(e.pkgName), id)
	envType := "struct " + fnName + "_env"
	ret := info.Type.FnReturn

	// Emit the lifted function into its own buffer, with the enclosing function's state set aside.
	savedSB, savedIndent, savedFn, savedPtr, savedPre, savedLine, savedMode, savedRetOut := e.sb, e.indent, e.curFn, e.ptrParams, e.preStmts, e.lastLine, e.lamMode, e.lamRetOut
	e.lamRetOut = false
	e.sb = &strings.Builder{}
	e.indent, e.preStmts, e.lastLine, e.lamMode = 0, nil, 0, lamScoped
	e.curFn = &types.FnSig{Name: "<closure>", Params: info.Params, Return: ret}
	e.ptrParams = make(map[string]bool)
	for _, p := range info.Params {
		if e.paramIsPtr(p, false) {
			e.ptrParams[p.Name] = true
		}
	}

	hasEnv := len(info.Captures) > 0 || len(e.tparams) > 0
	if hasEnv {
		e.line("%s {", envType)
		e.indent++
		for _, cp := range info.Captures {
			if opaque(cp.Type) {
				e.line("void* %s;", MangleLocal(cp.Name))
			} else {
				e.line("%s* %s;", e.cType(cp.Type, false), MangleLocal(cp.Name))
			}
		}
		// A closure inside a generic function needs the function's type information.
		for _, tp := range e.tparams {
			for _, h := range e.hiddenParams(tp) {
				e.line("%s;", h.decl)
			}
		}
		e.indent--
		e.line("};")
	}
	// The C signature follows the callee's declared borrow fn type, which for a generic callee mentions
	// type parameters (values of those types travel as void*). A concrete parameter type is
	// converted from that form on entry.
	abi := info.Type
	if info.ABI != nil {
		abi = info.ABI
	}
	params := []string{"void* _envp"}
	retOut := opaque(abi.FnReturn) // the convention returns a type parameter: through out_ret
	if retOut {
		params = append(params, "void* out_ret")
	}
	var prologue []string
	for i, p := range info.Params {
		ap := abi.FnParams[i]
		if opaque(ap.Type) && !opaque(p.Type) {
			g := fmt.Sprintf("_g%d", i)
			params = append(params, fmt.Sprintf("%s %s", e.cParamType(ap, false), g))
			ct := e.cType(p.Type, false)
			name := MangleLocal(p.Name)
			switch {
			case p.Mode == ast.ModeInout:
				prologue = append(prologue, fmt.Sprintf("%s* %s = (%s*)%s;", ct, name, ct, g))
			case p.Mode == ast.ModeSink:
				prologue = append(prologue, fmt.Sprintf("%s %s = *(%s*)%s;", ct, name, ct, g))
			case passByValue(p.Type):
				prologue = append(prologue, fmt.Sprintf("%s %s = *(const %s*)%s;", ct, name, ct, g))
			default:
				prologue = append(prologue, fmt.Sprintf("const %s* %s = (const %s*)%s;", ct, name, ct, g))
			}
		} else if ap.Type.Kind == types.KindSlice && types.ContainsTypeParam(ap.Type) && !types.ContainsTypeParam(p.Type) {
			g := fmt.Sprintf("_g%d", i)
			params = append(params, fmt.Sprintf("%s %s", e.cParamType(ap, false), g))
			ct := e.cType(p.Type, false)
			if p.Mode == ast.ModeInout {
				// The same layout with a typed pointer: changes to its elements reach the caller's slice.
				prologue = append(prologue, fmt.Sprintf("%s* %s = (%s*)%s;", ct, MangleLocal(p.Name), ct, g))
			} else {
				prologue = append(prologue, fmt.Sprintf("%s %s = { .ptr = %s.ptr, .len = %s.len };", ct, MangleLocal(p.Name), g, g))
			}
		} else {
			params = append(params, fmt.Sprintf("%s %s", e.cParamType(p, false), MangleLocal(p.Name)))
		}
	}
	cret := e.cType(ret, false)
	if retOut {
		cret = "void"
	}
	e.line("static %s %s(%s) {", cret, fnName, strings.Join(params, ", "))
	e.indent++
	if hasEnv {
		e.line("%s* _env = (%s*)_envp;", envType, envType)
		e.unpackHidden()
	} else {
		e.line("(void)_envp;")
	}
	for _, l := range prologue {
		e.line("%s", l)
	}
	e.lamRetOut = retOut && !opaque(ret)
	e.indent--
	e.withDescriptors(e.sb.Len(), func() {
		e.indent++
		if ex.IsBlock {
			for _, child := range e.file.Stmts[ex.Body].Stmts {
				e.emitStmt(child)
			}
			e.emitDropOps(e.drops.BlockExits[ex.Body])
			e.emitDropOps(e.drops.LambdaDrops[eid])
		} else {
			val := e.renderExpr(ex.RHS)
			e.flushPreStmts()
			if ret == types.Void {
				e.line("(void)(%s);", val)
				e.emitDropOps(e.drops.LambdaDrops[eid])
			} else if retOut && opaque(ret) {
				e.line("memcpy(out_ret, %s, %s->size);", val, e.typeInfoExpr(ret))
				e.emitDropOps(e.drops.LambdaDrops[eid])
			} else if retOut {
				e.line("*(%s*)out_ret = %s;", e.cType(ret, false), val)
				e.emitDropOps(e.drops.LambdaDrops[eid])
			} else if drops := e.drops.LambdaDrops[eid]; len(drops) > 0 {
				tmp := e.freshTmp("ret")
				e.line("%s %s = %s;", e.cType(ret, false), tmp, val)
				e.emitDropOps(drops)
				e.line("return %s;", tmp)
			} else {
				e.line("return %s;", val)
			}
		}
		e.indent--
	})
	e.line("}")
	e.line("")
	text := e.sb.String()
	e.sb, e.indent, e.curFn, e.ptrParams, e.preStmts, e.lastLine, e.lamMode, e.lamRetOut = savedSB, savedIndent, savedFn, savedPtr, savedPre, savedLine, savedMode, savedRetOut
	e.lifted.WriteString(text)

	// At the creation site: a stack environment pointing at the captured variables.
	envPtr := "NULL"
	if hasEnv {
		envVar := e.freshTmp("env")
		var inits []string
		for _, cp := range info.Captures {
			inits = append(inits, e.captureAddr(cp))
		}
		for _, tp := range e.tparams {
			for _, h := range e.hiddenParams(tp) {
				inits = append(inits, h.name)
			}
		}
		e.preStmts = append(e.preStmts, fmt.Sprintf("%s %s = { %s };", envType, envVar, strings.Join(inits, ", ")))
		envPtr = "&" + envVar
	}
	return fmt.Sprintf("((AsterClosure){ (void (*)(void))%s, %s })", fnName, envPtr)
}

// renderFnAsClosure wraps a plain function in a closure value: a lifted thunk that ignores its
// environment and forwards its arguments, which already follow the closure calling convention.
func (e *Emitter) renderFnAsClosure(sig *types.FnSig) string {
	id := e.lamID
	e.lamID++
	name := fmt.Sprintf("aster_fnclo_%s_%d", SanitizePkgName(e.pkgName), id)
	params := []string{"void* _envp"}
	var args []string
	for i, p := range sig.Params {
		params = append(params, fmt.Sprintf("%s a%d", e.cParamType(p, false), i))
		args = append(args, fmt.Sprintf("a%d", i))
	}
	call := fmt.Sprintf("%s(%s)", e.fnCSymbol(sig), strings.Join(args, ", "))
	if sig.Return != types.Void {
		call = "return " + call
	}
	fmt.Fprintf(&e.lifted, "static %s %s(%s) {\n    (void)_envp;\n    %s;\n}\n\n", e.cType(sig.Return, false), name, strings.Join(params, ", "), call)
	return fmt.Sprintf("((AsterClosure){ (void (*)(void))%s, NULL })", name)
}

// renderOwnedLambda lowers a closure that owns its captures (an owned fn or once fn) to an AsterOwnedClosure: a lifted
// function, a heap environment holding the captured values, and a function that drops them and frees it. The
// environment is filled where the closure is created, moving or copying each variable of the capture list. A value of a
// type known only through a descriptor follows the environment in the same block, which points at it. Inside a generic
// function the environment also holds the function's descriptors and witness tables, kept for good (aster_type_keep),
// since the closure may outlive the call that they were built for.
func (e *Emitter) renderOwnedLambda(eid ast.ExprID, ex ast.Expr, info *types.LambdaInfo) string {
	id := e.lamID
	e.lamID++
	fnName := fmt.Sprintf("aster_lam_%s_%d", SanitizePkgName(e.pkgName), id)
	envType := "struct " + fnName + "_env"
	ret := info.Type.FnReturn
	once := info.Type.Once
	hasEnv := len(info.List) > 0 || len(e.tparams) > 0

	savedSB, savedIndent, savedFn, savedPtr, savedPre, savedLine, savedMode, savedRetOut := e.sb, e.indent, e.curFn, e.ptrParams, e.preStmts, e.lastLine, e.lamMode, e.lamRetOut
	e.lamRetOut = false
	e.sb = &strings.Builder{}
	e.indent, e.preStmts, e.lastLine = 0, nil, 0
	e.lamMode = lamOwned
	if once {
		e.lamMode = lamOnce
	}
	e.curFn = &types.FnSig{Name: "<closure>", Params: info.Params, Return: ret}
	e.ptrParams = make(map[string]bool)
	abi := info.Type
	if info.ABI != nil {
		abi = info.ABI
	}
	retOut := opaque(abi.FnReturn)
	params := []string{"void* _envp"}
	if retOut {
		params = append(params, "void* out_ret")
	}
	var prologue []string
	for i, p := range info.Params {
		if e.paramIsPtr(p, false) {
			e.ptrParams[p.Name] = true
		}
		ap := abi.FnParams[i]
		if opaque(ap.Type) && !opaque(p.Type) {
			g := fmt.Sprintf("_g%d", i)
			params = append(params, fmt.Sprintf("%s %s", e.cParamType(ap, false), g))
			ct := e.cType(p.Type, false)
			name := MangleLocal(p.Name)
			switch {
			case p.Mode == ast.ModeInout:
				prologue = append(prologue, fmt.Sprintf("%s* %s = (%s*)%s;", ct, name, ct, g))
			case p.Mode == ast.ModeSink:
				prologue = append(prologue, fmt.Sprintf("%s %s = *(%s*)%s;", ct, name, ct, g))
			case passByValue(p.Type):
				prologue = append(prologue, fmt.Sprintf("%s %s = *(const %s*)%s;", ct, name, ct, g))
			default:
				prologue = append(prologue, fmt.Sprintf("const %s* %s = (const %s*)%s;", ct, name, ct, g))
			}
		} else {
			params = append(params, fmt.Sprintf("%s %s", e.cParamType(p, false), MangleLocal(p.Name)))
		}
	}

	if hasEnv {
		e.line("%s {", envType)
		e.indent++
		for _, oc := range info.List {
			e.line("%s %s;", e.valCType(oc.Type), MangleLocal(oc.Name))
		}
		for _, tp := range e.tparams {
			for _, h := range e.hiddenParams(tp) {
				e.line("%s;", h.decl)
			}
		}
		e.indent--
		e.line("};")
		// Drops what the environment still holds and frees it: for a closure that is dropped, and for an owned fn.
		e.line("static void %s_drop(void* _envp) {", fnName)
		e.indent++
		e.line("%s* _env = (%s*)_envp;", envType, envType)
		e.unpackHidden()
		e.indent--
		e.withDescriptors(e.sb.Len(), func() {
			e.indent++
			for i := len(info.List) - 1; i >= 0; i-- {
				oc := info.List[i]
				if !oc.Type.NeedsDrop() {
					continue
				}
				at := "_env->" + MangleLocal(oc.Name)
				if !opaque(oc.Type) {
					at = "&" + at
				}
				e.line("%s", e.dropPlaceStmt(oc.Type, at))
			}
			e.indent--
		})
		e.indent++
		e.line("aster_free(_env);")
		e.indent--
		e.line("}")
	}
	cret := e.cType(ret, false)
	if retOut {
		cret = "void"
	}
	e.line("static %s %s(%s) {", cret, fnName, strings.Join(params, ", "))
	e.indent++
	if hasEnv {
		e.line("%s* _env = (%s*)_envp;", envType, envType)
		e.unpackHidden()
	} else {
		e.line("(void)_envp;")
	}
	for _, l := range prologue {
		e.line("%s", l)
	}
	e.lamRetOut = retOut && !opaque(ret)
	e.indent--
	e.withDescriptors(e.sb.Len(), func() {
		e.indent++
		if once && hasEnv {
			// The body owns the captures from here on: move them out of the environment and free it.
			for _, oc := range info.List {
				name := MangleLocal(oc.Name)
				if opaque(oc.Type) {
					e.line("%s", e.copyOutOf(oc.Type, name, "_env->"+name))
				} else {
					e.line("%s %s = _env->%s;", e.cType(oc.Type, false), name, name)
				}
			}
			e.line("aster_free(_env);")
		}
		if ex.IsBlock {
			for _, child := range e.file.Stmts[ex.Body].Stmts {
				e.emitStmt(child)
			}
			e.emitDropOps(e.drops.BlockExits[ex.Body])
			e.emitDropOps(e.drops.LambdaDrops[eid])
		} else {
			val := e.renderExpr(ex.RHS)
			e.flushPreStmts()
			if ret == types.Void {
				e.line("(void)(%s);", val)
				e.emitDropOps(e.drops.LambdaDrops[eid])
			} else if retOut && opaque(ret) {
				e.line("memcpy(out_ret, %s, %s->size);", val, e.typeInfoExpr(ret))
				e.emitDropOps(e.drops.LambdaDrops[eid])
			} else if retOut {
				e.line("*(%s*)out_ret = %s;", e.cType(ret, false), val)
				e.emitDropOps(e.drops.LambdaDrops[eid])
			} else if drops := e.drops.LambdaDrops[eid]; len(drops) > 0 {
				tmp := e.freshTmp("ret")
				e.line("%s %s = %s;", e.cType(ret, false), tmp, val)
				e.emitDropOps(drops)
				e.line("return %s;", tmp)
			} else {
				e.line("return %s;", val)
			}
		}
		e.indent--
	})
	e.line("}")
	e.line("")
	text := e.sb.String()
	e.sb, e.indent, e.curFn, e.ptrParams, e.preStmts, e.lastLine, e.lamMode, e.lamRetOut = savedSB, savedIndent, savedFn, savedPtr, savedPre, savedLine, savedMode, savedRetOut
	e.lifted.WriteString(text)

	if !hasEnv {
		return fmt.Sprintf("((AsterOwnedClosure){ (void (*)(void))%s, NULL, NULL })", fnName)
	}
	// The block: the environment, then each capture known only through a descriptor, at an offset aligned for any type.
	envVar := e.freshTmp("oenv")
	size := fmt.Sprintf("sizeof(%s)", envType)
	offs := make([]string, len(info.List))
	for i, oc := range info.List {
		if !opaque(oc.Type) {
			continue
		}
		offs[i] = e.freshTmp("off")
		e.preStmts = append(e.preStmts, fmt.Sprintf("size_t %s = aster_align_up(%s, _Alignof(max_align_t));", offs[i], size))
		size = fmt.Sprintf("%s + %s->size", offs[i], e.typeInfoExpr(oc.Type))
	}
	e.preStmts = append(e.preStmts, fmt.Sprintf("%s* %s = (%s*)aster_alloc(%s);", envType, envVar, envType, size))
	for i, oc := range info.List {
		src := MangleLocal(oc.Name)
		dst := envVar + "->" + src
		if opaque(oc.Type) {
			e.preStmts = append(e.preStmts,
				fmt.Sprintf("%s = (char*)%s + %s;", dst, envVar, offs[i]),
				fmt.Sprintf("memcpy(%s, %s, %s->size);", dst, src, e.typeInfoExpr(oc.Type)))
			continue
		}
		if e.ptrParams[oc.Name] {
			src = "(*" + src + ")"
		}
		if oc.Type.Kind == types.KindStr {
			src = fmt.Sprintf("aster_str_retain(%s)", src) // a copy of the text: one more count
		}
		e.preStmts = append(e.preStmts, fmt.Sprintf("%s = %s;", dst, src))
	}
	for _, tp := range e.tparams {
		for i, h := range e.hiddenParams(tp) {
			keep := "aster_type_keep"
			if i > 0 {
				keep = "aster_witness_keep" // after the descriptor come the witness tables
			}
			e.preStmts = append(e.preStmts, fmt.Sprintf("%s->%s = %s(%s);", envVar, h.name, keep, h.name))
		}
	}
	return fmt.Sprintf("((AsterOwnedClosure){ (void (*)(void))%s, %s, %s_drop })", fnName, envVar, fnName)
}

// unpackHidden gives a closure's function the descriptors and witness tables of the generic function it is written in,
// from its environment _env.
func (e *Emitter) unpackHidden() {
	for _, tp := range e.tparams {
		for _, h := range e.hiddenParams(tp) {
			e.line("%s = _env->%s;", h.decl, h.name)
			e.line("(void)%s;", h.name)
		}
	}
}
