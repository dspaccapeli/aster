package asterfmt

import (
	"bytes"
	"errors"
	"strconv"
	"strings"

	"aster-lang/internal/ast"
	"aster-lang/internal/diag"
	"aster-lang/internal/lexer"
	"aster-lang/internal/parser"
)

// Format formats an Aster source file canonically, preserving comments and literal spellings.
// It returns an error if src has syntax errors.
func Format(src []byte) ([]byte, error) {
	return FormatFile("<input>", src)
}

// FormatFile formats an Aster source file, using filename in any parse error diagnostics.
func FormatFile(filename string, src []byte) ([]byte, error) {
	fs := diag.NewFileSet()
	diags := &diag.Bag{}
	f := fs.AddFile(filename, src)
	toks := lexer.Scan(f, diags)
	astFile := parser.Parse(f.ID, toks, diags)
	if diags.HasErrors() {
		return nil, errors.New(strings.TrimSpace(diags.Format(fs)))
	}
	p := &printer{
		src:      src,
		file:     astFile,
		comments: scanComments(src),
	}
	p.formatFile()
	out := p.buf.Bytes()
	// Ensure a single trailing newline for non-empty files.
	out = bytes.TrimRight(out, " \t\r\n")
	if len(out) > 0 {
		out = append(out, '\n')
	}
	return out, nil
}

type printer struct {
	src      []byte
	file     *ast.File
	comments []comment
	cidx     int
	indent   int
	inHeader bool
	buf      bytes.Buffer
	lastEnd  int // byte offset in src of the end of the last emitted AST node or comment
}

func (p *printer) writeIndent() {
	for range p.indent {
		p.buf.WriteString("    ")
	}
}

func (p *printer) writeLineStart() {
	p.writeIndent()
}

func (p *printer) writeByte(b byte) {
	p.buf.WriteByte(b)
}

func (p *printer) writeString(s string) {
	p.buf.WriteString(s)
}

func (p *printer) newline() {
	p.buf.WriteByte('\n')
}

// hasCommentBetween reports whether any unemitted comment starts before pos.
func (p *printer) hasCommentBetween(start, end int) bool {
	for i := p.cidx; i < len(p.comments); i++ {
		if p.comments[i].start >= end {
			return false
		}
		if p.comments[i].start >= start {
			return true
		}
	}
	return false
}

// emitTrailingComment emits the comments that start on the same source line after an item that ends at endPos, if any.
// Comments from limit on belong to the next item or to whatever encloses the list, even on the same source line.
func (p *printer) emitTrailingComment(endPos, limit int) {
	for p.cidx < len(p.comments) && p.comments[p.cidx].start < limit {
		c := p.comments[p.cidx]
		if c.start < endPos {
			// Already past? Emit inline.
			p.writeByte(' ')
			p.writeString(c.text)
			p.lastEnd = c.end
			p.cidx++
			if c.isLine {
				return
			}
			continue
		}
		if hasNewline(p.src, endPos, c.start) {
			return
		}
		p.writeByte(' ')
		p.writeString(c.text)
		p.lastEnd = c.end
		p.cidx++
		if c.isLine {
			return
		}
		endPos = c.end
	}
}

// nextStart returns the start of the item after items[i], or end if items[i] is the last one.
func nextStart[T any](items []T, i, end int, start func(T) int) int {
	if i+1 < len(items) {
		return start(items[i+1])
	}
	return end
}

// emitCommentsBefore flushes all unemitted comments starting before pos.
// It preserves blank lines between comments and before the upcoming item.
// Returns true if at least one comment was emitted.
func (p *printer) emitCommentsBefore(pos int, allowLeadingBlank bool) bool {
	emitted := false
	for p.cidx < len(p.comments) && p.comments[p.cidx].start < pos {
		c := p.comments[p.cidx]
		if (emitted || allowLeadingBlank) && p.lastEnd > 0 && countNewlines(p.src, p.lastEnd, c.start) >= 2 {
			p.newline()
		}
		p.writeLineStart()
		p.writeString(c.text)
		p.newline()
		p.lastEnd = c.end
		p.cidx++
		emitted = true
	}
	return emitted
}

