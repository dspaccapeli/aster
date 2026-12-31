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
	stmts := p.parseStmts()
	rb, _ := p.expect(lexer.RBrace)
	return p.file.AddStmt(ast.Stmt{
		Kind:  ast.StmtBlock,
		Span:  lb.Span.To(rb.Span),
		Stmts: stmts,
	})
}

// parseStmts parses the statements up to the end of the block. Those after a `let ... else` become part of it.
func (p *Parser) parseStmts() []ast.StmtID {
	var stmts []ast.StmtID
	p.skipSemis()
	for p.cur().Kind != lexer.RBrace && p.cur().Kind != lexer.EOF {
		s := p.parseStmt()
		if s != ast.NoStmt {
			stmts = append(stmts, s)
			if p.file.Stmts[s].LetElse {
				p.parseLetElseRest(s)
				break
			}
		}
		p.skipSemis()
	}
	return stmts
}

func (p *Parser) parseStmt() ast.StmtID {
	p.skipRustAttrs()
	switch p.cur().Kind {
	case lexer.KwLet:
		if p.atUnpack() {
			return p.parseUnpack()
		}
		if next := p.peek(2).Kind; p.peek(1).Kind == lexer.Ident && (next == lexer.Dot || next == lexer.LParen || next == lexer.Colon && p.peek(3).Kind == lexer.Colon) {
			return p.parseLetElse()
		}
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
		if p.peek(1).Kind == lexer.KwFn {
			return p.parseLocalDecl()
		}
		p.advance()
		b := p.parseBlock()
		if b != ast.NoStmt {
			p.file.Stmts[b].Unsafe = true
		}
		return b
	case lexer.KwConst:
		if p.atConstAssert() {
			return p.parseLocalDecl()
		}
		return p.parseBinding(ast.StmtConst)
	case lexer.KwFn, lexer.KwStruct, lexer.KwEnum, lexer.At, lexer.KwPub:
		return p.parseLocalDecl()
	default:
		if tok := p.cur(); tok.Kind == lexer.Ident && tok.Text == "_" && p.peek(1).Kind == lexer.Assign {
			return p.parseDiscard()
		}
		if p.atRustLoop() {
			return p.parseLoop()
		}
		if p.atShortDecl() {
			return p.parseShortDecl()
		}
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
				Span:   p.file.Exprs[lhs].Span.To(p.file.Exprs[rhs].Span),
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

func (p *Parser) parseLocalDecl() ast.StmtID {
	attrs := p.parseAttrs()
	if p.cur().Kind == lexer.KwPub {
		pubTok := p.advance()
		p.diags.Add(pubTok.Span, "'pub' is not allowed on local declarations")
		if p.cur().Kind == lexer.KwConst && !p.atConstAssert() {
			if len(attrs) > 0 {
				p.diags.Add(attrs[0].Span, "attributes are not supported on constants")
			}
			return p.parseBinding(ast.StmtConst)
		}
	}
	unsafe := false
	var unsafeTok lexer.Token
	if p.cur().Kind == lexer.KwUnsafe {
		unsafe = true
		unsafeTok = p.advance()
		if p.cur().Kind != lexer.KwFn {
			p.diags.Add(p.cur().Span, "expected 'fn' after 'unsafe', got %s", p.cur().Kind)
			return ast.NoStmt
		}
	}
	var id ast.DeclID
	switch kind := p.cur().Kind; {
	case kind == lexer.KwFn:
		id = p.parseFnDecl(false, attrs)
		if unsafe && id != ast.NoDecl {
			d := &p.file.Decls[id]
			d.Unsafe = true
			d.Span = unsafeTok.Span.To(d.Span)
		}
	case kind == lexer.KwStruct:
		id = p.parseStructDecl(false, attrs)
	case kind == lexer.KwEnum:
		id = p.parseEnumDecl(false, attrs)
	case p.atConstAssert():
		id = p.parseConstAssert(false, attrs)
	default:
		p.diags.Add(p.cur().Span, "expected 'fn', 'struct', or 'enum' in local declaration, got %s", p.cur().Kind)
		if p.cur().Kind != lexer.RBrace && p.cur().Kind != lexer.EOF {
			p.advance()
		}
		return ast.NoStmt
	}
	if id == ast.NoDecl {
		return ast.NoStmt
	}
	span := p.file.Decls[id].Span
	if len(attrs) > 0 {
		span = attrs[0].Span.To(span)
	}
	return p.file.AddStmt(ast.Stmt{
		Kind: ast.StmtDecl,
		Span: span,
		Decl: id,
	})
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

// declaredName parses the name that a let, var or const declares.
func (p *Parser) declaredName() (lexer.Token, bool) {
	name, ok := p.expect(lexer.Ident)
	if ok && name.Text == "_" {
		p.diags.Add(name.Span, "`_` is not a name, so it cannot be declared; `_ = ...` ignores a value")
	}
	return name, ok
}

func (p *Parser) parseBinding(kind ast.StmtKind) ast.StmtID {
	kw := p.advance()
	if p.atMut() {
		p.diags.Add(kw.Span.To(p.advance().Span), "Aster has no `mut`: a variable that changes is declared with `var`, as in `var %s = ...`", p.cur().Text)
		kind = ast.StmtVar
	}
	name, ok := p.declaredName()
	if !ok {
		return ast.NoStmt
	}
	typ := ast.NoType
	if p.accept(lexer.Colon) {
		typ = p.parseType()
	}
	if _, ok := p.expect(lexer.Assign); !ok {
		return ast.NoStmt
	}
	rhs := p.parseExpr(0)
	if rhs == ast.NoExpr {
		return ast.NoStmt
	}
	if p.cur().Kind == lexer.KwElse {
		p.diags.Add(p.cur().Span, "`else` goes with a pattern, as in `let Option.Some(%s) = ... else { ... }`; a name matches every value", name.Text)
		p.advance()
		p.parseBlock()
	}
	return p.file.AddStmt(ast.Stmt{
		Kind: kind,
		Span: kw.Span.To(p.file.Exprs[rhs].Span),
		Name: name.Text,
		Type: typ,
		Expr: rhs,
	})
}

// parseDiscard parses `_ = x`, which evaluates x and drops what it gives: a let without a name.
func (p *Parser) parseDiscard() ast.StmtID {
	name := p.advance()
	p.advance()
	value := p.parseExpr(0)
	if value == ast.NoExpr {
		return ast.NoStmt
	}
	return p.file.AddStmt(ast.Stmt{
		Kind: ast.StmtLet,
		Span: name.Span.To(p.file.Exprs[value].Span),
		Name: name.Text,
		Type: ast.NoType,
		Expr: value,
	})
}

// atUnpack reports whether a let takes a value apart: `let P {`, `let pkg.P {` or `let [`.
func (p *Parser) atUnpack() bool {
	switch p.peek(1).Kind {
	case lexer.LBracket:
		return true
	case lexer.Ident:
		return p.peek(2).Kind == lexer.LBrace || p.peek(2).Kind == lexer.Dot && p.peek(3).Kind == lexer.Ident && p.peek(4).Kind == lexer.LBrace
	}
	return false
}

// parseUnpack parses `let P { a, b: x, c: _ } = [sink] v` and `let [a, _] = [sink] v`.
func (p *Parser) parseUnpack() ast.StmtID {
	kw := p.advance()
	start := p.cur().Span
	u := &ast.Unpack{}
	closing := lexer.RBrace
	if p.accept(lexer.LBracket) {
		u.Array, closing = true, lexer.RBracket
	} else {
		u.Name = p.advance().Text
		if p.accept(lexer.Dot) {
			u.Qualifier, u.Name = []string{u.Name}, p.advance().Text
		}
		p.advance() // the brace
	}
	p.skipSemis()
	for p.cur().Kind != closing && p.cur().Kind != lexer.EOF {
		tok, ok := p.expect(lexer.Ident)
		if !ok {
			return ast.NoStmt
		}
		part := ast.UnpackPart{Name: tok.Text, Span: tok.Span}
		if !u.Array {
			part.Field = tok.Text
			if p.accept(lexer.Colon) {
				name, ok := p.expect(lexer.Ident)
				if !ok {
					return ast.NoStmt
				}
				part.Name, part.Span = name.Text, tok.Span.To(name.Span)
			}
		}
		u.Parts = append(u.Parts, part)
		p.skipSemis()
		if !p.accept(lexer.Comma) {
			break
		}
		p.skipSemis()
	}
	end, ok := p.expect(closing)
	if !ok {
		return ast.NoStmt
	}
	u.Span = start.To(end.Span)
	if _, ok := p.expect(lexer.Assign); !ok {
		return ast.NoStmt
	}
	sink := p.accept(lexer.KwSink)
	value := p.parseExpr(0)
	if value == ast.NoExpr {
		return ast.NoStmt
	}
	return p.file.AddStmt(ast.Stmt{
		Kind:   ast.StmtUnpack,
		Span:   kw.Span.To(p.file.Exprs[value].Span),
		Unpack: u,
		Sink:   sink,
		Expr:   value,
	})
}

// parseLetElse parses `let P = [sink] x else { ... }`, without what follows it, as a match (see ast.File.LetElseRest).
func (p *Parser) parseLetElse() ast.StmtID {
	kw := p.advance()
	pat, ok := p.parsePattern()
	if !ok {
		return ast.NoStmt
	}
	if _, ok := p.expect(lexer.Assign); !ok {
		return ast.NoStmt
	}
	sink := p.accept(lexer.KwSink)
	value := p.parseExpr(0)
	if value == ast.NoExpr {
		return ast.NoStmt
	}
	if p.cur().Kind != lexer.KwElse {
		p.diags.Add(kw.Span.To(p.file.Exprs[value].Span), "the value may not match this pattern: add `else { ... }` on the same line, with a block that leaves, such as by `return`")
		return ast.NoStmt
	}
	p.advance()
	elseBlock := p.parseBlock()
	if elseBlock == ast.NoStmt {
		return ast.NoStmt
	}
	elseSpan := p.file.Stmts[elseBlock].Span
	restSpan := diag.Span{File: elseSpan.File, Start: elseSpan.End, End: elseSpan.End}
	rest := p.file.AddStmt(ast.Stmt{Kind: ast.StmtBlock, Span: restSpan})
	return p.file.AddStmt(ast.Stmt{
		Kind:    ast.StmtMatch,
		Span:    kw.Span.To(elseSpan),
		Expr:    value,
		Sink:    sink,
		LetElse: true,
		Arms: []ast.MatchArm{
			{Patterns: []ast.Pattern{pat}, Body: rest, Span: restSpan},
			{Patterns: []ast.Pattern{{Kind: ast.PatWildcard, Span: elseSpan}}, Body: elseBlock, Span: elseSpan},
		},
	})
}

// parseLetElseRest parses the rest of the block that the `let ... else` sid is in, into its first arm.
func (p *Parser) parseLetElseRest(sid ast.StmtID) {
	stmts := p.parseStmts()
	end := p.cur().Span.Start // of the brace that ends the block
	s := &p.file.Stmts[sid]
	rest := &p.file.Stmts[s.Arms[0].Body]
	rest.Stmts = stmts
	rest.Span.End, s.Arms[0].Span.End, s.Span.End = end, end, end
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
		Span: kw.Span.To(p.file.Exprs[val].Span),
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
	if p.cur().Kind == lexer.KwLet {
		return p.parseLetCondition(kw)
	}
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
	if p.accept(lexer.KwElse) {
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
	if p.cur().Kind == lexer.KwLet {
		return p.parseLetCondition(kw)
	}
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
	if p.skipGoFor(kw) {
		return ast.NoStmt
	}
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
	sink := p.accept(lexer.KwSink)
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
		pats := []ast.Pattern{pat}
		for ok && p.accept(lexer.Pipe) {
			pat, ok = p.parsePattern()
			pats = append(pats, pat)
		}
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
			Patterns: pats,
			Body:     body,
			Span:     diag.Span{File: pat.Span.File, Start: pats[0].Span.Start, End: end},
		})
		p.accept(lexer.Comma)
		p.skipSemis()
	}
	rb, _ := p.expect(lexer.RBrace)
	return p.file.AddStmt(ast.Stmt{
		Kind: ast.StmtMatch,
		Span: kw.Span.To(rb.Span),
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
		return ast.Pattern{Kind: ast.PatInt, Span: tok.Span.To(num.Span), Name: "-" + num.Text}, ok
	case lexer.IntLit:
		p.advance()
		return ast.Pattern{Kind: ast.PatInt, Span: tok.Span, Name: tok.Text}, true
	case lexer.StrLit:
		p.advance()
		return ast.Pattern{Kind: ast.PatStr, Span: tok.Span, Name: tok.Text}, true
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
		names := []string{tok.Text} // up to three: pkg.Enum.Variant
		end := tok.Span.End
		for len(names) < 3 && p.acceptDot() {
			part, ok := p.expect(lexer.Ident)
			if !ok {
				return ast.Pattern{}, false
			}
			names = append(names, part.Text)
			end = part.Span.End
		}
		binding := ""
		if p.accept(lexer.LParen) {
			bTok, ok := p.expect(lexer.Ident)
			if !ok {
				return ast.Pattern{}, false
			}
			binding = bTok.Text
			rp, _ := p.expect(lexer.RParen)
			end = rp.Span.End
		}
		return ast.Pattern{
			Kind:      ast.PatVariant,
			Span:      diag.Span{File: tok.Span.File, Start: tok.Span.Start, End: end},
			Qualifier: names[:len(names)-1],
			Name:      names[len(names)-1],
			Binding:   binding,
		}, true
	default:
		p.diags.Add(tok.Span, "expected pattern, got %s", tok.Kind)
		return ast.Pattern{}, false
	}
}
