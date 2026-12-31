// Package lexer tokenizes Aster source files into tokens and source spans.
package lexer

import (
	"strconv"
	"strings"
	"unicode/utf8"

	"aster-lang/internal/diag"
)

type Lexer struct {
	fileID int
	src    []byte
	pos    int
	diags  *diag.Bag

	importsOnly bool // see ScanImports
}

func Scan(f *diag.File, diags *diag.Bag) []Token {
	l := &Lexer{
		fileID: f.ID,
		src:    f.Src,
		diags:  diags,
	}
	return l.scanAll()
}

// ScanImports scans the imports a file starts with, and no further than the first token after them. Every build reads
// the imports of every package, changed or not, so this keeps a build with nothing to do from scanning all the code.
func ScanImports(f *diag.File) []Token {
	l := &Lexer{
		fileID:      f.ID,
		src:         f.Src,
		diags:       &diag.Bag{}, // the build reports errors when it scans the file as a whole
		importsOnly: true,
	}
	return l.scanAll()
}

func (l *Lexer) scanAll() []Token {
	var toks []Token
	lastKind := Illegal
	done := false

	emit := func(k Kind, text string, start, end int) {
		toks = append(toks, Token{
			Kind: k,
			Text: text,
			Span: diag.Span{File: l.fileID, Start: start, End: end},
		})
		lastKind = k
		done = l.importsOnly && k != KwImport && k != StrLit && k != Semi
	}

	for l.pos < len(l.src) && !done {
		ch := l.src[l.pos]

		// Horizontal whitespace
		if ch == ' ' || ch == '\t' || ch == '\r' {
			l.pos++
			continue
		}

		// Newline -> Go-style automatic statement termination
		if ch == '\n' {
			start := l.pos
			l.pos++
			if lastKind.CanEndStmt() {
				emit(Semi, "\n", start, l.pos)
			}
			continue
		}

		// Comments
		if ch == '/' && l.peek(1) == '/' {
			l.pos += 2
			for l.pos < len(l.src) && l.src[l.pos] != '\n' {
				l.pos++
			}
			continue
		}
		if ch == '/' && l.peek(1) == '*' {
			l.skipBlockComment()
			continue
		}

		start := l.pos

		// Identifiers & keywords
		if isIdentStart(ch) {
			l.pos++
			for l.pos < len(l.src) && isIdentCont(l.src[l.pos]) {
				l.pos++
			}
			text := string(l.src[start:l.pos])
			emit(LookupKeyword(text), text, start, l.pos)
			continue
		}

		// Number literals
		if isDigit(ch) {
			kind, text := l.scanNumber()
			emit(kind, text, start, l.pos)
			continue
		}

		// Character literals: a number, written as the character with that code
		if ch == '\'' {
			if end, ok := l.lifetimeEnd(toks); ok {
				l.pos = end
				emit(Lifetime, string(l.src[start:end]), start, end)
				continue
			}
			emit(IntLit, strconv.Itoa(int(l.scanChar())), start, l.pos)
			continue
		}

		// String literals
		if ch == '"' {
			val, ok := l.scanString()
			if ok {
				emit(StrLit, val, start, l.pos)
			} else {
				emit(Illegal, "", start, l.pos)
			}
			continue
		}

		if l.atIncDec(toks) {
			l.pos += 2
			emit(IncDec, string(l.src[start:l.pos]), start, l.pos)
			continue
		}

		// Operators & delimiters
		l.pos++
		switch ch {
		case '+':
			if l.match('=') {
				emit(PlusEq, "+=", start, l.pos)
			} else {
				emit(Plus, "+", start, l.pos)
			}
		case '-':
			if l.match('>') {
				emit(Arrow, "->", start, l.pos)
			} else if l.match('=') {
				emit(MinusEq, "-=", start, l.pos)
			} else {
				emit(Minus, "-", start, l.pos)
			}
		case '*':
			if l.match('=') {
				emit(StarEq, "*=", start, l.pos)
			} else {
				emit(Star, "*", start, l.pos)
			}
		case '/':
			if l.match('=') {
				emit(SlashEq, "/=", start, l.pos)
			} else {
				emit(Slash, "/", start, l.pos)
			}
		case '%':
			if l.match('=') {
				emit(PercentEq, "%=", start, l.pos)
			} else {
				emit(Percent, "%", start, l.pos)
			}
		case '=':
			if l.match('=') {
				emit(Eq, "==", start, l.pos)
			} else if l.match('>') {
				emit(FatArrow, "=>", start, l.pos)
			} else {
				emit(Assign, "=", start, l.pos)
			}
		case '.':
			if l.match('.') {
				emit(DotDot, "..", start, l.pos)
			} else {
				emit(Dot, ".", start, l.pos)
			}
		case '?':
			emit(Question, "?", start, l.pos)
		case '!':
			if l.match('=') {
				emit(NotEq, "!=", start, l.pos)
			} else {
				emit(Bang, "!", start, l.pos)
			}
		case '<':
			if l.match('=') {
				emit(LtEq, "<=", start, l.pos)
			} else if l.match('<') {
				if l.match('=') {
					emit(ShlEq, "<<=", start, l.pos)
				} else {
					emit(Shl, "<<", start, l.pos)
				}
			} else {
				emit(Lt, "<", start, l.pos)
			}
		case '>':
			if l.match('=') {
				emit(GtEq, ">=", start, l.pos)
			} else {
				emit(Gt, ">", start, l.pos)
			}
		case '&':
			if l.match('&') {
				emit(AndAnd, "&&", start, l.pos)
			} else if l.match('=') {
				emit(AmpEq, "&=", start, l.pos)
			} else {
				emit(Amp, "&", start, l.pos)
			}
		case '^':
			if l.match('=') {
				emit(CaretEq, "^=", start, l.pos)
			} else {
				emit(Caret, "^", start, l.pos)
			}
		case '|':
			if l.match('|') {
				emit(OrOr, "||", start, l.pos)
			} else if l.match('=') {
				emit(PipeEq, "|=", start, l.pos)
			} else {
				emit(Pipe, "|", start, l.pos)
			}
		case '(':
			emit(LParen, "(", start, l.pos)
		case ')':
			emit(RParen, ")", start, l.pos)
		case '{':
			emit(LBrace, "{", start, l.pos)
		case '}':
			emit(RBrace, "}", start, l.pos)
		case '[':
			emit(LBracket, "[", start, l.pos)
		case ']':
			emit(RBracket, "]", start, l.pos)
		case ',':
			emit(Comma, ",", start, l.pos)
		case ':':
			emit(Colon, ":", start, l.pos)
		case '@':
			emit(At, "@", start, l.pos)
		case ';':
			emit(Semi, ";", start, l.pos)
		default:
			if ch == '#' && (l.peek(0) == '[' || l.peek(0) == '!' && l.peek(1) == '[') {
				emit(Hash, "#", start, l.pos)
				continue
			}
			l.diags.Add(diag.Span{File: l.fileID, Start: start, End: l.pos}, "unexpected character %q", ch)
			emit(Illegal, string(ch), start, l.pos)
		}
	}

	if lastKind.CanEndStmt() {
		emit(Semi, "", l.pos, l.pos)
	}
	emit(EOF, "", l.pos, l.pos)
	return toks
}

