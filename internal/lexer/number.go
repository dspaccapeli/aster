package lexer

import (
	"errors"
	"strconv"
	"strings"

	"aster-lang/internal/diag"
)

// scanNumber scans an integer (decimal, 0x, 0o or 0b) or a decimal float literal. An IntLit token always holds
// plain decimal digits, whatever base it was written in; a FloatLit token holds the text without underscores.
func (l *Lexer) scanNumber() (Kind, string) {
	start := l.pos
	fail := func(format string, args ...any) (Kind, string) {
		for l.pos < len(l.src) && isIdentCont(l.src[l.pos]) {
			l.pos++
		}
		l.diags.Add(diag.Span{File: l.fileID, Start: start, End: l.pos}, format, args...)
		return IntLit, "0"
	}
	digits := func(valid func(byte) bool) string {
		from := l.pos
		for l.pos < len(l.src) && (valid(l.src[l.pos]) || l.src[l.pos] == '_') {
			l.pos++
		}
		return strings.ReplaceAll(string(l.src[from:l.pos]), "_", "")
	}
	integer := func(text string, base int) (Kind, string) {
		v, err := strconv.ParseUint(text, base, 64)
		tooLarge := errors.Is(err, strconv.ErrRange)
		valid := err == nil || tooLarge && validDigits(text, base) // ParseUint stops where the number gets too large
		if !valid || l.pos < len(l.src) && isIdentCont(l.src[l.pos]) {
			return fail("invalid number")
		}
		if tooLarge {
			return fail("integer literal does not fit in 64 bits")
		}
		return IntLit, strconv.FormatUint(v, 10)
	}

	if l.src[l.pos] == '0' {
		base := 0
		switch l.peek(1) {
		case 'x', 'X':
			base = 16
		case 'o', 'O':
			base = 8
		case 'b', 'B':
			base = 2
		}
		if base != 0 {
			l.pos += 2
			return integer(digits(func(ch byte) bool { return isDigit(ch) || base == 16 && isIdentCont(ch) }), base)
		}
	}

	text := digits(isDigit)
	float := false
	if l.peek(0) == '.' && isDigit(l.peek(1)) { // not `0..n` or `1.method()`
		l.pos++
		text += "." + digits(isDigit)
		float = true
	}
	if ch := l.peek(0); ch == 'e' || ch == 'E' {
		l.pos++
		text += "e"
		if sign := l.peek(0); sign == '+' || sign == '-' {
			text += string(sign)
			l.pos++
		}
		if !isDigit(l.peek(0)) {
			return fail("the exponent of a number needs digits")
		}
		text += digits(isDigit)
		float = true
	}
	if !float {
		if len(text) > 1 && text[0] == '0' {
			return fail("a number cannot start with 0; write 0o%s for octal", strings.TrimLeft(text, "0"))
		}
		return integer(text, 10)
	}
	if isIdentCont(l.peek(0)) {
		return fail("invalid number")
	}
	return FloatLit, text
}

// validDigits reports whether text has only digits of that base.
func validDigits(text string, base int) bool {
	for _, ch := range text {
		if _, err := strconv.ParseUint(string(ch), base, 64); err != nil {
			return false
		}
	}
	return true
}
