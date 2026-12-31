package semantic

import (
	"aster-lang/internal/ast"
	"aster-lang/internal/diag"
	"aster-lang/internal/types"
)

func topLevelDecl(fs *diag.FileSet, file *ast.File, kind ast.DeclKind, name string) (diag.Span, bool) {
	for _, did := range file.Top {
		d := file.Decls[did]
		if d.Kind == kind && d.Name == name {
			return IdentSpan(fs, d.Span, d.Name), true
		}
	}
	return diag.Span{}, false
}

// LocalBinding finds the innermost local variable, parameter, lambda parameter, or match binding
// named `name` that is in scope at byte offset `off`.
func LocalBinding(fs *diag.FileSet, file *ast.File, name string, off int) (diag.Span, bool) {
	// Find enclosing function or method declaration.
	var fnDecl *ast.Decl
	for i := range file.Decls {
		d := &file.Decls[i]
		if d.Kind == ast.DeclFn && d.Body != ast.NoStmt && Contains(d.Span, off) {
			fnDecl = d
			break
		}
	}
	if fnDecl == nil {
		return diag.Span{}, false
	}

	var best diag.Span
	found := false

	// Function parameters are in outermost function scope.
	for _, p := range fnDecl.Params {
		if p.Name == name {
			best = IdentSpan(fs, p.Span, p.Name)
			found = true
		}
	}

	// Walk statements enclosing `off` from outermost to innermost so shadowing resolves to innermost.
	var walkStmt func(sid ast.StmtID)
	var walkExpr func(eid ast.ExprID)

	walkExpr = func(eid ast.ExprID) {
		if eid == ast.NoExpr {
			return
		}
		e := file.Exprs[eid]
		if !Contains(e.Span, off) {
			return
		}
		if e.Kind == ast.ExprLambda {
			for _, lp := range e.LParams {
				if lp.Name == name {
					best = IdentSpan(fs, lp.Span, lp.Name)
					found = true
				}
			}
			if e.IsBlock {
				walkStmt(e.Body)
			} else {
				walkExpr(e.RHS)
			}
			return
		}
		switch e.Kind {
		case ast.ExprBinary, ast.ExprRange, ast.ExprIndex, ast.ExprArrayRepeat:
			walkExpr(e.LHS)
			walkExpr(e.RHS)
		case ast.ExprUnary, ast.ExprTry, ast.ExprCast, ast.ExprField:
			walkExpr(e.LHS)
		case ast.ExprCall:
			walkExpr(e.LHS)
			for _, a := range e.Args {
				walkExpr(a)
			}
		case ast.ExprSliceLit:
			for _, a := range e.Args {
				walkExpr(a)
			}
		case ast.ExprStructLit:
			for _, fi := range e.Fields {
				walkExpr(fi.Expr)
			}
		}
	}

	walkStmt = func(sid ast.StmtID) {
		if sid == ast.NoStmt {
			return
		}
		s := file.Stmts[sid]
		if !Contains(s.Span, off) {
			return
		}
		switch s.Kind {
		case ast.StmtBlock:
			for _, child := range s.Stmts {
				cs := file.Stmts[child]
				if cs.Span.Start > off {
					break
				}
				if (cs.Kind == ast.StmtLet || cs.Kind == ast.StmtVar || cs.Kind == ast.StmtConst) && cs.Name == name && cs.Span.End <= off {
					best = IdentSpan(fs, cs.Span, cs.Name)
					found = true
				}
				if cs.Kind == ast.StmtUnpack && cs.Span.End <= off {
					for _, part := range cs.Unpack.Parts {
						if part.Name == name {
							best = part.NameSpan()
							found = true
						}
					}
				}
				if cs.Kind == ast.StmtDecl {
					d := file.Decls[cs.Decl]
					if d.Kind == ast.DeclFn && d.Name == name {
						best = IdentSpan(fs, d.Span, d.Name)
						found = true
					}
				}
				if Contains(cs.Span, off) {
					walkStmt(child)
				}
			}
		case ast.StmtDecl:
			d := file.Decls[s.Decl]
			if d.Kind == ast.DeclFn {
				for _, p := range d.Params {
					if p.Name == name {
						best = IdentSpan(fs, p.Span, p.Name)
						found = true
					}
				}
				walkStmt(d.Body)
			}
		case ast.StmtLet, ast.StmtUnpack, ast.StmtVar, ast.StmtConst:
			walkExpr(s.Expr)
		case ast.StmtAssign:
			walkExpr(s.Target)
			walkExpr(s.Expr)
		case ast.StmtReturn, ast.StmtExpr:
			walkExpr(s.Expr)
		case ast.StmtIf:
			walkExpr(s.Expr)
			walkStmt(s.Body)
			walkStmt(s.ElseBody)
		case ast.StmtWhile:
			walkExpr(s.Expr)
			walkStmt(s.Body)
		case ast.StmtFor:
			walkExpr(s.Expr)
			if Contains(file.Stmts[s.Body].Span, off) {
				if s.Name == name {
					best = IdentSpan(fs, s.Span, s.Name)
					found = true
				}
				walkStmt(s.Body)
			}
		case ast.StmtMatch:
			walkExpr(s.Expr)
			for _, arm := range s.Arms {
				if Contains(arm.Span, off) {
					if arm.Binding() == name {
						best = IdentSpan(fs, arm.Patterns[0].Span, name)
						found = true
					}
					walkStmt(arm.Body)
				}
			}
		}
	}

	walkStmt(fnDecl.Body)
	return best, found
}

