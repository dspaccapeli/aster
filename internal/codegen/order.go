package codegen

import (
	"fmt"
	"slices"

	"aster-lang/internal/ast"
	"aster-lang/internal/lexer"
	"aster-lang/internal/types"
)

// C does not say in which order it evaluates operands and arguments. Aster evaluates them left to right, and
// depends on it: a later operand may drop or replace what an earlier one was computed from, and an earlier one may
// change what a later one reads. So an operand whose place in the order can be observed is evaluated into a variable
// first.

// renderOrdered renders n operands evaluated left to right. render returns an operand's C expression and type.
func (e *Emitter) renderOrdered(ids []ast.ExprID, render func(i int) (expr, ctype string)) []string {
	out, _ := e.renderOrderedWith(ids, render)
	return out
}

// renderOrderedWith behaves like renderOrdered and also reports which operands were hoisted into fresh temporaries.
func (e *Emitter) renderOrderedWith(ids []ast.ExprID, render func(i int) (expr, ctype string)) ([]string, []bool) {
	n := len(ids)
	out, ctypes, hoistedFlags, marks := make([]string, n), make([]string, n), make([]bool, n), make([]int, n+1)
	for i := range ids {
		marks[i] = len(e.preStmts)
		out[i], ctypes[i] = render(i)
	}
	marks[n] = len(e.preStmts)
	runs, writes := false, false // whether a later operand calls something, or may change a variable
	reads := map[string]bool{}   // the variables that later operands read
	for i := n - 1; i >= 0; i-- {
		hoisted := len(e.preStmts) > marks[i+1] // something later already runs before this statement
		if (runs || hoisted) && (e.calls(ids[i]) || e.mayOverflow(ids[i])) || writes && e.readsVar(ids[i]) && passByValue(e.checked.ExprTypes[ids[i]]) ||
			e.mayWrite(ids[i], reads) {
			tmp := e.freshTmp("op")
			rest := append([]string{fmt.Sprintf("%s %s = %s;", ctypes[i], tmp, out[i])}, e.preStmts[marks[i+1]:]...)
			e.preStmts = append(e.preStmts[:marks[i+1]:marks[i+1]], rest...)
			out[i] = tmp
			hoistedFlags[i] = true
		}
		runs = runs || e.calls(ids[i])
		writes = writes || e.mayWrite(ids[i], nil)
		e.file.AnyExpr(ids[i], func(_ ast.ExprID, x ast.Expr) bool {
			if x.Kind == ast.ExprIdent {
				reads[x.Text] = true
			}
			return false
		})
	}
	return out, hoistedFlags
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

// mayOverflow reports whether evaluating an expression can panic because of an overflow. That matters only next to an
// operand that calls something: which of two overflows comes first cannot be told apart otherwise.
func (e *Emitter) mayOverflow(id ast.ExprID) bool {
	return e.file.AnyExpr(id, func(id ast.ExprID, x ast.Expr) bool {
		t := e.checked.ExprTypes[id]
		return (x.Kind == ast.ExprBinary || x.Kind == ast.ExprUnary) && checkedOp[x.Op] != "" && t != nil && t.IsInt() && e.checked.ConstExprs[id] == nil
	})
}

func (e *Emitter) readsVar(id ast.ExprID) bool {
	return e.file.AnyExpr(id, func(id ast.ExprID, x ast.Expr) bool {
		t := e.checked.ExprTypes[id]
		return x.Kind == ast.ExprIdent && t != nil && t.Kind != types.KindCFn && t.Kind != types.KindFnLent
	})
}

// mayWrite reports whether evaluating an expression can change one of vars, variables of this function. If vars is nil,
// it reports whether it can change any variable.
func (e *Emitter) mayWrite(id ast.ExprID, vars map[string]bool) bool {
	// among reports whether changing place changes one of vars. Without unsafe code nothing else changes with it: no two
	// names in a call reach the same variable, and a closure that is kept owns what it changes.
	among := func(place ast.ExprID) bool {
		return vars == nil || e.file.AnyExpr(place, func(_ ast.ExprID, x ast.Expr) bool {
			return x.Kind == ast.ExprIdent && vars[x.Text]
		})
	}
	return e.file.AnyExpr(id, func(id ast.ExprID, x ast.Expr) bool {
		switch x.Kind {
		case ast.ExprLambda:
			info := e.checked.Lambdas[id]
			return slices.ContainsFunc(info.Captures, func(cp *types.Capture) bool {
				return cp.Written && !cp.Sink && (vars == nil || vars[cp.Name])
			})
		case ast.ExprCall:
			for i, m := range x.ArgModes {
				if m == ast.ModeInout && among(x.Args[i]) {
					return true
				}
			}
			if sig := e.checked.MethodCalls[id]; sig != nil {
				// A named accessor changes nothing itself, even one that takes `inout self`.
				return sig.Params[0].Mode == ast.ModeInout && !sig.View && among(e.file.Exprs[x.LHS].LHS)
			}
			if ref, ok := e.checked.TraitMethodCalls[id]; ok {
				return ref.Method.HasSelf() && ref.Method.Params[0].Mode == ast.ModeInout && among(e.file.Exprs[x.LHS].LHS)
			}
			ct := e.checked.CallableCalls[id]
			return ct != nil && ct.Invoke == ast.ModeInout && among(x.LHS) // it may change what this closure has captured as well
		case ast.ExprIndex:
			sig := e.checked.BorrowIndex[id]
			return sig != nil && sig.Params[0].Mode == ast.ModeInout && among(x.LHS)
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
