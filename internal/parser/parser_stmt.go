package parser

import (
	"aster-lang/internal/ast"
	"aster-lang/internal/diag"
	"aster-lang/internal/lexer"
)

func (p *Parser) parseBlock() ast.StmtID {
	lb, ok := p.expect(lexer.LBrace)
	if !ok {
		return ast.NoStmt
	}
	var stmts []ast.StmtID
	p.skipSemis()
	for p.cur().Kind != lexer.RBrace && p.cur().Kind != lexer.EOF {
		s := p.parseStmt()
		if s != ast.NoStmt {
			stmts = append(stmts, s)
		}
		p.skipSemis()
	}
	rb, _ := p.expect(lexer.RBrace)
	return p.file.AddStmt(ast.Stmt{
		Kind:  ast.StmtBlock,
		Span:  diag.Span{File: lb.Span.File, Start: lb.Span.Start, End: rb.Span.End},
		Stmts: stmts,
	})
}

func (p *Parser) parseStmt() ast.StmtID {
	switch p.cur().Kind {
	case lexer.KwLet:
		return p.parseBinding(ast.StmtLet)
	case lexer.KwVar:
		return p.parseBinding(ast.StmtVar)
	case lexer.KwReturn:
		return p.parseReturn()
	case lexer.KwIf:
		return p.parseIf()
	case lexer.KwWhile:
		return p.parseWhile()
	case lexer.KwFor:
		return p.parseFor()
	case lexer.KwMatch:
		return p.parseMatch()
	case lexer.KwBreak:
		tok := p.advance()
		return p.file.AddStmt(ast.Stmt{Kind: ast.StmtBreak, Span: tok.Span})
	case lexer.KwContinue:
		tok := p.advance()
		return p.file.AddStmt(ast.Stmt{Kind: ast.StmtContinue, Span: tok.Span})
	case lexer.LBrace:
		return p.parseBlock()
	case lexer.KwUnsafe:
		p.advance()
		b := p.parseBlock()
		if b != ast.NoStmt {
			p.file.Stmts[b].Unsafe = true
		}
		return b
	case lexer.KwConst:
		p.diags.Add(p.cur().Span, "constants are declared outside functions; use `let` here")
		p.advance()
		return ast.NoStmt
	default:
		lhs := p.parseExpr(0)
		if lhs == ast.NoExpr {
			p.advance()
			return ast.NoStmt
		}
		if op, width := p.operator(); isAssignOp(op) {
			for ; width > 0; width-- {
				p.advance()
			}
			rhs := p.parseExpr(0)
			if rhs == ast.NoExpr {
				return ast.NoStmt
			}
			return p.file.AddStmt(ast.Stmt{
				Kind:   ast.StmtAssign,
				Span:   diag.Span{File: p.file.Exprs[lhs].Span.File, Start: p.file.Exprs[lhs].Span.Start, End: p.file.Exprs[rhs].Span.End},
				Target: lhs,
				Op:     op,
				Expr:   rhs,
			})
		}
		return p.file.AddStmt(ast.Stmt{
			Kind: ast.StmtExpr,
			Span: p.file.Exprs[lhs].Span,
			Expr: lhs,
		})
	}
}

func isAssignOp(k lexer.Kind) bool {
	switch k {
	case lexer.Assign, lexer.PlusEq, lexer.MinusEq, lexer.StarEq, lexer.SlashEq, lexer.PercentEq,
		lexer.AmpEq, lexer.PipeEq, lexer.CaretEq, lexer.ShlEq, lexer.ShrEq:
		return true
	default:
		return false
	}
}