func LocalType(cf *types.CheckedFile, name string, off int) *types.Type {
	if did, ok := localTypeDecl(cf.File, name, off); ok {
		return cf.LocalTypes[did]
	}
	return nil
}

func localTypeDecl(file *ast.File, name string, off int) (ast.DeclID, bool) {
	best := ast.NoDecl
	var found bool

	var walkStmt func(sid ast.StmtID)
	var walkExpr func(eid ast.ExprID)

	walkExpr = func(eid ast.ExprID) {
		if eid == ast.NoExpr {
			return
		}
		e := file.Exprs[eid]
		if !Contains(e.Span, off) {
			return
		}
		if e.Kind == ast.ExprLambda {
			if e.IsBlock {
				walkStmt(e.Body)
			} else {
				walkExpr(e.RHS)
			}
			return
		}
		switch e.Kind {
		case ast.ExprBinary, ast.ExprRange, ast.ExprIndex, ast.ExprArrayRepeat:
			walkExpr(e.LHS)
			walkExpr(e.RHS)
		case ast.ExprUnary, ast.ExprTry, ast.ExprCast, ast.ExprField:
			walkExpr(e.LHS)
		case ast.ExprCall:
			walkExpr(e.LHS)
			for _, a := range e.Args {
				walkExpr(a)
			}
		case ast.ExprSliceLit:
			for _, a := range e.Args {
				walkExpr(a)
			}
		case ast.ExprStructLit:
			for _, fi := range e.Fields {
				walkExpr(fi.Expr)
			}
		}
	}

	walkStmt = func(sid ast.StmtID) {
		if sid == ast.NoStmt {
			return
		}
		s := file.Stmts[sid]
		if !Contains(s.Span, off) {
			return
		}
		switch s.Kind {
		case ast.StmtBlock:
			for _, child := range s.Stmts {
				cs := file.Stmts[child]
				if cs.Span.Start > off {
					break
				}
				if cs.Kind == ast.StmtDecl {
					d := file.Decls[cs.Decl]
					if (d.Kind == ast.DeclStruct || d.Kind == ast.DeclEnum) && d.Name == name {
						best = cs.Decl
						found = true
					}
				}
				if Contains(cs.Span, off) {
					walkStmt(child)
				}
			}
		case ast.StmtDecl:
			d := file.Decls[s.Decl]
			if d.Kind == ast.DeclFn {
				walkStmt(d.Body)
			}
		case ast.StmtLet, ast.StmtUnpack, ast.StmtVar, ast.StmtConst, ast.StmtReturn, ast.StmtExpr:
			walkExpr(s.Expr)
		case ast.StmtAssign:
			walkExpr(s.Target)
			walkExpr(s.Expr)
		case ast.StmtIf:
			walkExpr(s.Expr)
			walkStmt(s.Body)
			walkStmt(s.ElseBody)
		case ast.StmtWhile, ast.StmtFor:
			walkExpr(s.Expr)
			walkStmt(s.Body)
		case ast.StmtMatch:
			walkExpr(s.Expr)
			for _, arm := range s.Arms {
				walkStmt(arm.Body)
			}
		}
	}

	for _, did := range file.Top {
		d := file.Decls[did]
		if !Contains(d.Span, off) {
			continue
		}
		switch d.Kind {
		case ast.DeclFn:
			walkStmt(d.Body)
		case ast.DeclImpl:
			for _, mid := range d.Methods {
				m := file.Decls[mid]
				if Contains(m.Span, off) {
					walkStmt(m.Body)
				}
			}
		}
	}
	return best, found
}
