package parser

import (
	"aster-lang/internal/ast"
	"aster-lang/internal/diag"
	"aster-lang/internal/lexer"
)

func (p *Parser) parseType() ast.TypeID {
	p.refType()
	tok := p.cur()
	switch tok.Kind {
	case lexer.At:
		return p.parseMarkedFnType()
	case lexer.LParen:
		return p.parseGroupedType()
	case lexer.LBracket:
		return p.parseArrayType()
	case lexer.KwFn, lexer.KwInout, lexer.KwSink:
		return p.parseFnType()
	case lexer.KwExtern:
		return p.parseCFnType()
	}
	if tok.Kind == lexer.Ident || tok.Kind == lexer.KwSelfType {
		p.advance()
		pkgQual := ""
		typeName := tok.Text
		end := tok.Span.End
		for tok.Kind == lexer.Ident && (p.atPathSep() || pkgQual == "" && p.cur().Kind == lexer.Dot) {
			p.acceptDot()
			subTok, ok := p.expect(lexer.Ident)
			if !ok {
				return ast.NoType
			}
			pkgQual = typeName // of a Rust path, the last two names count
			typeName = subTok.Text
			end = subTok.Span.End
		}
		var args []ast.TypeID
		if p.accept(lexer.Lt) {
			for p.cur().Kind != lexer.Gt && p.cur().Kind != lexer.EOF {
				if p.skipLifetime() {
					continue
				}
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

// parseArrayType parses `[T; N]`: a fixed-size array of N elements of type T.
func (p *Parser) parseArrayType() ast.TypeID {
	lb := p.advance()
	elem := p.parseType()
	if elem == ast.NoType {
		return ast.NoType
	}
	if rb := p.cur(); rb.Kind == lexer.RBracket {
		p.advance()
		span := lb.Span.To(rb.Span)
		p.diags.Add(span, "an array type has a length, as in `[T; 4]`; a view of any number of elements is `Slice<T>`")
		return p.file.AddType(ast.TypeExpr{Kind: ast.TypeNamed, Span: span, Name: "Slice", Args: []ast.TypeID{elem}})
	}
	semi, ok := p.expect(lexer.Semi)
	if !ok {
		return ast.NoType
	}
	prev := p.allowStructLit
	p.allowStructLit = false
	lenExpr := p.parseExpr(0)
	p.allowStructLit = prev
	if lenExpr == ast.NoExpr {
		return ast.NoType
	}
	rb, ok := p.expect(lexer.RBracket)
	if !ok {
		return ast.NoType
	}
	return p.file.AddType(ast.TypeExpr{
		Kind:    ast.TypeArray,
		Span:    lb.Span.To(rb.Span),
		Args:    []ast.TypeID{elem},
		LenExpr: lenExpr,
		LenSpan: diag.Span{File: lb.Span.File, Start: semi.Span.End, End: rb.Span.Start},
	})
}

// parseFnType parses `fn(A) -> R`, `inout fn(A) -> R` or `sink fn(A) -> R`. In the parameter list a leading inout or
// sink is always the parameter's mode, so the way a callable parameter is itself called goes in parentheses when it has
// no mode of its own: `fn((inout fn()))`.
func (p *Parser) parseFnType() ast.TypeID {
	start := p.cur()
	invoke := p.parseParamMode()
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

// parseSignature parses `fn(A, sink B) -> R` into t, whose span starts where the whole type does.
func (p *Parser) parseSignature(t ast.TypeExpr) ast.TypeID {
	if _, ok := p.expect(lexer.KwFn); !ok {
		return ast.NoType
	}
	if _, ok := p.expect(lexer.LParen); !ok {
		return ast.NoType
	}
	for p.cur().Kind != lexer.RParen && p.cur().Kind != lexer.EOF {
		mode := p.parseParamMode()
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

// parseMarkedFnType parses `@sendable sink fn() -> T`, a callable whose captures may be used from another thread, and
// `@linear sink fn() -> T`, one that must be called.
func (p *Parser) parseMarkedFnType() ast.TypeID {
	at := p.advance()
	name, ok := p.expect(lexer.Ident)
	if !ok {
		return ast.NoType
	}
	mark := at.Span.To(name.Span)
	if name.Text != "sendable" && name.Text != "linear" {
		p.diags.Add(mark, "unknown attribute @%s on a type; only @sendable and @linear may come before a callable type", name.Text)
	}
	id := p.parseType()
	if id == ast.NoType {
		return id
	}
	t := &p.file.Types[id]
	switch {
	case t.Kind != ast.TypeFn && name.Text == "linear":
		p.diags.Add(at.Span.To(t.Span), "@linear only applies to sink fn types here: other types say so where they are declared")
	case t.Kind != ast.TypeFn:
		p.diags.Add(at.Span.To(t.Span), "@sendable only applies to fn, inout fn and sink fn types: the compiler works it out for the others")
	case name.Text == "linear" && t.Invoke != ast.ModeSink:
		p.diags.Add(mark, "only a sink fn can be @linear: nothing says when the last call of another one is")
	case name.Text == "linear":
		t.Linear = true
	case name.Text == "sendable":
		t.Sendable = true
	}
	if t.Kind == ast.TypeFn {
		t.Span = at.Span.To(t.Span)
	}
	return id
}
