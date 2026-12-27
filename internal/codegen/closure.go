package codegen

import (
	"fmt"
	"slices"
	"strings"

	"aster-lang/internal/ast"
	"aster-lang/internal/types"
)

// A closure lowers to a static C function that takes an environment pointer first, plus an environment struct with a
// member for each capture: a pointer to a variable it borrows, or the value of one it took with `sink`. Lent to a
// call, it is an AsterClosure { fn, env } (see runtime.h) whose environment lives on the stack of the function that
// creates it, which is sound because what is lent cannot escape the call. Owned, it is an AsterOwnedClosure, whose
// environment is a heap block.
//
// Every callable, lent or owned, is called by one C convention, so that generic code, which knows a T only through a
// descriptor, and code that knows the type can call and make the same ones:
//
//	void fn(void* env, void* out_ret, [const] void* param...)
//
// Each argument is a pointer to the value; that of a sink parameter is moved out by the closure. The result is written
// to out_ret, storage of the result's size that the caller provides. For unit, out_ret may be NULL.

// capturedPlace renders a capture of the closure being emitted, as its body reaches it: through a pointer in the
// environment, in the environment itself, or, for a sink fn, the local that the body moved it into.
func (e *Emitter) capturedPlace(cp *types.Capture) string {
	name := mangleLocal(cp.Name)
	switch {
	case cp.Sink && e.lamInvoke == ast.ModeSink:
		return name
	case cp.Sink || opaque(cp.Type): // an opaque value is represented as a pointer to its storage
		return "(_env->" + name + ")"
	}
	return "(*_env->" + name + ")"
}

// closureCallExpr renders a direct invocation of a closure value fnVar with no return value (out_ret = NULL).
func closureCallExpr(fnVar string, paramTypes, paramArgs []string) string {
	return closureCallWithRet(fnVar, "NULL", paramTypes, paramArgs)
}

func closureCallWithRet(fnVar, outRet string, paramTypes, paramArgs []string) string {
	ptypes := append([]string{"void*", "void*"}, paramTypes...)
	args := append([]string{fmt.Sprintf("(%s).env", fnVar), outRet}, paramArgs...)
	return fmt.Sprintf("((void (*)(%s))(%s).fn)(%s)", strings.Join(ptypes, ", "), fnVar, strings.Join(args, ", "))
}

