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
		// Postfix call: expr([name:] [inout|sink] arg1, ...)
		if p.accept(lexer.LParen) {
			prev := p.allowStructLit
			p.allowStructLit = true
			var args []ast.ExprID
			var argModes []ast.ParamMode
			var argNames []ast.ArgName
			for p.cur().Kind != lexer.RParen && p.cur().Kind != lexer.EOF {
				name := p.acceptArgName()
				mode := ast.ModeLet
				switch p.cur().Kind {
				case lexer.KwInout:
					p.advance()
					mode = ast.ModeInout
				case lexer.KwLet:
					// An argument written without a mode leaves the caller's variables as they are, so there is nothing for `let` to say.
					p.diags.Add(p.cur().Span, "`let` is not a parameter mode: leave it out, an argument without a mode is borrowed, copied or a new value")
					p.advance()
				case lexer.KwSink:
					p.advance()
					mode = ast.ModeSink
				case lexer.Amp:
					mode = p.refArg()
				}
				if name.Name == "" && mode != ast.ModeLet {
					if name = p.acceptArgName(); name.Name != "" {
						p.diags.Add(name.Span, "the name of an argument goes before its mode: write `%s: %s ...`", name.Name, mode)
					}
				}
				arg := p.parseExpr(0)
				if arg == ast.NoExpr {
					break
				}
				if name.Name != "" && argNames == nil {
					argNames = make([]ast.ArgName, len(args))
				}
				if argNames != nil {
					argNames = append(argNames, name)
				}
				args = append(args, arg)
				argModes = append(argModes, mode)
				if !p.accept(lexer.Comma) {
					break
				}
			}
			p.allowStructLit = prev
			rp, _ := p.expect(lexer.RParen)
			if fn := p.file.Exprs[lhs]; fn.Kind == ast.ExprIdent && fn.Text == "panic" {
				p.panics = true
			}
			lhs = p.file.AddExpr(ast.Expr{
				Kind:     ast.ExprCall,
				Span:     p.file.Exprs[lhs].Span.To(rp.Span),
				LHS:      lhs,
				Args:     args,
				ArgModes: argModes,
				ArgNames: argNames,
			})
			continue
		}

		// Postfix field access: expr.field (or qualified struct literal: pkg.Type { ... })
		if p.skipCallTypeArgs() || p.skipIncDec() {
			continue
		}
		if p.acceptDot() {
			fTok, ok := p.expect(lexer.Ident)
			if !ok {
				return ast.NoExpr
			}
			// A generic type of another package: vec.Vec<i32>.new() or vec.Vec<i32> { ... }
			var targs []ast.TypeID
			p.skipTurbofish()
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
				Span: p.file.Exprs[lhs].Span.To(fTok.Span),
				LHS:  lhs,
				Text: fTok.Text,

				TypeArgs: targs,
			})
			continue
		}

		// Postfix index: expr[idx]
		if p.accept(lexer.LBracket) {
			idx := p.parseExpr(0)
			rb, _ := p.expect(lexer.RBracket)
			lhs = p.file.AddExpr(ast.Expr{
				Kind: ast.ExprIndex,
				Span: p.file.Exprs[lhs].Span.To(rb.Span),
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
				Span: p.file.Exprs[lhs].Span.To(q.Span),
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
				Span:     p.file.Exprs[lhs].Span.To(p.file.Types[ct].Span),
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
		if op == lexer.DotDot {
			p.skipInclusive()
		}
		rhs := p.parseExpr(prec)
		if rhs == ast.NoExpr {
			return ast.NoExpr
		}
		if op == lexer.DotDot {
			lhs = p.file.AddExpr(ast.Expr{
				Kind: ast.ExprRange,
				Span: p.file.Exprs[lhs].Span.To(p.file.Exprs[rhs].Span),
				LHS:  lhs,
				RHS:  rhs,
			})
		} else {
			lhs = p.file.AddExpr(ast.Expr{
				Kind: ast.ExprBinary,
				Span: p.file.Exprs[lhs].Span.To(p.file.Exprs[rhs].Span),
				Op:   op,
				LHS:  lhs,
				RHS:  rhs,
			})
		}
	}
	return lhs
}

// acceptArgName reads the `name:` before an argument, if there is one.
func (p *Parser) acceptArgName() ast.ArgName {
	if p.cur().Kind != lexer.Ident || p.peek(1).Kind != lexer.Colon {
		return ast.ArgName{}
	}
	tok := p.advance()
	p.advance()
	return ast.ArgName{Name: tok.Text, Span: tok.Span}
}

func (p *Parser) parsePrefix() ast.ExprID {
	p.refValue()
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
	case lexer.KwSelfType:
		p.advance()
		return p.file.AddExpr(ast.Expr{Kind: ast.ExprIdent, Span: tok.Span, Text: "Self"})
	case lexer.Ident:
		p.advance()
		if p.skipMacroBang(tok) && p.cur().Kind == lexer.LBracket {
			return p.parsePrefix() // the elements of a `vec![...]`, not an index
		}
		p.skipTurbofish()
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
			return p.parseCapturingLambda()
		}
		// Slice/array literal: [e1, e2, ...] or repeat literal: [val; N]
		p.advance()
		var elems []ast.ExprID
		if p.cur().Kind != lexer.RBracket && p.cur().Kind != lexer.EOF {
			first := p.parseExpr(0)
			if first != ast.NoExpr {
				if p.accept(lexer.Semi) {
					count := p.parseExpr(0)
					rb, _ := p.expect(lexer.RBracket)
					return p.file.AddExpr(ast.Expr{
						Kind: ast.ExprArrayRepeat,
						Span: tok.Span.To(rb.Span),
						LHS:  first,
						RHS:  count,
					})
				}
				elems = append(elems, first)
				for p.accept(lexer.Comma) && p.cur().Kind != lexer.RBracket && p.cur().Kind != lexer.EOF {
					el := p.parseExpr(0)
					if el == ast.NoExpr {
						break
					}
					elems = append(elems, el)
				}
			}
		}
		rb, _ := p.expect(lexer.RBracket)
		return p.file.AddExpr(ast.Expr{
			Kind: ast.ExprSliceLit,
			Span: tok.Span.To(rb.Span),
			Args: elems,
		})
	case lexer.KwIf, lexer.KwMatch:
		return p.parseStmtAsValue()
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
			Span: tok.Span.To(p.file.Exprs[operand].Span),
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
			Span: fName.Span.To(p.file.Exprs[val].Span),
		})
		p.accept(lexer.Comma)
		p.skipSemis()
	}
	rb, _ := p.expect(lexer.RBrace)
	return p.file.AddExpr(ast.Expr{
		Kind:   ast.ExprStructLit,
		Span:   startSpan.To(rb.Span),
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
		case lexer.Semi:
			if depth == 1 {
				return false
			}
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

// parseCapturingLambda parses a closure with a capture list: `[a, sink b] |x| body`.
func (p *Parser) parseCapturingLambda() ast.ExprID {
	lb := p.advance()
	var caps []ast.LambdaCapture
	for p.cur().Kind != lexer.RBracket && p.cur().Kind != lexer.EOF {
		if tok := p.cur(); tok.Kind == lexer.KwInout {
			p.advance()
			p.diags.Add(tok.Span, "a capture is borrowed or taken with `sink`; an `inout fn` may change what it borrows, so leave `inout` out")
		}
		sink := p.accept(lexer.KwSink)
		nameTok := p.cur()
		if nameTok.Kind == lexer.KwSelf {
			p.advance()
		} else if _, ok := p.expect(lexer.Ident); !ok {
			break
		}
		caps = append(caps, ast.LambdaCapture{Name: nameTok.Text, Sink: sink, Span: nameTok.Span})
		if dot := p.cur(); dot.Kind == lexer.Dot {
			p.diags.Add(dot.Span, "a capture names a whole variable, so write only %q here", nameTok.Text)
			for p.accept(lexer.Dot) {
				p.accept(lexer.Ident)
			}
		}
		if !p.accept(lexer.Comma) {
			break
		}
	}
	if _, ok := p.expect(lexer.RBracket); !ok {
		return ast.NoExpr
	}
	id := p.parseLambda()
	if id != ast.NoExpr {
		lam := &p.file.Exprs[id]
		lam.Captures = caps
		lam.Span.Start = lb.Span.Start
	}
	return id
}

// parseLambda parses a closure expression: `|a, b| expr`, `|a: T| { stmts }` or `|| expr`.
// Parameter types and modes are optional here; the checker takes them from the callable type expected where the
// closure is written.
func (p *Parser) parseLambda() ast.ExprID {
	defer func(outer bool) { p.panics = outer }(p.panics)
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
			if p.accept(lexer.Colon) {
				lp.Type = p.parseType()
			}
			params = append(params, lp)
			if !p.accept(lexer.Comma) {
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
	depth, brackets := 0, 0
	for i := 0; ; i++ {
		k := p.peek(i).Kind
		switch k {
		case lexer.EOF:
			return false
		case lexer.LBracket:
			brackets++
		case lexer.RBracket:
			if brackets == 0 {
				return false
			}
			brackets--
		case lexer.Lt:
			if brackets == 0 {
				depth++
			}
		case lexer.Gt:
			if brackets == 0 {
				depth--
				if depth == 0 {
					next := p.peek(i + 1).Kind
					return next == lexer.Dot || next == lexer.Colon && p.peek(i+2).Kind == lexer.Colon || (next == lexer.LBrace && p.allowStructLit)
				}
			}
		case lexer.Ident, lexer.KwSelfType, lexer.Comma, lexer.Dot, lexer.At, lexer.KwFn, lexer.KwExtern, lexer.StrLit, lexer.KwInout, lexer.KwSink, lexer.LParen, lexer.RParen, lexer.Arrow, lexer.Lifetime:
		default:
			if brackets == 0 {
				return false
			}
		}
	}
}
