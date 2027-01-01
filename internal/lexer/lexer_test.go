package lexer_test

import (
	"strings"
	"testing"

	"aster-lang/internal/diag"
	"aster-lang/internal/lexer"
)

func scan(src string) ([]lexer.Token, *diag.Bag) {
	fs := diag.NewFileSet()
	diags := &diag.Bag{}
	f := fs.AddFile("t.aster", []byte(src))
	return lexer.Scan(f, diags), diags
}

func kinds(toks []lexer.Token) []lexer.Kind {
	out := make([]lexer.Kind, len(toks))
	for i, t := range toks {
		out[i] = t.Kind
	}
	return out
}

func sameKinds(a, b []lexer.Kind) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func expectKinds(t *testing.T, src string, want ...lexer.Kind) {
	t.Helper()
	toks, diags := scan(src)
	if diags.HasErrors() {
		t.Fatalf("scan(%q) reported errors: %v", src, diags.Diags)
	}
	if got := kinds(toks); !sameKinds(got, want) {
		t.Fatalf("scan(%q)\n got  %v\n want %v", src, got, want)
	}
}

func expectError(t *testing.T, src, want string) {
	t.Helper()
	_, diags := scan(src)
	for _, d := range diags.Diags {
		if strings.Contains(d.Msg, want) {
			return
		}
	}
	t.Fatalf("scan(%q): expected an error containing %q, got %v", src, want, diags.Diags)
}

func TestOperatorsUseLongestMatch(t *testing.T) {
	cases := []struct {
		src  string
		want lexer.Kind
	}{
		{"+", lexer.Plus}, {"+=", lexer.PlusEq},
		{"-", lexer.Minus}, {"-=", lexer.MinusEq}, {"->", lexer.Arrow},
		{"*", lexer.Star}, {"*=", lexer.StarEq},
		{"/", lexer.Slash}, {"/=", lexer.SlashEq},
		{"%", lexer.Percent},
		{"=", lexer.Assign}, {"==", lexer.Eq}, {"=>", lexer.FatArrow},
		{"!", lexer.Bang}, {"!=", lexer.NotEq},
		{"<", lexer.Lt}, {"<=", lexer.LtEq},
		{">", lexer.Gt}, {">=", lexer.GtEq},
		{"&&", lexer.AndAnd}, {"||", lexer.OrOr}, {"|", lexer.Pipe},
		{".", lexer.Dot}, {"..", lexer.DotDot},
		{"?", lexer.Question}, {"@", lexer.At},
		{"(", lexer.LParen}, {")", lexer.RParen},
		{"{", lexer.LBrace}, {"}", lexer.RBrace},
		{"[", lexer.LBracket}, {"]", lexer.RBracket},
		{",", lexer.Comma}, {":", lexer.Colon},
	}
	for _, tc := range cases {
		toks, diags := scan(tc.src)
		if diags.HasErrors() {
			t.Errorf("scan(%q): unexpected errors %v", tc.src, diags.Diags)
			continue
		}
		if toks[0].Kind != tc.want || toks[0].Text != tc.src {
			t.Errorf("scan(%q): first token = %v %q, want %v", tc.src, toks[0].Kind, toks[0].Text, tc.want)
		}
	}
}

func TestAdjacentOperatorsDoNotMerge(t *testing.T) {
	// `a-=-b` is a -= then unary minus, `x..y` is a range, `x<-1` is `<` then `-`.
	expectKinds(t, "a-=-b", lexer.Ident, lexer.MinusEq, lexer.Minus, lexer.Ident, lexer.Semi, lexer.EOF)
	expectKinds(t, "x..y", lexer.Ident, lexer.DotDot, lexer.Ident, lexer.Semi, lexer.EOF)
	expectKinds(t, "x<-1", lexer.Ident, lexer.Lt, lexer.Minus, lexer.IntLit, lexer.Semi, lexer.EOF)
	// Closure parameter delimiters: `|a|` is two pipes, `||` stays the logical-or / empty-parameter token.
	expectKinds(t, "|a|b", lexer.Pipe, lexer.Ident, lexer.Pipe, lexer.Ident, lexer.Semi, lexer.EOF)
	expectKinds(t, "a||b", lexer.Ident, lexer.OrOr, lexer.Ident, lexer.Semi, lexer.EOF)
}

