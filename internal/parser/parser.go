package parser

import (
	"strings"

	"aster-lang/internal/ast"
	"aster-lang/internal/diag"
	"aster-lang/internal/lexer"
)

type Parser struct {
	file           *ast.File
	toks           []lexer.Token
	pos            int
	diags          *diag.Bag
	allowStructLit bool
}

func Parse(fileID int, toks []lexer.Token, diags *diag.Bag) *ast.File {
	p := &Parser{
		file:           &ast.File{FileID: fileID},
		toks:           toks,
		diags:          diags,
		allowStructLit: true,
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
	for p.cur().Kind == lexer.KwImport {
		impTok := p.advance()
		pathTok, ok := p.expect(lexer.StrLit)
		if ok {
			alias := pathTok.Text
			if idx := strings.LastIndex(alias, "/"); idx >= 0 {
				alias = alias[idx+1:]
			}
			p.file.Imports = append(p.file.Imports, ast.ImportDecl{
				Path:  pathTok.Text,
				Alias: alias,
				Span:  diag.Span{File: impTok.Span.File, Start: impTok.Span.Start, End: pathTok.Span.End},
			})
		}
		p.skipSemis()
	}
	for p.cur().Kind != lexer.EOF {
		attrs := p.parseAttrs()
		pub := false
		if p.cur().Kind == lexer.KwPub {
			pub = true
			p.advance()
		}
		var id ast.DeclID
		switch p.cur().Kind {
		case lexer.KwFn:
			id = p.parseFnDecl(pub, attrs)
		case lexer.KwExtern:
			id = p.parseExternFnDecl(pub, attrs)
		case lexer.KwStruct:
			id = p.parseStructDecl(pub, attrs)
		case lexer.KwEnum:
			id = p.parseEnumDecl(pub, attrs)
		case lexer.KwTrait:
			id = p.parseTraitDecl(pub, attrs)
		case lexer.KwImpl:
			id = p.parseImplDecl(attrs)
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

func (p *Parser) parseAttrs() []ast.Attr {
	var attrs []ast.Attr
	for p.cur().Kind == lexer.At {
		at := p.advance()
		nameTok, ok := p.expect(lexer.Ident)
		if !ok {
			break
		}
		end := nameTok.Span.End
		var args []string
		if p.cur().Kind == lexer.LParen {
			p.advance()
			for p.cur().Kind != lexer.RParen && p.cur().Kind != lexer.EOF {
				aTok, ok := p.expect(lexer.Ident)
				if !ok {
					break
				}
				args = append(args, aTok.Text)
				if p.cur().Kind == lexer.Comma {
					p.advance()
				} else {
					break
				}
			}
			rp, _ := p.expect(lexer.RParen)
			end = rp.Span.End
		}
		attrs = append(attrs, ast.Attr{
			Name: nameTok.Text,
			Args: args,
			Span: diag.Span{File: at.Span.File, Start: at.Span.Start, End: end},
		})
		p.skipSemis()
	}
	return attrs
}

func (p *Parser) parseTraitDecl(pub bool, attrs []ast.Attr) ast.DeclID {
	start := p.advance().Span // 'trait'
	nameTok, ok := p.expect(lexer.Ident)
	if !ok {
		return ast.NoDecl
	}
	if _, ok := p.expect(lexer.LBrace); !ok {
		return ast.NoDecl
	}
	var methods []ast.DeclID
	p.skipSemis()
	for p.cur().Kind != lexer.RBrace && p.cur().Kind != lexer.EOF {
		if p.cur().Kind == lexer.KwFn {
			fnStart := p.advance().Span
			mName, tparams, params, retType, endSpan, ok := p.parseFnSig()
			if ok {
				mid := p.file.AddDecl(ast.Decl{
					Kind:       ast.DeclFn,
					Span:       diag.Span{File: fnStart.File, Start: fnStart.Start, End: endSpan.End},
					Name:       mName,
					TypeParams: tparams,
					Params:     params,
					ReturnType: retType,
					Body:       ast.NoStmt,
				})
				methods = append(methods, mid)
			}
		} else {
			p.diags.Add(p.cur().Span, "expected method signature in trait block, got %s", p.cur().Kind)
			p.advance()
		}
		p.skipSemis()
	}
	rb, _ := p.expect(lexer.RBrace)
	return p.file.AddDecl(ast.Decl{
		Kind:    ast.DeclTrait,
		Pub:     pub,
		Attrs:   attrs,
		Span:    diag.Span{File: start.File, Start: start.Start, End: rb.Span.End},
		Name:    nameTok.Text,
		Methods: methods,
	})
}

func (p *Parser) parseImplDecl(attrs []ast.Attr) ast.DeclID {
	start := p.advance().Span // 'impl'
	first, ok := p.expect(lexer.Ident)
	if !ok {
		return ast.NoDecl
	}
	traitName := ""
	targetName := first.Text
	if p.cur().Kind == lexer.KwFor {
		p.advance()
		tTok, ok := p.expect(lexer.Ident)
		if !ok {
			return ast.NoDecl
		}
		traitName = first.Text
		targetName = tTok.Text
		if p.cur().Kind == lexer.Dot {
			p.advance()
			subTok, ok := p.expect(lexer.Ident)
			if !ok {
				return ast.NoDecl
			}
			targetName = tTok.Text + "." + subTok.Text
		}
	}
	if _, ok := p.expect(lexer.LBrace); !ok {
		return ast.NoDecl
	}
	var methods []ast.DeclID
	p.skipSemis()
	for p.cur().Kind != lexer.RBrace && p.cur().Kind != lexer.EOF {
		mAttrs := p.parseAttrs()
		mPub := false
		if p.cur().Kind == lexer.KwPub {
			mPub = true
			p.advance()
		}
		if p.cur().Kind == lexer.KwFn {
			mid := p.parseFnDecl(mPub, mAttrs)
			if mid != ast.NoDecl {
				methods = append(methods, mid)
			}
		} else {
			p.diags.Add(p.cur().Span, "expected method declaration in impl block, got %s", p.cur().Kind)
			p.advance()
		}
		p.skipSemis()
	}
	rb, _ := p.expect(lexer.RBrace)
	return p.file.AddDecl(ast.Decl{
		Kind:      ast.DeclImpl,
		Attrs:     attrs,
		Span:      diag.Span{File: start.File, Start: start.Start, End: rb.Span.End},
		Name:      targetName,
		TraitName: traitName,
		Methods:   methods,
	})
}

func (p *Parser) parseStructDecl(pub bool, attrs []ast.Attr) ast.DeclID {
	start := p.advance().Span // 'struct'
	nameTok, ok := p.expect(lexer.Ident)
	if !ok {
		return ast.NoDecl
	}
	if _, ok := p.expect(lexer.LBrace); !ok {
		return ast.NoDecl
	}
	var fields []ast.FieldDecl
	p.skipSemis()
	for p.cur().Kind != lexer.RBrace && p.cur().Kind != lexer.EOF {
		fPub := false
		if p.cur().Kind == lexer.KwPub {
			fPub = true
			p.advance()
		}
		fName, ok := p.expect(lexer.Ident)
		if !ok {
			break
		}
		if _, ok := p.expect(lexer.Colon); !ok {
			break
		}
		fType := p.parseType()
		if fType == ast.NoType {
			break
		}
		fields = append(fields, ast.FieldDecl{
			Pub:  fPub,
			Name: fName.Text,
			Type: fType,
			Span: diag.Span{File: fName.Span.File, Start: fName.Span.Start, End: p.file.Types[fType].Span.End},
		})
		if p.cur().Kind == lexer.Comma {
			p.advance()
		}
		p.skipSemis()
	}
	rb, _ := p.expect(lexer.RBrace)
	return p.file.AddDecl(ast.Decl{
		Kind:   ast.DeclStruct,
		Pub:    pub,
		Attrs:  attrs,
		Span:   diag.Span{File: start.File, Start: start.Start, End: rb.Span.End},
		Name:   nameTok.Text,
		Fields: fields,
	})
}

func (p *Parser) parseEnumDecl(pub bool, attrs []ast.Attr) ast.DeclID {
	start := p.advance().Span // 'enum'
	nameTok, ok := p.expect(lexer.Ident)
	if !ok {
		return ast.NoDecl
	}
	if _, ok := p.expect(lexer.LBrace); !ok {
		return ast.NoDecl
	}
	var variants []ast.VariantDecl
	p.skipSemis()
	for p.cur().Kind != lexer.RBrace && p.cur().Kind != lexer.EOF {
		vName, ok := p.expect(lexer.Ident)
		if !ok {
			break
		}
		payload := ast.NoType
		end := vName.Span.End
		if p.cur().Kind == lexer.LParen {
			p.advance()
			payload = p.parseType()
			rp, _ := p.expect(lexer.RParen)
			end = rp.Span.End
		}
		variants = append(variants, ast.VariantDecl{
			Name:    vName.Text,
			Payload: payload,
			Span:    diag.Span{File: vName.Span.File, Start: vName.Span.Start, End: end},
		})
		if p.cur().Kind == lexer.Comma {
			p.advance()
		}
		p.skipSemis()
	}
	rb, _ := p.expect(lexer.RBrace)
	return p.file.AddDecl(ast.Decl{
		Kind:     ast.DeclEnum,
		Pub:      pub,
		Attrs:    attrs,
		Span:     diag.Span{File: start.File, Start: start.Start, End: rb.Span.End},
		Name:     nameTok.Text,
		Variants: variants,
	})
}

func (p *Parser) parseExternFnDecl(pub bool, attrs []ast.Attr) ast.DeclID {
	start := p.advance().Span // 'extern'
	abiTok, ok := p.expect(lexer.StrLit)
	if !ok {
		return ast.NoDecl
	}
	if _, ok := p.expect(lexer.KwFn); !ok {
		return ast.NoDecl
	}
	name, tparams, params, retType, endSpan, ok := p.parseFnSig()
	if !ok {
		return ast.NoDecl
	}
	return p.file.AddDecl(ast.Decl{
		Kind:       ast.DeclExternFn,
		Pub:        pub,
		Attrs:      attrs,
		Span:       diag.Span{File: start.File, Start: start.Start, End: endSpan.End},
		Name:       name,
		ABI:        abiTok.Text,
		TypeParams: tparams,
		Params:     params,
		ReturnType: retType,
		Body:       ast.NoStmt,
	})
}

func (p *Parser) parseFnDecl(pub bool, attrs []ast.Attr) ast.DeclID {
	start := p.advance().Span // 'fn'
	name, tparams, params, retType, _, ok := p.parseFnSig()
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
		Pub:        pub,
		Attrs:      attrs,
		Span:       diag.Span{File: start.File, Start: start.Start, End: end},
		Name:       name,
		TypeParams: tparams,
		Params:     params,
		ReturnType: retType,
		Body:       body,
	})
}

func (p *Parser) parseParamMode() (ast.ParamMode, bool) {
	switch p.cur().Kind {
	case lexer.KwLet:
		p.advance()
		return ast.ModeLet, true
	case lexer.KwInout:
		p.advance()
		return ast.ModeInout, true
	case lexer.KwSink:
		p.advance()
		return ast.ModeSink, true
	default:
		return ast.ModeLet, false
	}
}

func (p *Parser) parseFnSig() (string, []ast.TypeParam, []ast.Param, ast.TypeID, diag.Span, bool) {
	nameTok, ok := p.expect(lexer.Ident)
	if !ok {
		return "", nil, nil, ast.NoType, nameTok.Span, false
	}
	var tparams []ast.TypeParam
	if p.cur().Kind == lexer.Lt {
		p.advance()
		for p.cur().Kind != lexer.Gt && p.cur().Kind != lexer.EOF {
			tpTok, ok := p.expect(lexer.Ident)
			if !ok {
				return "", nil, nil, ast.NoType, tpTok.Span, false
			}
			bound := ""
			end := tpTok.Span.End
			if p.cur().Kind == lexer.Colon {
				p.advance()
				bTok, ok := p.expect(lexer.Ident)
				if !ok {
					return "", nil, nil, ast.NoType, bTok.Span, false
				}
				bound = bTok.Text
				end = bTok.Span.End
			}
			tparams = append(tparams, ast.TypeParam{
				Name:  tpTok.Text,
				Bound: bound,
				Span:  diag.Span{File: tpTok.Span.File, Start: tpTok.Span.Start, End: end},
			})
			if p.cur().Kind == lexer.Comma {
				p.advance()
			} else {
				break
			}
		}
		if _, ok := p.expect(lexer.Gt); !ok {
			return "", nil, nil, ast.NoType, nameTok.Span, false
		}
	}
	if _, ok := p.expect(lexer.LParen); !ok {
		return "", nil, nil, ast.NoType, nameTok.Span, false
	}
	var params []ast.Param
	for p.cur().Kind != lexer.RParen && p.cur().Kind != lexer.EOF {
		pStart := p.cur().Span
		mode, _ := p.parseParamMode()
		if p.cur().Kind == lexer.KwSelf {
			sTok := p.advance()
			params = append(params, ast.Param{
				Mode:   mode,
				IsSelf: true,
				Name:   "self",
				Type:   ast.NoType,
				Span:   diag.Span{File: pStart.File, Start: pStart.Start, End: sTok.Span.End},
			})
		} else {
			pName, ok := p.expect(lexer.Ident)
			if !ok {
				return "", nil, nil, ast.NoType, pName.Span, false
			}
			if _, ok := p.expect(lexer.Colon); !ok {
				return "", nil, nil, ast.NoType, pName.Span, false
			}
			pType := p.parseType()
			if pType == ast.NoType {
				return "", nil, nil, ast.NoType, pName.Span, false
			}
			params = append(params, ast.Param{
				Mode: mode,
				Name: pName.Text,
				Type: pType,
				Span: diag.Span{File: pStart.File, Start: pStart.Start, End: p.file.Types[pType].Span.End},
			})
		}
		if p.cur().Kind == lexer.Comma {
			p.advance()
		} else {
			break
		}
	}
	rp, ok := p.expect(lexer.RParen)
	if !ok {
		return "", nil, nil, ast.NoType, rp.Span, false
	}
	retType := ast.NoType
	endSpan := rp.Span
	if p.cur().Kind == lexer.Arrow {
		p.advance()
		retType = p.parseType()
		if retType == ast.NoType {
			return "", nil, nil, ast.NoType, rp.Span, false
		}
		endSpan = p.file.Types[retType].Span
	}
	return nameTok.Text, tparams, params, retType, endSpan, true
}

func (p *Parser) parseType() ast.TypeID {
	tok := p.cur()
	if tok.Kind == lexer.KwFn {
		p.advance()
		if _, ok := p.expect(lexer.LParen); !ok {
			return ast.NoType
		}
		var args []ast.TypeID
		var modes []ast.ParamMode
		for p.cur().Kind != lexer.RParen && p.cur().Kind != lexer.EOF {
			mode, _ := p.parseParamMode()
			pt := p.parseType()
			if pt == ast.NoType {
				break
			}
			args = append(args, pt)
			modes = append(modes, mode)
			if p.cur().Kind == lexer.Comma {
				p.advance()
			} else {
				break
			}
		}
		rp, _ := p.expect(lexer.RParen)
		ret := ast.NoType
		end := rp.Span.End
		if p.cur().Kind == lexer.Arrow {
			p.advance()
			ret = p.parseType()
			if ret != ast.NoType {
				end = p.file.Types[ret].Span.End
			}
		}
		return p.file.AddType(ast.TypeExpr{
			Kind:       ast.TypeFn,
			Span:       diag.Span{File: tok.Span.File, Start: tok.Span.Start, End: end},
			Args:       args,
			ParamModes: modes,
			ReturnType: ret,
		})
	}
	if tok.Kind == lexer.Ident || tok.Kind == lexer.KwVoid || tok.Kind == lexer.KwSelfType {
		p.advance()
		pkgQual := ""
		typeName := tok.Text
		end := tok.Span.End
		if tok.Kind == lexer.Ident && p.cur().Kind == lexer.Dot {
			p.advance()
			subTok, ok := p.expect(lexer.Ident)
			if !ok {
				return ast.NoType
			}
			pkgQual = tok.Text
			typeName = subTok.Text
			end = subTok.Span.End
		}
		var args []ast.TypeID
		if p.cur().Kind == lexer.Lt {
			p.advance()
			for p.cur().Kind != lexer.Gt && p.cur().Kind != lexer.EOF {
				arg := p.parseType()
				if arg == ast.NoType {
					break
				}
				args = append(args, arg)
				if p.cur().Kind == lexer.Comma {
					p.advance()
				} else {
					break
				}
			}
			gt, _ := p.expect(lexer.Gt)
			end = gt.Span.End
		}
		return p.file.AddType(ast.TypeExpr{
			Kind: ast.TypeNamed,
			Span: diag.Span{File: tok.Span.File, Start: tok.Span.Start, End: end},
			Pkg:  pkgQual,
			Name: typeName,
			Args: args,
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
	default:
		lhs := p.parseExpr(0)
		if lhs == ast.NoExpr {
			p.advance()
			return ast.NoStmt
		}
		if isAssignOp(p.cur().Kind) {
			op := p.advance()
			rhs := p.parseExpr(0)
			if rhs == ast.NoExpr {
				return ast.NoStmt
			}
			return p.file.AddStmt(ast.Stmt{
				Kind:   ast.StmtAssign,
				Span:   diag.Span{File: p.file.Exprs[lhs].Span.File, Start: p.file.Exprs[lhs].Span.Start, End: p.file.Exprs[rhs].Span.End},
				Target: lhs,
				Op:     op.Kind,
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
	})
}

func (p *Parser) parsePattern() (ast.Pattern, bool) {
	tok := p.cur()
	switch tok.Kind {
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

func binaryPrec(k lexer.Kind) int {
	switch k {
	case lexer.DotDot:
		return 1
	case lexer.OrOr:
		return 2
	case lexer.AndAnd:
		return 3
	case lexer.Eq, lexer.NotEq:
		return 4
	case lexer.Lt, lexer.LtEq, lexer.Gt, lexer.GtEq:
		return 5
	case lexer.Plus, lexer.Minus:
		return 6
	case lexer.Star, lexer.Slash, lexer.Percent:
		return 7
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
		// Postfix call: expr([inout|sink] arg1, ...)
		if p.cur().Kind == lexer.LParen {
			p.advance()
			prev := p.allowStructLit
			p.allowStructLit = true
			var args []ast.ExprID
			var argModes []ast.ParamMode
			for p.cur().Kind != lexer.RParen && p.cur().Kind != lexer.EOF {
				mode, _ := p.parseParamMode()
				arg := p.parseExpr(0)
				if arg == ast.NoExpr {
					break
				}
				args = append(args, arg)
				argModes = append(argModes, mode)
				if p.cur().Kind == lexer.Comma {
					p.advance()
				} else {
					break
				}
			}
			p.allowStructLit = prev
			rp, _ := p.expect(lexer.RParen)
			lhs = p.file.AddExpr(ast.Expr{
				Kind:     ast.ExprCall,
				Span:     diag.Span{File: p.file.Exprs[lhs].Span.File, Start: p.file.Exprs[lhs].Span.Start, End: rp.Span.End},
				LHS:      lhs,
				Args:     args,
				ArgModes: argModes,
			})
			continue
		}

		// Postfix field access: expr.field (or qualified struct literal: pkg.Type { ... })
		if p.cur().Kind == lexer.Dot {
			p.advance()
			fTok, ok := p.expect(lexer.Ident)
			if !ok {
				return ast.NoExpr
			}
			if p.allowStructLit && p.cur().Kind == lexer.LBrace && p.file.Exprs[lhs].Kind == ast.ExprIdent {
				pkgName := p.file.Exprs[lhs].Text
				startSpan := p.file.Exprs[lhs].Span
				lhs = p.parseStructLit(pkgName, fTok, startSpan)
				continue
			}
			lhs = p.file.AddExpr(ast.Expr{
				Kind: ast.ExprField,
				Span: diag.Span{File: p.file.Exprs[lhs].Span.File, Start: p.file.Exprs[lhs].Span.Start, End: fTok.Span.End},
				LHS:  lhs,
				Text: fTok.Text,
			})
			continue
		}

		// Postfix index: expr[idx]
		if p.cur().Kind == lexer.LBracket {
			p.advance()
			idx := p.parseExpr(0)
			rb, _ := p.expect(lexer.RBracket)
			lhs = p.file.AddExpr(ast.Expr{
				Kind: ast.ExprIndex,
				Span: diag.Span{File: p.file.Exprs[lhs].Span.File, Start: p.file.Exprs[lhs].Span.Start, End: rb.Span.End},
				LHS:  lhs,
				RHS:  idx,
			})
			continue
		}

		// Postfix try: expr?
		if p.cur().Kind == lexer.Question {
			q := p.advance()
			lhs = p.file.AddExpr(ast.Expr{
				Kind: ast.ExprTry,
				Span: diag.Span{File: p.file.Exprs[lhs].Span.File, Start: p.file.Exprs[lhs].Span.Start, End: q.Span.End},
				LHS:  lhs,
			})
			continue
		}

		// Postfix cast: expr as Type
		if p.cur().Kind == lexer.KwAs {
			p.advance()
			ct := p.parseType()
			if ct == ast.NoType {
				return ast.NoExpr
			}
			lhs = p.file.AddExpr(ast.Expr{
				Kind:     ast.ExprCast,
				Span:     diag.Span{File: p.file.Exprs[lhs].Span.File, Start: p.file.Exprs[lhs].Span.Start, End: p.file.Types[ct].Span.End},
				LHS:      lhs,
				CastType: ct,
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
		if op.Kind == lexer.DotDot {
			lhs = p.file.AddExpr(ast.Expr{
				Kind: ast.ExprRange,
				Span: diag.Span{File: p.file.Exprs[lhs].Span.File, Start: p.file.Exprs[lhs].Span.Start, End: p.file.Exprs[rhs].Span.End},
				LHS:  lhs,
				RHS:  rhs,
			})
		} else {
			lhs = p.file.AddExpr(ast.Expr{
				Kind: ast.ExprBinary,
				Span: diag.Span{File: p.file.Exprs[lhs].Span.File, Start: p.file.Exprs[lhs].Span.Start, End: p.file.Exprs[rhs].Span.End},
				Op:   op.Kind,
				LHS:  lhs,
				RHS:  rhs,
			})
		}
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
	case lexer.KwSelf:
		p.advance()
		return p.file.AddExpr(ast.Expr{Kind: ast.ExprIdent, Span: tok.Span, Text: "self"})
	case lexer.Ident:
		p.advance()
		// Struct literal: Name { field: expr, ... }
		if p.allowStructLit && p.cur().Kind == lexer.LBrace {
			return p.parseStructLit("", tok, tok.Span)
		}
		// Generic enum qualifier: Option<i32>.Some(...) or Result<i32, E>.Ok(...)
		if (tok.Text == "Option" || tok.Text == "Result") && p.cur().Kind == lexer.Lt {
			p.advance()
			var targs []ast.TypeID
			for p.cur().Kind != lexer.Gt && p.cur().Kind != lexer.EOF {
				ta := p.parseType()
				if ta == ast.NoType {
					break
				}
				targs = append(targs, ta)
				if p.cur().Kind == lexer.Comma {
					p.advance()
				} else {
					break
				}
			}
			gt, _ := p.expect(lexer.Gt)
			return p.file.AddExpr(ast.Expr{
				Kind:     ast.ExprIdent,
				Span:     diag.Span{File: tok.Span.File, Start: tok.Span.Start, End: gt.Span.End},
				Text:     tok.Text,
				TypeArgs: targs,
			})
		}
		return p.file.AddExpr(ast.Expr{Kind: ast.ExprIdent, Span: tok.Span, Text: tok.Text})
	case lexer.LBracket:
		// Slice literal: [e1, e2, ...]
		p.advance()
		var elems []ast.ExprID
		for p.cur().Kind != lexer.RBracket && p.cur().Kind != lexer.EOF {
			el := p.parseExpr(0)
			if el == ast.NoExpr {
				break
			}
			elems = append(elems, el)
			if p.cur().Kind == lexer.Comma {
				p.advance()
			} else {
				break
			}
		}
		rb, _ := p.expect(lexer.RBracket)
		return p.file.AddExpr(ast.Expr{
			Kind: ast.ExprSliceLit,
			Span: diag.Span{File: tok.Span.File, Start: tok.Span.Start, End: rb.Span.End},
			Args: elems,
		})
	case lexer.Minus, lexer.Bang:
		p.advance()
		operand := p.parseExpr(8)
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
		prev := p.allowStructLit
		p.allowStructLit = true
		inner := p.parseExpr(0)
		p.allowStructLit = prev
		p.expect(lexer.RParen)
		return inner
	default:
		p.diags.Add(tok.Span, "expected expression, got %s", tok.Kind)
		return ast.NoExpr
	}
}

func (p *Parser) parseStructLit(pkgName string, nameTok lexer.Token, startSpan diag.Span) ast.ExprID {
	p.advance() // '{'
	var fields []ast.FieldInit
	p.skipSemis()
	for p.cur().Kind != lexer.RBrace && p.cur().Kind != lexer.EOF {
		fName, ok := p.expect(lexer.Ident)
		if !ok {
			break
		}
		if _, ok := p.expect(lexer.Colon); !ok {
			break
		}
		val := p.parseExpr(0)
		if val == ast.NoExpr {
			break
		}
		fields = append(fields, ast.FieldInit{
			Name: fName.Text,
			Expr: val,
			Span: diag.Span{File: fName.Span.File, Start: fName.Span.Start, End: p.file.Exprs[val].Span.End},
		})
		if p.cur().Kind == lexer.Comma {
			p.advance()
		}
		p.skipSemis()
	}
	rb, _ := p.expect(lexer.RBrace)
	return p.file.AddExpr(ast.Expr{
		Kind:   ast.ExprStructLit,
		Span:   diag.Span{File: startSpan.File, Start: startSpan.Start, End: rb.Span.End},
		Pkg:    pkgName,
		Text:   nameTok.Text,
		Fields: fields,
	})
}
