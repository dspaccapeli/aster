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

// Every closure, borrow fn or owned, is called by one C convention, so that generic code, which knows a T only through a
// descriptor, and code that knows the type can call and make the same ones:
//
//	void fn(void* env, void* out_ret, [const] void* param...)
//
// Each argument is a pointer to the value; that of a sink parameter is moved out by the closure. The result is written
// to out_ret, storage of the result's size that the caller provides. For void, out_ret may be NULL.

func (e *Emitter) renderClosureCall(ex ast.Expr, ct *types.Type) string {
	ret := ct.FnReturn
	all := append([]ast.ExprID{ex.LHS}, ex.Args...)
	rendered := e.renderOrdered(all, func(i int) (string, string) {
		if i == 0 {
			return e.renderExpr(ex.LHS), e.cType(ct, false)
		}
		p, a := ct.FnParams[i-1], ex.Args[i-1]
		if opaque(p.Type) {
			return e.renderGenericValueArg(a, p), e.cParamType(p, false)
		}
		return e.renderCallArg(a, p, false), e.cParamType(p, false)
	})
	fnVar := rendered[0]
	// Avoid evaluating a non-variable callee twice when reading both .env and .fn.
	if e.file.Exprs[ex.LHS].Kind != ast.ExprIdent && e.drops.Temps[ex.LHS] == "" && !strings.HasPrefix(fnVar, "_op") {
		tmp := e.freshTmp("cl")
		e.preStmts = append(e.preStmts, fmt.Sprintf("%s %s = %s;", e.cType(ct, false), tmp, fnVar))
		fnVar = tmp
	}
	ptypes := []string{"void*", "void*"}
	args := []string{fmt.Sprintf("(%s).env", fnVar), "NULL"}
	for i, p := range ct.FnParams {
		arg := rendered[i+1]
		if !opaque(p.Type) && !e.paramIsPtr(p, false) {
			tmp := e.freshTmp("ca")
			e.preStmts = append(e.preStmts, fmt.Sprintf("%s %s = %s;", e.cType(p.Type, false), tmp, arg))
			arg = "&" + tmp
		}
		ptypes = append(ptypes, closureParamType(p))
		args = append(args, arg)
	}
	fn := fmt.Sprintf("((void (*)(%s))(%s).fn)", strings.Join(ptypes, ", "), fnVar)
	if ret == types.Void {
		return fmt.Sprintf("%s(%s)", fn, strings.Join(args, ", "))
	}
	out := e.freshTmp("cret")
	if opaque(ret) {
		e.preStmts = append(e.preStmts, e.opaqueStorage(ret, out))
		args[1] = out
	} else {
		e.preStmts = append(e.preStmts, fmt.Sprintf("%s %s;", e.cType(ret, false), out))
		args[1] = "&" + out
	}
	e.preStmts = append(e.preStmts, fmt.Sprintf("%s(%s);", fn, strings.Join(args, ", ")))
	return out
}

func closureParamType(p types.ParamInfo) string {
	if p.Mode == ast.ModeLet {
		return "const void*"
	}
	return "void*"
}

// closureParams gives the C parameters of a closure's function, and the lines that begin its body by reading those of
// known types through their pointers into variables like a function's parameters.
func (e *Emitter) closureParams(ps []types.ParamInfo) (params, prologue []string) {
	params = []string{"void* _envp", "void* out_ret"}
	for i, p := range ps {
		name := MangleLocal(p.Name)
		if opaque(p.Type) {
			params = append(params, closureParamType(p)+" "+name)
			continue
		}
		g := fmt.Sprintf("_g%d", i)
		params = append(params, closureParamType(p)+" "+g)
		ct := e.cParamType(p, false)
		if e.paramIsPtr(p, false) {
			prologue = append(prologue, fmt.Sprintf("%s %s = (%s)%s;", ct, name, ct, g))
		} else {
			prologue = append(prologue, fmt.Sprintf("%s %s = *(const %s*)%s;", ct, name, ct, g))
		}
	}
	return params, prologue
}