func TestKeywordsAndIdentifiers(t *testing.T) {
	for word, kind := range map[string]lexer.Kind{
		"fn": lexer.KwFn, "let": lexer.KwLet, "var": lexer.KwVar, "inout": lexer.KwInout,
		"sink": lexer.KwSink, "self": lexer.KwSelf, "Self": lexer.KwSelfType, "match": lexer.KwMatch,
		"true": lexer.KwTrue, "false": lexer.KwFalse, "as": lexer.KwAs,
	} {
		if toks, _ := scan(word); toks[0].Kind != kind {
			t.Errorf("%q lexed as %v, want %v", word, toks[0].Kind, kind)
		}
	}
	// Keywords are only whole-word matches.
	for _, word := range []string{"letter", "fnord", "iffy", "self_", "Selfish", "_", "_x1", "X9"} {
		if toks, _ := scan(word); toks[0].Kind != lexer.Ident || toks[0].Text != word {
			t.Errorf("%q should be a plain identifier, got %v %q", word, toks[0].Kind, toks[0].Text)
		}
	}
	// `borrow` is reserved for scoped accessors such as `borrow [i: usize](inout self) -> T`.
	if toks, _ := scan("borrow"); toks[0].Kind != lexer.KwBorrow {
		t.Errorf("borrow lexed as %v, want KwBorrow", toks[0].Kind)
	}
}

func TestIntegerLiterals(t *testing.T) {
	toks, _ := scan("1_000_000 42 0")
	for i, want := range []string{"1000000", "42", "0"} {
		if toks[i].Kind != lexer.IntLit || toks[i].Text != want {
			t.Errorf("token %d = %v %q, want IntLit %q", i, toks[i].Kind, toks[i].Text, want)
		}
	}
}

func TestIntegerLiteralLimits(t *testing.T) {
	const most = "18446744073709551615"
	for _, src := range []string{most, "18_446_744_073_709_551_615", "0xffff_FFFF_ffff_FFFF", "0x000ffffffffffffffff",
		"0o1777777777777777777777", "0b" + strings.Repeat("1", 64)} {
		toks, diags := scan(src)
		if diags.HasErrors() || toks[0].Kind != lexer.IntLit || toks[0].Text != most {
			t.Errorf("%s: got %v %q, %+v", src, toks[0].Kind, toks[0].Text, diags.Diags)
		}
	}
	for src, want := range map[string]string{
		"18446744073709551616":     "does not fit in 64 bits",
		"0x1_0000_0000_0000_0000":  "does not fit in 64 bits",
		"0o2000000000000000000000": "does not fit in 64 bits",
		// A wrong digit counts more than the size, also if it comes after the number got too large.
		"0xfffffffffffffffffz":      "invalid number",
		"0o77777777777777777777778": "invalid number",
		"99999999999999999999999a":  "invalid number",
		"0x":                        "invalid number",
		"0b2":                       "invalid number",
	} {
		_, diags := scan(src)
		if len(diags.Diags) != 1 || !strings.Contains(diags.Diags[0].Msg, want) {
			t.Errorf("%s: want one error containing %q, got %+v", src, want, diags.Diags)
		}
	}
}

// A character literal is a number, so the parser and checker need not know about it.
func TestCharacterLiterals(t *testing.T) {
	toks, diags := scan(`'a' '+' ' ' '"' '\'' '\\' '\n' '\r' '\t' '\0' '/'`)
	want := []string{"97", "43", "32", "34", "39", "92", "10", "13", "9", "0", "47"}
	if diags.HasErrors() {
		t.Fatalf("unexpected errors: %+v", diags.Diags)
	}
	for i, w := range want {
		if toks[i].Kind != lexer.IntLit || toks[i].Text != w {
			t.Errorf("literal %d: got %v %q, want %q", i, toks[i].Kind, toks[i].Text, w)
		}
	}
	if len(toks) != len(want)+2 { // and the final semicolon and EOF
		t.Errorf("got %d tokens: %+v", len(toks), toks)
	}
}

