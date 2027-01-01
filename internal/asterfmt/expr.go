package asterfmt

import (
	"fmt"
	"strconv"

	"aster-lang/internal/ast"
	"aster-lang/internal/diag"
	"aster-lang/internal/lexer"
)

func (p *printer) formatBlock(s ast.Stmt) {
	if s.Unsafe {
		p.writeString("unsafe ")
	}
	stmts := p.file.BlockStmts(s)
	if len(stmts) == 0 && !p.hasCommentBetween(s.Span.Start, s.Span.End) {
		p.writeString("{}")
		return
	}
	singleLine := len(stmts) == 1 && !p.needsLines(p.file.Stmts[stmts[0]]) && !hasNewline(p.src, s.Span.Start, s.Span.End) && !p.hasCommentBetween(s.Span.Start, s.Span.End)
	if singleLine {
		p.writeString("{ ")
		p.formatStmtInline(p.file.Stmts[stmts[0]])
		p.writeString(" }")
		return
	}
	p.writeString("{\n")
	p.indent++
	for i, sid := range stmts {
		st := p.file.Stmts[sid]
		emitted := p.emitCommentsBefore(st.Span.Start, i > 0)
		if i > 0 && !emitted && countNewlines(p.src, p.lastEnd, st.Span.Start) >= 2 {
			p.newline()
		} else if emitted && countNewlines(p.src, p.lastEnd, st.Span.Start) >= 2 {
			p.newline()
		}
		if st.Kind == ast.StmtDecl {
			p.formatDecl(p.file.Decls[st.Decl])
		} else {
			p.writeLineStart()
			p.formatStmtInline(st)
		}
		end := st.WrittenEnd()
		p.emitTrailingComment(end, nextStart(stmts, i, s.Span.End, func(id ast.StmtID) int { return p.file.Stmts[id].Span.Start }))
		p.newline()
		if end > p.lastEnd {
			p.lastEnd = end
		}
	}
	p.emitCommentsBefore(s.Span.End, len(stmts) > 0)
	p.indent--
	p.writeLineStart()
	p.writeByte('}')
}

// needsLines reports whether s is a local function or type, which never shares a line with the braces around it.
func (p *printer) needsLines(s ast.Stmt) bool {
	return s.Kind == ast.StmtDecl && p.file.Decls[s.Decl].Kind != ast.DeclConstAssert
}