func (l *Lexer) peek(offset int) byte {
	idx := l.pos + offset
	if idx >= len(l.src) {
		return 0
	}
	return l.src[idx]
}

func (l *Lexer) match(expected byte) bool {
	if l.pos < len(l.src) && l.src[l.pos] == expected {
		l.pos++
		return true
	}
	return false
}

func (l *Lexer) skipBlockComment() {
	start := l.pos
	l.pos += 2
	depth := 1
	for l.pos < len(l.src) && depth > 0 {
		if l.src[l.pos] == '/' && l.peek(1) == '*' {
			depth++
			l.pos += 2
		} else if l.src[l.pos] == '*' && l.peek(1) == '/' {
			depth--
			l.pos += 2
		} else {
			l.pos++
		}
	}
	if depth > 0 {
		l.diags.Add(diag.Span{File: l.fileID, Start: start, End: l.pos}, "unterminated block comment")
	}
}

// atIncDec reports whether the cursor is on the `++` or `--` of `i++`: right after an operand and at the end of a
// statement, where no operand follows, as one does in `a--b`, which is `a - -b`.
func (l *Lexer) atIncDec(toks []Token) bool {
	ch := l.src[l.pos]
	if ch != '+' && ch != '-' || l.peek(1) != ch || len(toks) == 0 {
		return false
	}
	if prev := toks[len(toks)-1]; !prev.Kind.CanEndStmt() || prev.Span.End != l.pos {
		return false
	}
	i := 2
	for l.peek(i) == ' ' || l.peek(i) == '\t' || l.peek(i) == '\r' {
		i++
	}
	switch l.peek(i) {
	case 0, '\n', ';', '{', '}', ')', ',':
		return true
	case '/':
		return l.peek(i+1) == '/'
	}
	return false
}