func (e *Emitter) renderClosureCall(ex ast.Expr, ct *types.Type) string {
	ret := ct.FnReturn
	all := append([]ast.ExprID{ex.LHS}, ex.Args...)
	rendered, hoisted := e.renderOrderedWith(all, func(i int) (string, string) {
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
	if e.file.Exprs[ex.LHS].Kind != ast.ExprIdent && e.drops.Temps[ex.LHS] == "" && !hoisted[0] {
		tmp := e.freshTmp("cl")
		e.preStmts = append(e.preStmts, fmt.Sprintf("%s %s = %s;", e.cType(ct, false), tmp, fnVar))
		fnVar = tmp
	}
	var ptypes, args []string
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
	usesUp := ct.Invoke == ast.ModeSink // the body took the captures, so only the environment is left to free
	if ret == types.Unit {
		call := closureCallExpr(fnVar, ptypes, args)
		if usesUp {
			return fmt.Sprintf("(%s, aster_owned_fn_called(&%s))", call, fnVar)
		}
		return call
	}
	out := e.freshTmp("cret")
	outRet := "&" + out
	if opaque(ret) {
		e.preStmts = append(e.preStmts, e.opaqueStorage(ret, out))
		outRet = out
	} else {
		e.preStmts = append(e.preStmts, fmt.Sprintf("%s %s;", e.cType(ret, false), out))
	}
	e.preStmts = append(e.preStmts, closureCallWithRet(fnVar, outRet, ptypes, args)+";")
	if usesUp {
		e.preStmts = append(e.preStmts, fmt.Sprintf("aster_owned_fn_called(&%s);", fnVar))
	}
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
		name := mangleLocal(p.Name)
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
	e.emitLineDirective(e.file.Exprs[ex.RHS].Span) // a block has those of its statements
	if vref, ok := e.returnsVariantInPlace(ex.RHS, ret); ok {
		e.renderOpaqueVariantAt(ex.RHS, e.file.Exprs[ex.RHS], vref, "out_ret")
		e.flushPreStmts()
		e.emitDropOps(e.drops.LambdaDrops[eid])
		return
	}
	val := e.renderConsumed(ex.RHS) // copied into out_ret right away
	e.flushPreStmts()
	switch {
	case ret == types.Unit:
		e.line("(void)(%s);", val)
	case opaque(ret):
		e.line("memcpy(out_ret, %s, %s->size);", val, e.typeInfoExpr(ret))
	default:
		e.line("*(%s*)out_ret = %s;", e.cType(ret, false), val)
	}
	e.emitDropOps(e.drops.LambdaDrops[eid])
}

// captureSource renders the variable that a capture refers to, as seen from the code that creates the closure.
func (e *Emitter) captureSource(cp *types.Capture) string {
	switch {
	case cp.Outer != nil:
		return e.capturedPlace(cp.Outer)
	case e.ptrParams[cp.Name]:
		return fmt.Sprintf("(*%s)", mangleLocal(cp.Name))
	}
	return mangleLocal(cp.Name)
}

// renderLambda lowers a closure expression: it emits the lifted function, with the environment struct and a function that
// drops what the environment owns, and fills the environment where the closure is created, taking or pointing at each
// variable of the capture list. Inside a generic function the environment also holds that function's descriptors and
// witness tables. An owned closure may outlive the call that they were built for, so they are kept for good
// (aster_type_keep).
//
// The result is an AsterOwnedClosure if the closure owns something that has to be dropped, even one written to be lent,
// which renderExpr then lends from the hidden variable that owns it.
func (e *Emitter) renderLambda(eid ast.ExprID, ex ast.Expr) string {
	info := e.checked.Lambdas[eid]
	onHeap := info.Type.Kind == types.KindFnOwned
	hasEnv := len(info.Captures) > 0 || len(e.hidden()) > 0
	hasDrop := onHeap && hasEnv || e.drops.Temps[eid] != ""
	id := e.lamID
	e.lamID++
	fnName := fmt.Sprintf("aster_lam_%s_%d", SanitizePkgName(e.pkgName), id)
	envType := "struct " + fnName + "_env"

	saved := e.beginLambda(info)
	if hasEnv {
		e.line("%s {", envType)
		e.indent++
		for _, cp := range info.Captures {
			switch {
			case opaque(cp.Type):
				e.line("void* %s;", mangleLocal(cp.Name))
			case cp.Sink:
				e.line("%s %s;", e.cType(cp.Type, false), mangleLocal(cp.Name))
			default:
				e.line("%s* %s;", e.cType(cp.Type, false), mangleLocal(cp.Name))
			}
		}
		for _, h := range e.hidden() {
			e.line("%s;", h.decl)
		}
		e.indent--
		e.line("};")
	}
	if hasDrop {
		e.emitEnvDrop(fnName, envType, info, onHeap)
	}
	e.emitLambdaFn(fnName, envType, info, hasEnv, func() {
		if info.Type.Invoke == ast.ModeSink && hasEnv {
			// The body owns the captures from here on: move them out of the environment, which the caller frees.
			for _, cp := range info.Captures {
				name := mangleLocal(cp.Name)
				if opaque(cp.Type) {
					e.line("%s", e.copyOutOf(cp.Type, name, "_env->"+name))
				} else {
					e.line("%s %s = _env->%s;", e.cType(cp.Type, false), name, name)
				}
			}
		}
		e.emitClosureBody(eid, ex, info.Type.FnReturn)
	})
	e.endLambda(saved)

	env := "NULL"
	switch {
	case hasEnv && onHeap:
		env = e.fillHeapEnv(envType, info)
	case hasEnv:
		env = e.fillStackEnv(envType, info)
	}
	switch {
	case hasDrop:
		return fmt.Sprintf("((AsterOwnedClosure){ (void (*)(void))%s, %s, %s_drop })", fnName, env, fnName)
	case onHeap:
		return fmt.Sprintf("((AsterOwnedClosure){ (void (*)(void))%s, NULL, NULL })", fnName)
	}
	return fmt.Sprintf("((AsterClosure){ (void (*)(void))%s, %s })", fnName, env)
}

// emitEnvDrop emits the function that drops what a closure's environment owns, and frees it if it is a heap block. For a
// sink fn that has been called, whose body took the captures, only the block is left. An fn or inout fn drops them either
// way.
func (e *Emitter) emitEnvDrop(fnName, envType string, info *types.LambdaInfo, onHeap bool) {
	e.line("static void %s_drop(void* _envp, bool _called) {", fnName)
	e.indent++
	e.line("%s* _env = (%s*)_envp;", envType, envType)
	e.unpackHidden()
	mayBeTaken := info.Type.Invoke == ast.ModeSink && slices.ContainsFunc(info.Captures, func(cp *types.Capture) bool {
		return cp.Sink && cp.Type.NeedsDrop()
	})
	if mayBeTaken {
		e.line("if (!_called) {")
	} else {
		e.line("(void)_called;")
	}
	e.indent--
	e.withDescriptors(func() {
		e.indent++
		for i := len(info.Captures) - 1; i >= 0; i-- {
			cp := info.Captures[i]
			if !cp.Sink || !cp.Type.NeedsDrop() {
				continue
			}
			at := "_env->" + mangleLocal(cp.Name)
			if !opaque(cp.Type) {
				at = "&" + at
			}
			e.line("%s", e.dropPlaceStmt(cp.Type, at))
		}
		e.indent--
	})
	if mayBeTaken {
		e.indent++
		e.line("}")
		e.indent--
	}
	if onHeap {
		e.indent++
		e.line("aster_free(_env);")
		e.indent--
	}
	e.line("}")
}

// fillStackEnv declares the environment of a lent closure on the stack, and returns a pointer to it.
func (e *Emitter) fillStackEnv(envType string, info *types.LambdaInfo) string {
	var inits []string
	for _, cp := range info.Captures {
		src := e.captureSource(cp)
		switch {
		case cp.Sink && opaque(cp.Type):
			own := e.freshTmp("own")
			e.preStmts = append(e.preStmts, e.opaqueStorage(cp.Type, own), fmt.Sprintf("memcpy(%s, %s, %s->size);", own, src, e.typeInfoExpr(cp.Type)))
			src = own
		case cp.Sink:
			src = e.taken(cp, src)
		case opaque(cp.Type):
			src = "(void*)" + src
		default:
			// A parameter that this function only reads is const, which a closure that captures it need not know.
			src = fmt.Sprintf("(%s*)&%s", e.cType(cp.Type, false), src)
		}
		inits = append(inits, src)
	}
	for _, h := range e.hidden() {
		inits = append(inits, h.name)
	}
	env := e.freshTmp("env")
	e.preStmts = append(e.preStmts, fmt.Sprintf("%s %s = { %s };", envType, env, strings.Join(inits, ", ")))
	return "&" + env
}

// fillHeapEnv allocates the environment of an owned closure and fills it. A value of a type known only through a
// descriptor follows the environment in the same block, which points at it, at an offset aligned for any type.
func (e *Emitter) fillHeapEnv(envType string, info *types.LambdaInfo) string {
	env := e.freshTmp("oenv")
	size := fmt.Sprintf("sizeof(%s)", envType)
	offs := make([]string, len(info.Captures))
	for i, cp := range info.Captures {
		if !opaque(cp.Type) {
			continue
		}
		offs[i] = e.freshTmp("off")
		e.preStmts = append(e.preStmts, fmt.Sprintf("size_t %s = aster_align_up(%s, _Alignof(max_align_t));", offs[i], size))
		size = fmt.Sprintf("%s + %s->size", offs[i], e.typeInfoExpr(cp.Type))
	}
	e.preStmts = append(e.preStmts, fmt.Sprintf("%s* %s = (%s*)aster_alloc(%s);", envType, env, envType, size))
	for i, cp := range info.Captures {
		src := e.captureSource(cp)
		dst := env + "->" + mangleLocal(cp.Name)
		if opaque(cp.Type) {
			e.preStmts = append(e.preStmts,
				fmt.Sprintf("%s = (char*)%s + %s;", dst, env, offs[i]),
				fmt.Sprintf("memcpy(%s, %s, %s->size);", dst, src, e.typeInfoExpr(cp.Type)))
			continue
		}
		e.preStmts = append(e.preStmts, fmt.Sprintf("%s = %s;", dst, e.taken(cp, src)))
	}
	for _, h := range e.hidden() {
		val := h.name
		if h.keep != "" {
			val = fmt.Sprintf("%s(%s)", h.keep, val)
		}
		e.preStmts = append(e.preStmts, fmt.Sprintf("%s->%s = %s;", env, h.name, val))
	}
	return env
}

// taken is the value that a closure gets of its own from the variable src.
func (e *Emitter) taken(cp *types.Capture, src string) string {
	if cp.Type.Kind == types.KindStr {
		return fmt.Sprintf("aster_str_retain(%s)", src) // a copy of the text: one more count
	}
	return src
}

// beginLambda starts emitting a closure's lifted function into a buffer of its own, and returns the state of the function
// it is written in, for endLambda.
func (e *Emitter) beginLambda(info *types.LambdaInfo) fnState {
	saved := e.fnState
	e.fnState = fnState{
		sb:        &strings.Builder{},
		curFn:     &types.FnSig{Name: "<closure>", Params: info.Params, Return: info.Type.FnReturn},
		ptrParams: make(map[string]bool),
		lamInvoke: info.Type.Invoke,
		inClosure: true,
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
	if ret == types.Unit {
		e.line("if (out_ret) *(AsterUnit*)out_ret = 0;")
	} else if ret.Kind == types.KindTypeParam {
		// This closure is written once for every T. A caller that knows T to be unit passes no result storage (NULL),
		// as for any closure that returns nothing, so give the write a place to go. Without it that call crashes.
		e.line("AsterUnit _none;")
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
	for _, p := range info.Params {
		e.line("(void)%s;", mangleLocal(p.Name))
	}
	e.lamRetOut = !opaque(ret)
	e.indent--
	e.withDescriptors(func() {
		e.indent++
		body()
		e.indent--
	})
	e.line("}")
	e.line("")
}

// renderNamedFn makes a callable of type t, lent or owned, of a function used by its name: a lifted function that ignores
// its environment, which is NULL, and calls it.
func (e *Emitter) renderNamedFn(sig *types.FnSig, t *types.Type) string {
	id := e.lamID
	e.lamID++
	name := fmt.Sprintf("aster_fnclo_%s_%d", SanitizePkgName(e.pkgName), id)
	ps := make([]types.ParamInfo, len(sig.Params))
	args := make([]string, len(sig.Params))
	for i, p := range sig.Params {
		ps[i] = types.ParamInfo{Mode: p.Mode, Name: fmt.Sprintf("a%d", i), Type: p.Type}
		args[i] = mangleLocal(ps[i].Name)
	}
	args = append(args, noCallLine(sig)...)
	params, prologue := e.closureParams(ps)
	call := fmt.Sprintf("%s(%s)", e.fnCSymbol(sig), strings.Join(args, ", "))
	if sig.Return == types.Unit {
		prologue = append(prologue, "if (out_ret) *(AsterUnit*)out_ret = 0;", call+";")
	} else {
		prologue = append(prologue, fmt.Sprintf("*(%s*)out_ret = %s;", e.cType(sig.Return, false), call))
	}
	fmt.Fprintf(&e.lifted, "static void %s(%s) {\n    (void)_envp;\n    %s\n}\n\n", name, strings.Join(params, ", "), strings.Join(prologue, "\n    "))
	if t.Kind == types.KindFnOwned {
		return fmt.Sprintf("((AsterOwnedClosure){ (void (*)(void))%s, NULL, NULL })", name)
	}
	return fmt.Sprintf("((AsterClosure){ (void (*)(void))%s, NULL })", name)
}

// cFnPointer is a function used by its name as a C function pointer. One whose panics name the line of the call has
// parameters that the pointer's type does not have, so C calls it through a wrapper. Every package that needs it has one, of
// which the linker keeps the first: a function has one address.
func (e *Emitter) cFnPointer(sig *types.FnSig) string {
	sym := e.fnCSymbol(sig)
	if !sig.CallLine() {
		return sym
	}
	name := "aster_CP_" + strings.TrimPrefix(sym, "aster_")
	if e.wrappers[name] {
		return name
	}
	e.wrappers[name] = true
	plain := *sig
	plain.Panics = false
	ret, params, names := e.fnParts(&plain, false)
	list := strings.Join(params, ", ")
	if list == "" {
		list = "void"
	}
	proto := fmt.Sprintf("__attribute__((weak)) %s %s(%s)", ret, name, list)
	fmt.Fprintf(&e.wrapProtos, "%s;\n", proto)
	fmt.Fprintf(&e.wrapDefs, "%s {\n    %s%s(%s);\n}\n\n", proto, returning(ret), sym, strings.Join(append(names, noCallLine(sig)...), ", "))
	return name
}

// unpackHidden gives a closure's function the descriptors and witness tables of the generic function it is written in,
// from its environment _env.
func (e *Emitter) unpackHidden() {
	for _, h := range e.hidden() {
		e.line("%s = _env->%s;", h.decl, h.name)
		e.line("(void)%s;", h.name)
	}
}
