package parser

import (
	"aster-lang/internal/ast"
	"aster-lang/internal/diag"
	"aster-lang/internal/lexer"
)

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

func (p *Parser) parseConstDecl(pub bool, attrs []ast.Attr) ast.DeclID {
	start := p.advance().Span // 'const'
	if len(attrs) > 0 {
		p.diags.Add(attrs[0].Span, "attributes are not supported on constants")
	}
	nameTok, ok := p.expect(lexer.Ident)
	if !ok {
		return ast.NoDecl
	}
	typ := ast.NoType
	if p.cur().Kind == lexer.Colon {
		p.advance()
		typ = p.parseType()
	}
	if _, ok := p.expect(lexer.Assign); !ok {
		return ast.NoDecl
	}
	val := p.parseExpr(0)
	if val == ast.NoExpr {
		return ast.NoDecl
	}
	return p.file.AddDecl(ast.Decl{
		Kind:  ast.DeclConst,
		Pub:   pub,
		Span:  diag.Span{File: start.File, Start: start.Start, End: p.file.Exprs[val].Span.End},
		Name:  nameTok.Text,
		Type:  typ,
		Value: val,
	})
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
	implParams, ok := p.parseTypeParams()
	if !ok {
		return ast.NoDecl
	}
	first, ok := p.expect(lexer.Ident)
	if !ok {
		return ast.NoDecl
	}
	traitName := ""
	targetName := first.Text
	if p.cur().Kind == lexer.Dot {
		// A trait of another package, `impl core.Display for P`, or a foreign type, which the checker rejects.
		p.advance()
		subTok, ok := p.expect(lexer.Ident)
		if !ok {
			return ast.NoDecl
		}
		targetName = first.Text + "." + subTok.Text
	}
	var targetArgs []ast.TypeID
	if p.cur().Kind == lexer.Lt {
		targetArgs, ok = p.parseTypeArgs()
		if !ok {
			return ast.NoDecl
		}
	}
	if p.cur().Kind == lexer.KwFor {
		p.advance()
		tTok, ok := p.expect(lexer.Ident)
		if !ok {
			return ast.NoDecl
		}
		traitName = targetName
		targetName = tTok.Text
		targetArgs = nil
		if p.cur().Kind == lexer.Lt {
			targetArgs, ok = p.parseTypeArgs()
			if !ok {
				return ast.NoDecl
			}
		}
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
		mUnsafe := false
		if p.cur().Kind == lexer.KwUnsafe {
			mUnsafe = true
			p.advance()
		}
		if p.cur().Kind == lexer.KwFn {
			mid := p.parseFnDecl(mPub, mAttrs)
			if mid != ast.NoDecl {
				p.file.Decls[mid].Unsafe = mUnsafe
				methods = append(methods, mid)
			}
		} else if p.cur().Kind == lexer.KwBorrow {
			if mid := p.parseBorrowAccessor(mPub); mid != ast.NoDecl {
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
		Kind:       ast.DeclImpl,
		Attrs:      attrs,
		Span:       diag.Span{File: start.File, Start: start.Start, End: rb.Span.End},
		Name:       targetName,
		TypeParams: implParams,
		TargetArgs: targetArgs,
		TraitName:  traitName,
		Methods:    methods,
	})
}

func (p *Parser) parseStructDecl(pub bool, attrs []ast.Attr) ast.DeclID {
	start := p.advance().Span // 'struct'
	nameTok, ok := p.expect(lexer.Ident)
	if !ok {
		return ast.NoDecl
	}
	structParams, ok := p.parseTypeParams()
	if !ok {
		return ast.NoDecl
	}
	p.oneBoundEach(structParams)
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
		Kind:       ast.DeclStruct,
		Pub:        pub,
		Attrs:      attrs,
		Span:       diag.Span{File: start.File, Start: start.Start, End: rb.Span.End},
		Name:       nameTok.Text,
		TypeParams: structParams,
		Fields:     fields,
	})
}

// parseBorrowAccessor parses `borrow [i: usize](inout self) -> T { body }`, a scoped accessor that makes
// `value[i]` valid for user types, or `borrow name(self) -> str { body }`, a method whose result is a view of
// self. The first is stored as a method whose parameters are (self, i); its body returns a Ptr<T> to the
// element (see SPEC 4.6).
func (p *Parser) parseBorrowAccessor(pub bool) ast.DeclID {
	start := p.advance().Span // 'borrow'
	if p.cur().Kind == lexer.Ident {
		id := p.parseFnAfterKeyword(start, pub, nil)
		if id != ast.NoDecl {
			p.file.Decls[id].Borrow = true
			if d := p.file.Decls[id]; len(d.TypeParams) > 0 {
				p.diags.Add(d.Span, "a borrow accessor cannot have type parameters")
			}
		}
		return id
	}
	if _, ok := p.expect(lexer.LBracket); !ok {
		return ast.NoDecl
	}
	idxName, ok := p.expect(lexer.Ident)
	if !ok {
		return ast.NoDecl
	}
	if _, ok := p.expect(lexer.Colon); !ok {
		return ast.NoDecl
	}
	idxType := p.parseType()
	if idxType == ast.NoType {
		return ast.NoDecl
	}
	if _, ok := p.expect(lexer.RBracket); !ok {
		return ast.NoDecl
	}
	params, retType, _, ok := p.parseParamsAndReturn()
	if !ok {
		return ast.NoDecl
	}
	if len(params) != 1 || !params[0].IsSelf {
		p.diags.Add(start, "a borrow accessor takes exactly `self` after its index, as in `borrow [i: usize](inout self) -> T`")
		return ast.NoDecl
	}
	params = append(params, ast.Param{Name: idxName.Text, Type: idxType, Span: idxName.Span})
	body := p.parseBlock()
	end := start.End
	if body != ast.NoStmt {
		end = p.file.Stmts[body].Span.End
	}
	return p.file.AddDecl(ast.Decl{
		Kind:       ast.DeclFn,
		Pub:        pub,
		Span:       diag.Span{File: start.File, Start: start.Start, End: end},
		Name:       "borrow[]",
		Borrow:     true,
		Params:     params,
		ReturnType: retType,
		Body:       body,
	})
}