// lifetimeEnd returns where the Rust lifetime at the cursor ends, such as `'a` in `<'a>` or `&'a str`, given the tokens
// before it. It is none if it could be a character literal, right or wrong.
func (l *Lexer) lifetimeEnd(toks []Token) (end int, ok bool) {
	if !isIdentStart(l.peek(1)) || len(toks) == 0 {
		return 0, false
	}
	end = l.pos + 2
	for end < len(l.src) && isIdentCont(l.src[end]) {
		end++
	}
	if end < len(l.src) && l.src[end] == '\'' {
		return 0, false
	}
	prev := toks[len(toks)-1]
	switch prev.Kind {
	case Amp, Lt:
		if prev.Span.End == l.pos {
			return end, true
		}
	case Comma:
		if len(toks) > 1 && toks[len(toks)-2].Kind == Lifetime {
			return end, true
		}
	case Colon, Plus:
		if string(l.src[l.pos:end]) == "'static" {
			return end, true
		}
	}
	for _, t := range toks {
		if t.Kind == Lifetime && t.Text == string(l.src[l.pos:end]) {
			return end, true
		}
	}
	return 0, false
}

// scanChar scans a character literal and returns its value. A text holds bytes, and `s[i] == 'é'` could never be true,
// since that character takes two of them. So a literal can only hold a character that is one byte.
func (l *Lexer) scanChar() byte {
	start := l.pos
	l.pos++ // skip opening '\''
	from := l.pos
	for l.pos < len(l.src) && l.src[l.pos] != '\n' && (l.src[l.pos] != '\'' || l.pos == from && l.peek(1) == '\'') {
		if l.src[l.pos] == '\\' && l.peek(1) != '\n' {
			l.pos++
		}
		l.pos++
	}
	l.pos = min(l.pos, len(l.src))
	text := l.src[from:l.pos]
	fail := func(format string, args ...any) byte {
		l.diags.Add(diag.Span{File: l.fileID, Start: start, End: l.pos}, format, args...)
		return 0
	}
	if !l.match('\'') {
		return fail("unterminated character literal")
	}
	switch {
	case len(text) == 0:
		return fail("a character literal needs a character")
	case text[0] == '\'':
		return fail(`write '\'' for a quote`)
	case text[0] == '\\' && len(text) == 2:
		if ch, ok := unescape(text[1], '\''); ok {
			return ch
		}
		return fail("unknown escape sequence \\%c", text[1])
	case len(text) == 1 && text[0] < utf8.RuneSelf:
		return text[0]
	case utf8.RuneCount(text) == 1 && utf8.Valid(text):
		return fail("%s takes %d bytes in a text, and a character literal is one byte; compare it as text", text, len(text))
	}
	return fail("a character literal holds one character; text is written in double quotes")
}

// unescape gives the character that `\esc` stands for in a literal enclosed in quote.
func unescape(esc, quote byte) (ch byte, ok bool) {
	switch esc {
	case 'n':
		return '\n', true
	case 'r':
		return '\r', true
	case 't':
		return '\t', true
	case '0':
		return 0, true
	case '\\', quote:
		return esc, true
	}
	return 0, false
}

func (l *Lexer) scanString() (string, bool) {
	start := l.pos
	l.pos++ // skip opening '"'
	var sb strings.Builder
	for l.pos < len(l.src) {
		ch := l.src[l.pos]
		if ch == '"' {
			l.pos++
			return sb.String(), true
		}
		if ch == '\n' {
			l.diags.Add(diag.Span{File: l.fileID, Start: start, End: l.pos}, "unterminated string literal")
			return "", false
		}
		if ch == '\\' {
			l.pos++
			if l.pos >= len(l.src) {
				break
			}
			esc := l.src[l.pos]
			l.pos++
			out, ok := unescape(esc, '"')
			if !ok {
				l.diags.Add(diag.Span{File: l.fileID, Start: l.pos - 2, End: l.pos}, "unknown escape sequence \\%c", esc)
				return "", false
			}
			sb.WriteByte(out)
			continue
		}
		sb.WriteByte(ch)
		l.pos++
	}
	l.diags.Add(diag.Span{File: l.fileID, Start: start, End: l.pos}, "unterminated string literal")
	return "", false
}

func isIdentStart(ch byte) bool {
	return (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || ch == '_'
}

func isIdentCont(ch byte) bool {
	return isIdentStart(ch) || isDigit(ch)
}

func isDigit(ch byte) bool {
	return ch >= '0' && ch <= '9'
}