func (p *printer) formatFile() {
	wroteAny := false
	declStart := func(id ast.DeclID) int { return declStartPos(p.file.Decls[id]) }

	importsEnd := nextStart(p.file.Top, -1, len(p.src), declStart)
	for i, imp := range p.file.Imports {
		emitted := p.emitCommentsBefore(imp.Span.Start, wroteAny)
		if wroteAny && !emitted && countNewlines(p.src, p.lastEnd, imp.Span.Start) >= 2 {
			p.newline()
		} else if emitted && countNewlines(p.src, p.lastEnd, imp.Span.Start) >= 2 {
			p.newline()
		}
		p.writeString("import ")
		p.writeString(strconv.Quote(imp.Path))
		p.emitTrailingComment(imp.Span.End, nextStart(p.file.Imports, i, importsEnd, func(imp ast.ImportDecl) int { return imp.Span.Start }))
		p.newline()
		if imp.Span.End > p.lastEnd {
			p.lastEnd = imp.Span.End
		}
		wroteAny = true
	}

	for i, did := range p.file.Top {
		d := p.file.Decls[did]
		startPos := declStartPos(d)
		if i == 0 && len(p.file.Imports) > 0 {
			// Always separate imports from the first top-level declaration with a blank line.
			p.newline()
			if p.emitCommentsBefore(startPos, false) {
				if countNewlines(p.src, p.lastEnd, startPos) >= 2 {
					p.newline()
				}
			}
		} else if wroteAny {
			// Preserve blank lines between top-level declarations, defaulting to a blank line
			// unless consecutive const (or const assert) or extern decls were intentionally grouped without one.
			emitted := p.emitCommentsBefore(startPos, true)
			if emitted {
				if countNewlines(p.src, p.lastEnd, startPos) >= 2 {
					p.newline()
				}
			} else if i > 0 {
				prev := p.file.Decls[p.file.Top[i-1]]
				sameTightGroup := (isConst(prev) && isConst(d)) ||
					(prev.Kind == ast.DeclExternFn && d.Kind == ast.DeclExternFn)
				if !sameTightGroup || countNewlines(p.src, p.lastEnd, startPos) >= 2 {
					p.newline()
				}
			}
		} else {
			if p.emitCommentsBefore(startPos, false) && countNewlines(p.src, p.lastEnd, startPos) >= 2 {
				p.newline()
			}
		}

		p.formatDecl(d)
		p.emitTrailingComment(d.Span.End, nextStart(p.file.Top, i, len(p.src), declStart))
		p.newline()
		if d.Span.End > p.lastEnd {
			p.lastEnd = d.Span.End
		}
		wroteAny = true
	}

	// Trailing comments at end of file.
	p.emitCommentsBefore(len(p.src)+1, wroteAny)
}

// isConst reports whether d is a constant or a compile-time assertion, which can stand together without blank lines.
func isConst(d ast.Decl) bool { return d.Kind == ast.DeclConst || d.Kind == ast.DeclConstAssert }

func declStartPos(d ast.Decl) int {
	pos := d.Span.Start
	if len(d.Attrs) > 0 && d.Attrs[0].Span.Start < pos {
		pos = d.Attrs[0].Span.Start
	}
	return pos
}

// formatAttrs writes the attributes of a declaration that starts at declStart.
func (p *printer) formatAttrs(attrs []ast.Attr, declStart int) {
	for i, a := range attrs {
		p.writeLineStart()
		p.formatAttr(a)
		p.emitTrailingComment(a.Span.End, nextStart(attrs, i, declStart, func(a ast.Attr) int { return a.Span.Start }))
		p.newline()
		if a.Span.End > p.lastEnd {
			p.lastEnd = a.Span.End
		}
	}
}

func (p *printer) formatAttr(a ast.Attr) {
	p.writeByte('@')
	p.writeString(a.Name)
	if a.Text != "" {
		p.writeByte('(')
		p.writeString(strconv.Quote(a.Text))
		p.writeByte(')')
	} else if len(a.Args) > 0 {
		p.writeByte('(')
		p.writeString(strings.Join(a.Args, ", "))
		p.writeByte(')')
	}
}

func (p *printer) formatTypeParams(tps []ast.TypeParam) {
	if len(tps) == 0 {
		return
	}
	p.writeByte('<')
	for i, tp := range tps {
		if i > 0 {
			p.writeString(", ")
		}
		if tp.Linear {
			p.writeString("@linear ")
		}
		p.writeString(tp.Name)
		bounds := tp.Bounds()
		if len(bounds) > 0 {
			p.writeString(": ")
			p.writeString(strings.Join(bounds, " + "))
		}
	}
	p.writeByte('>')
}

