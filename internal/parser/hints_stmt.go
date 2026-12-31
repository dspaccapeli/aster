package parser

import (
	"slices"
	"strings"

	"aster-lang/internal/ast"
	"aster-lang/internal/lexer"
)

// These are the hints about statements and declarations of Rust and Go; see hints.go.

// atWord reports whether the cursor is on the name word, followed by a token of kind next. Such a word is a keyword of
// another language, and a name like any other in Aster.
func (p *Parser) atWord(word string, next lexer.Kind) bool {
	return p.cur().Kind == lexer.Ident && p.cur().Text == word && p.peek(1).Kind == next
}

// skipTo moves to the next token of one of kinds that is in no brackets opened on the way, or to the end of the file.
func (p *Parser) skipTo(kinds ...lexer.Kind) {
	for depth := 0; p.cur().Kind != lexer.EOF; p.advance() {
		k := p.cur().Kind
		if depth == 0 && slices.Contains(kinds, k) {
			return
		}
		switch k {
		case lexer.LParen, lexer.LBracket, lexer.LBrace:
			depth++
		case lexer.RParen, lexer.RBracket, lexer.RBrace:
			depth--
		}
	}
}

// usePackages are the packages that have what a module of Rust's `std` has.
var usePackages = map[string]string{
	"collections": "std/map", "env": "std/os", "fmt": "std/core", "fs": "std/fs", "io": "std/io", "process": "std/os",
	"sync": "std/sync", "thread": "std/thread", "time": "std/time", "vec": "std/vec",
}

// skipUse reports `use std::fs;` and moves past it.
func (p *Parser) skipUse() {
	start := p.cur().Span
	path := "std/fs"
	if p.peek(1).Text == "std" && p.peek(2).Kind == lexer.Colon {
		if known, ok := usePackages[p.peek(4).Text]; ok {
			path = known
		}
	}
	p.skipTo(lexer.Semi)
	p.diags.Add(start.To(p.toks[p.pos-1].Span), "Aster has no `use`: write `import %q`, which imports a whole package. Its names are used with the last part of the path, as in `fs.read_file(path)` or `map.Map<K, V>`", path)
	p.skipSemis()
}

// skipRustAttrs reports attributes such as `#[derive(Clone)]` and moves past them.
func (p *Parser) skipRustAttrs() {
	for p.cur().Kind == lexer.Hash {
		start := p.advance().Span
		p.accept(lexer.Bang)
		first := p.pos + 1 // after the `[`
		p.advance()
		p.skipTo(lexer.RBracket)
		words := p.toks[min(first, p.pos):p.pos]
		has := func(word string) bool {
			return slices.ContainsFunc(words, func(t lexer.Token) bool { return t.Text == word })
		}
		hint := "leave it out"
		if len(words) > 0 {
			switch words[0].Text {
			case "derive":
				hint = "leave it out, a struct or enum has Eq, Hash, Clone and core.Display by itself if everything in it has them"
				if has("Copy") {
					hint = "write `@copy` to make a type copyable. Eq, Hash, Clone and core.Display it has by itself if everything in it has them"
				}
			case "test":
				hint = "write `@test`, in a file whose name ends in _test.aster"
			}
		}
		p.diags.Add(start.To(p.cur().Span), "Aster has no `#[...]` attributes: %s", hint)
		p.accept(lexer.RBracket)
		p.skipSemis()
	}
}

// parseStmtAsValue reports an `if` or `match` where a value belongs, and parses it. What it stands for is like a `todo()`,
// which has whatever type is expected.
func (p *Parser) parseStmtAsValue() ast.ExprID {
	kw := p.cur()
	p.diags.Add(kw.Span, "`%s` is a statement in Aster and has no value: declare a `var` with a first value before it and assign to that in it, or put the `%s` in a function that returns from each branch", kw.Text, kw.Text)
	prev := p.allowStructLit
	p.allowStructLit = true
	if kw.Kind == lexer.KwIf {
		p.parseIf()
	} else {
		p.parseMatch()
	}
	p.allowStructLit = prev
	callee := p.file.AddExpr(ast.Expr{Kind: ast.ExprIdent, Span: kw.Span, Text: "todo"})
	return p.file.AddExpr(ast.Expr{Kind: ast.ExprCall, Span: kw.Span, LHS: callee})
}

