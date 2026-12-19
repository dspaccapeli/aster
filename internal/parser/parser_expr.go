package parser

import (
	"aster-lang/internal/ast"
	"aster-lang/internal/diag"
	"aster-lang/internal/lexer"
)

// operator returns the operator at the cursor and how many tokens it spans. `>>` and `>>=` come as two tokens,
// because `>>` also closes nested type arguments.
func (p *Parser) operator() (lexer.Kind, int) {
	tok, next := p.cur(), p.peek(1)
	if tok.Kind == lexer.Gt && next.Span.Start == tok.Span.End {
		switch next.Kind {
		case lexer.Gt:
			return lexer.Shr, 2
		case lexer.GtEq:
			return lexer.ShrEq, 2
		}
	}
	return tok.Kind, 1
}

const unaryPrec = 8 // higher than any binary operator

// binaryPrec is the precedence of a binary operator, or 0. As in Go, the bitwise operators bind like the
// arithmetic ones, so `x & 1 == 0` means `(x & 1) == 0`.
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
	case lexer.Plus, lexer.Minus, lexer.Pipe, lexer.Caret:
		return 6
	case lexer.Star, lexer.Slash, lexer.Percent, lexer.Shl, lexer.Shr, lexer.Amp:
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
			// A generic type of another package: vec.Vec<i32>.new() or vec.Vec<i32> { ... }
			var targs []ast.TypeID
			if p.cur().Kind == lexer.Lt && p.file.Exprs[lhs].Kind == ast.ExprIdent && p.genericTypeExprAhead() {
				targs, _ = p.parseTypeArgs()
			}
			if p.allowStructLit && p.cur().Kind == lexer.LBrace && p.file.Exprs[lhs].Kind == ast.ExprIdent {
				pkgName := p.file.Exprs[lhs].Text
				startSpan := p.file.Exprs[lhs].Span
				lhs = p.parseStructLit(pkgName, fTok, startSpan)
				if lhs == ast.NoExpr {
					return ast.NoExpr
				}
				p.file.Exprs[lhs].TypeArgs = targs
				continue
			}
			lhs = p.file.AddExpr(ast.Expr{
				Kind: ast.ExprField,
				Span: diag.Span{File: p.file.Exprs[lhs].Span.File, Start: p.file.Exprs[lhs].Span.Start, End: fTok.Span.End},
				LHS:  lhs,
				Text: fTok.Text,

				TypeArgs: targs,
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

		// Cast: expr as Type. It binds tighter than binary operators but looser than unary ones.
		if p.cur().Kind == lexer.KwAs && minPrec < unaryPrec {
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

		op, width := p.operator()
		prec := binaryPrec(op)
		if prec == 0 || prec <= minPrec {
			break
		}
		for ; width > 0; width-- {
			p.advance()
		}
		rhs := p.parseExpr(prec)
		if rhs == ast.NoExpr {
			return ast.NoExpr
		}
		if op == lexer.DotDot {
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
				Op:   op,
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
	case lexer.FloatLit:
		p.advance()
		return p.file.AddExpr(ast.Expr{Kind: ast.ExprFloatLit, Span: tok.Span, Text: tok.Text})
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
		// A generic type used as an expression: Vec<i32>.new(), Option<i32>.None or Vec<i32> { ... }
		if p.cur().Kind == lexer.Lt && p.genericTypeExprAhead() {
			targs, _ := p.parseTypeArgs()
			if p.allowStructLit && p.cur().Kind == lexer.LBrace {
				id := p.parseStructLit("", tok, tok.Span)
				if id != ast.NoExpr {
					p.file.Exprs[id].TypeArgs = targs
				}
				return id
			}
			return p.file.AddExpr(ast.Expr{Kind: ast.ExprIdent, Span: tok.Span, Text: tok.Text, TypeArgs: targs})
		}
		return p.file.AddExpr(ast.Expr{Kind: ast.ExprIdent, Span: tok.Span, Text: tok.Text})
	case lexer.LBracket:
		if p.captureListAhead() {
			return p.parseOwnedLambda()
		}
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
	case lexer.Pipe, lexer.OrOr:
		return p.parseLambda()

	case lexer.Minus, lexer.Bang, lexer.Caret:
		p.advance()
		operand := p.parseExpr(unaryPrec)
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

// captureListAhead reports whether the `[` at the cursor starts a capture list: its matching `]` is followed by
// `|` or `||`.
func (p *Parser) captureListAhead() bool {
	depth := 0
	for i := p.pos; i < len(p.toks); i++ {
		switch p.toks[i].Kind {
		case lexer.LBracket:
			depth++
		case lexer.RBracket:
			depth--
			if depth == 0 {
				return i+1 < len(p.toks) && (p.toks[i+1].Kind == lexer.Pipe || p.toks[i+1].Kind == lexer.OrOr)
			}
		case lexer.EOF:
			return false
		}
	}
	return false
}

// parseOwnedLambda parses a closure that owns its captures: `[sink a, b] |x| body`.
func (p *Parser) parseOwnedLambda() ast.ExprID {
	lb := p.advance()
	var caps []ast.LambdaCapture
	for p.cur().Kind != lexer.RBracket && p.cur().Kind != lexer.EOF {
		sink := false
		if p.cur().Kind == lexer.KwSink {
			p.advance()
			sink = true
		}
		nameTok, ok := p.expect(lexer.Ident)
		if !ok {
			break
		}
		caps = append(caps, ast.LambdaCapture{Name: nameTok.Text, Sink: sink, Span: nameTok.Span})
		if p.cur().Kind == lexer.Comma {
			p.advance()
		} else {
			break
		}
	}
	if _, ok := p.expect(lexer.RBracket); !ok {
		return ast.NoExpr
	}
	id := p.parseLambda()
	if id != ast.NoExpr {
		lam := &p.file.Exprs[id]
		lam.Owned, lam.Captures = true, caps
		lam.Span.Start = lb.Span.Start
	}
	return id
}

// parseLambda parses a closure expression: `|a, b| expr`, `|a: T| { stmts }` or `|| expr`.
// Parameter types and modes are optional here; the checker takes them from the borrow fn(...) type the
// closure is passed as.
func (p *Parser) parseLambda() ast.ExprID {
	tok := p.cur()
	var params []ast.LambdaParam
	if tok.Kind == lexer.OrOr {
		p.advance() // `||`: no parameters
	} else {
		p.advance() // opening `|`
		for p.cur().Kind != lexer.Pipe && p.cur().Kind != lexer.EOF {
			nameTok, ok := p.expect(lexer.Ident)
			if !ok {
				break
			}
			lp := ast.LambdaParam{Name: nameTok.Text, Type: ast.NoType, Span: nameTok.Span}
			if p.cur().Kind == lexer.Colon {
				p.advance()
				lp.Type = p.parseType()
			}
			params = append(params, lp)
			if p.cur().Kind == lexer.Comma {
				p.advance()
			} else {
				break
			}
		}
		if _, ok := p.expect(lexer.Pipe); !ok {
			return ast.NoExpr
		}
	}
	lam := ast.Expr{Kind: ast.ExprLambda, Span: tok.Span, LParams: params, LHS: ast.NoExpr, RHS: ast.NoExpr, Body: ast.NoStmt}
	if p.cur().Kind == lexer.LBrace {
		body := p.parseBlock()
		if body == ast.NoStmt {
			return ast.NoExpr
		}
		lam.IsBlock = true
		lam.Body = body
		lam.Span.End = p.file.Stmts[body].Span.End
	} else {
		prev := p.allowStructLit
		p.allowStructLit = true
		body := p.parseExpr(0)
		p.allowStructLit = prev
		if body == ast.NoExpr {
			return ast.NoExpr
		}
		lam.RHS = body
		lam.Span.End = p.file.Exprs[body].Span.End
	}
	return p.file.AddExpr(lam)
}

// genericTypeExprAhead reports whether the tokens at the cursor, which is on a `<`, look like type
// arguments followed by `.member` or a struct literal body: `<i32>.new`, `<Ptr<u8>, i32> {`.
// It only scans tokens, so a comparison such as `a < b` is left alone.
func (p *Parser) genericTypeExprAhead() bool {
	depth := 0
	for i := 0; ; i++ {
		switch p.peek(i).Kind {
		case lexer.Lt:
			depth++
		case lexer.Gt:
			depth--
			if depth == 0 {
				next := p.peek(i + 1).Kind
				return next == lexer.Dot || (next == lexer.LBrace && p.allowStructLit)
			}
		case lexer.Ident, lexer.Comma, lexer.Dot, lexer.KwFn, lexer.KwBorrow, lexer.KwInout, lexer.KwSink, lexer.LParen, lexer.RParen, lexer.Arrow:
		default:
			return false
		}
	}
}