func (p *printer) formatStmtInline(s ast.Stmt) {
	switch s.Kind {
	case ast.StmtDecl: // as the only statement of a block on one line, or the body of a match arm
		d := p.file.Decls[s.Decl]
		for _, a := range d.Attrs {
			p.formatAttr(a)
			p.writeByte(' ')
		}
		p.formatDeclInline(d)
	case ast.StmtBlock:
		p.formatBlock(s)
	case ast.StmtLet:
		if s.Name != "_" { // else it is `_ = x`
			p.writeString("let ")
		}
		p.writeString(s.Name)
		if s.Type != ast.NoType {
			p.writeString(": ")
			p.formatType(s.Type)
		}
		p.writeString(" = ")
		p.formatExpr(s.Expr, 0)
	case ast.StmtUnpack:
		p.writeString("let ")
		p.formatUnpack(s)
		p.writeString(" = ")
		if s.Sink {
			p.writeString("sink ")
		}
		p.formatExpr(s.Expr, 0)
	case ast.StmtVar:
		p.writeString("var ")
		p.writeString(s.Name)
		if s.Type != ast.NoType {
			p.writeString(": ")
			p.formatType(s.Type)
		}
		p.writeString(" = ")
		p.formatExpr(s.Expr, 0)
	case ast.StmtConst:
		p.writeString("const ")
		p.writeString(s.Name)
		if s.Type != ast.NoType {
			p.writeString(": ")
			p.formatType(s.Type)
		}
		p.writeString(" = ")
		p.formatExpr(s.Expr, 0)
	case ast.StmtAssign:
		p.formatExpr(s.Target, 0)
		p.writeByte(' ')
		p.writeString(assignOpString(s.Op))
		p.writeByte(' ')
		p.formatExpr(s.Expr, 0)
	case ast.StmtReturn:
		p.writeString("return")
		if s.Expr != ast.NoExpr {
			p.writeByte(' ')
			p.formatExpr(s.Expr, 0)
		}
	case ast.StmtBreak:
		p.writeString("break")
	case ast.StmtContinue:
		p.writeString("continue")
	case ast.StmtExpr:
		p.formatExpr(s.Expr, 0)
	case ast.StmtIf:
		p.writeString("if ")
		p.formatHeaderExpr(s.Expr)
		p.writeByte(' ')
		p.formatBlock(p.file.Stmts[s.Body])
		if s.ElseBody != ast.NoStmt {
			p.writeString(" else ")
			eb := p.file.Stmts[s.ElseBody]
			if eb.Kind == ast.StmtIf {
				p.formatStmtInline(eb)
			} else {
				p.formatBlock(eb)
			}
		}
	case ast.StmtWhile:
		p.writeString("while ")
		p.formatHeaderExpr(s.Expr)
		p.writeByte(' ')
		p.formatBlock(p.file.Stmts[s.Body])
	case ast.StmtFor:
		p.writeString("for ")
		p.writeString(s.Name)
		p.writeString(" in ")
		p.formatHeaderExpr(s.Expr)
		p.writeByte(' ')
		p.formatBlock(p.file.Stmts[s.Body])
	case ast.StmtMatch:
		if s.LetElse {
			p.writeString("let ")
			p.formatPattern(s.Arms[0].Patterns[0])
			p.writeString(" = ")
			if s.Sink {
				p.writeString("sink ")
			}
			p.formatExpr(s.Expr, 0)
			p.writeString(" else ")
			p.formatBlock(p.file.Stmts[s.Arms[1].Body])
			return
		}
		p.writeString("match ")
		if s.Sink {
			p.writeString("sink ")
		}
		p.formatHeaderExpr(s.Expr)
		p.writeString(" {\n")
		p.indent++
		for i, arm := range s.Arms {
			emitted := p.emitCommentsBefore(arm.Span.Start, i > 0)
			if i > 0 && !emitted && countNewlines(p.src, p.lastEnd, arm.Span.Start) >= 2 {
				p.newline()
			} else if emitted && countNewlines(p.src, p.lastEnd, arm.Span.Start) >= 2 {
				p.newline()
			}
			p.writeLineStart()
			for j, pat := range arm.Patterns {
				if j > 0 {
					p.writeString(" | ")
				}
				p.formatPattern(pat)
			}
			p.writeString(" => ")
			p.formatStmtInline(p.file.Stmts[arm.Body])
			p.emitTrailingComment(arm.Span.End, nextStart(s.Arms, i, s.Span.End, func(arm ast.MatchArm) int { return arm.Span.Start }))
			p.newline()
			if arm.Span.End > p.lastEnd {
				p.lastEnd = arm.Span.End
			}
		}
		p.emitCommentsBefore(s.Span.End, len(s.Arms) > 0)
		p.indent--
		p.writeLineStart()
		p.writeByte('}')
	}
}

// formatUnpack writes what a let takes a value apart into, on one line unless it holds a comment or was split.
func (p *printer) formatUnpack(s ast.Stmt) {
	u := s.Unpack
	for _, q := range u.Qualifier {
		p.writeString(q)
		p.writeByte('.')
	}
	open, closing, pad := "[", "]", ""
	if !u.Array {
		p.writeString(u.Name)
		open, closing, pad = " {", "}", " "
	}
	p.writeString(open)
	multiLine := p.hasCommentBetween(u.Span.Start, u.Span.End)
	if n := len(u.Parts); n > 0 {
		multiLine = multiLine || hasNewline(p.src, u.Span.Start, u.Parts[n-1].Span.Start)
	} else {
		pad = ""
	}
	if multiLine {
		p.newline()
		p.indent++
	} else {
		p.writeString(pad)
	}
	for i, part := range u.Parts {
		if multiLine {
			p.emitCommentsBefore(part.Span.Start, i > 0)
			p.writeLineStart()
		} else if i > 0 {
			p.writeString(", ")
		}
		if part.Field != "" && part.Field != part.Name {
			p.writeString(part.Field)
			p.writeString(": ")
		}
		p.writeString(part.Name)
		if multiLine {
			p.writeByte(',')
			p.emitTrailingComment(part.Span.End, nextStart(u.Parts, i, u.Span.End, func(part ast.UnpackPart) int { return part.Span.Start }))
			p.newline()
			p.lastEnd = max(p.lastEnd, part.Span.End)
		}
	}
	if multiLine {
		p.emitCommentsBefore(u.Span.End, len(u.Parts) > 0)
		p.indent--
		p.writeLineStart()
	} else {
		p.writeString(pad)
	}
	p.writeString(closing)
}

