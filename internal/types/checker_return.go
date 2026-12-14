package types

import "aster-lang/internal/ast"

// cannotFallThrough reports whether control can never reach the statement after sid. A function or
// block closure that returns a value must end in such a statement, or it would hand its caller
// whatever happens to be in memory.
//
// The rule is structural, like Go's "terminating statements": conditions are not evaluated, except
// that the literal `while true` loops until something inside it leaves.
func (c *Checker) cannotFallThrough(sid ast.StmtID) bool {
	if sid == ast.NoStmt {
		return false
	}
	s := c.file.Stmts[sid]
	switch s.Kind {
	case ast.StmtReturn:
		return true
	case ast.StmtExpr:
		return c.isPanicCall(s.Expr)
	case ast.StmtBlock:
		for _, child := range s.Stmts {
			if c.cannotFallThrough(child) {
				return true
			}
		}
	case ast.StmtIf:
		return c.cannotFallThrough(s.Body) && c.cannotFallThrough(s.ElseBody)
	case ast.StmtMatch:
		// checkMatch has already required the arms to be exhaustive.
		for _, arm := range s.Arms {
			if !c.cannotFallThrough(arm.Body) {
				return false
			}
		}
		return len(s.Arms) > 0
	case ast.StmtWhile:
		cond := c.file.Exprs[s.Expr]
		return cond.Kind == ast.ExprBoolLit && cond.BoolVal && !c.breaksLoop(s.Body)
	}
	return false
}

// breaksLoop reports whether sid holds a `break` that leaves the loop whose body it is part of.
// A `break` in a nested loop belongs to that loop, so the search does not enter one.
func (c *Checker) breaksLoop(sid ast.StmtID) bool {
	if sid == ast.NoStmt {
		return false
	}
	s := c.file.Stmts[sid]
	switch s.Kind {
	case ast.StmtBreak:
		return true
	case ast.StmtBlock:
		for _, child := range s.Stmts {
			if c.breaksLoop(child) {
				return true
			}
		}
	case ast.StmtIf:
		return c.breaksLoop(s.Body) || c.breaksLoop(s.ElseBody)
	case ast.StmtMatch:
		for _, arm := range s.Arms {
			if c.breaksLoop(arm.Body) {
				return true
			}
		}
	}
	return false
}

// isPanicCall reports whether eid calls the built-in panic, which aborts the program.
func (c *Checker) isPanicCall(eid ast.ExprID) bool {
	e := c.file.Exprs[eid]
	if e.Kind != ast.ExprCall {
		return false
	}
	callee := c.file.Exprs[e.LHS]
	return callee.Kind == ast.ExprIdent && callee.Text == "panic"
}
