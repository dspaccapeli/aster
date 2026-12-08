package parser

import (
	"aster-lang/internal/ast"
	"aster-lang/internal/diag"
	"aster-lang/internal/lexer"
)

type Parser struct {
	file  *ast.File
	toks  []lexer.Token
	pos   int
	diags *diag.Bag
}

func Parse(fileID int, toks []lexer.Token, diags *diag.Bag) *ast.File {
	p := &Parser{
		file:  &ast.File{FileID: fileID},
		toks:  toks,
		diags: diags,
	}
	p.parseFile()
	return p.file
}

func (p *Parser) cur() lexer.Token {
	if p.pos >= len(p.toks) {
		return p.toks[len(p.toks)-1]
	}
	return p.toks[p.pos]
}

func (p *Parser) peek(off int) lexer.Token {
	idx := p.pos + off
	if idx >= len(p.toks) {
		return p.toks[len(p.toks)-1]
	}
	return p.toks[idx]
}

func (p *Parser) advance() lexer.Token {
	tok := p.cur()
	if p.pos < len(p.toks)-1 {
		p.pos++
	}
	return tok
}

func (p *Parser) skipSemis() {
	for p.cur().Kind == lexer.Semi {
		p.advance()
	}
}

func (p *Parser) expect(k lexer.Kind) (lexer.Token, bool) {
	if p.cur().Kind == k {
		return p.advance(), true
	}
	p.diags.Add(p.cur().Span, "expected %s, got %s", k, p.cur().Kind)
	return p.cur(), false
}

func (p *Parser) parseFile() {
	p.skipSemis()
	for p.cur().Kind != lexer.EOF {
		var id ast.DeclID
		switch p.cur().Kind {
		case lexer.KwFn:
			id = p.parseFnDecl()
		case lexer.KwExtern:
			id = p.parseExternFnDecl()
		default:
			p.diags.Add(p.cur().Span, "expected top-level declaration, got %s", p.cur().Kind)
			p.advance()
			p.skipSemis()
			continue
		}
		if id != ast.NoDecl {
			p.file.Top = append(p.file.Top, id)
		}
		p.skipSemis()
	}
}

func (p *Parser) parseExternFnDecl() ast.DeclID {
	start := p.advance().Span // 'extern'
	abiTok, ok := p.expect(lexer.StrLit)
	if !ok {
		return ast.NoDecl
	}
	if _, ok := p.expect(lexer.KwFn); !ok {
		return ast.NoDecl
	}
	name, params, retType, endSpan, ok := p.parseFnSig()
	if !ok {
		return ast.NoDecl
	}
	return p.file.AddDecl(ast.Decl{
		Kind:       ast.DeclExternFn,
		Span:       diag.Span{File: start.File, Start: start.Start, End: endSpan.End},
		Name:       name,
		ABI:        abiTok.Text,
		Params:     params,
		ReturnType: retType,
		Body:       ast.NoStmt,
	})
}

func (p *Parser) parseFnDecl() ast.DeclID {
	start := p.advance().Span // 'fn'
	name, params, retType, _, ok := p.parseFnSig()
	if !ok {
		return ast.NoDecl
	}
	body := p.parseBlock()
	end := start.End
	if body != ast.NoStmt {
		end = p.file.Stmts[body].Span.End
	}
	return p.file.AddDecl(ast.Decl{
		Kind:       ast.DeclFn,
		Span:       diag.Span{File: start.File, Start: start.Start, End: end},
		Name:       name,
		Params:     params,
		ReturnType: retType,
		Body:       body,
	})
}

func (p *Parser) parseFnSig() (string, []ast.Param, ast.TypeID, diag.Span, bool) {
	nameTok, ok := p.expect(lexer.Ident)
	if !ok {
		return "", nil, ast.NoType, nameTok.Span, false
	}
	if _, ok := p.expect(lexer.LParen); !ok {
		return "", nil, ast.NoType, nameTok.Span, false
	}
	var params []ast.Param
	for p.cur().Kind != lexer.RParen && p.cur().Kind != lexer.EOF {
		pName, ok := p.expect(lexer.Ident)
		if !ok {
			return "", nil, ast.NoType, pName.Span, false
		}
		if _, ok := p.expect(lexer.Colon); !ok {
			return "", nil, ast.NoType, pName.Span, false
		}
		pType := p.parseType()
		if pType == ast.NoType {
			return "", nil, ast.NoType, pName.Span, false
		}
		params = append(params, ast.Param{
			Name: pName.Text,
			Type: pType,
			Span: diag.Span{File: pName.Span.File, Start: pName.Span.Start, End: p.file.Types[pType].Span.End},
		})
		if p.cur().Kind == lexer.Comma {
			p.advance()
		} else {
			break
		}
	}
	rp, ok := p.expect(lexer.RParen)
	if !ok {
		return "", nil, ast.NoType, rp.Span, false
	}
	retType := ast.NoType
	endSpan := rp.Span
	if p.cur().Kind == lexer.Arrow {
		p.advance()
		retType = p.parseType()
		if retType == ast.NoType {
			return "", nil, ast.NoType, rp.Span, false
		}
		endSpan = p.file.Types[retType].Span
	}
	return nameTok.Text, params, retType, endSpan, true
}

