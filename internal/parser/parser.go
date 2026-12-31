package parser

import (
	"aster-lang/internal/ast"
	"aster-lang/internal/diag"
	"aster-lang/internal/lexer"
	"aster-lang/internal/pkg"
)

type Parser struct {
	file           *ast.File
	toks           []lexer.Token
	pos            int
	diags          *diag.Bag
	allowStructLit bool
	panics         bool // the function or closure being parsed has called `panic` so far
}

func Parse(fileID int, toks []lexer.Token, diags *diag.Bag) *ast.File {
	p := &Parser{
		file:           &ast.File{FileID: fileID},
		toks:           toks,
		diags:          diags,
		allowStructLit: true,
	}
	p.parseFile()
	return p.file
}

func (p *Parser) cur() lexer.Token {
	if p.pos >= len(p.toks) {
		return p.toks[len(p.toks)-1]
	}
	return p.toks[p.pos]
}

func (p *Parser) peek(off int) lexer.Token {
	idx := p.pos + off
	if idx >= len(p.toks) {
		return p.toks[len(p.toks)-1]
	}
	return p.toks[idx]
}

func (p *Parser) advance() lexer.Token {
	tok := p.cur()
	if p.pos < len(p.toks)-1 {
		p.pos++
	}
	return tok
}

func (p *Parser) skipSemis() {
	for p.cur().Kind == lexer.Semi {
		p.advance()
	}
}

func (p *Parser) expect(k lexer.Kind) (lexer.Token, bool) {
	if p.cur().Kind == k {
		return p.advance(), true
	}
	p.diags.Add(p.cur().Span, "expected %s, got %s", k, p.cur().Kind)
	return p.cur(), false
}

// accept moves past the current token if it is of kind k, and says whether it was.
func (p *Parser) accept(k lexer.Kind) bool {
	if p.cur().Kind != k {
		return false
	}
	p.advance()
	return true
}

func (p *Parser) parseFile() {
	p.skipSemis()
	p.skipRustAttrs()
	for p.cur().Kind == lexer.KwImport || p.atWord("use", lexer.Ident) {
		if p.cur().Kind != lexer.KwImport {
			p.skipUse()
			continue
		}
		impTok := p.advance()
		pathTok, ok := p.expect(lexer.StrLit)
		if ok {
			p.file.Imports = append(p.file.Imports, ast.ImportDecl{
				Path:  pathTok.Text,
				Alias: pkg.ImportAlias(pathTok.Text),
				Span:  impTok.Span.To(pathTok.Span),
			})
		}
		p.skipSemis()
	}
	for p.cur().Kind != lexer.EOF {
		attrs := p.parseAttrs()
		pub := p.accept(lexer.KwPub)
		unsafe := false
		var unsafeTok lexer.Token
		if p.cur().Kind == lexer.KwUnsafe {
			unsafe = true
			unsafeTok = p.advance()
			if p.cur().Kind != lexer.KwFn && p.cur().Kind != lexer.KwImpl {
				p.diags.Add(p.cur().Span, "expected 'fn' or 'impl' after 'unsafe', got %s", p.cur().Kind)
			}
		}
		var id ast.DeclID
		switch p.cur().Kind {
		case lexer.KwFn:
			id = p.parseFnDecl(pub, attrs)
			if unsafe && id != ast.NoDecl {
				p.file.Decls[id].Unsafe = true
			}
		case lexer.KwExtern:
			id = p.parseExternFnDecl(pub, attrs)
		case lexer.KwStruct:
			id = p.parseStructDecl(pub, attrs)
		case lexer.KwEnum:
			id = p.parseEnumDecl(pub, attrs)
		case lexer.KwTrait:
			id = p.parseTraitDecl(pub, attrs)
		case lexer.KwImpl:
			id = p.parseImplDecl(attrs)
			if unsafe && id != ast.NoDecl {
				d := &p.file.Decls[id]
				d.Unsafe = true
				d.Span = unsafeTok.Span.To(d.Span) // part of the interface of a generic type
			}
		case lexer.KwConst:
			if p.atConstAssert() {
				id = p.parseConstAssert(pub, attrs)
			} else {
				id = p.parseConstDecl(pub, attrs)
			}
		default:
			if p.atWord("use", lexer.Ident) {
				p.skipUse()
				continue
			}
			p.diags.Add(p.cur().Span, "expected top-level declaration, got %s", p.cur().Kind)
			p.advance()
			p.skipSemis()
			continue
		}
		if id != ast.NoDecl {
			p.file.Top = append(p.file.Top, id)
		}
		p.skipSemis()
	}
}
