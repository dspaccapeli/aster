package parser

import (
	"aster-lang/internal/ast"
	"aster-lang/internal/diag"
	"aster-lang/internal/lexer"
)

func (p *Parser) parseType() ast.TypeID {
	tok := p.cur()
	switch tok.Kind {
	case lexer.At:
		return p.parseSendableType()
	case lexer.LParen:
		return p.parseGroupedType()
	case lexer.KwFn, lexer.KwInout, lexer.KwSink:
		return p.parseFnType()
	case lexer.KwExtern:
		return p.parseCFnType()
	case lexer.KwBorrow:
		return p.parseOldFnType()
	case lexer.Ident:
		if (tok.Text == "owned" || tok.Text == "once") && p.peek(1).Kind == lexer.KwFn {
			return p.parseOldFnType()
		}
	}
	if tok.Kind == lexer.Ident || tok.Kind == lexer.KwSelfType {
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

// parseGroupedType parses `( Type )`. The parentheses only group: `fn(sink (sink fn()))` tells a parameter's mode apart
// from the way the callable passed for it is called.
func (p *Parser) parseGroupedType() ast.TypeID {
	lp := p.advance()
	id := p.parseType()
	if id == ast.NoType {
		return id
	}
	rp, ok := p.expect(lexer.RParen)
	if !ok {
		return ast.NoType
	}
	p.file.Types[id].Span = lp.Span.To(rp.Span)
	return id
}

// parseFnType parses `fn(A) -> R`, `inout fn(A) -> R` or `sink fn(A) -> R`. In the parameter list a leading inout or
// sink is always the parameter's mode, so the way a callable parameter is itself called goes in parentheses when it has
// no mode of its own: `fn((inout fn()))`.
func (p *Parser) parseFnType() ast.TypeID {
	start := p.cur()
	invoke, _ := p.parseParamMode()
	if p.cur().Kind != lexer.KwFn {
		p.diags.Add(start.Span, "`%s` in a type says how a callable is called, as in `%s fn()`; the mode of a parameter goes before its name", start.Text, start.Text)
		return p.parseType()
	}
	return p.parseSignature(ast.TypeExpr{Kind: ast.TypeFn, Span: start.Span, Invoke: invoke})
}

// parseCFnType parses `extern "C" fn(A) -> R`: a bare C function pointer.
func (p *Parser) parseCFnType() ast.TypeID {
	start := p.advance()
	abi, ok := p.expect(lexer.StrLit)
	if !ok {
		return ast.NoType
	}
	if abi.Text != "C" {
		p.diags.Add(abi.Span, "unsupported ABI %q in a function pointer type; only \"C\" is known", abi.Text)
	}
	return p.parseSignature(ast.TypeExpr{Kind: ast.TypeCFn, Span: start.Span})
}

// parseOldFnType reports `borrow fn`, `owned fn` and `once fn`, which `fn`, `inout fn` and `sink fn` replaced, and reads
// them as the type they most likely stand for.
func (p *Parser) parseOldFnType() ast.TypeID {
	old := p.advance()
	t := ast.TypeExpr{Kind: ast.TypeFn, Span: old.Span}
	now := map[string]string{
		"borrow": "`fn`, or `inout fn` if the callback may change what it captures",
		"owned":  "`fn`",
		"once":   "`sink fn`",
	}[old.Text]
	if old.Text == "once" {
		t.Invoke = ast.ModeSink
	}
	if p.cur().Kind != lexer.KwFn {
		p.diags.Add(old.Span, "expected type, got %s", old.Kind)
		return ast.NoType
	}
	p.diags.Add(old.Span.To(p.cur().Span), "`%s fn` types are gone: write %s", old.Text, now)
	return p.parseSignature(t)
}

// parseSignature parses `fn(A, sink B) -> R` into t, whose span starts where the whole type does.
func (p *Parser) parseSignature(t ast.TypeExpr) ast.TypeID {
	if _, ok := p.expect(lexer.KwFn); !ok {
		return ast.NoType
	}
	if _, ok := p.expect(lexer.LParen); !ok {
		return ast.NoType
	}
	for p.cur().Kind != lexer.RParen && p.cur().Kind != lexer.EOF {
		mode, _ := p.parseParamMode()
		pt := p.parseType()
		if pt == ast.NoType {
			break
		}
		t.Args = append(t.Args, pt)
		t.ParamModes = append(t.ParamModes, mode)
		if !p.accept(lexer.Comma) {
			break
		}
	}
	rp, _ := p.expect(lexer.RParen)
	t.Span.End = rp.Span.End
	t.ReturnType = ast.NoType
	if p.accept(lexer.Arrow) {
		t.ReturnType = p.parseType()
		if t.ReturnType != ast.NoType {
			t.Span.End = p.file.Types[t.ReturnType].Span.End
		}
	}
	return p.file.AddType(t)
}

// parseSendableType parses `@sendable sink fn() -> T`: a callable whose captures may be used from another thread.
func (p *Parser) parseSendableType() ast.TypeID {
	at := p.advance()
	name, ok := p.expect(lexer.Ident)
	if !ok {
		return ast.NoType
	}
	if name.Text != "sendable" {
		p.diags.Add(at.Span.To(name.Span), "unknown attribute @%s on a type; only @sendable may come before a callable type", name.Text)
	}
	id := p.parseType()
	if id == ast.NoType {
		return id
	}
	t := &p.file.Types[id]
	if t.Kind == ast.TypeFn {
		t.Sendable = true
		t.Span = at.Span.To(t.Span)
	} else {
		p.diags.Add(at.Span.To(t.Span), "@sendable only applies to fn, inout fn and sink fn types: the compiler works it out for the others")
	}
	return id
}
