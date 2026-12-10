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
	args := []string{fmt.Sprintf("(%s).env", fnVar)}
	for i, p := range ct.FnParams {
		ptypes = append(ptypes, e.cParamType(p, false))
		args = append(args, e.renderCallArg(ex.Args[i], p, false))
	}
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

	if len(info.Captures) > 0 {
		e.line("%s {", envType)
		e.indent++
		for _, cp := range info.Captures {
			e.line("%s* %s;", e.cType(cp.Type, false), MangleLocal(cp.Name))
		}
		e.indent--
		e.line("};")
	}
	params := []string{"void* _envp"}
	for _, p := range info.Params {
		params = append(params, fmt.Sprintf("%s %s", e.cParamType(p, false), MangleLocal(p.Name)))
	}
	e.line("static %s %s(%s) {", e.cType(ret, false), fnName, strings.Join(params, ", "))
	e.indent++
	if len(info.Captures) > 0 {
		e.line("%s* _env = (%s*)_envp;", envType, envType)
	} else {
		e.line("(void)_envp;")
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
	e.line("}")
	e.line("")
	text := e.sb.String()
	e.sb, e.indent, e.curFn, e.ptrParams, e.preStmts, e.lastLine = savedSB, savedIndent, savedFn, savedPtr, savedPre, savedLine
	e.lifted.WriteString(text)

	// At the creation site: a stack environment pointing at the captured variables.
	envPtr := "NULL"
	if len(info.Captures) > 0 {
		envVar := e.freshTmp("env")
		var inits []string
		for _, cp := range info.Captures {
			inits = append(inits, "&("+e.captureRef(cp)+")")
		}
		e.preStmts = append(e.preStmts, fmt.Sprintf("%s %s = { %s };", envType, envVar, strings.Join(inits, ", ")))
		envPtr = "&" + envVar
	}
	return fmt.Sprintf("((AsterClosure){ (void (*)(void))%s, %s })", fnName, envPtr)
}
