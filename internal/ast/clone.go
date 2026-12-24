package ast

// Cloner deep-copies declarations (with their statements, expressions and type expressions) from one
// File into another, which may be the same file. Generic structs are instantiated by cloning their
// impl blocks and checking each copy with the type parameters bound to concrete types, so every
// instance gets its own expression IDs.
//
// The arenas leave unused ID fields at their zero value, which is a valid ID, so each node kind
// clones only the fields it actually uses.
type Cloner struct {
	Src, Dst *File
}

func (c *Cloner) Decl(id DeclID) DeclID {
	if id == NoDecl {
		return NoDecl
	}
	d := c.Src.Decls[id]
	d.Attrs = append([]Attr(nil), d.Attrs...)
	d.TypeParams = append([]TypeParam(nil), d.TypeParams...)
	switch d.Kind {
	case DeclFn, DeclExternFn:
		d.Params = append([]Param(nil), d.Params...)
		for i := range d.Params {
			if !d.Params[i].IsSelf {
				d.Params[i].Type = c.Type(d.Params[i].Type)
			}
		}
		d.ReturnType = c.Type(d.ReturnType)
		d.Body = c.Stmt(d.Body)
	case DeclStruct:
		d.Fields = append([]FieldDecl(nil), d.Fields...)
		for i := range d.Fields {
			d.Fields[i].Type = c.Type(d.Fields[i].Type)
			d.Fields[i].Default = c.Expr(d.Fields[i].Default)
		}
	case DeclEnum:
		d.Variants = append([]VariantDecl(nil), d.Variants...)
		for i := range d.Variants {
			d.Variants[i].Payload = c.Type(d.Variants[i].Payload)
		}
	case DeclImpl, DeclTrait:
		if d.TargetArgs != nil {
			args := make([]TypeID, len(d.TargetArgs))
			for i, t := range d.TargetArgs {
				args[i] = c.Type(t)
			}
			d.TargetArgs = args
		}
		ms := make([]DeclID, len(d.Methods))
		for i, m := range d.Methods {
			ms[i] = c.Decl(m)
		}
		d.Methods = ms
	}
	return c.Dst.AddDecl(d)
}

func (c *Cloner) Type(id TypeID) TypeID {
	if id == NoType {
		return NoType
	}
	t := c.Src.Types[id]
	if t.Args != nil {
		args := make([]TypeID, len(t.Args))
		for i, a := range t.Args {
			args[i] = c.Type(a)
		}
		t.Args = args
	}
	t.ParamModes = append([]ParamMode(nil), t.ParamModes...)
	if t.Kind == TypeFn || t.Kind == TypeCFn {
		t.ReturnType = c.Type(t.ReturnType)
	}
	return c.Dst.AddType(t)
}

func (c *Cloner) Stmt(id StmtID) StmtID {
	if id == NoStmt {
		return NoStmt
	}
	s := c.Src.Stmts[id]
	switch s.Kind {
	case StmtBlock:
		ss := make([]StmtID, len(s.Stmts))
		for i, ch := range s.Stmts {
			ss[i] = c.Stmt(ch)
		}
		s.Stmts = ss
	case StmtLet, StmtVar:
		s.Type = c.Type(s.Type)
		s.Expr = c.Expr(s.Expr)
	case StmtAssign:
		s.Target = c.Expr(s.Target)
		s.Expr = c.Expr(s.Expr)
	case StmtReturn, StmtExpr:
		s.Expr = c.Expr(s.Expr)
	case StmtIf:
		s.Expr = c.Expr(s.Expr)
		s.Body = c.Stmt(s.Body)
		s.ElseBody = c.Stmt(s.ElseBody)
	case StmtWhile, StmtFor:
		s.Expr = c.Expr(s.Expr)
		s.Body = c.Stmt(s.Body)
	case StmtMatch:
		s.Expr = c.Expr(s.Expr)
		arms := append([]MatchArm(nil), s.Arms...)
		for i := range arms {
			arms[i].Body = c.Stmt(arms[i].Body)
		}
		s.Arms = arms
	}
	return c.Dst.AddStmt(s)
}

func (c *Cloner) exprs(ids []ExprID) []ExprID {
	if ids == nil {
		return nil
	}
	out := make([]ExprID, len(ids))
	for i, a := range ids {
		out[i] = c.Expr(a)
	}
	return out
}

func (c *Cloner) types(ids []TypeID) []TypeID {
	if ids == nil {
		return nil
	}
	out := make([]TypeID, len(ids))
	for i, a := range ids {
		out[i] = c.Type(a)
	}
	return out
}

func (c *Cloner) Expr(id ExprID) ExprID {
	if id == NoExpr {
		return NoExpr
	}
	e := c.Src.Exprs[id]
	e.ArgModes = append([]ParamMode(nil), e.ArgModes...)
	switch e.Kind {
	case ExprIdent:
		e.TypeArgs = c.types(e.TypeArgs)
	case ExprUnary, ExprTry:
		e.LHS = c.Expr(e.LHS)
	case ExprField:
		e.LHS = c.Expr(e.LHS)
		e.TypeArgs = c.types(e.TypeArgs)
	case ExprBinary, ExprIndex, ExprRange:
		e.LHS = c.Expr(e.LHS)
		e.RHS = c.Expr(e.RHS)
	case ExprCall:
		e.LHS = c.Expr(e.LHS)
		e.Args = c.exprs(e.Args)
	case ExprCast:
		e.LHS = c.Expr(e.LHS)
		e.CastType = c.Type(e.CastType)
	case ExprStructLit:
		e.TypeArgs = c.types(e.TypeArgs)
		fs := append([]FieldInit(nil), e.Fields...)
		for i := range fs {
			fs[i].Expr = c.Expr(fs[i].Expr)
		}
		e.Fields = fs
	case ExprSliceLit:
		e.Args = c.exprs(e.Args)
	case ExprLambda:
		lps := append([]LambdaParam(nil), e.LParams...)
		for i := range lps {
			lps[i].Type = c.Type(lps[i].Type)
		}
		e.LParams = lps
		if e.IsBlock {
			e.Body = c.Stmt(e.Body)
		} else {
			e.RHS = c.Expr(e.RHS)
		}
	}
	return c.Dst.AddExpr(e)
}
