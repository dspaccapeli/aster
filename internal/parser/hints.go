package parser

import (
	"aster-lang/internal/ast"
	"aster-lang/internal/diag"
	"aster-lang/internal/lexer"
)

// What is common in Rust or Go and is not Aster gets an error here that says what to write instead. The parser then goes on
// as if that had been written, so that one habit does not lead to a list of errors about what follows it.

// atMut reports whether the cursor is on a `mut` before a name. By itself, `mut` is a name like any other.
func (p *Parser) atMut() bool {
	next := p.peek(1).Kind
	return p.cur().Kind == lexer.Ident && p.cur().Text == "mut" && (next == lexer.Ident || next == lexer.KwSelf)
}

// adjoins reports whether the next token follows the one at the cursor without a space, as after a prefix operator. A
// line that starts with `& x` or `* x` rather goes on with the expression of the line before.
func (p *Parser) adjoins() bool {
	return p.peek(1).Span.Start == p.cur().Span.End
}

// acceptRef moves past `&` or `&mut`, with a lifetime if it has one, and returns where it is and whether it has the `mut`.
func (p *Parser) acceptRef() (span diag.Span, mut, ok bool) {
	if p.cur().Kind != lexer.Amp || !p.adjoins() {
		return diag.Span{}, false, false
	}
	span = p.advance().Span
	if p.cur().Kind == lexer.Lifetime {
		span = span.To(p.advance().Span)
	}
	if tok := p.cur(); tok.Kind == lexer.Ident && tok.Text == "mut" {
		switch p.peek(1).Kind {
		case lexer.Comma, lexer.RParen, lexer.Semi, lexer.Dot, lexer.Gt: // a name after all
		default:
			return span.To(p.advance().Span), true, true
		}
	}
	return span, false, true
}

// refParamName reports a `&`, `&mut` or `mut` before the name of a parameter, and returns the mode it stands for.
func (p *Parser) refParamName(mode ast.ParamMode) ast.ParamMode {
	if p.atMut() {
		p.diags.Add(p.advance().Span, "Aster has no `mut`: write `inout` to change the caller's variable, or leave `mut` out and copy the parameter into a `var` to change only the copy")
		return mode
	}
	span, mut, ok := p.acceptRef()
	switch {
	case mut:
		p.diags.Add(span, "Aster does not borrow with `&mut`: write `inout` instead, as in `inout self`")
		return ast.ModeInout
	case ok:
		p.diags.Add(span, "Aster does not borrow with `&`: leave it out, a plain parameter is already a read-only borrow")
	}
	return mode
}

// refParamType reports a `&` or `&mut` before the type of the parameter called name, and returns the mode it stands for.
func (p *Parser) refParamType(name string, mode ast.ParamMode) ast.ParamMode {
	span, mut, ok := p.acceptRef()
	switch {
	case mut:
		p.diags.Add(span, "Aster does not borrow with `&mut`: write `inout` before the name of the parameter, as in `inout %s: ...`", name)
		return ast.ModeInout
	case ok:
		p.diags.Add(span, "Aster does not borrow with `&`: leave it out, a plain parameter is already a read-only borrow")
	}
	return mode
}

// refType reports a `&` or `&mut` before any other type.
func (p *Parser) refType() {
	if span, _, ok := p.acceptRef(); ok {
		p.diags.Add(span, "Aster has no reference types: write the type alone. Only a parameter borrows: read-only when it is plain, or to change it with `inout` before its name")
	}
}

// refArg reports a `&` or `&mut` before an argument, and returns the mode it stands for.
func (p *Parser) refArg() ast.ParamMode {
	span, mut, ok := p.acceptRef()
	switch {
	case mut:
		p.diags.Add(span, "Aster does not borrow with `&mut`: write `inout` instead, as in `f(inout x)`")
		return ast.ModeInout
	case ok:
		p.diags.Add(span, "Aster does not borrow with `&`: leave it out, a plain argument is already borrowed")
	}
	return ast.ModeLet
}

// refValue reports a `&`, `&mut` or `*` before any other expression.
func (p *Parser) refValue() {
	for p.cur().Kind == lexer.Star && p.adjoins() {
		p.diags.Add(p.advance().Span, "Aster has no references to follow with `*`: leave it out, a parameter is used like any variable, also an `inout` one. What a `Ptr` points at is read with `p.read()` and written with `p.write(...)`")
	}
	if span, _, ok := p.acceptRef(); ok {
		p.diags.Add(span, "Aster has no references to keep in a variable: use the value itself, or pass it to a function, where a plain argument is borrowed and `inout x` lets the function change it")
	}
}

// macroHints say what to write for the macros of Rust.
var macroHints = map[string]string{
	"format":        "write `text.format(\"{} of {}\", [core.to_str(a), core.to_str(b)])`, with import \"std/text\" and import \"std/core\"",
	"vec":           "write `vec.from([a, b])`, or `vec.Vec<T>.new()` for an empty one, with import \"std/vec\"",
	"panic":         "write `panic(\"...\")`, which takes one str",
	"unreachable":   "write `panic(\"...\")`, which takes one str",
	"todo":          "write `todo()`",
	"unimplemented": "write `todo()`",
	"assert":        "write `if !condition { panic(\"...\") }`, or in a test `test.assert(condition, \"...\")`, with import \"std/test\"",
	"assert_eq":     "in a test, write `test.eq(got, want)`, with import \"std/test\"",
	"assert_ne":     "in a test, write `test.ne(got, not_want)`, with import \"std/test\"",
}