func (p *printer) formatPattern(pat ast.Pattern) {
	switch pat.Kind {
	case ast.PatWildcard:
		p.writeByte('_')
	case ast.PatInt:
		if raw := p.rawSpan(pat.Span); raw != "" {
			p.writeString(raw)
		} else {
			p.writeString(pat.Name)
		}
	case ast.PatBool:
		if pat.BoolVal {
			p.writeString("true")
		} else {
			p.writeString("false")
		}
	case ast.PatStr:
		if raw := p.rawSpan(pat.Span); raw != "" {
			p.writeString(raw)
		} else {
			p.writeString(strconv.Quote(pat.Name))
		}
	case ast.PatVariant:
		for _, q := range pat.Qualifier {
			p.writeString(q)
			p.writeByte('.')
		}
		p.writeString(pat.Name)
		if pat.Binding != "" {
			p.writeByte('(')
			p.writeString(pat.Binding)
			p.writeByte(')')
		}
	}
}

func (p *printer) rawSpan(sp diag.Span) string {
	if sp.Start >= 0 && sp.End > sp.Start && sp.End <= len(p.src) {
		return string(p.src[sp.Start:sp.End])
	}
	return ""
}

func exprPrec(e ast.Expr) int {
	switch e.Kind {
	case ast.ExprRange:
		return 1
	case ast.ExprBinary:
		switch e.Op {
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
		}
	case ast.ExprCast:
		return 8
	case ast.ExprUnary:
		return 9
	case ast.ExprLambda:
		return 0
	}
	return 10
}

// The parser reserves braces for the statement body in an unparenthesized header.
func (p *printer) formatHeaderExpr(eid ast.ExprID) {
	prev := p.inHeader
	p.inHeader = true
	p.formatExpr(eid, 0)
	p.inHeader = prev
}

