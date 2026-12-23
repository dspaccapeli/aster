package codegen

import (
	"fmt"
	"slices"

	"aster-lang/internal/ast"
	"aster-lang/internal/lexer"
	"aster-lang/internal/types"
)

// C does not say in which order it evaluates operands and arguments. Aster evaluates them left to right, and
// depends on it: a later operand may drop or replace what an earlier one was computed from. So when a later
// operand does something observable, the earlier ones are evaluated into variables first.

// renderOrdered renders n operands evaluated left to right. render returns an operand's C expression and type.
func (e *Emitter) renderOrdered(ids []ast.ExprID, render func(i int) (expr, ctype string)) []string {
	n := len(ids)
	out, ctypes, marks := make([]string, n), make([]string, n), make([]int, n+1)
	for i := range ids {
		marks[i] = len(e.preStmts)
		out[i], ctypes[i] = render(i)
	}
	marks[n] = len(e.preStmts)
	runs, writes := false, false // whether a later operand calls something, or may change a variable
	for i := n - 1; i >= 0; i-- {
		hoisted := len(e.preStmts) > marks[i+1] // something later already runs before this statement
		if (runs || hoisted) && e.calls(ids[i]) || writes && e.readsVar(ids[i]) && passByValue(e.checked.ExprTypes[ids[i]]) {
			tmp := e.freshTmp("op")
			rest := append([]string{fmt.Sprintf("%s %s = %s;", ctypes[i], tmp, out[i])}, e.preStmts[marks[i+1]:]...)
			e.preStmts = append(e.preStmts[:marks[i+1]:marks[i+1]], rest...)
			out[i] = tmp
		}
		runs = runs || e.calls(ids[i])
		writes = writes || e.mayWrite(ids[i])
	}
	return out
}

// calls reports whether evaluating an expression runs other code or can panic or return.
func (e *Emitter) calls(id ast.ExprID) bool {
	return e.file.AnyExpr(id, func(id ast.ExprID, x ast.Expr) bool {
		switch x.Kind {
		case ast.ExprCall:
			_, variant := e.checked.VariantExprs[id]
			return !variant && e.checked.BuiltinMethods[id] != "len"
		case ast.ExprTry, ast.ExprIndex:
			return true
		case ast.ExprBinary:
			_, isTrait := e.checked.TraitMethodCalls[id]
			return x.Op == lexer.Slash || x.Op == lexer.Percent || x.Op == lexer.Shl || x.Op == lexer.Shr ||
				e.checked.MethodCalls[id] != nil || isTrait
		}
		return false
	})
}

func (e *Emitter) readsVar(id ast.ExprID) bool {
	return e.file.AnyExpr(id, func(id ast.ExprID, x ast.Expr) bool {
		t := e.checked.ExprTypes[id]
		return x.Kind == ast.ExprIdent && t != nil && t.Kind != types.KindCFn && t.Kind != types.KindFnLent
	})
}

// mayWrite reports whether evaluating an expression can change a variable of this function.
func (e *Emitter) mayWrite(id ast.ExprID) bool {
	return e.file.AnyExpr(id, func(id ast.ExprID, x ast.Expr) bool {
		switch x.Kind {
		case ast.ExprLambda:
			info := e.checked.Lambdas[id]
			return slices.ContainsFunc(info.Captures, func(cp *types.Capture) bool { return cp.Written && !cp.Sink })
		case ast.ExprCall:
			for _, m := range x.ArgModes {
				if m == ast.ModeInout {
					return true
				}
			}
			if sig := e.checked.MethodCalls[id]; sig != nil {
				return sig.Params[0].Mode == ast.ModeInout
			}
			if ref, ok := e.checked.TraitMethodCalls[id]; ok {
				return ref.Method.Params[0].Mode == ast.ModeInout
			}
			ct := e.checked.CallableCalls[id]
			return ct != nil && ct.Invoke == ast.ModeInout // it may change what this closure has captured as well
		case ast.ExprIndex:
			sig := e.checked.BorrowIndex[id]
			return sig != nil && sig.Params[0].Mode == ast.ModeInout
		}
		return false
	})
}

// endExpr emits the statements an expression needs before it, and returns the expression. If the
// statement has temporaries, the value goes into a variable first so that they can be dropped.
func (e *Emitter) endExpr(sid ast.StmtID, ctype, expr string) string {
	e.flushPreStmts()
	drops := e.drops.TempDrops[sid]
	if len(drops) == 0 {
		return expr
	}
	tmp := e.freshTmp("val")
	e.line("%s %s = %s;", ctype, tmp, expr)
	e.emitDropOps(drops)
	return tmp
}