func (p *printer) formatTypeArgs(args []ast.TypeID) {
	if len(args) == 0 {
		return
	}
	p.writeByte('<')
	for i, a := range args {
		if i > 0 {
			p.writeString(", ")
		}
		p.formatType(a)
	}
	p.writeByte('>')
}

func (p *printer) formatDecl(d ast.Decl) {
	p.formatAttrs(d.Attrs, d.Span.Start)
	p.writeLineStart()
	p.formatDeclInline(d)
}

// formatDeclInline writes d where the line already is, without its attributes.
func (p *printer) formatDeclInline(d ast.Decl) {
	if d.Pub {
		p.writeString("pub ")
	}
	switch d.Kind {
	case ast.DeclConst:
		p.writeString("const ")
		p.writeString(d.Name)
		if d.Type != ast.NoType {
			p.writeString(": ")
			p.formatType(d.Type)
		}
		p.writeString(" = ")
		p.formatExpr(d.Value, 0)

	case ast.DeclConstAssert:
		p.writeString("const assert(")
		args := []ast.ExprID{d.Value}
		if d.Message != ast.NoExpr {
			args = append(args, d.Message)
		}
		last := p.file.Exprs[args[len(args)-1]]
		multiLine := hasNewline(p.src, d.Span.Start, last.Span.Start) || p.hasCommentBetween(d.Span.Start, d.Span.End)
		p.formatArgs(ast.Expr{Args: args}, d.Span.End, multiLine)
		p.writeByte(')')

	case ast.DeclStruct:
		p.writeString("struct ")
		p.writeString(d.Name)
		p.formatTypeParams(d.TypeParams)
		p.writeByte(' ')
		p.formatStructBody(d)

	case ast.DeclEnum:
		p.writeString("enum ")
		p.writeString(d.Name)
		p.formatTypeParams(d.TypeParams)
		p.writeByte(' ')
		p.formatEnumBody(d)

	case ast.DeclTrait:
		p.writeString("trait ")
		p.writeString(d.Name)
		p.writeByte(' ')
		p.formatMethodBlock(d.Methods, d.Span)

	case ast.DeclImpl:
		if d.Unsafe {
			p.writeString("unsafe ")
		}
		p.writeString("impl")
		p.formatTypeParams(d.TypeParams)
		p.writeByte(' ')
		if d.TraitName != "" {
			p.writeString(d.TraitName)
			p.writeString(" for ")
		}
		p.writeString(d.Name)
		p.formatTypeArgs(d.TargetArgs)
		p.writeByte(' ')
		p.formatMethodBlock(d.Methods, d.Span)

	case ast.DeclExternFn:
		p.writeString("extern ")
		if d.ABI != "" {
			p.writeString(strconv.Quote(d.ABI))
			p.writeByte(' ')
		}
		p.writeString("fn ")
		p.writeString(d.Name)
		p.formatParams(d.Params)
		if d.ReturnType != ast.NoType {
			p.writeString(" -> ")
			p.formatType(d.ReturnType)
		}

	case ast.DeclFn:
		if d.Unsafe {
			p.writeString("unsafe ")
		}
		if d.Borrow {
			p.writeString("borrow ")
			if d.Name == "borrow[]" && len(d.Params) == 2 {
				p.writeByte('[')
				p.writeString(d.Params[1].Name)
				p.writeString(": ")
				p.formatType(d.Params[1].Type)
				p.writeString("](")
				p.formatParam(d.Params[0])
				p.writeByte(')')
			} else {
				p.writeString(d.Name)
				p.formatTypeParams(d.TypeParams)
				p.formatParams(d.Params)
			}
		} else {
			p.writeString("fn ")
			p.writeString(d.Name)
			p.formatTypeParams(d.TypeParams)
			p.formatParams(d.Params)
		}
		if d.ReturnType != ast.NoType {
			p.writeString(" -> ")
			p.formatType(d.ReturnType)
		}
		if d.Body != ast.NoStmt {
			p.writeByte(' ')
			p.formatBlock(p.file.Stmts[d.Body])
		}
	}
}

