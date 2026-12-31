package parser

import (
	"aster-lang/internal/ast"
	"aster-lang/internal/diag"
	"aster-lang/internal/lexer"
)

func (p *Parser) parseAttrs() []ast.Attr {
	var attrs []ast.Attr
	p.skipRustAttrs()
	for p.cur().Kind == lexer.At {
		at := p.advance()
		nameTok, ok := p.expect(lexer.Ident)
		if !ok {
			break
		}
		end := nameTok.Span.End
		var args []string
		text := ""
		if p.accept(lexer.LParen) {
			if tok := p.cur(); tok.Kind == lexer.StrLit && (nameTok.Text == "because" || nameTok.Text == "same_thread") {
				text = p.advance().Text
			}
			for p.cur().Kind != lexer.RParen && p.cur().Kind != lexer.EOF {
				aTok, ok := p.expect(lexer.Ident)
				if !ok {
					break
				}
				args = append(args, aTok.Text)
				if !p.accept(lexer.Comma) {
					break
				}
			}
			rp, _ := p.expect(lexer.RParen)
			end = rp.Span.End
		}
		attrs = append(attrs, ast.Attr{
			Name: nameTok.Text,
			Args: args,
			Text: text,
			Span: diag.Span{File: at.Span.File, Start: at.Span.Start, End: end},
		})
		p.skipSemis()
		p.skipRustAttrs()
	}
	return attrs
}

func (p *Parser) parseConstDecl(pub bool, attrs []ast.Attr) ast.DeclID {
	start := p.advance().Span // 'const'
	if len(attrs) > 0 {
		p.diags.Add(attrs[0].Span, "attributes are not supported on constants")
	}
	nameTok, ok := p.declaredName()
	if !ok {
		return ast.NoDecl
	}
	typ := ast.NoType
	if p.accept(lexer.Colon) {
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
		Span:  start.To(p.file.Exprs[val].Span),
		Name:  nameTok.Text,
		Type:  typ,
		Value: val,
	})
}

// atConstAssert reports whether `const assert(` comes next. Anywhere else assert is an ordinary name, also in
// `const assert = 1`.
func (p *Parser) atConstAssert() bool {
	name := p.peek(1)
	return p.cur().Kind == lexer.KwConst && name.Kind == lexer.Ident && name.Text == "assert" && p.peek(2).Kind == lexer.LParen
}