func TestCharacterLiteralErrors(t *testing.T) {
	for src, want := range map[string]string{
		"''":      "needs a character",
		"'''":     "for a quote",
		"'ab'":    "holds one character",
		"'fn'":    "holds one character",
		"'é'":     "takes 2 bytes",
		"'😀'":     "takes 4 bytes",
		`'\q'`:    "unknown escape sequence",
		`'\"'`:    "unknown escape sequence",
		"'a\n":    "unterminated character literal",
		"'a":      "unterminated character literal",
		`'\`:      "unterminated character literal",
		"'":       "unterminated character literal",
		"'\xffa'": "holds one character",
	} {
		toks, diags := scan(src)
		if len(diags.Diags) != 1 || !strings.Contains(diags.Diags[0].Msg, want) {
			t.Errorf("%q: want one error containing %q, got %+v", src, want, diags.Diags)
		}
		if toks[0].Kind != lexer.IntLit {
			t.Errorf("%q: got %v, want a number, so that the parser has nothing to add", src, toks[0].Kind)
		}
	}
}

func TestStringEscapes(t *testing.T) {
	toks, diags := scan(`"a\n\t\r\"\\\0b"`)
	if diags.HasErrors() {
		t.Fatalf("unexpected errors: %v", diags.Diags)
	}
	if want := "a\n\t\r\"\\\x00b"; toks[0].Kind != lexer.StrLit || toks[0].Text != want {
		t.Fatalf("string = %q, want %q", toks[0].Text, want)
	}
}

func TestStringKeepsUTF8Bytes(t *testing.T) {
	toks, diags := scan("\"héllo ✓\"")
	if diags.HasErrors() {
		t.Fatalf("unexpected errors: %v", diags.Diags)
	}
	if toks[0].Text != "héllo ✓" {
		t.Fatalf("string = %q", toks[0].Text)
	}
}

func TestStringErrors(t *testing.T) {
	expectError(t, "\"abc\nrest", "unterminated string")
	expectError(t, `"abc`, "unterminated string")
	expectError(t, `"a\qb"`, "unknown escape")
	expectError(t, `"ends with backslash\`, "unterminated string")
}

func TestComments(t *testing.T) {
	expectKinds(t, "a // line comment\nb", lexer.Ident, lexer.Semi, lexer.Ident, lexer.Semi, lexer.EOF)
	expectKinds(t, "a /* block */ b", lexer.Ident, lexer.Ident, lexer.Semi, lexer.EOF)
	expectKinds(t, "a /* outer /* inner */ still outer */ b", lexer.Ident, lexer.Ident, lexer.Semi, lexer.EOF)
	expectKinds(t, "// only a comment", lexer.EOF)
}

func TestUnterminatedBlockComment(t *testing.T) {
	expectError(t, "a /* never closed", "unterminated block comment")
	expectError(t, "/* outer /* inner */ never closed", "unterminated block comment")
}

func TestNewlineInsertsSemicolonOnlyAfterStatementEnders(t *testing.T) {
	// After an identifier, literal, `)`, `]`, `}`, `?` and return/break/continue: yes.
	for _, ender := range []string{"x", "1", `"s"`, "true", ")", "]", "}", "?", "return", "break", "continue", "self"} {
		toks, _ := scan(ender + "\nx")
		if toks[1].Kind != lexer.Semi {
			t.Errorf("newline after %q did not insert a semicolon (got %v)", ender, toks[1].Kind)
		}
	}
	// After an operator or opening delimiter: no, so expressions can wrap across lines.
	for _, cont := range []string{"+", "&&", ",", "(", "{", "[", "=", "->", "=>", ".", ":"} {
		toks, _ := scan(cont + "\nx")
		if toks[1].Kind == lexer.Semi {
			t.Errorf("newline after %q inserted a semicolon", cont)
		}
	}
}

func TestExplicitAndFinalSemicolons(t *testing.T) {
	expectKinds(t, "a; b", lexer.Ident, lexer.Semi, lexer.Ident, lexer.Semi, lexer.EOF)
	// A file that does not end in a newline still gets a terminating Semi.
	expectKinds(t, "a", lexer.Ident, lexer.Semi, lexer.EOF)
	// Blank lines do not stack synthetic semicolons.
	expectKinds(t, "a\n\n\nb\n", lexer.Ident, lexer.Semi, lexer.Ident, lexer.Semi, lexer.EOF)
}

func TestCRLFLineEndings(t *testing.T) {
	expectKinds(t, "a\r\nb\r\n", lexer.Ident, lexer.Semi, lexer.Ident, lexer.Semi, lexer.EOF)
}

func TestEmptyInput(t *testing.T) {
	expectKinds(t, "", lexer.EOF)
	expectKinds(t, "  \t\n\n", lexer.EOF)
}

func TestIllegalCharacters(t *testing.T) {
	expectError(t, "a # b", "unexpected character '#'")
	expectError(t, "a # b", "unexpected character")
	expectError(t, "a $ b", "unexpected character")
	// Non-ASCII outside strings is rejected rather than silently skipped.
	expectError(t, "let é = 1", "unexpected character")
}

func TestScanningContinuesAfterAnError(t *testing.T) {
	toks, diags := scan("a # b")
	if !diags.HasErrors() {
		t.Fatal("expected an error")
	}
	if len(toks) < 4 || toks[len(toks)-1].Kind != lexer.EOF {
		t.Fatalf("lexer did not recover and reach EOF: %v", kinds(toks))
	}
}

func TestTokenSpans(t *testing.T) {
	src := "let xs = 12 + foo"
	toks, _ := scan(src)
	for _, tok := range toks {
		if tok.Kind == lexer.Semi || tok.Kind == lexer.EOF {
			continue
		}
		if got := src[tok.Span.Start:tok.Span.End]; got != tok.Text {
			t.Errorf("span of %v covers %q, token text is %q", tok.Kind, got, tok.Text)
		}
	}
}

func TestStringSpanIncludesQuotes(t *testing.T) {
	src := `x = "hi"`
	toks, _ := scan(src)
	s := toks[2]
	if s.Kind != lexer.StrLit || src[s.Span.Start:s.Span.End] != `"hi"` {
		t.Fatalf("string token span covers %q", src[s.Span.Start:s.Span.End])
	}
}

// ScanImports reads the same leading tokens as Scan, for every source, and stops at the first one after them.
func TestScanImportsStopsAfterTheImports(t *testing.T) {
	for _, src := range []string{
		"import \"a\"\nimport \"b/c\"\n\nfn main() { \"unterminated\n",
		"// import \"no\"\n/* import \"no\" */ import \"a\"; import \"b\"\npub fn f() {}\nimport \"late\"\n",
		"import \"a\" import x\n",
		"import \"unterminated\nfn f() {}\n",
		"fn f() {}\n",
		"import \"a\"",
		"",
	} {
		fs := diag.NewFileSet()
		f := fs.AddFile("t.aster", []byte(src))
		all, imports := lexer.Scan(f, &diag.Bag{}), lexer.ScanImports(f)
		for i, tok := range imports {
			if tok != all[i] {
				t.Errorf("%q: token %d is %+v, want %+v", src, i, tok, all[i])
			}
			if tok.Kind != lexer.KwImport && tok.Kind != lexer.StrLit && tok.Kind != lexer.Semi {
				// Only what ends every scan may follow: a statement end and EOF.
				if len(imports) > i+3 {
					t.Errorf("%q: scanned on after token %d, %+v: %v", src, i, tok, kinds(imports))
				}
				break
			}
		}
	}
}

func TestLifetimesAreNotCharacters(t *testing.T) {
	for src, want := range map[string]string{
		"f<'a, 'b>(x: &'a str, y: &'static T) + 'a": "'a 'b 'a 'static 'a",
		"x < 'a' && y<'b' && z &'c' == 'd'":         "",
		"T: 'static":                                "'static",
	} {
		toks, diags := scan(src)
		var got []string
		for _, tok := range toks {
			if tok.Kind == lexer.Lifetime {
				got = append(got, tok.Text)
			}
		}
		if diags.HasErrors() || strings.Join(got, " ") != want {
			t.Errorf("%s: lifetimes %q, want %q; errors: %v", src, got, want, diags.Diags)
		}
	}
	expectError(t, "f(x, 'hello, world')", "holds one character")
	expectError(t, "x == 'hello world'", "holds one character")
}