// parseLetCondition reports `if let P = x { ... } else { ... }` or `while let P = x { ... }`, whose first keyword was just
// parsed, and parses it as a match.
func (p *Parser) parseLetCondition(kw lexer.Token) ast.StmtID {
	let := p.advance()
	pat, ok := p.parsePattern()
	if ok {
		_, ok = p.expect(lexer.Assign)
	}
	if !ok {
		p.skipTo(lexer.LBrace)
		p.parseBlock()
		return ast.NoStmt
	}
	value := p.parseHeaderExpr()
	p.diags.Add(kw.Span.To(let.Span), "Aster has no `%s let`: %s", kw.Text, letConditionHint(kw.Kind, pat))
	if value == ast.NoExpr {
		return ast.NoStmt
	}
	then := p.parseBlock()
	otherwise := ast.NoStmt
	if kw.Kind == lexer.KwIf && p.accept(lexer.KwElse) {
		if p.cur().Kind == lexer.KwIf {
			otherwise = p.parseIf()
		} else {
			otherwise = p.parseBlock()
		}
	}
	end := p.toks[p.pos-1].Span
	if otherwise == ast.NoStmt {
		otherwise = p.file.AddStmt(ast.Stmt{Kind: ast.StmtBlock, Span: end})
	}
	return p.file.AddStmt(ast.Stmt{
		Kind: ast.StmtMatch,
		Span: kw.Span.To(end),
		Expr: value,
		Arms: []ast.MatchArm{
			{Patterns: []ast.Pattern{pat}, Body: then, Span: pat.Span.To(end)},
			{Patterns: []ast.Pattern{{Kind: ast.PatWildcard, Span: end}}, Body: otherwise, Span: end},
		},
	})
}

func letConditionHint(kind lexer.Kind, pat ast.Pattern) string {
	pattern := "<pattern>"
	letElse := false
	if pat.Kind == ast.PatVariant {
		enum := strings.Join(pat.Qualifier, ".")
		if enum == "" {
			switch pat.Name {
			case "Some", "None":
				enum = "Option"
			case "Ok", "Err":
				enum = "Result"
			}
		}
		pattern = pat.Name
		if enum != "" {
			pattern = enum + "." + pattern
		}
		if pat.Binding != "" {
			pattern += "(" + pat.Binding + ")"
		}
		letElse = pat.Binding != "" || enum == "Option" || enum == "Result"
	}
	if kind == lexer.KwWhile {
		if letElse {
			return "write `while true { let " + pattern + " = x else { break } ... }`"
		}
		return "write `while true { match x { " + pattern + " => { ... }, _ => { break } } }`"
	}
	hint := "write `match x { " + pattern + " => { ... }, _ => { ... } }`"
	if letElse {
		hint += ", or `let " + pattern + " = x else { return }` to go on with what it holds"
	}
	return hint
}

// skipGoFor reports a loop of Go, whose `for` was just parsed, moves past it, and says whether there was one.
func (p *Parser) skipGoFor(kw lexer.Token) bool {
	hint := ""
	switch {
	case p.cur().Kind == lexer.LBrace:
		hint = "a loop without end is `while true { ... }`"
	case p.atShortDecl() && !isRange(p.peek(3)):
		hint = "write `for i in 0..n { ... }`, or a `while` loop to count in another way"
	case p.atShortDecl(), p.cur().Kind == lexer.Ident && p.peek(1).Kind == lexer.Comma:
		hint = "write `for x in xs { ... }`, or `for i in 0..xs.len() { ... }` for the positions"
	default:
		return false
	}
	p.skipTo(lexer.LBrace)
	p.diags.Add(kw.Span.To(p.toks[p.pos-1].Span), "Aster has only `for ... in`: %s", hint)
	p.parseBlock()
	return true
}

func isRange(t lexer.Token) bool {
	return t.Kind == lexer.Ident && t.Text == "range"
}

// atRustLoop leaves field initializers and empty literals to the Aster expression parser.
func (p *Parser) atRustLoop() bool {
	if !p.atWord("loop", lexer.LBrace) {
		return false
	}
	i := 2
	for p.peek(i).Kind == lexer.Semi {
		i++
	}
	switch p.peek(i).Kind {
	case lexer.RBrace:
		return false
	case lexer.Ident:
		return p.peek(i+1).Kind != lexer.Colon || p.peek(i+2).Kind == lexer.Colon
	default:
		return true
	}
}

// parseLoop reports the `loop { ... }` of Rust and parses it as `while true { ... }`.
func (p *Parser) parseLoop() ast.StmtID {
	kw := p.advance()
	p.diags.Add(kw.Span, "Aster has no `loop`: write `while true { ... }`")
	cond := p.file.AddExpr(ast.Expr{Kind: ast.ExprBoolLit, Span: kw.Span, BoolVal: true})
	body := p.parseBlock()
	return p.file.AddStmt(ast.Stmt{Kind: ast.StmtWhile, Span: kw.Span.To(p.toks[p.pos-1].Span), Expr: cond, Body: body})
}

// skipIncDec reports `x++` or `x--`, whose operand was just parsed, and says whether there was one.
func (p *Parser) skipIncDec() bool {
	tok := p.cur()
	if tok.Kind != lexer.IncDec {
		return false
	}
	p.advance()
	p.diags.Add(tok.Span, "Aster has no `%s`: write `x %c= 1`, as a statement of its own", tok.Text, tok.Text[0])
	return true
}

// skipInclusive reports the `=` of `a..=b`, whose `..` was just parsed.
func (p *Parser) skipInclusive() {
	if tok := p.cur(); tok.Kind == lexer.Assign && p.toks[p.pos-1].Span.End == tok.Span.Start {
		p.diags.Add(p.toks[p.pos-1].Span.To(p.advance().Span), "Aster has no `..=`: a range leaves out its end, so write `0..n + 1` to include `n`")
	}
}
