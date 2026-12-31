package query

import (
	"strings"

	"aster-lang/internal/ast"
	"aster-lang/internal/diag"
	"aster-lang/internal/driver"
	"aster-lang/internal/lexer"
	"aster-lang/internal/semantic"
	"aster-lang/internal/types"
)

// declared returns the symbols that a package declares. Without errors in it, that is all of them.
func declared(p *driver.WorkspacePackage) []*Symbol {
	res := p.Analysis
	file, fs := res.AST, res.FileSet
	var out []*Symbol
	add := func(s Symbol, owner string, within diag.Span) {
		s.pkg, s.Package = p, p.Name
		s.span = semantic.IdentSpan(fs, within, s.base)
		if s.base == semantic.IndexAccessor {
			s.span.End = s.span.Start + len("borrow")
		}
		s.At = fs.Range(s.span)
		s.inTest = strings.HasSuffix(s.At.File, "_test.aster")
		s.Name = p.Name + "." + s.base
		if owner != "" {
			s.Name = p.Name + "." + semantic.BareName(owner) + "." + s.base
		}
		s.short = s.Name
		if s.Trait != "" {
			s.long = p.Name + "." + semantic.BareName(owner) + "." + semantic.BareName(s.Trait) + "." + s.base
			s.qualified = p.Name + "." + owner + "." + s.Trait + "." + s.base
		}
		out = append(out, &s)
	}
	pubTypes := make(map[string]bool) // the types and traits declared here
	for _, did := range file.Top {
		if d := file.Decls[did]; d.Kind == ast.DeclStruct || d.Kind == ast.DeclEnum || d.Kind == ast.DeclTrait {
			pubTypes[d.Name] = d.Pub
		}
	}
	// Types and traits of other packages can be used if they can be named here.
	visible := func(name string) bool { pub, own := pubTypes[name]; return pub || !own }

	for _, did := range file.Top {
		d := file.Decls[did]
		pub := ""
		if d.Pub {
			pub = "pub "
		}
		top := Symbol{base: d.Name, Pub: d.Pub, exported: d.Pub, decl: ast.NoDecl}
		switch d.Kind {
		case ast.DeclFn, ast.DeclExternFn:
			top.Kind, top.decl, top.Signature = Function, did, signature(res, did)
			add(top, "", d.Span)
		case ast.DeclConst:
			top.Kind, top.Signature = Const, pub+"const "+d.Name
			if res.Checked != nil && res.Checked.Consts[d.Name] != nil {
				top.Signature += ": " + res.Checked.Consts[d.Name].Type.String()
			}
			add(top, "", d.Span)
		case ast.DeclStruct:
			top.Kind, top.Signature = Struct, pub+head(fs, d.Span)
			add(top, "", d.Span)
			for _, f := range d.Fields {
				text := source(fs, f.Span)
				if f.Pub {
					text = "pub " + text
				}
				add(Symbol{base: f.Name, Kind: Field, Pub: f.Pub, exported: d.Pub && f.Pub, decl: ast.NoDecl, Signature: text}, d.Name, f.Span)
			}
		case ast.DeclEnum:
			top.Kind, top.Signature = Enum, pub+head(fs, d.Span)
			add(top, "", d.Span)
			for _, v := range d.Variants {
				add(Symbol{base: v.Name, Kind: Variant, Pub: d.Pub, exported: d.Pub, decl: ast.NoDecl, Signature: source(fs, v.Span)}, d.Name, v.Span)
			}
		case ast.DeclTrait:
			top.Kind, top.Signature = Trait, pub+head(fs, d.Span)
			add(top, "", d.Span)
			for _, mid := range d.Methods {
				m := file.Decls[mid]
				add(Symbol{base: m.Name, Kind: Method, Pub: d.Pub, exported: d.Pub, decl: mid, Signature: head(fs, m.Span)}, d.Name, m.Span)
			}
		case ast.DeclImpl:
			for _, mid := range d.Methods {
				m := file.Decls[mid]
				if m.Written {
					continue
				}
				s := Symbol{base: m.Name, Kind: Method, Pub: m.Pub, Trait: d.TraitName, decl: mid, Signature: signature(res, mid)}
				if d.TraitName != "" {
					s.Pub = d.TraitName != "Drop" && visible(d.TraitName) // nobody can call drop
				}
				s.exported = s.Pub && visible(d.Name)
				add(s, d.Name, m.Span)
			}
		}
	}
	return out
}

// signature shows a function as the language server does, or as it is written if it was not checked.
func signature(res *driver.AnalysisResult, did ast.DeclID) string {
	if res.Checked != nil {
		if sig := res.Checked.DeclSigs[did]; sig != nil && sig.Return != nil && sig.Return.Kind != types.KindInvalid {
			return semantic.FormatFn(sig)
		}
	}
	d := res.AST.Decls[did]
	text := head(res.FileSet, d.Span)
	if d.Unsafe {
		text = "unsafe " + text
	}
	if d.Pub {
		text = "pub " + text
	}
	return text
}

// head is the text of a declaration up to its body, on one line.
func head(fs *diag.FileSet, sp diag.Span) string {
	return renderSource(fs, sp, true)
}

// source is the text of a span without comments, with single spaces between its words.
func source(fs *diag.FileSet, sp diag.Span) string {
	return renderSource(fs, sp, false)
}

func renderSource(fs *diag.FileSet, sp diag.Span, header bool) string {
	f := fs.File(sp.File)
	if f == nil || sp.Start < 0 || sp.End > len(f.Src) || sp.End < sp.Start {
		return ""
	}
	src := f.Src[sp.Start:sp.End]
	tokens := lexer.Scan(&diag.File{Src: src}, &diag.Bag{})
	var text strings.Builder
	end := 0
	prev := lexer.Illegal
	for i, tok := range tokens {
		if tok.Kind == lexer.EOF || header && tok.Kind == lexer.LBrace {
			break
		}
		if tok.Kind == lexer.Semi && tok.Text == "\n" {
			continue
		}
		if header && tok.Kind == lexer.Comma && tokens[i+1].Kind == lexer.RParen {
			continue
		}
		space := end != 0 && end < tok.Span.Start
		if space && (!header || prev != lexer.LParen && tok.Kind != lexer.RParen) {
			text.WriteByte(' ')
		}
		text.Write(src[tok.Span.Start:tok.Span.End])
		end, prev = tok.Span.End, tok.Kind
	}
	return text.String()
}
