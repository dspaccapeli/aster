package parser

import (
	"aster-lang/internal/ast"
	"aster-lang/internal/diag"
	"aster-lang/internal/lexer"
)

// What is common in Rust and is not Aster gets an error here that says what to write instead. The parser then goes on
// as if that had been written, so that one habit does not lead to a list of errors about what follows it.

// atMut reports whether the cursor is on a `mut` before a name. By itself, `mut` is a name like any other.
func (p *Parser) atMut() bool {
	next := p.peek(1).Kind
	return p.cur().Kind == lexer.Ident && p.cur().Text == "mut" && (next == lexer.Ident || next == lexer.KwSelf)
}

// acceptRef moves past `&` or `&mut`, and returns where it is and whether it has the `mut`.
func (p *Parser) acceptRef() (span diag.Span, mut, ok bool) {
	if p.cur().Kind != lexer.Amp {
		return diag.Span{}, false, false
	}
	span = p.advance().Span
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

// refValue reports a `&` or `&mut` before any other expression.
func (p *Parser) refValue() {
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