// emitClosureBody emits the statements of closure eid, whose function returns ret through out_ret.
func (e *Emitter) emitClosureBody(eid ast.ExprID, ex ast.Expr, ret *types.Type) {
	if ex.IsBlock {
		for _, child := range e.file.Stmts[ex.Body].Stmts {
			e.emitStmt(child)
		}
		e.emitDropOps(e.drops.BlockExits[ex.Body])
		e.emitDropOps(e.drops.LambdaDrops[eid])
		return
	}
	if vref, ok := e.returnsVariantInPlace(ex.RHS, ret); ok {
		e.renderOpaqueVariantAt(ex.RHS, e.file.Exprs[ex.RHS], vref, "out_ret")
		e.flushPreStmts()
		e.emitDropOps(e.drops.LambdaDrops[eid])
		return
	}
	val := e.renderConsumed(ex.RHS) // copied into out_ret right away
	e.flushPreStmts()
	switch {
	case ret == types.Void:
		e.line("(void)(%s);", val)
	case opaque(ret):
		e.line("memcpy(out_ret, %s, %s->size);", val, e.typeInfoExpr(ret))
	default:
		e.line("*(%s*)out_ret = %s;", e.cType(ret, false), val)
	}
	e.emitDropOps(e.drops.LambdaDrops[eid])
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
		if cp.FromOuterCapture && e.lamMode != lamOnce {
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

	saved := e.beginLambda(info, lamScoped)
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
	e.emitLambdaFn(fnName, envType, info, hasEnv, func() {
		e.emitClosureBody(eid, ex, ret)
	})
	e.endLambda(saved)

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

// beginLambda starts emitting a closure's lifted function into a buffer of its own, and returns the state of the function
// it is written in, for endLambda.
func (e *Emitter) beginLambda(info *types.LambdaInfo, mode int) fnState {
	saved := e.fnState
	e.fnState = fnState{
		sb:        &strings.Builder{},
		curFn:     &types.FnSig{Name: "<closure>", Params: info.Params, Return: info.Type.FnReturn},
		ptrParams: make(map[string]bool),
		lamMode:   mode,
	}
	for _, p := range info.Params {
		if e.paramIsPtr(p, false) {
			e.ptrParams[p.Name] = true
		}
	}
	return saved
}

// endLambda puts the lifted function with the others and goes back to the function the closure is written in.
func (e *Emitter) endLambda(saved fnState) {
	text := e.sb.String()
	e.fnState = saved
	e.lifted.WriteString(text)
}

// emitLambdaFn emits the lifted function of a closure: what every closure starts with, then body.
func (e *Emitter) emitLambdaFn(fnName, envType string, info *types.LambdaInfo, hasEnv bool, body func()) {
	params, prologue := e.closureParams(info.Params)
	ret := info.Type.FnReturn
	e.line("static void %s(%s) {", fnName, strings.Join(params, ", "))
	e.indent++
	if ret == types.Void {
		e.line("if (out_ret) *(AsterVoid*)out_ret = 0;")
	} else if ret.Kind == types.KindTypeParam {
		// This closure is written once for every T. A caller that knows T to be void passes no result storage (NULL),
		// as for any closure that returns nothing, so give the write a place to go. Without it that call crashes.
		e.line("AsterVoid _none;")
		e.line("if (!out_ret) out_ret = &_none;")
	}
	if hasEnv {
		e.line("%s* _env = (%s*)_envp;", envType, envType)
		e.unpackHidden()
	} else {
		e.line("(void)_envp;")
	}
	for _, l := range prologue {
		e.line("%s", l)
	}
	e.lamRetOut = !opaque(ret)
	e.indent--
	e.withDescriptors(e.sb.Len(), func() {
		e.indent++
		body()
		e.indent--
	})
	e.line("}")
	e.line("")
}

// renderFnAsClosure wraps a plain function in a closure value of type t: a lifted function that ignores its environment
// and calls it.
func (e *Emitter) renderFnAsClosure(sig *types.FnSig, t *types.Type) string {
	id := e.lamID
	e.lamID++
	name := fmt.Sprintf("aster_fnclo_%s_%d", SanitizePkgName(e.pkgName), id)
	ps := make([]types.ParamInfo, len(sig.Params))
	args := make([]string, len(sig.Params))
	for i, p := range sig.Params {
		ps[i] = types.ParamInfo{Mode: p.Mode, Name: fmt.Sprintf("a%d", i), Type: p.Type}
		args[i] = MangleLocal(ps[i].Name)
	}
	params, prologue := e.closureParams(ps)
	call := fmt.Sprintf("%s(%s)", e.fnCSymbol(sig), strings.Join(args, ", "))
	if sig.Return == types.Void {
		prologue = append(prologue, "if (out_ret) *(AsterVoid*)out_ret = 0;", call+";")
	} else {
		prologue = append(prologue, fmt.Sprintf("*(%s*)out_ret = %s;", e.cType(sig.Return, false), call))
	}
	fmt.Fprintf(&e.lifted, "static void %s(%s) {\n    (void)_envp;\n    %s\n}\n\n", name, strings.Join(params, ", "), strings.Join(prologue, "\n    "))
	if t.Kind == types.KindOwnedFn {
		return fmt.Sprintf("((AsterOwnedClosure){ (void (*)(void))%s, NULL, NULL })", name)
	}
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

	mode := lamOwned
	if once {
		mode = lamOnce
	}
	saved := e.beginLambda(info, mode)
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
	e.emitLambdaFn(fnName, envType, info, hasEnv, func() {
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
		e.emitClosureBody(eid, ex, ret)
	})
	e.endLambda(saved)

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