func (p *Parser) parseBinding(kind ast.StmtKind) ast.StmtID {
	kw := p.advance()
	name, ok := p.expect(lexer.Ident)
	if !ok {
		return ast.NoStmt
	}
	typ := ast.NoType
	if p.cur().Kind == lexer.Colon {
		p.advance()
		typ = p.parseType()
	}
	if _, ok := p.expect(lexer.Assign); !ok {
		return ast.NoStmt
	}
	rhs := p.parseExpr(0)
	if rhs == ast.NoExpr {
		return ast.NoStmt
	}
	return p.file.AddStmt(ast.Stmt{
		Kind: kind,
		Span: diag.Span{File: kw.Span.File, Start: kw.Span.Start, End: p.file.Exprs[rhs].Span.End},
		Name: name.Text,
		Type: typ,
		Expr: rhs,
	})
}

func (p *Parser) parseReturn() ast.StmtID {
	kw := p.advance()
	if p.cur().Kind == lexer.Semi || p.cur().Kind == lexer.RBrace || p.cur().Kind == lexer.Comma || p.cur().Kind == lexer.EOF {
		return p.file.AddStmt(ast.Stmt{
			Kind: ast.StmtReturn,
			Span: kw.Span,
			Expr: ast.NoExpr,
		})
	}
	val := p.parseExpr(0)
	if val == ast.NoExpr {
		return ast.NoStmt
	}
	return p.file.AddStmt(ast.Stmt{
		Kind: ast.StmtReturn,
		Span: diag.Span{File: kw.Span.File, Start: kw.Span.Start, End: p.file.Exprs[val].Span.End},
		Expr: val,
	})
}

func (p *Parser) parseHeaderExpr() ast.ExprID {
	prev := p.allowStructLit
	p.allowStructLit = false
	e := p.parseExpr(0)
	p.allowStructLit = prev
	return e
}

func (p *Parser) parseIf() ast.StmtID {
	kw := p.advance()
	cond := p.parseHeaderExpr()
	if cond == ast.NoExpr {
		return ast.NoStmt
	}
	thenBlock := p.parseBlock()
	elseBody := ast.NoStmt
	end := kw.Span.End
	if thenBlock != ast.NoStmt {
		end = p.file.Stmts[thenBlock].Span.End
	}
	if p.cur().Kind == lexer.KwElse {
		p.advance()
		if p.cur().Kind == lexer.KwIf {
			elseBody = p.parseIf()
		} else {
			elseBody = p.parseBlock()
		}
		if elseBody != ast.NoStmt {
			end = p.file.Stmts[elseBody].Span.End
		}
	}
	return p.file.AddStmt(ast.Stmt{
		Kind:     ast.StmtIf,
		Span:     diag.Span{File: kw.Span.File, Start: kw.Span.Start, End: end},
		Expr:     cond,
		Body:     thenBlock,
		ElseBody: elseBody,
	})
}

func (p *Parser) parseWhile() ast.StmtID {
	kw := p.advance()
	cond := p.parseHeaderExpr()
	if cond == ast.NoExpr {
		return ast.NoStmt
	}
	body := p.parseBlock()
	end := kw.Span.End
	if body != ast.NoStmt {
		end = p.file.Stmts[body].Span.End
	}
	return p.file.AddStmt(ast.Stmt{
		Kind: ast.StmtWhile,
		Span: diag.Span{File: kw.Span.File, Start: kw.Span.Start, End: end},
		Expr: cond,
		Body: body,
	})
}

func (p *Parser) parseFor() ast.StmtID {
	kw := p.advance()
	varTok, ok := p.expect(lexer.Ident)
	if !ok {
		return ast.NoStmt
	}
	if _, ok := p.expect(lexer.KwIn); !ok {
		return ast.NoStmt
	}
	iter := p.parseHeaderExpr()
	if iter == ast.NoExpr {
		return ast.NoStmt
	}
	body := p.parseBlock()
	end := kw.Span.End
	if body != ast.NoStmt {
		end = p.file.Stmts[body].Span.End
	}
	return p.file.AddStmt(ast.Stmt{
		Kind: ast.StmtFor,
		Span: diag.Span{File: kw.Span.File, Start: kw.Span.Start, End: end},
		Name: varTok.Text,
		Expr: iter,
		Body: body,
	})
}