func (p *Parser) parseType() ast.TypeID {
	tok := p.cur()
	if tok.Kind == lexer.Ident || tok.Kind == lexer.KwVoid {
		p.advance()
		return p.file.AddType(ast.TypeExpr{
			Kind: ast.TypeNamed,
			Span: tok.Span,
			Name: tok.Text,
		})
	}
	p.diags.Add(tok.Span, "expected type, got %s", tok.Kind)
	return ast.NoType
}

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
	case lexer.LBrace:
		return p.parseBlock()
	default:
		// Assignment: ident (= | += | -= | *= | /=) expr
		if p.cur().Kind == lexer.Ident && isAssignOp(p.peek(1).Kind) {
			return p.parseAssign()
		}
		expr := p.parseExpr(0)
		if expr == ast.NoExpr {
			p.advance()
			return ast.NoStmt
		}
		return p.file.AddStmt(ast.Stmt{
			Kind: ast.StmtExpr,
			Span: p.file.Exprs[expr].Span,
			Expr: expr,
		})
	}
}

func isAssignOp(k lexer.Kind) bool {
	switch k {
	case lexer.Assign, lexer.PlusEq, lexer.MinusEq, lexer.StarEq, lexer.SlashEq:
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

func (p *Parser) parseAssign() ast.StmtID {
	name := p.advance()
	op := p.advance()
	rhs := p.parseExpr(0)
	if rhs == ast.NoExpr {
		return ast.NoStmt
	}
	return p.file.AddStmt(ast.Stmt{
		Kind: ast.StmtAssign,
		Span: diag.Span{File: name.Span.File, Start: name.Span.Start, End: p.file.Exprs[rhs].Span.End},
		Name: name.Text,
		Op:   op.Kind,
		Expr: rhs,
	})
}

func (p *Parser) parseReturn() ast.StmtID {
	kw := p.advance()
	if p.cur().Kind == lexer.Semi || p.cur().Kind == lexer.RBrace || p.cur().Kind == lexer.EOF {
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

func (p *Parser) parseIf() ast.StmtID {
	kw := p.advance()
	cond := p.parseExpr(0)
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
	cond := p.parseExpr(0)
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

// --- Pratt Expression Parser ---

func binaryPrec(k lexer.Kind) int {
	switch k {
	case lexer.OrOr:
		return 1
	case lexer.AndAnd:
		return 2
	case lexer.Eq, lexer.NotEq:
		return 3
	case lexer.Lt, lexer.LtEq, lexer.Gt, lexer.GtEq:
		return 4
	case lexer.Plus, lexer.Minus:
		return 5
	case lexer.Star, lexer.Slash, lexer.Percent:
		return 6
	default:
		return 0
	}
}

func (p *Parser) parseExpr(minPrec int) ast.ExprID {
	lhs := p.parsePrefix()
	if lhs == ast.NoExpr {
		return ast.NoExpr
	}

	for {
		// Postfix call: expr(arg1, arg2, ...)
		if p.cur().Kind == lexer.LParen {
			p.advance()
			var args []ast.ExprID
			for p.cur().Kind != lexer.RParen && p.cur().Kind != lexer.EOF {
				arg := p.parseExpr(0)
				if arg == ast.NoExpr {
					break
				}
				args = append(args, arg)
				if p.cur().Kind == lexer.Comma {
					p.advance()
				} else {
					break
				}
			}
			rp, _ := p.expect(lexer.RParen)
			lhs = p.file.AddExpr(ast.Expr{
				Kind: ast.ExprCall,
				Span: diag.Span{File: p.file.Exprs[lhs].Span.File, Start: p.file.Exprs[lhs].Span.Start, End: rp.Span.End},
				LHS:  lhs,
				Args: args,
			})
			continue
		}

		prec := binaryPrec(p.cur().Kind)
		if prec == 0 || prec <= minPrec {
			break
		}
		op := p.advance()
		rhs := p.parseExpr(prec)
		if rhs == ast.NoExpr {
			return ast.NoExpr
		}
		lhs = p.file.AddExpr(ast.Expr{
			Kind: ast.ExprBinary,
			Span: diag.Span{File: p.file.Exprs[lhs].Span.File, Start: p.file.Exprs[lhs].Span.Start, End: p.file.Exprs[rhs].Span.End},
			Op:   op.Kind,
			LHS:  lhs,
			RHS:  rhs,
		})
	}
	return lhs
}

func (p *Parser) parsePrefix() ast.ExprID {
	tok := p.cur()
	switch tok.Kind {
	case lexer.IntLit:
		p.advance()
		return p.file.AddExpr(ast.Expr{Kind: ast.ExprIntLit, Span: tok.Span, Text: tok.Text})
	case lexer.KwTrue:
		p.advance()
		return p.file.AddExpr(ast.Expr{Kind: ast.ExprBoolLit, Span: tok.Span, BoolVal: true})
	case lexer.KwFalse:
		p.advance()
		return p.file.AddExpr(ast.Expr{Kind: ast.ExprBoolLit, Span: tok.Span, BoolVal: false})
	case lexer.StrLit:
		p.advance()
		return p.file.AddExpr(ast.Expr{Kind: ast.ExprStrLit, Span: tok.Span, Text: tok.Text})
	case lexer.Ident:
		p.advance()
		return p.file.AddExpr(ast.Expr{Kind: ast.ExprIdent, Span: tok.Span, Text: tok.Text})
	case lexer.Minus, lexer.Bang:
		p.advance()
		operand := p.parseExpr(7)
		if operand == ast.NoExpr {
			return ast.NoExpr
		}
		return p.file.AddExpr(ast.Expr{
			Kind: ast.ExprUnary,
			Span: diag.Span{File: tok.Span.File, Start: tok.Span.Start, End: p.file.Exprs[operand].Span.End},
			Op:   tok.Kind,
			LHS:  operand,
		})
	case lexer.LParen:
		p.advance()
		inner := p.parseExpr(0)
		p.expect(lexer.RParen)
		return inner
	default:
		p.diags.Add(tok.Span, "expected expression, got %s", tok.Kind)
		return ast.NoExpr
	}
}