// skipMacroBang reports the `!` of a macro call such as `println!(...)` or `vec![...]`, whose name was just parsed, and
// moves past it. It returns whether there was one.
func (p *Parser) skipMacroBang(name lexer.Token) bool {
	bang, open := p.cur(), p.peek(1)
	if bang.Kind != lexer.Bang || bang.Span.Start != name.Span.End || open.Span.Start != bang.Span.End ||
		open.Kind != lexer.LParen && open.Kind != lexer.LBracket {
		return false
	}
	p.advance()
	hint, ok := macroHints[name.Text]
	switch name.Text {
	case "print", "println", "eprint", "eprintln":
		hint = "write `io." + name.Text + "(x)`, with import \"std/io\". It takes one value; `text.format(...)` of \"std/text\" fills in a template"
	default:
		if !ok {
			hint = "call a function instead"
		}
	}
	p.diags.Add(name.Span.To(bang.Span), "Aster has no macros, so there is no `%s!`: %s", name.Text, hint)
	return true
}

// atPathSep reports whether the cursor is on a `::`, which comes as two tokens.
func (p *Parser) atPathSep() bool {
	return p.cur().Kind == lexer.Colon && p.peek(1).Kind == lexer.Colon && p.adjoins()
}

// acceptDot moves past a `.`, or past a `::`, which it reports, and says whether there was one.
func (p *Parser) acceptDot() bool {
	if !p.atPathSep() {
		return p.accept(lexer.Dot)
	}
	// One error is enough for a path such as `std::fs::read`.
	inPath := p.pos >= 3 && p.toks[p.pos-2].Kind == lexer.Colon && p.toks[p.pos-3].Kind == lexer.Colon
	span := p.advance().Span
	span = span.To(p.advance().Span)
	if !inPath {
		p.diags.Add(span, "Aster has no `::`: write `.` instead, as in `Option.Some(x)` or `io.println(x)`")
	}
	return true
}

// skipTurbofish reports the `::` in `Vec::<i32>::new()` and moves past it, to the type arguments.
func (p *Parser) skipTurbofish() {
	if !p.atPathSep() || p.peek(2).Kind != lexer.Lt {
		return
	}
	start := p.pos
	p.pos += 2
	if !p.genericTypeExprAhead() {
		p.pos = start // see skipCallTypeArgs
		return
	}
	p.diags.Add(p.toks[start].Span.To(p.toks[start+1].Span), "Aster has no `::`: write the type arguments right after the name, as in `vec.Vec<i32>.new()`")
}

// skipCallTypeArgs reports the type arguments of a call such as `parse::<i32>(s)`, moves past them, and says whether
// there were any.
func (p *Parser) skipCallTypeArgs() bool {
	if !p.atPathSep() || p.peek(2).Kind != lexer.Lt {
		return false
	}
	start := p.cur().Span
	p.pos += 2
	p.parseTypeArgs()
	p.diags.Add(start.To(p.toks[p.pos-1].Span), "a call has no type arguments in Aster: leave them out, they come from the arguments")
	return true
}

// skipLifetime reports a lifetime in a list of type parameters or arguments, with its bounds, and moves past it and the
// comma after it. It says whether there was one.
func (p *Parser) skipLifetime() bool {
	if !p.lifetimeBound() {
		return false
	}
	if p.accept(lexer.Colon) {
		for p.cur().Kind == lexer.Lifetime {
			p.advance()
			p.accept(lexer.Plus)
		}
	}
	p.accept(lexer.Comma)
	return true
}

// lifetimeBound reports a lifetime and moves past it, and says whether there was one.
func (p *Parser) lifetimeBound() bool {
	tok := p.cur()
	if tok.Kind != lexer.Lifetime {
		return false
	}
	p.advance()
	p.diags.Add(tok.Span, "Aster has no lifetimes: leave `%s` out, with the `<>` if nothing else is in it. A borrow lasts for a call, and is not stored or returned", tok.Text)
	return true
}

// atShortDecl reports whether the cursor is on the `x :=` of Go.
func (p *Parser) atShortDecl() bool {
	colon, assign := p.peek(1), p.peek(2)
	return p.cur().Kind == lexer.Ident && colon.Kind == lexer.Colon && assign.Kind == lexer.Assign && colon.Span.End == assign.Span.Start
}

// parseShortDecl reports `x := value` and parses it as the declaration of a variable.
func (p *Parser) parseShortDecl() ast.StmtID {
	name := p.advance()
	colon := p.advance()
	assign := p.advance()
	p.diags.Add(colon.Span.To(assign.Span), "Aster has no `:=`: write `let %s = ...`, or `var %s = ...` for a variable that changes", name.Text, name.Text)
	value := p.parseExpr(0)
	if value == ast.NoExpr {
		return ast.NoStmt
	}
	return p.file.AddStmt(ast.Stmt{
		Kind: ast.StmtVar,
		Span: name.Span.To(p.file.Exprs[value].Span),
		Name: name.Text,
		Type: ast.NoType,
		Expr: value,
	})
}
