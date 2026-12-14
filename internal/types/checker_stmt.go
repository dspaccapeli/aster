package types

import (
	"aster-lang/internal/ast"
	"aster-lang/internal/lexer"
)

func (c *Checker) pushScope() {
	c.scopes = append(c.scopes, make(map[string]localVar))
}

func (c *Checker) popScope() {
	c.scopes = c.scopes[:len(c.scopes)-1]
}

func (c *Checker) defineVar(name string, v localVar) {
	if name == "_" {
		return
	}
	top := c.scopes[len(c.scopes)-1]
	if _, exists := top[name]; exists {
		c.diags.Add(v.span, "redefinition of variable %q in the same scope", name)
		return
	}
	top[name] = v
}

func (c *Checker) lookupVar(name string) (localVar, bool) {
	for i := len(c.scopes) - 1; i >= 0; i-- {
		if v, ok := c.scopes[i][name]; ok {
			return v, true
		}
	}
	return localVar{}, false
}

func (c *Checker) checkFnBody(did ast.DeclID, d ast.Decl) {
	sig := c.checked.DeclSigs[did]
	if sig == nil || d.Body == ast.NoStmt {
		return
	}
	c.curFn = sig
	if b := c.declBind[did]; b != nil {
		c.typeParams = b // an instance method of a generic struct: its type parameters are concrete
	}
	c.unsafeDepth = 0
	if d.Unsafe {
		c.unsafeDepth = 1
	}
	if len(sig.TypeParams) > 0 {
		c.typeParams = make(map[string]*Type, len(sig.TypeParams))
		for _, tp := range sig.TypeParams {
			c.typeParams[tp.Name] = tp
		}
	}
	c.pushScope()
	for _, p := range sig.Params {
		c.defineVar(p.Name, localVar{
			typ:     p.Type,
			mutable: p.Mode == ast.ModeInout,
			span:    p.Span,
		})
	}
	c.checkStmt(d.Body)
	if sig.Return != Void && sig.Return != Invalid && !c.cannotFallThrough(d.Body) {
		c.diags.Add(d.Span, "function %q returns %s, but it can reach its end without returning: add a `return` or `panic`", d.Name, sig.Return)
	}
	c.popScope()
	c.typeParams = nil
	c.curFn = nil
}

func (c *Checker) checkStmt(sid ast.StmtID) {
	if sid == ast.NoStmt {
		return
	}
	s := c.file.Stmts[sid]
	switch s.Kind {
	case ast.StmtBlock:
		if s.Unsafe {
			c.unsafeDepth++
		}
		c.pushScope()
		for _, child := range s.Stmts {
			c.checkStmt(child)
		}
		c.popScope()
		if s.Unsafe {
			c.unsafeDepth--
		}

	case ast.StmtLet, ast.StmtVar:
		var expected *Type
		if s.Type != ast.NoType {
			expected = c.resolveType(s.Type)
		}
		if c.file.Exprs[s.Expr].Kind == ast.ExprSliceLit {
			c.sliceInit[s.Expr] = true
		}
		rhsType := c.checkExpr(s.Expr, expected)
		c.checkSliceInit(s, rhsType)
		if expected != nil && expected != Invalid && rhsType != Invalid && expected != rhsType {
			c.diags.Add(s.Span, "cannot initialize %q of type %s with value of type %s", s.Name, expected, rhsType)
		}
		finalType := rhsType
		if expected != nil && expected != Invalid {
			finalType = expected
		}
		c.checked.StmtTypes[sid] = finalType
		c.defineVar(s.Name, localVar{
			typ:     finalType,
			mutable: s.Kind == ast.StmtVar,
			span:    s.Span,
		})

	case ast.StmtAssign:
		lhsType := c.checkExpr(s.Target, nil)
		c.checkAssignable(s.Target)
		if lhsType.Kind == KindSlice {
			c.diags.Add(s.Span, "a slice variable cannot be reassigned; assign its elements or declare a new variable")
			return
		}
		rhsType := c.checkExpr(s.Expr, lhsType)
		if lhsType != Invalid && rhsType != Invalid {
			if s.Op != lexer.Assign && !lhsType.IsInt() {
				c.diags.Add(s.Span, "compound assignment %s requires integer type, got %s", s.Op, lhsType)
			}
			if s.Op == lexer.SlashEq {
				c.checkDivisor(s.Expr)
			}
			if lhsType != rhsType {
				c.diags.Add(s.Span, "cannot assign value of type %s to target of type %s", rhsType, lhsType)
			}
		}

	case ast.StmtReturn:
		if s.Expr == ast.NoExpr {
			if c.curFn.Return != Void && c.curFn.Return != Invalid {
				c.diags.Add(s.Span, "missing return value of type %s", c.curFn.Return)
			}
			return
		}
		valType := c.checkExpr(s.Expr, c.curFn.Return)
		if c.curFn.Return != Invalid && valType != Invalid && valType != c.curFn.Return {
			c.diags.Add(s.Span, "cannot return value of type %s from function returning %s", valType, c.curFn.Return)
		}

	case ast.StmtIf:
		condType := c.checkExpr(s.Expr, Bool)
		if condType != Invalid && condType != Bool {
			c.diags.Add(c.file.Exprs[s.Expr].Span, "if condition must be bool, got %s", condType)
		}
		c.checkStmt(s.Body)
		if s.ElseBody != ast.NoStmt {
			c.checkStmt(s.ElseBody)
		}

	case ast.StmtWhile:
		condType := c.checkExpr(s.Expr, Bool)
		if condType != Invalid && condType != Bool {
			c.diags.Add(c.file.Exprs[s.Expr].Span, "while condition must be bool, got %s", condType)
		}
		c.loopDepth++
		c.checkStmt(s.Body)
		c.loopDepth--

	case ast.StmtFor:
		iterExpr := c.file.Exprs[s.Expr]
		if iterExpr.Kind != ast.ExprRange {
			c.diags.Add(iterExpr.Span, "for loop requires a range expression (start..end)")
			return
		}
		var startT, endT *Type
		if c.file.Exprs[iterExpr.LHS].Kind == ast.ExprIntLit && c.file.Exprs[iterExpr.RHS].Kind != ast.ExprIntLit {
			endT = c.checkExpr(iterExpr.RHS, nil)
			startT = c.checkExpr(iterExpr.LHS, endT)
		} else {
			startT = c.checkExpr(iterExpr.LHS, nil)
			endT = c.checkExpr(iterExpr.RHS, startT)
		}
		if startT != Invalid && endT != Invalid {
			if !startT.IsInt() || startT != endT {
				c.diags.Add(iterExpr.Span, "range bounds must be matching integer types, got %s and %s", startT, endT)
			}
		}
		c.checked.StmtTypes[sid] = startT
		c.pushScope()
		c.defineVar(s.Name, localVar{typ: startT, mutable: false, span: s.Span})
		c.loopDepth++
		c.checkStmt(s.Body)
		c.loopDepth--
		c.popScope()

	case ast.StmtBreak:
		if c.loopDepth == 0 {
			c.diags.Add(s.Span, "break outside of loop")
		}

	case ast.StmtContinue:
		if c.loopDepth == 0 {
			c.diags.Add(s.Span, "continue outside of loop")
		}

	case ast.StmtMatch:
		c.checkMatch(sid, s)

	case ast.StmtExpr:
		c.checkExpr(s.Expr, nil)
	}
}