func (p *printer) formatStructBody(d ast.Decl) {
	if len(d.Fields) == 0 && !p.hasCommentBetween(d.Span.Start, d.Span.End) {
		p.writeString("{}")
		return
	}
	singleLine := !hasNewline(p.src, d.Span.Start, d.Span.End) && !p.hasCommentBetween(d.Span.Start, d.Span.End)
	if singleLine {
		p.writeString("{ ")
		for i, f := range d.Fields {
			if i > 0 {
				p.writeString(", ")
			}
			p.formatFieldDecl(f)
		}
		p.writeString(" }")
		return
	}
	p.writeString("{\n")
	p.indent++
	for i, f := range d.Fields {
		emitted := p.emitCommentsBefore(f.Span.Start, i > 0)
		if i > 0 && !emitted && countNewlines(p.src, p.lastEnd, f.Span.Start) >= 2 {
			p.newline()
		} else if emitted && countNewlines(p.src, p.lastEnd, f.Span.Start) >= 2 {
			p.newline()
		}
		p.writeLineStart()
		p.formatFieldDecl(f)
		p.writeByte(',')
		p.emitTrailingComment(f.Span.End, nextStart(d.Fields, i, d.Span.End, func(f ast.FieldDecl) int { return f.Span.Start }))
		p.newline()
		if f.Span.End > p.lastEnd {
			p.lastEnd = f.Span.End
		}
	}
	p.emitCommentsBefore(d.Span.End, len(d.Fields) > 0)
	p.indent--
	p.writeLineStart()
	p.writeByte('}')
}

func (p *printer) formatFieldDecl(f ast.FieldDecl) {
	if f.Pub {
		p.writeString("pub ")
	}
	p.writeString(f.Name)
	p.writeString(": ")
	p.formatType(f.Type)
	if f.Default != ast.NoExpr {
		p.writeString(" = ")
		p.formatExpr(f.Default, 0)
	}
}

func (p *printer) formatEnumBody(d ast.Decl) {
	if len(d.Variants) == 0 && !p.hasCommentBetween(d.Span.Start, d.Span.End) {
		p.writeString("{}")
		return
	}
	singleLine := !hasNewline(p.src, d.Span.Start, d.Span.End) && !p.hasCommentBetween(d.Span.Start, d.Span.End)
	if singleLine {
		p.writeString("{ ")
		for i, v := range d.Variants {
			if i > 0 {
				p.writeString(", ")
			}
			p.formatVariantDecl(v)
		}
		p.writeString(" }")
		return
	}
	p.writeString("{\n")
	p.indent++
	for i, v := range d.Variants {
		emitted := p.emitCommentsBefore(v.Span.Start, i > 0)
		if i > 0 && !emitted && countNewlines(p.src, p.lastEnd, v.Span.Start) >= 2 {
			p.newline()
		} else if emitted && countNewlines(p.src, p.lastEnd, v.Span.Start) >= 2 {
			p.newline()
		}
		p.writeLineStart()
		p.formatVariantDecl(v)
		p.writeByte(',')
		p.emitTrailingComment(v.Span.End, nextStart(d.Variants, i, d.Span.End, func(v ast.VariantDecl) int { return v.Span.Start }))
		p.newline()
		if v.Span.End > p.lastEnd {
			p.lastEnd = v.Span.End
		}
	}
	p.emitCommentsBefore(d.Span.End, len(d.Variants) > 0)
	p.indent--
	p.writeLineStart()
	p.writeByte('}')
}

func (p *printer) formatVariantDecl(v ast.VariantDecl) {
	p.writeString(v.Name)
	if v.Payload != ast.NoType {
		p.writeByte('(')
		p.formatType(v.Payload)
		p.writeByte(')')
	}
}

func (p *printer) formatMethodBlock(methods []ast.DeclID, span diag.Span) {
	if len(methods) == 0 && !p.hasCommentBetween(span.Start, span.End) {
		p.writeString("{}")
		return
	}
	singleLine := len(methods) == 1 && !hasNewline(p.src, span.Start, span.End) && !p.hasCommentBetween(span.Start, span.End)
	if singleLine {
		p.writeString("{ ")
		m := p.file.Decls[methods[0]]
		p.formatMethodInline(m)
		p.writeString(" }")
		return
	}
	p.writeString("{\n")
	p.indent++
	for i, mid := range methods {
		m := p.file.Decls[mid]
		startPos := declStartPos(m)
		emitted := p.emitCommentsBefore(startPos, i > 0)
		if i > 0 && !emitted && countNewlines(p.src, p.lastEnd, startPos) >= 2 {
			p.newline()
		} else if emitted && countNewlines(p.src, p.lastEnd, startPos) >= 2 {
			p.newline()
		}
		p.formatDecl(m)
		p.emitTrailingComment(m.Span.End, nextStart(methods, i, span.End, func(id ast.DeclID) int { return declStartPos(p.file.Decls[id]) }))
		p.newline()
		if m.Span.End > p.lastEnd {
			p.lastEnd = m.Span.End
		}
	}
	p.emitCommentsBefore(span.End, len(methods) > 0)
	p.indent--
	p.writeLineStart()
	p.writeByte('}')
}

