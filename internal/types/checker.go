package types

import (
	"aster-lang/internal/ast"
	"aster-lang/internal/diag"
	"aster-lang/internal/lexer"
)

type localVar struct {
	typ     *Type
	mutable bool
	span    diag.Span
}

type Checker struct {
	file    *ast.File
	diags   *diag.Bag
	checked *CheckedFile
	scopes  []map[string]localVar
	curFn   *FnSig
}

func Check(file *ast.File, diags *diag.Bag) *CheckedFile {
	cf := &CheckedFile{
		File:      file,
		Fns:       make(map[string]*FnSig),
		ExprTypes: make([]*Type, len(file.Exprs)),
		StmtTypes: make([]*Type, len(file.Stmts)),
	}
	c := &Checker{
		file:    file,
		diags:   diags,
		checked: cf,
	}

	// Pass 1: register all top-level function signatures.
	for _, did := range file.Top {
		d := file.Decls[did]
		c.registerFn(d)
	}

	// Pass 2: type-check function bodies.
	for _, did := range file.Top {
		d := file.Decls[did]
		if d.Kind == ast.DeclFn {
			c.checkFnBody(d)
		}
	}

	return cf
}

func (c *Checker) registerFn(d ast.Decl) {
	if _, exists := c.checked.Fns[d.Name]; exists {
		c.diags.Add(d.Span, "duplicate function %q", d.Name)
		return
	}
	params := make([]ParamInfo, 0, len(d.Params))
	for _, p := range d.Params {
		pt := c.resolveType(p.Type)
		params = append(params, ParamInfo{Name: p.Name, Type: pt, Span: p.Span})
	}
	ret := Void
	if d.ReturnType != ast.NoType {
		ret = c.resolveType(d.ReturnType)
	}
	c.checked.Fns[d.Name] = &FnSig{
		Name:     d.Name,
		IsExtern: d.Kind == ast.DeclExternFn,
		ABI:      d.ABI,
		Params:   params,
		Return:   ret,
		Span:     d.Span,
	}
}

func (c *Checker) resolveType(tid ast.TypeID) *Type {
	if tid == ast.NoType {
		return Void
	}
	te := c.file.Types[tid]
	if t := LookupPrimitive(te.Name); t != nil {
		return t
	}
	c.diags.Add(te.Span, "unknown type %q", te.Name)
	return Invalid
}

func (c *Checker) pushScope() {
	c.scopes = append(c.scopes, make(map[string]localVar))
}

func (c *Checker) popScope() {
	c.scopes = c.scopes[:len(c.scopes)-1]
}