func (p *Parser) parseMatch() ast.StmtID {
	kw := p.advance()
	sink := false
	if p.cur().Kind == lexer.KwSink {
		p.advance()
		sink = true
	}
	scrutinee := p.parseHeaderExpr()
	if scrutinee == ast.NoExpr {
		return ast.NoStmt
	}
	if _, ok := p.expect(lexer.LBrace); !ok {
		return ast.NoStmt
	}
	var arms []ast.MatchArm
	p.skipSemis()
	for p.cur().Kind != lexer.RBrace && p.cur().Kind != lexer.EOF {
		pat, ok := p.parsePattern()
		if !ok {
			p.advance()
			p.skipSemis()
			continue
		}
		if _, ok := p.expect(lexer.FatArrow); !ok {
			break
		}
		body := p.parseStmt()
		end := pat.Span.End
		if body != ast.NoStmt {
			end = p.file.Stmts[body].Span.End
		}
		arms = append(arms, ast.MatchArm{
			Pattern: pat,
			Body:    body,
			Span:    diag.Span{File: pat.Span.File, Start: pat.Span.Start, End: end},
		})
		if p.cur().Kind == lexer.Comma {
			p.advance()
		}
		p.skipSemis()
	}
	rb, _ := p.expect(lexer.RBrace)
	return p.file.AddStmt(ast.Stmt{
		Kind: ast.StmtMatch,
		Span: diag.Span{File: kw.Span.File, Start: kw.Span.Start, End: rb.Span.End},
		Expr: scrutinee,
		Arms: arms,
		Sink: sink,
	})
}

func (p *Parser) parsePattern() (ast.Pattern, bool) {
	tok := p.cur()
	switch tok.Kind {
	case lexer.Minus:
		p.advance()
		num, ok := p.expect(lexer.IntLit)
		return ast.Pattern{Kind: ast.PatInt, Span: diag.Span{File: tok.Span.File, Start: tok.Span.Start, End: num.Span.End}, Name: "-" + num.Text}, ok
	case lexer.IntLit:
		p.advance()
		return ast.Pattern{Kind: ast.PatInt, Span: tok.Span, Name: tok.Text}, true
	case lexer.KwTrue:
		p.advance()
		return ast.Pattern{Kind: ast.PatBool, Span: tok.Span, BoolVal: true}, true
	case lexer.KwFalse:
		p.advance()
		return ast.Pattern{Kind: ast.PatBool, Span: tok.Span, BoolVal: false}, true
	case lexer.Ident:
		p.advance()
		if tok.Text == "_" {
			return ast.Pattern{Kind: ast.PatWildcard, Span: tok.Span}, true
		}
		enumName := ""
		varName := tok.Text
		end := tok.Span.End
		if p.cur().Kind == lexer.Dot {
			p.advance()
			vTok, ok := p.expect(lexer.Ident)
			if !ok {
				return ast.Pattern{}, false
			}
			enumName = tok.Text
			varName = vTok.Text
			end = vTok.Span.End
		}
		binding := ""
		if p.cur().Kind == lexer.LParen {
			p.advance()
			bTok, ok := p.expect(lexer.Ident)
			if !ok {
				return ast.Pattern{}, false
			}
			binding = bTok.Text
			rp, _ := p.expect(lexer.RParen)
			end = rp.Span.End
		}
		return ast.Pattern{
			Kind:     ast.PatVariant,
			Span:     diag.Span{File: tok.Span.File, Start: tok.Span.Start, End: end},
			EnumName: enumName,
			Name:     varName,
			Binding:  binding,
		}, true
	default:
		p.diags.Add(tok.Span, "expected pattern, got %s", tok.Kind)
		return ast.Pattern{}, false
	}
}

// --- Pratt Expression Parser ---
