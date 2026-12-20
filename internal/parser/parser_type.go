package parser

import (
	"aster-lang/internal/ast"
	"aster-lang/internal/diag"
	"aster-lang/internal/lexer"
)

func (p *Parser) parseType() ast.TypeID {
	if p.cur().Kind == lexer.At {
		return p.parseSendableType()
	}
	tok := p.cur()
	isClosure := tok.Kind == lexer.KwBorrow || tok.Kind == lexer.KwOwned || tok.Kind == lexer.KwOnce
	if tok.Kind == lexer.KwFn || isClosure {
		kind := ast.TypeFn
		switch tok.Kind {
		case lexer.KwBorrow:
			kind = ast.TypeClosure
		case lexer.KwOwned:
			kind = ast.TypeOwned
		case lexer.KwOnce:
			kind = ast.TypeOnce
		}
		p.advance()
		if isClosure {
			if _, ok := p.expect(lexer.KwFn); !ok {
				return ast.NoType
			}
		}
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
			if !p.accept(lexer.Comma) {
				break
			}
		}
		rp, _ := p.expect(lexer.RParen)
		ret := ast.NoType
		end := rp.Span.End
		if p.accept(lexer.Arrow) {
			ret = p.parseType()
			if ret != ast.NoType {
				end = p.file.Types[ret].Span.End
			}
		}
		return p.file.AddType(ast.TypeExpr{
			Kind:       kind,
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
		if p.accept(lexer.Lt) {
			for p.cur().Kind != lexer.Gt && p.cur().Kind != lexer.EOF {
				arg := p.parseType()
				if arg == ast.NoType {
					break
				}
				args = append(args, arg)
				if !p.accept(lexer.Comma) {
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

// parseSendableType parses `@sendable once fn() -> T`: a closure type whose captures may be used from another thread.
func (p *Parser) parseSendableType() ast.TypeID {
	at := p.advance()
	name, ok := p.expect(lexer.Ident)
	if !ok {
		return ast.NoType
	}
	if name.Text != "sendable" {
		p.diags.Add(at.Span.To(name.Span), "unknown attribute @%s on a type; only @sendable may come before a closure type", name.Text)
	}
	id := p.parseType()
	if id == ast.NoType {
		return id
	}
	t := &p.file.Types[id]
	switch t.Kind {
	case ast.TypeClosure, ast.TypeOwned, ast.TypeOnce:
		t.Sendable = true
		t.Span = at.Span.To(t.Span)
	default:
		p.diags.Add(at.Span.To(t.Span), "@sendable only applies to borrow fn, owned fn and once fn types: the compiler works it out for the others")
	}
	return id
}