func (c *Checker) defineVar(name string, v localVar) {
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

func (c *Checker) checkFnBody(d ast.Decl) {
	sig := c.checked.Fns[d.Name]
	if sig == nil || d.Body == ast.NoStmt {
		return
	}
	c.curFn = sig
	c.pushScope()
	for _, p := range sig.Params {
		c.defineVar(p.Name, localVar{typ: p.Type, mutable: false, span: p.Span})
	}
	c.checkStmt(d.Body)
	c.popScope()
	c.curFn = nil
}

func (c *Checker) checkStmt(sid ast.StmtID) {
	if sid == ast.NoStmt {
		return
	}
	s := c.file.Stmts[sid]
	switch s.Kind {
	case ast.StmtBlock:
		c.pushScope()
		for _, child := range s.Stmts {
			c.checkStmt(child)
		}
		c.popScope()

	case ast.StmtLet, ast.StmtVar:
		var expected *Type
		if s.Type != ast.NoType {
			expected = c.resolveType(s.Type)
		}
		rhsType := c.checkExpr(s.Expr, expected)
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
		v, ok := c.lookupVar(s.Name)
		if !ok {
			c.diags.Add(s.Span, "undefined variable %q", s.Name)
			c.checkExpr(s.Expr, nil)
			return
		}
		if !v.mutable {
			c.diags.Add(s.Span, "cannot assign to immutable variable %q (declared with let)", s.Name)
		}
		rhsType := c.checkExpr(s.Expr, v.typ)
		if v.typ != Invalid && rhsType != Invalid {
			if s.Op != lexer.Assign && !v.typ.IsInt() {
				c.diags.Add(s.Span, "compound assignment %s requires integer type, got %s", s.Op, v.typ)
			}
			if v.typ != rhsType {
				c.diags.Add(s.Span, "cannot assign value of type %s to variable %q of type %s", rhsType, s.Name, v.typ)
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
		c.checkStmt(s.Body)

	case ast.StmtExpr:
		c.checkExpr(s.Expr, nil)
	}
}

func (c *Checker) checkExpr(eid ast.ExprID, expected *Type) *Type {
	if eid == ast.NoExpr {
		return Invalid
	}
	e := c.file.Exprs[eid]
	var t *Type

	switch e.Kind {
	case ast.ExprIntLit:
		if expected != nil && expected.IsInt() {
			t = expected
		} else {
			t = I32
		}

	case ast.ExprBoolLit:
		t = Bool

	case ast.ExprStrLit:
		t = Str

	case ast.ExprIdent:
		if v, ok := c.lookupVar(e.Text); ok {
			t = v.typ
		} else {
			c.diags.Add(e.Span, "undefined identifier %q", e.Text)
			t = Invalid
		}

	case ast.ExprUnary:
		opType := c.checkExpr(e.LHS, expected)
		if opType == Invalid {
			t = Invalid
			break
		}
		switch e.Op {
		case lexer.Minus:
			if !opType.IsInt() {
				c.diags.Add(e.Span, "unary '-' requires integer type, got %s", opType)
				t = Invalid
			} else {
				t = opType
			}
		case lexer.Bang:
			if opType != Bool {
				c.diags.Add(e.Span, "unary '!' requires bool, got %s", opType)
				t = Invalid
			} else {
				t = Bool
			}
		default:
			t = Invalid
		}

	case ast.ExprBinary:
		lt := c.checkExpr(e.LHS, nil)
		rt := c.checkExpr(e.RHS, lt)
		if lt == Invalid || rt == Invalid {
			t = Invalid
			break
		}
		switch e.Op {
		case lexer.Plus, lexer.Minus, lexer.Star, lexer.Slash, lexer.Percent:
			if !lt.IsInt() || lt != rt {
				c.diags.Add(e.Span, "operator %s requires matching integer operands, got %s and %s", e.Op, lt, rt)
				t = Invalid
			} else {
				t = lt
			}
		case lexer.Lt, lexer.LtEq, lexer.Gt, lexer.GtEq:
			if !lt.IsInt() || lt != rt {
				c.diags.Add(e.Span, "operator %s requires matching integer operands, got %s and %s", e.Op, lt, rt)
				t = Invalid
			} else {
				t = Bool
			}
		case lexer.Eq, lexer.NotEq:
			if lt != rt {
				c.diags.Add(e.Span, "operator %s requires matching operand types, got %s and %s", e.Op, lt, rt)
				t = Invalid
			} else {
				t = Bool
			}
		case lexer.AndAnd, lexer.OrOr:
			if lt != Bool || rt != Bool {
				c.diags.Add(e.Span, "operator %s requires bool operands, got %s and %s", e.Op, lt, rt)
				t = Invalid
			} else {
				t = Bool
			}
		default:
			t = Invalid
		}

	case ast.ExprCall:
		callee := c.file.Exprs[e.LHS]
		if callee.Kind != ast.ExprIdent {
			c.diags.Add(callee.Span, "callee must be a function name")
			t = Invalid
			break
		}
		sig, ok := c.checked.Fns[callee.Text]
		if !ok {
			c.diags.Add(callee.Span, "undefined function %q", callee.Text)
			for _, a := range e.Args {
				c.checkExpr(a, nil)
			}
			t = Invalid
			break
		}
		if len(e.Args) != len(sig.Params) {
			c.diags.Add(e.Span, "function %q expects %d argument(s), got %d", sig.Name, len(sig.Params), len(e.Args))
		}
		for i, a := range e.Args {
			var want *Type
			if i < len(sig.Params) {
				want = sig.Params[i].Type
			}
			got := c.checkExpr(a, want)
			if want != nil && want != Invalid && got != Invalid && got != want {
				c.diags.Add(c.file.Exprs[a].Span, "argument %d to %q has type %s, expected %s", i+1, sig.Name, got, want)
			}
		}
		t = sig.Return
	}

	c.checked.ExprTypes[eid] = t
	return t
}