// parseConstAssert parses `const assert(condition)` or `const assert(condition, message)`, in a package or a function.
func (p *Parser) parseConstAssert(pub bool, attrs []ast.Attr) ast.DeclID {
	start := p.advance().Span // 'const'
	p.advance()               // 'assert'
	p.advance()               // '('
	if len(attrs) > 0 {
		p.diags.Add(attrs[0].Span, "attributes are not supported on compile-time assertions")
	}
	if pub {
		p.diags.Add(start, "a compile-time assertion cannot be pub")
	}
	condition := p.parseExpr(0)
	if condition == ast.NoExpr {
		return ast.NoDecl
	}
	message := ast.NoExpr
	if p.accept(lexer.Comma) && p.cur().Kind != lexer.RParen {
		if message = p.parseExpr(0); message == ast.NoExpr {
			return ast.NoDecl
		}
		p.accept(lexer.Comma)
	}
	end, ok := p.expect(lexer.RParen)
	if !ok {
		return ast.NoDecl
	}
	return p.file.AddDecl(ast.Decl{
		Kind:    ast.DeclConstAssert,
		Span:    start.To(end.Span),
		Value:   condition,
		Message: message,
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
					Span:       fnStart.To(endSpan),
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
		Span:    start.To(rb.Span),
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
	// A trait of another package, `impl core.Display for P`, or a foreign type, which the checker rejects.
	targetName, _, ok := p.parseQualifiedName()
	if !ok {
		return ast.NoDecl
	}
	targetArgs, ok := p.parseTypeArgs()
	if !ok {
		return ast.NoDecl
	}
	traitName := ""
	if p.accept(lexer.KwFor) {
		traitName = targetName
		if targetName, _, ok = p.parseQualifiedName(); !ok {
			return ast.NoDecl
		}
		if targetArgs, ok = p.parseTypeArgs(); !ok {
			return ast.NoDecl
		}
	}
	if _, ok := p.expect(lexer.LBrace); !ok {
		return ast.NoDecl
	}
	var methods []ast.DeclID
	p.skipSemis()
	for p.cur().Kind != lexer.RBrace && p.cur().Kind != lexer.EOF {
		mAttrs := p.parseAttrs()
		mPub := p.accept(lexer.KwPub)
		mUnsafe := p.accept(lexer.KwUnsafe)
		if p.cur().Kind == lexer.KwFn {
			mid := p.parseFnDecl(mPub, mAttrs)
			if mid != ast.NoDecl {
				p.file.Decls[mid].Unsafe = mUnsafe
				methods = append(methods, mid)
			}
		} else if p.cur().Kind == lexer.KwBorrow {
			if mid := p.parseBorrowAccessor(mPub); mid != ast.NoDecl {
				p.file.Decls[mid].Unsafe = mUnsafe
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
		Span:       start.To(rb.Span),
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
		p.skipRustAttrs()
		fPub := p.accept(lexer.KwPub)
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
		field := ast.FieldDecl{
			Pub:     fPub,
			Name:    fName.Text,
			Type:    fType,
			Default: ast.NoExpr,
			Span:    fName.Span.To(p.file.Types[fType].Span),
		}
		if p.accept(lexer.Assign) {
			if field.Default = p.parseExpr(0); field.Default == ast.NoExpr {
				break
			}
			field.Span = fName.Span.To(p.file.Exprs[field.Default].Span)
		}
		fields = append(fields, field)
		p.accept(lexer.Comma)
		p.skipSemis()
	}
	rb, _ := p.expect(lexer.RBrace)
	return p.file.AddDecl(ast.Decl{
		Kind:       ast.DeclStruct,
		Pub:        pub,
		Attrs:      attrs,
		Span:       start.To(rb.Span),
		Name:       nameTok.Text,
		TypeParams: structParams,
		Fields:     fields,
	})
}

// parseBorrowAccessor parses `borrow [i: usize](inout self) -> T { body }`, a scoped accessor that makes
// `value[i]` valid for user types, or `borrow name(self) -> T { body }`, a method whose result is a place in self or a
// view of it. The first is stored as a method whose parameters are (self, i) (see SPEC 4.6).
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
		p.skipRustAttrs()
		vName, ok := p.expect(lexer.Ident)
		if !ok {
			break
		}
		payload := ast.NoType
		end := vName.Span.End
		if p.accept(lexer.LParen) {
			payload = p.parseType()
			rp, _ := p.expect(lexer.RParen)
			end = rp.Span.End
		}
		variants = append(variants, ast.VariantDecl{
			Name:    vName.Text,
			Payload: payload,
			Span:    diag.Span{File: vName.Span.File, Start: vName.Span.Start, End: end},
		})
		p.accept(lexer.Comma)
		p.skipSemis()
	}
	rb, _ := p.expect(lexer.RBrace)
	return p.file.AddDecl(ast.Decl{
		Kind:       ast.DeclEnum,
		Pub:        pub,
		Attrs:      attrs,
		Span:       start.To(rb.Span),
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
		Span:       start.To(endSpan),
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
	defer func(outer bool) { p.panics = outer }(p.panics)
	p.panics = false
	body := p.parseBlock()
	end := start.End
	if body != ast.NoStmt {
		end = p.file.Stmts[body].Span.End
	}
	return p.file.AddDecl(ast.Decl{
		Kind:       ast.DeclFn,
		Pub:        pub,
		Panics:     p.panics,
		Attrs:      attrs,
		Span:       diag.Span{File: start.File, Start: start.Start, End: end},
		Name:       name,
		TypeParams: tparams,
		Params:     params,
		ReturnType: retType,
		Body:       body,
	})
}

// parseParamMode parses an optional `inout` or `sink` before a parameter or a parameter type in a
// closure type. With neither, the mode is the default read-only borrow (ast.ModeLet), which has no
// keyword: a written `let` is reported and skipped. Call arguments have their own rule, in parseExpr.
func (p *Parser) parseParamMode() ast.ParamMode {
	switch p.cur().Kind {
	case lexer.KwLet:
		tok := p.advance()
		p.diags.Add(tok.Span, "`let` is not a parameter mode: leave it out, a plain parameter is already a read-only borrow")
		return ast.ModeLet
	case lexer.KwInout:
		p.advance()
		return ast.ModeInout
	case lexer.KwSink:
		p.advance()
		return ast.ModeSink
	default:
		return ast.ModeLet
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

// oneBoundEach reports type parameters of a struct with several bounds.
func (p *Parser) oneBoundEach(tps []ast.TypeParam) {
	for _, tp := range tps {
		if len(tp.More) > 0 {
			p.diags.Add(tp.Span, "only a function or impl block can bound a type parameter by several traits")
		}
	}
}

// parseQualifiedName parses the name of a trait or type, `Ord`, or `core.Ord` for one of an imported package, and
// returns where it ends too.
func (p *Parser) parseQualifiedName() (string, int, bool) {
	tok, ok := p.expect(lexer.Ident)
	if !ok {
		return "", 0, false
	}
	if !p.acceptDot() {
		return tok.Text, tok.Span.End, true
	}
	sub, ok := p.expect(lexer.Ident)
	if !ok {
		return "", 0, false
	}
	return tok.Text + "." + sub.Text, sub.Span.End, true
}

// parseTypeParams parses an optional `<T, U: Bound>` list.
func (p *Parser) parseTypeParams() ([]ast.TypeParam, bool) {
	var tparams []ast.TypeParam
	if p.accept(lexer.Lt) {
		for p.cur().Kind != lexer.Gt && p.cur().Kind != lexer.EOF {
			if p.skipLifetime() {
				continue
			}
			start := p.cur().Span
			linear := false
			if p.accept(lexer.At) {
				attr, ok := p.expect(lexer.Ident)
				if !ok {
					return nil, false
				}
				if linear = attr.Text == "linear"; !linear {
					p.diags.Add(start.To(attr.Span), "unknown attribute @%s on a type parameter; only @linear may come before one", attr.Text)
				}
			}
			tpTok, ok := p.expect(lexer.Ident)
			if !ok {
				return nil, false
			}
			bound := ""
			end := tpTok.Span.End
			if p.accept(lexer.Colon) && (!p.lifetimeBound() || p.accept(lexer.Plus)) {
				if bound, end, ok = p.parseQualifiedName(); !ok {
					return nil, false
				}
			}
			var more []string
			for bound != "" && p.cur().Kind == lexer.Plus {
				p.advance()
				if p.lifetimeBound() {
					continue
				}
				b, e, ok := p.parseQualifiedName()
				if !ok {
					return nil, false
				}
				more = append(more, b)
				end = e
			}
			tparams = append(tparams, ast.TypeParam{
				Name:   tpTok.Text,
				Linear: linear,
				Bound:  bound,
				More:   more,
				Span:   diag.Span{File: start.File, Start: start.Start, End: end},
			})
			if !p.accept(lexer.Comma) {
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
		if p.skipLifetime() {
			continue
		}
		ta := p.parseType()
		if ta == ast.NoType {
			return nil, false
		}
		targs = append(targs, ta)
		if !p.accept(lexer.Comma) {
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
		mode := p.refParamName(p.parseParamMode())
		if p.cur().Kind == lexer.KwSelf {
			sTok := p.advance()
			params = append(params, ast.Param{
				Mode:   mode,
				IsSelf: true,
				Name:   "self",
				Type:   ast.NoType,
				Span:   pStart.To(sTok.Span),
			})
		} else {
			pName, ok := p.expect(lexer.Ident)
			if !ok {
				return nil, ast.NoType, pName.Span, false
			}
			if _, ok := p.expect(lexer.Colon); !ok {
				return nil, ast.NoType, pName.Span, false
			}
			mode = p.refParamType(pName.Text, mode)
			pType := p.parseType()
			if pType == ast.NoType {
				return nil, ast.NoType, pName.Span, false
			}
			params = append(params, ast.Param{
				Mode: mode,
				Name: pName.Text,
				Type: pType,
				Span: pStart.To(p.file.Types[pType].Span),
			})
		}
		if !p.accept(lexer.Comma) {
			break
		}
	}
	rp, ok := p.expect(lexer.RParen)
	if !ok {
		return nil, ast.NoType, rp.Span, false
	}
	retType := ast.NoType
	endSpan := rp.Span
	if p.accept(lexer.Arrow) {
		retType = p.parseType()
		if retType == ast.NoType {
			return nil, ast.NoType, rp.Span, false
		}
		endSpan = p.file.Types[retType].Span
	}
	return params, retType, endSpan, true
}

// ParseMethod parses the tokens of one method, which the compiler wrote and not the source, into file.
func ParseMethod(file *ast.File, toks []lexer.Token, diags *diag.Bag) ast.DeclID {
	p := &Parser{file: file, toks: toks, diags: diags, allowStructLit: true}
	return p.parseFnDecl(false, nil)
}