func (p *printer) formatExpr(eid ast.ExprID, parentPrec int) {
	if eid == ast.NoExpr {
		return
	}
	e := p.file.Exprs[eid]
	prec := exprPrec(e)
	needParen := (parentPrec > 0 && prec < parentPrec) || (p.inHeader && e.Kind == ast.ExprStructLit)
	inHeader := p.inHeader
	if needParen {
		p.writeByte('(')
		p.inHeader = false
	}
	switch e.Kind {
	case ast.ExprIntLit, ast.ExprFloatLit, ast.ExprStrLit:
		if raw := p.rawSpan(e.Span); raw != "" {
			p.writeString(raw)
		} else if e.Kind == ast.ExprStrLit {
			p.writeString(strconv.Quote(e.Text))
		} else {
			p.writeString(e.Text)
		}
	case ast.ExprBoolLit:
		if e.BoolVal {
			p.writeString("true")
		} else {
			p.writeString("false")
		}
	case ast.ExprIdent:
		p.writeString(e.Text)
		p.formatTypeArgs(e.TypeArgs)
	case ast.ExprUnary:
		p.writeString(opString(e.Op))
		// Avoid `--x` becoming ambiguous or weird spacing; parens if operand is unary of same op.
		child := p.file.Exprs[e.LHS]
		if child.Kind == ast.ExprUnary && child.Op == e.Op {
			p.writeByte('(')
			p.formatExpr(e.LHS, 0)
			p.writeByte(')')
		} else {
			p.formatExpr(e.LHS, prec)
		}
	case ast.ExprBinary:
		p.formatExpr(e.LHS, prec)
		p.writeByte(' ')
		p.writeString(opString(e.Op))
		p.writeByte(' ')
		// Right-hand side needs parens if it has equal precedence (left-associative).
		p.formatExpr(e.RHS, prec+1)
	case ast.ExprRange:
		p.formatExpr(e.LHS, prec+1)
		p.writeString("..")
		p.formatExpr(e.RHS, prec+1)
	case ast.ExprCast:
		p.formatExpr(e.LHS, prec)
		p.writeString(" as ")
		p.formatType(e.CastType)
	case ast.ExprTry:
		p.formatExpr(e.LHS, 10)
		p.writeByte('?')
	case ast.ExprField:
		p.formatExpr(e.LHS, 10)
		p.writeByte('.')
		p.writeString(e.Text)
		p.formatTypeArgs(e.TypeArgs)
	case ast.ExprIndex:
		p.formatExpr(e.LHS, 10)
		p.writeByte('[')
		p.formatExpr(e.RHS, 0)
		p.writeByte(']')
	case ast.ExprCall:
		p.formatExpr(e.LHS, 10)
		p.writeByte('(')
		p.inHeader = false
		p.formatArgs(e, e.Span.End, p.hasCommentBetween(p.file.Exprs[e.LHS].Span.End, e.Span.End))
		p.writeByte(')')
	case ast.ExprSliceLit:
		p.formatSliceLit(e)
	case ast.ExprArrayRepeat:
		p.writeByte('[')
		p.formatExpr(e.LHS, 0)
		p.writeString("; ")
		p.formatExpr(e.RHS, 0)
		p.writeByte(']')
	case ast.ExprStructLit:
		p.formatStructLit(e)
	case ast.ExprLambda:
		p.formatLambda(e)
	}
	if needParen {
		p.writeByte(')')
	}
	p.inHeader = inHeader
}

func (p *printer) formatSliceLit(e ast.Expr) {
	multiLine := p.hasCommentBetween(e.Span.Start, e.Span.End)
	if len(e.Args) > 1 {
		first, last := e.Args[0], e.Args[len(e.Args)-1]
		multiLine = multiLine || hasNewline(p.src, p.file.Exprs[first].Span.Start, p.file.Exprs[last].Span.Start)
	}
	p.writeByte('[')
	p.formatArgs(e, e.Span.End, multiLine)
	p.writeByte(']')
}

// formatArgs writes the arguments of a call, or the elements of a slice literal, which ends at end.
func (p *printer) formatArgs(e ast.Expr, end int, multiLine bool) {
	starts := make([]int, len(e.Args))
	for i, a := range e.Args {
		starts[i] = p.file.Exprs[a].Span.Start
		if name := e.ArgName(i); name.Name != "" {
			starts[i] = name.Span.Start
		}
	}
	if multiLine {
		p.newline()
		p.indent++
	}
	for i, a := range e.Args {
		ae := p.file.Exprs[a]
		if multiLine {
			p.emitCommentsBefore(starts[i], i > 0)
			p.writeLineStart()
		} else if i > 0 {
			p.writeString(", ")
		}
		if name := e.ArgName(i); name.Name != "" {
			p.writeString(name.Name)
			p.writeString(": ")
		}
		if i < len(e.ArgModes) && e.ArgModes[i] != ast.ModeLet {
			p.writeString(e.ArgModes[i].String())
			p.writeByte(' ')
		}
		p.formatExpr(a, 0)
		if !multiLine {
			continue
		}
		p.writeByte(',')
		p.emitTrailingComment(ae.Span.End, nextStart(starts, i, end, func(start int) int { return start }))
		p.newline()
		if ae.Span.End > p.lastEnd {
			p.lastEnd = ae.Span.End
		}
	}
	if multiLine {
		p.emitCommentsBefore(end, len(e.Args) > 0)
		p.indent--
		p.writeLineStart()
	}
}