func (p *printer) formatMethodInline(d ast.Decl) {
	if d.Pub {
		p.writeString("pub ")
	}
	if d.Unsafe {
		p.writeString("unsafe ")
	}
	if d.Borrow {
		p.writeString("borrow ")
		if d.Name == "borrow[]" && len(d.Params) == 2 {
			p.writeByte('[')
			p.writeString(d.Params[1].Name)
			p.writeString(": ")
			p.formatType(d.Params[1].Type)
			p.writeString("](")
			p.formatParam(d.Params[0])
			p.writeByte(')')
		} else {
			p.writeString(d.Name)
			p.formatTypeParams(d.TypeParams)
			p.formatParams(d.Params)
		}
	} else {
		p.writeString("fn ")
		p.writeString(d.Name)
		p.formatTypeParams(d.TypeParams)
		p.formatParams(d.Params)
	}
	if d.ReturnType != ast.NoType {
		p.writeString(" -> ")
		p.formatType(d.ReturnType)
	}
	if d.Body != ast.NoStmt {
		p.writeByte(' ')
		p.formatBlock(p.file.Stmts[d.Body])
	}
}

func (p *printer) formatParams(params []ast.Param) {
	p.writeByte('(')
	for i, param := range params {
		if i > 0 {
			p.writeString(", ")
		}
		p.formatParam(param)
	}
	p.writeByte(')')
}

func (p *printer) formatParam(param ast.Param) {
	if param.Mode != ast.ModeLet {
		p.writeString(param.Mode.String())
		p.writeByte(' ')
	}
	if param.IsSelf {
		p.writeString("self")
		return
	}
	p.writeString(param.Name)
	p.writeString(": ")
	p.formatType(param.Type)
}

func (p *printer) formatType(tid ast.TypeID) {
	if tid == ast.NoType {
		return
	}
	t := p.file.Types[tid]
	switch t.Kind {
	case ast.TypeNamed:
		if t.Pkg != "" {
			p.writeString(t.Pkg)
			p.writeByte('.')
		}
		p.writeString(t.Name)
		p.formatTypeArgs(t.Args)
	case ast.TypeArray:
		p.writeByte('[')
		p.formatType(t.Args[0])
		p.writeString("; ")
		p.formatHeaderExpr(t.LenExpr) // the parser takes no bare struct literal here either
		p.writeByte(']')
	case ast.TypeFn:
		if t.Sendable {
			p.writeString("@sendable ")
		}
		if t.Linear {
			p.writeString("@linear ")
		}
		if t.Invoke != ast.ModeLet {
			p.writeString(t.Invoke.String())
			p.writeByte(' ')
		}
		p.writeString("fn(")
		p.formatFnTypeParams(t)
		p.writeByte(')')
		if t.ReturnType != ast.NoType {
			p.writeString(" -> ")
			p.formatType(t.ReturnType)
		}
	case ast.TypeCFn:
		p.writeString(`extern "C" fn(`)
		p.formatFnTypeParams(t)
		p.writeByte(')')
		if t.ReturnType != ast.NoType {
			p.writeString(" -> ")
			p.formatType(t.ReturnType)
		}
	}
}

func (p *printer) formatFnTypeParams(t ast.TypeExpr) {
	for i, a := range t.Args {
		if i > 0 {
			p.writeString(", ")
		}
		mode := ast.ModeLet
		if i < len(t.ParamModes) {
			mode = t.ParamModes[i]
		}
		if mode != ast.ModeLet {
			p.writeString(mode.String())
			p.writeByte(' ')
		}
		argType := p.file.Types[a]
		// Parenthesize an inner callable type with an explicit invoke mode so it is not
		// parsed as the enclosing parameter's mode (e.g. `fn((inout fn()))` or `fn(sink (sink fn()))`).
		needParen := argType.Kind == ast.TypeFn && !argType.Sendable && !argType.Linear && argType.Invoke != ast.ModeLet
		if needParen {
			p.writeByte('(')
		}
		p.formatType(a)
		if needParen {
			p.writeByte(')')
		}
	}
}
