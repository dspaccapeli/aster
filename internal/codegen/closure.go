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

func (e *Emitter) renderClosureCall(ex ast.Expr, ct *types.Type) string {
	fnVar := e.renderExpr(ex.LHS)
	ptypes := []string{"void*"}
	for _, p := range ct.FnParams {
		ptypes = append(ptypes, e.cParamType(p, false))
	}
	args := []string{fmt.Sprintf("(%s).env", fnVar)}
	args = append(args, e.renderOrdered(ex.Args, func(i int) (string, string) {
		p, a := ct.FnParams[i], ex.Args[i]
		if p.Type.Kind == types.KindTypeParam {
			return e.renderGenericValueArg(a, p), ptypes[i+1]
		} else if p.Type.Kind == types.KindSlice && types.ContainsTypeParam(p.Type) {
			return e.renderGenericSliceArg(a, p.Mode), ptypes[i+1]
		}
		return e.renderCallArg(a, p, false), ptypes[i+1]
	})...)
	return fmt.Sprintf("((%s (*)(%s))(%s).fn)(%s)", e.cType(ct.FnReturn, false), strings.Join(ptypes, ", "), fnVar, strings.Join(args, ", "))
}

// captureRef renders the variable a capture refers to, as seen from the code that creates the closure.
func (e *Emitter) captureRef(cp *types.Capture) string {
	switch {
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
	if cp.Type.Kind == types.KindTypeParam {
		// A T value is already represented as a pointer to its storage.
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
	id := e.lamID
	e.lamID++
	fnName := fmt.Sprintf("aster_lam_%s_%d", sanitizeIdent(e.pkgName), id)
	envType := "struct " + fnName + "_env"
	ret := info.Type.FnReturn

	// Emit the lifted function into its own buffer, with the enclosing function's state set aside.
	savedSB, savedIndent, savedFn, savedPtr, savedPre, savedLine := e.sb, e.indent, e.curFn, e.ptrParams, e.preStmts, e.lastLine
	e.sb = &strings.Builder{}
	e.indent, e.preStmts, e.lastLine = 0, nil, 0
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
			if cp.Type.Kind == types.KindTypeParam {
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
	// The C signature follows the callee's declared scoped fn type, which for a generic callee mentions
	// type parameters (values of those types travel as void*). A concrete parameter type is
	// converted from that form on entry.
	abi := info.Type
	if info.ABI != nil {
		abi = info.ABI
	}
	params := []string{"void* _envp"}
	var prologue []string
	for i, p := range info.Params {
		ap := abi.FnParams[i]
		if ap.Type.Kind == types.KindTypeParam && p.Type.Kind != types.KindTypeParam {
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
			prologue = append(prologue, fmt.Sprintf("%s %s = { .ptr = %s.ptr, .len = %s.len };", ct, MangleLocal(p.Name), g, g))
		} else {
			params = append(params, fmt.Sprintf("%s %s", e.cParamType(p, false), MangleLocal(p.Name)))
		}
	}
	e.line("static %s %s(%s) {", e.cType(ret, false), fnName, strings.Join(params, ", "))
	e.indent++
	if hasEnv {
		e.line("%s* _env = (%s*)_envp;", envType, envType)
		for _, tp := range e.tparams {
			for _, h := range e.hiddenParams(tp) {
				e.line("%s = _env->%s;", h.decl, h.name)
			}
		}
	} else {
		e.line("(void)_envp;")
	}
	for _, l := range prologue {
		e.line("%s", l)
	}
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
	e.sb, e.indent, e.curFn, e.ptrParams, e.preStmts, e.lastLine = savedSB, savedIndent, savedFn, savedPtr, savedPre, savedLine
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
	name := fmt.Sprintf("aster_fnclo_%s_%d", sanitizeIdent(e.pkgName), id)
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