func (c *Checker) checkAssignable(target ast.ExprID) {
	c.checkAssignableAt(target, nil)
}

// checkAssignableAt checks that target can be assigned to; fields is the chain of field accesses
// already seen above it (target is the base of `target.f1.f2`).
func (c *Checker) checkAssignableAt(target ast.ExprID, fields []string) {
	e := c.file.Exprs[target]
	switch e.Kind {
	case ast.ExprIdent:
		v, idx, ok := c.resolveLocal(e.Text)
		if ok && !v.mutable {
			c.diags.Add(e.Span, "cannot assign to immutable variable %q (declared with let)", e.Text)
		}
		if ok {
			c.noteCapture(e.Text, v, idx, true, fields)
		}
	case ast.ExprField:
		c.checkAssignableAt(e.LHS, append([]string{e.Text}, fields...))
	case ast.ExprIndex:
		recvT := c.checked.ExprTypes[e.LHS]
		if recvT == Str {
			c.diags.Add(e.Span, "cannot mutate bytes of immutable str")
			return
		}
		c.checkAssignableAt(e.LHS, fields)
	default:
		c.diags.Add(e.Span, "invalid assignment target")
	}
}

func (c *Checker) checkMatch(sid ast.StmtID, s ast.Stmt) {
	scrutT := c.checkExpr(s.Expr, nil)
	if scrutT == Invalid {
		return
	}
	armIndices := make([]int, len(s.Arms))
	for i := range armIndices {
		armIndices[i] = -1
	}

	hasWildcard := false
	covered := make(map[int]bool)
	seenTrue, seenFalse := false, false

	for i, arm := range s.Arms {
		pat := arm.Pattern
		c.pushScope()
		switch pat.Kind {
		case ast.PatWildcard:
			hasWildcard = true

		case ast.PatInt:
			if !scrutT.IsInt() {
				c.diags.Add(pat.Span, "integer pattern cannot match type %s", scrutT)
			}

		case ast.PatBool:
			if scrutT != Bool {
				c.diags.Add(pat.Span, "bool pattern cannot match type %s", scrutT)
			} else if pat.BoolVal {
				seenTrue = true
			} else {
				seenFalse = true
			}

		case ast.PatVariant:
			if scrutT.Kind != KindEnum {
				c.diags.Add(pat.Span, "variant pattern %q cannot match non-enum type %s", pat.Name, scrutT)
			} else {
				if pat.EnumName != "" && pat.EnumName != scrutT.BaseName && pat.EnumName != scrutT.Name {
					c.diags.Add(pat.Span, "pattern enum %q does not match scrutinee type %s", pat.EnumName, scrutT)
				}
				v, vIdx := scrutT.VariantByName(pat.Name)
				if v == nil {
					c.diags.Add(pat.Span, "enum %s has no variant %q", scrutT, pat.Name)
				} else {
					armIndices[i] = vIdx
					covered[vIdx] = true
					if pat.Binding != "" {
						if v.Payload == nil {
							c.diags.Add(pat.Span, "unit variant %s.%s has no payload to bind", scrutT, v.Name)
						} else if pat.Binding != "_" {
							c.defineVar(pat.Binding, localVar{typ: v.Payload, mutable: false, span: pat.Span})
						}
					}
				}
			}
		}
		c.checkStmt(arm.Body)
		c.popScope()
	}

	c.checked.ArmVariantIdx[sid] = armIndices

	// Exhaustiveness check.
	if !hasWildcard {
		switch {
		case scrutT.Kind == KindEnum:
			for i, v := range scrutT.Variants {
				if !covered[i] {
					c.diags.Add(s.Span, "non-exhaustive match on %s: missing variant %q", scrutT, v.Name)
				}
			}
		case scrutT == Bool:
			if !seenTrue || !seenFalse {
				c.diags.Add(s.Span, "non-exhaustive match on bool")
			}
		case scrutT.IsInt():
			c.diags.Add(s.Span, "non-exhaustive match on %s: wildcard '_' arm required", scrutT)
		}
	}
}