func (p *Parser) parseEnumDecl(pub bool, attrs []ast.Attr) ast.DeclID {
	start := p.advance().Span // 'enum'
	nameTok, ok := p.expect(lexer.Ident)
	if !ok {
		return ast.NoDecl
	}
	enumParams, ok := p.parseTypeParams()
	if !ok {
		return ast.NoDecl
	}
	p.oneBoundEach(enumParams)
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
		Kind:       ast.DeclEnum,
		Pub:        pub,
		Attrs:      attrs,
		Span:       diag.Span{File: start.File, Start: start.Start, End: rb.Span.End},
		Name:       nameTok.Text,
		TypeParams: enumParams,
		Variants:   variants,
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
	return p.parseFnAfterKeyword(p.advance().Span, pub, attrs)
}

func (p *Parser) parseFnAfterKeyword(start diag.Span, pub bool, attrs []ast.Attr) ast.DeclID {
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
	tparams, ok := p.parseTypeParams()
	if !ok {
		return "", nil, nil, ast.NoType, nameTok.Span, false
	}
	params, retType, endSpan, ok := p.parseParamsAndReturn()
	if !ok {
		return "", nil, nil, ast.NoType, nameTok.Span, false
	}
	return nameTok.Text, tparams, params, retType, endSpan, true
}

// parseTypeParams parses an optional `<T, U: Bound>` list.
// oneBoundEach reports type parameters of a struct with several bounds.
func (p *Parser) oneBoundEach(tps []ast.TypeParam) {
	for _, tp := range tps {
		if len(tp.More) > 0 {
			p.diags.Add(tp.Span, "only a function or impl block can bound a type parameter by several traits")
		}
	}
}

// parseTraitName parses a trait name in a bound: `Ord`, or `core.Ord` for a trait of an imported package.
func (p *Parser) parseTraitName() (string, int, bool) {
	tok, ok := p.expect(lexer.Ident)
	if !ok {
		return "", 0, false
	}
	if p.cur().Kind != lexer.Dot {
		return tok.Text, tok.Span.End, true
	}
	p.advance()
	sub, ok := p.expect(lexer.Ident)
	if !ok {
		return "", 0, false
	}
	return tok.Text + "." + sub.Text, sub.Span.End, true
}

func (p *Parser) parseTypeParams() ([]ast.TypeParam, bool) {
	var tparams []ast.TypeParam
	if p.cur().Kind == lexer.Lt {
		p.advance()
		for p.cur().Kind != lexer.Gt && p.cur().Kind != lexer.EOF {
			tpTok, ok := p.expect(lexer.Ident)
			if !ok {
				return nil, false
			}
			bound := ""
			end := tpTok.Span.End
			if p.cur().Kind == lexer.Colon {
				p.advance()
				if bound, end, ok = p.parseTraitName(); !ok {
					return nil, false
				}
			}
			var more []string
			for bound != "" && p.cur().Kind == lexer.Plus {
				p.advance()
				b, e, ok := p.parseTraitName()
				if !ok {
					return nil, false
				}
				more = append(more, b)
				end = e
			}
			tparams = append(tparams, ast.TypeParam{
				Name:  tpTok.Text,
				Bound: bound,
				More:  more,
				Span:  diag.Span{File: tpTok.Span.File, Start: tpTok.Span.Start, End: end},
			})
			if p.cur().Kind == lexer.Comma {
				p.advance()
			} else {
				break
			}
		}
		if _, ok := p.expect(lexer.Gt); !ok {
			return nil, false
		}
	}
	return tparams, true
}

// parseTypeArgs parses an optional `<A, B>` list of types.
func (p *Parser) parseTypeArgs() ([]ast.TypeID, bool) {
	var targs []ast.TypeID
	if p.cur().Kind != lexer.Lt {
		return nil, true
	}
	p.advance()
	for p.cur().Kind != lexer.Gt && p.cur().Kind != lexer.EOF {
		ta := p.parseType()
		if ta == ast.NoType {
			return nil, false
		}
		targs = append(targs, ta)
		if p.cur().Kind == lexer.Comma {
			p.advance()
		} else {
			break
		}
	}
	_, ok := p.expect(lexer.Gt)
	return targs, ok
}

// parseParamsAndReturn parses `(params) [-> Type]`.
func (p *Parser) parseParamsAndReturn() ([]ast.Param, ast.TypeID, diag.Span, bool) {
	nameTok := p.cur()
	if _, ok := p.expect(lexer.LParen); !ok {
		return nil, ast.NoType, nameTok.Span, false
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
				return nil, ast.NoType, pName.Span, false
			}
			if _, ok := p.expect(lexer.Colon); !ok {
				return nil, ast.NoType, pName.Span, false
			}
			pType := p.parseType()
			if pType == ast.NoType {
				return nil, ast.NoType, pName.Span, false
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
		return nil, ast.NoType, rp.Span, false
	}
	retType := ast.NoType
	endSpan := rp.Span
	if p.cur().Kind == lexer.Arrow {
		p.advance()
		retType = p.parseType()
		if retType == ast.NoType {
			return nil, ast.NoType, rp.Span, false
		}
		endSpan = p.file.Types[retType].Span
	}
	return params, retType, endSpan, true
}