func (p *printer) formatStructLit(e ast.Expr) {
	if e.Pkg != "" {
		p.writeString(e.Pkg)
		p.writeByte('.')
	}
	p.writeString(e.Text)
	p.formatTypeArgs(e.TypeArgs)
	p.writeByte(' ')
	if len(e.Fields) == 0 && !p.hasCommentBetween(e.Span.Start, e.Span.End) {
		p.writeString("{}")
		return
	}
	singleLine := !hasNewline(p.src, e.Span.Start, e.Span.End) && !p.hasCommentBetween(e.Span.Start, e.Span.End)
	if singleLine {
		p.writeString("{ ")
		for i, f := range e.Fields {
			if i > 0 {
				p.writeString(", ")
			}
			p.writeString(f.Name)
			p.writeString(": ")
			p.formatExpr(f.Expr, 0)
		}
		p.writeString(" }")
		return
	}
	p.writeString("{\n")
	p.indent++
	for i, f := range e.Fields {
		p.emitCommentsBefore(f.Span.Start, i > 0)
		p.writeLineStart()
		p.writeString(f.Name)
		p.writeString(": ")
		p.formatExpr(f.Expr, 0)
		p.writeByte(',')
		p.emitTrailingComment(f.Span.End, nextStart(e.Fields, i, e.Span.End, func(f ast.FieldInit) int { return f.Span.Start }))
		p.newline()
		if f.Span.End > p.lastEnd {
			p.lastEnd = f.Span.End
		}
	}
	p.emitCommentsBefore(e.Span.End, len(e.Fields) > 0)
	p.indent--
	p.writeLineStart()
	p.writeByte('}')
}

func (p *printer) formatLambda(e ast.Expr) {
	if len(e.Captures) > 0 {
		p.writeByte('[')
		for i, cap := range e.Captures {
			if i > 0 {
				p.writeString(", ")
			}
			if cap.Sink {
				p.writeString("sink ")
			}
			p.writeString(cap.Name)
		}
		p.writeString("] ")
	}
	p.writeByte('|')
	for i, lp := range e.LParams {
		if i > 0 {
			p.writeString(", ")
		}
		p.writeString(lp.Name)
		if lp.Type != ast.NoType {
			p.writeString(": ")
			p.formatType(lp.Type)
		}
	}
	p.writeString("| ")
	if e.IsBlock {
		p.formatBlock(p.file.Stmts[e.Body])
	} else {
		p.formatExpr(e.RHS, 0)
	}
}

func opString(k lexer.Kind) string {
	switch k {
	case lexer.Plus:
		return "+"
	case lexer.Minus:
		return "-"
	case lexer.Star:
		return "*"
	case lexer.Slash:
		return "/"
	case lexer.Percent:
		return "%"
	case lexer.Eq:
		return "=="
	case lexer.NotEq:
		return "!="
	case lexer.Lt:
		return "<"
	case lexer.LtEq:
		return "<="
	case lexer.Gt:
		return ">"
	case lexer.GtEq:
		return ">="
	case lexer.AndAnd:
		return "&&"
	case lexer.OrOr:
		return "||"
	case lexer.Pipe:
		return "|"
	case lexer.Amp:
		return "&"
	case lexer.Caret:
		return "^"
	case lexer.Shl:
		return "<<"
	case lexer.Shr:
		return ">>"
	case lexer.Bang:
		return "!"
	default:
		return fmt.Sprintf("/*op:%v*/", k)
	}
}

func assignOpString(k lexer.Kind) string {
	switch k {
	case lexer.Assign:
		return "="
	case lexer.PlusEq:
		return "+="
	case lexer.MinusEq:
		return "-="
	case lexer.StarEq:
		return "*="
	case lexer.SlashEq:
		return "/="
	case lexer.PercentEq:
		return "%="
	case lexer.AmpEq:
		return "&="
	case lexer.PipeEq:
		return "|="
	case lexer.CaretEq:
		return "^="
	case lexer.ShlEq:
		return "<<="
	case lexer.ShrEq:
		return ">>="
	default:
		return "="
	}
}
