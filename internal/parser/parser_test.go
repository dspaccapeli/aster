package parser_test

import (
	"os"
	"strings"
	"testing"
	"time"

	"aster-lang/internal/ast"
	"aster-lang/internal/diag"
	"aster-lang/internal/lexer"
	"aster-lang/internal/parser"
)

func parse(src string) (*ast.File, string) {
	fs := diag.NewFileSet()
	diags := &diag.Bag{}
	f := fs.AddFile("t.aster", []byte(src))
	toks := lexer.Scan(f, diags)
	file := parser.Parse(f.ID, toks, diags)
	return file, diags.Format(fs)
}

func sourceFixture(t *testing.T, name string) string {
	t.Helper()
	src, err := os.ReadFile("testdata/" + name + ".aster")
	if err != nil {
		t.Fatal(err)
	}
	return string(src)
}

func mustParse(t *testing.T, src string) *ast.File {
	t.Helper()
	file, errs := parse(src)
	if errs != "" {
		t.Fatalf("unexpected parse errors:\n%s\nsource:\n%s", errs, src)
	}
	return file
}

func mustFail(t *testing.T, src, want string) {
	t.Helper()
	_, errs := parse(src)
	if errs == "" {
		t.Fatalf("expected an error containing %q, but parsing succeeded:\n%s", want, src)
	}
	if !strings.Contains(errs, want) {
		t.Fatalf("expected an error containing %q, got:\n%s", want, errs)
	}
}

// exprOf parses `fn f() { let x = <expr> }` and returns the initializer expression.
func exprOf(t *testing.T, expr string) (*ast.File, ast.ExprID) {
	t.Helper()
	file := mustParse(t, "fn f() {\n    let x = "+expr+"\n}\n")
	body := file.Stmts[file.Decls[file.Top[0]].Body]
	let := file.Stmts[body.Stmts[0]]
	return file, let.Expr
}

// shape renders an expression as a fully parenthesized string, which makes precedence and
// associativity visible: `1 + 2 * 3` becomes `(1 + (2 * 3))`.
func shape(f *ast.File, id ast.ExprID) string {
	e := f.Exprs[id]
	switch e.Kind {
	case ast.ExprIntLit, ast.ExprIdent:
		return e.Text
	case ast.ExprBoolLit:
		if e.BoolVal {
			return "true"
		}
		return "false"
	case ast.ExprStrLit:
		return `"` + e.Text + `"`
	case ast.ExprBinary:
		return "(" + shape(f, e.LHS) + " " + e.Op.String() + " " + shape(f, e.RHS) + ")"
	case ast.ExprRange:
		return "(" + shape(f, e.LHS) + " .. " + shape(f, e.RHS) + ")"
	case ast.ExprUnary:
		return "(" + e.Op.String() + shape(f, e.LHS) + ")"
	case ast.ExprField:
		return shape(f, e.LHS) + "." + e.Text
	case ast.ExprIndex:
		return shape(f, e.LHS) + "[" + shape(f, e.RHS) + "]"
	case ast.ExprTry:
		return shape(f, e.LHS) + "?"
	case ast.ExprCast:
		return "(" + shape(f, e.LHS) + " as " + f.Types[e.CastType].Name + ")"
	case ast.ExprCall:
		var args []string
		for i, a := range e.Args {
			s := shape(f, a)
			if i < len(e.ArgModes) && e.ArgModes[i] != ast.ModeLet {
				s = e.ArgModes[i].String() + " " + s
			}
			args = append(args, s)
		}
		return shape(f, e.LHS) + "(" + strings.Join(args, ", ") + ")"
	}
	return "?kind"
}

func TestExpressionPrecedenceAndAssociativity(t *testing.T) {
	cases := []struct{ src, want string }{
		{"1 + 2 * 3", "(1 + (2 * 3))"},
		{"1 * 2 + 3", "((1 * 2) + 3)"},
		{"8 - 3 - 2", "((8 - 3) - 2)"},
		{"8 / 4 / 2", "((8 / 4) / 2)"},
		{"a % b * c", "((a % b) * c)"},
		{"a || b && c", "(a || (b && c))"},
		{"a && b || c", "((a && b) || c)"},
		{"a == b + c", "(a == (b + c))"},
		{"a < b == c < d", "((a < b) == (c < d))"},
		{"a + b < c", "((a + b) < c)"},
		{"0..n + 1", "(0 .. (n + 1))"},
		// `..` has the lowest precedence, so ranges can take whole expressions as endpoints.
		{"a || b..c", "((a || b) .. c)"},
		{"(1 + 2) * 3", "((1 + 2) * 3)"},
		{"-a + b", "((-a) + b)"},
		{"!a && b", "((!a) && b)"},
	}
	for _, tc := range cases {
		t.Run(tc.src, func(t *testing.T) {
			f, id := exprOf(t, tc.src)
			if got := shape(f, id); got != tc.want {
				t.Fatalf("parsed as %s, want %s", got, tc.want)
			}
		})
	}
}

func TestPostfixOperatorsChain(t *testing.T) {
	cases := []struct{ src, want string }{
		{"a.b.c", "a.b.c"},
		{"a.b(1, 2)", "a.b(1, 2)"},
		{"f(1)(2)", "f(1)(2)"},
		{"xs[i + 1]", "xs[(i + 1)]"},
		{"xs[0].len()", "xs[0].len()"},
		{"read(p)?", "read(p)?"},
		{"a.b(c)?.d", "a.b(c)?.d"},
		{"f()?[0]", "f()?[0]"},
	}
	for _, tc := range cases {
		t.Run(tc.src, func(t *testing.T) {
			f, id := exprOf(t, tc.src)
			if got := shape(f, id); got != tc.want {
				t.Fatalf("parsed as %s, want %s", got, tc.want)
			}
		})
	}
}

func TestCastBindsTighterThanBinaryOperators(t *testing.T) {
	f, id := exprOf(t, "a + b as i64 * 2")
	if got, want := shape(f, id), "(a + ((b as i64) * 2))"; got != want {
		t.Fatalf("parsed as %s, want %s", got, want)
	}
	f, id = exprOf(t, "x?.y as u8")
	if got, want := shape(f, id), "(x?.y as u8)"; got != want {
		t.Fatalf("parsed as %s, want %s", got, want)
	}
}

func TestCallArgumentModes(t *testing.T) {
	f, id := exprOf(t, "g(inout a, sink b, c, inout d.e, sink (f), sink o?)")
	if got, want := shape(f, id), "g(inout a, sink b, c, inout d.e, sink f, sink o?)"; got != want {
		t.Fatalf("parsed as %s, want %s", got, want)
	}
}

// A mode belongs to a whole argument, so it stands nowhere else in an expression.
func TestModeOutsideCallArgument(t *testing.T) {
	mustFail(t, "fn f() {\n    g((sink b))\n}\n", "expected expression, got sink")
	mustFail(t, "fn f() {\n    let a = sink b\n}\n", "expected expression, got sink")
	mustFail(t, "fn f() {\n    g(sink sink b)\n}\n", "expected expression, got sink")
}

func TestCallWithTrailingComma(t *testing.T) {
	f, id := exprOf(t, "g(1, 2,)")
	if got, want := shape(f, id), "g(1, 2)"; got != want {
		t.Fatalf("parsed as %s, want %s", got, want)
	}
}

func TestStructLiteralsAndBlockAmbiguity(t *testing.T) {
	// In statement position after `if`/`while`, `x {` starts the block, not a struct literal.
	mustParse(t, sourceFixture(t, "block_ambiguity"))
	// Inside parentheses or call arguments struct literals are allowed again.
	mustParse(t, sourceFixture(t, "struct_literals"))
	f, id := exprOf(t, "geometry.Vec2 { x: 1, y: 2 }")
	e := f.Exprs[id]
	if e.Kind != ast.ExprStructLit || e.Pkg != "geometry" || e.Text != "Vec2" || len(e.Fields) != 2 {
		t.Fatalf("qualified struct literal parsed wrong: kind=%v pkg=%q name=%q fields=%d", e.Kind, e.Pkg, e.Text, len(e.Fields))
	}
}

func TestDeclarations(t *testing.T) {
	f := mustParse(t, sourceFixture(t, "declarations"))
	if len(f.Imports) != 2 || f.Imports[0].Path != "std/io" || f.Imports[0].Alias != "io" || f.Imports[1].Alias != "geometry" {
		t.Fatalf("imports parsed wrong: %+v", f.Imports)
	}

	byName := map[string]ast.Decl{}
	var impls []ast.Decl
	for _, id := range f.Top {
		d := f.Decls[id]
		if d.Kind == ast.DeclImpl {
			impls = append(impls, d)
		} else {
			byName[d.Name] = d
		}
	}

	p := byName["P"]
	if p.Kind != ast.DeclStruct || !p.Pub || len(p.Fields) != 2 || !p.Fields[0].Pub || p.Fields[1].Pub {
		t.Errorf("struct P parsed wrong: %+v", p)
	}
	if len(p.Attrs) != 1 || p.Attrs[0].Name != "copy" || len(p.Attrs[0].Args) != 0 {
		t.Errorf("attributes parsed wrong: %+v", p.Attrs)
	}

	e := byName["E"]
	if e.Kind != ast.DeclEnum || len(e.Variants) != 3 ||
		e.Variants[0].Payload != ast.NoType || e.Variants[1].Payload == ast.NoType {
		t.Errorf("enum E parsed wrong: %+v", e)
	}

	if tr := byName["Shape"]; tr.Kind != ast.DeclTrait || len(tr.Methods) != 2 {
		t.Errorf("trait Shape parsed wrong: %+v", tr)
	}

	if len(impls) != 2 || impls[0].TraitName != "Shape" || impls[0].Name != "P" || impls[1].TraitName != "" {
		t.Errorf("impl blocks parsed wrong: %+v", impls)
	}
	grow := f.Decls[impls[0].Methods[1]]
	if len(grow.Params) != 2 || !grow.Params[0].IsSelf || grow.Params[0].Mode != ast.ModeInout || grow.ReturnType != ast.NoType {
		t.Errorf("inout self method parsed wrong: %+v", grow)
	}

	if ext := byName["puts"]; ext.Kind != ast.DeclExternFn || ext.ABI != "C" || ext.Body != ast.NoStmt {
		t.Errorf("extern fn parsed wrong: %+v", ext)
	}

	mx := byName["max"]
	if !mx.Pub || len(mx.TypeParams) != 1 || mx.TypeParams[0].Name != "T" || mx.TypeParams[0].Bound != "Ord" ||
		mx.Params[0].Mode != ast.ModeSink {
		t.Errorf("generic fn parsed wrong: %+v", mx)
	}
}

func TestFieldDefaults(t *testing.T) {
	src := "struct S<T> {\n    pub a: T\n    b: i32 = 1 + 2, c: Option<i32>\n    d: str = \"x\"\n}\n"
	f := mustParse(t, src)
	fields := f.Decls[f.Top[0]].Fields
	var got []string
	for _, fd := range fields {
		got = append(got, src[fd.Span.Start:fd.Span.End])
		if (fd.Default == ast.NoExpr) != !strings.Contains(got[len(got)-1], "=") {
			t.Errorf("field %s: default %d", fd.Name, fd.Default)
		}
	}
	if want := "a: T|b: i32 = 1 + 2|c: Option<i32>|d: str = \"x\""; strings.Join(got, "|") != want {
		t.Errorf("got %s, want %s", strings.Join(got, "|"), want)
	}
}

func TestStatements(t *testing.T) {
	f := mustParse(t, sourceFixture(t, "statements"))
	body := f.Stmts[f.Decls[f.Top[0]].Body]
	var kinds []ast.StmtKind
	for _, id := range body.Stmts {
		kinds = append(kinds, f.Stmts[id].Kind)
	}
	want := []ast.StmtKind{
		ast.StmtLet, ast.StmtVar, ast.StmtAssign, ast.StmtAssign, ast.StmtAssign, ast.StmtAssign,
		ast.StmtFor, ast.StmtMatch, ast.StmtLet, ast.StmtLet, ast.StmtReturn,
	}
	if len(kinds) != len(want) {
		t.Fatalf("statement kinds = %v, want %v", kinds, want)
	}
	for i := range want {
		if kinds[i] != want[i] {
			t.Fatalf("statement %d kind = %v, want %v (all: %v)", i, kinds[i], want[i], kinds)
		}
	}
	ops := []lexer.Kind{lexer.PlusEq, lexer.MinusEq, lexer.StarEq, lexer.SlashEq}
	for i, op := range ops {
		if got := f.Stmts[body.Stmts[2+i]].Op; got != op {
			t.Errorf("compound assignment %d op = %v, want %v", i, got, op)
		}
	}
	if let := f.Stmts[body.Stmts[0]]; let.Type == ast.NoType {
		t.Error("`let a: i32` lost its type annotation")
	}
}

func TestMatchPatterns(t *testing.T) {
	f := mustParse(t, sourceFixture(t, "match_patterns"))
	body := f.Stmts[f.Decls[f.Top[0]].Body]
	m0 := f.Stmts[body.Stmts[0]]
	got := []struct {
		kind    ast.PatternKind
		enum    string
		name    string
		binding string
	}{}
	for _, arm := range m0.Arms {
		got = append(got, struct {
			kind    ast.PatternKind
			enum    string
			name    string
			binding string
		}{arm.Patterns[0].Kind, strings.Join(arm.Patterns[0].Qualifier, "."), arm.Patterns[0].Name, arm.Binding()})
	}
	if len(got) != 4 ||
		got[0].kind != ast.PatVariant || got[0].enum != "E" || got[0].name != "A" ||
		got[1].binding != "v" ||
		got[2].enum != "" || got[2].name != "Plain" ||
		got[3].kind != ast.PatWildcard {
		t.Fatalf("enum match patterns parsed wrong: %+v", got)
	}
	if arms := f.Stmts[body.Stmts[1]].Arms; arms[0].Patterns[0].Kind != ast.PatInt || arms[0].Patterns[0].Name != "0" {
		t.Errorf("integer pattern parsed wrong: %+v", arms[0].Patterns)
	}
	if arms := f.Stmts[body.Stmts[2]].Arms; arms[0].Patterns[0].Kind != ast.PatBool || !arms[0].Patterns[0].BoolVal || arms[1].Patterns[0].BoolVal {
		t.Errorf("bool patterns parsed wrong: %+v", arms)
	}
	text := f.Stmts[body.Stmts[3]].Arms
	if len(text) != 3 || len(text[0].Patterns) != 1 || text[0].Patterns[0].Kind != ast.PatStr || text[0].Patterns[0].Name != "fn" {
		t.Fatalf("text patterns parsed wrong: %+v", text)
	}
	var several []string
	for _, p := range text[1].Patterns {
		several = append(several, strings.Join(p.Qualifier, ".")+"/"+p.Name)
	}
	if got := strings.Join(several, " "); got != "/let /var /NAME lib/NAME lib.E/A" {
		t.Errorf("an arm with several patterns parsed wrong: %s", got)
	}
}

// What follows a `let ... else` in its block is the first arm of the match that it stands for.
func TestLetElse(t *testing.T) {
	src := "fn f() { a()\n let E.A(v) = sink x else { return }\n b()\n let B = c\n let E.B = y else { break }\n }\n"
	f := mustParse(t, src)
	body := f.Stmts[f.Decls[f.Top[0]].Body]
	if len(body.Stmts) != 2 || len(f.BlockStmts(body)) != 5 {
		t.Fatalf("got %d statements, and %d as written", len(body.Stmts), len(f.BlockStmts(body)))
	}
	s := f.Stmts[body.Stmts[1]]
	if !s.LetElse || !s.Sink || s.Kind != ast.StmtMatch || s.Arms[0].Binding() != "v" || s.Arms[1].Patterns[0].Kind != ast.PatWildcard {
		t.Errorf("parsed wrong: %+v", s)
	}
	if got := src[s.Span.Start:s.WrittenEnd()]; got != "let E.A(v) = sink x else { return }" {
		t.Errorf("written as %q", got)
	}
	if got := src[s.Span.End:]; got != "}\n" {
		t.Errorf("%q is left after the rest of the block", got)
	}
}

// A payload binding is a bare identifier (SPEC.md §2.4, §5.1): the match, not the binding, decides
// whether the arm owns or borrows the payload, so a mode before the binding is a syntax error.
func TestMatchBindingsTakeNoMode(t *testing.T) {
	for _, mode := range []string{"sink", "inout", "let"} {
		mustFail(t, `
fn f(e: E) {
    match e {
        E.B(`+mode+` v) => { }
        _ => { }
    }
}
`, "expected identifier, got "+mode)
	}
}

// A plain parameter is the read-only borrow; `let` is not written as a mode anywhere a mode may stand.
func TestLetIsNotAParameterMode(t *testing.T) {
	const want = "`let` is not a parameter mode"
	for _, src := range []string{
		"fn f(let x: i32) { }\n",
		"impl S { fn f(let self) { } }\n",
		"trait T { fn f(let self) }\n",
		"extern \"C\" fn f(let x: i32)\n",
		"fn f(g: inout fn(let i32)) { }\n",
		"fn f(g: sink fn(sink i32, let i32) -> i32) { }\n",
		"fn f() { g(let x) }\n",
	} {
		mustFail(t, src, want)
	}
}

func TestFunctionTypes(t *testing.T) {
	f := mustParse(t, sourceFixture(t, "function_types"))
	d := f.Decls[f.Top[0]]
	fnTy := f.Types[f.Decls[f.Top[0]].Params[0].Type]
	if fnTy.Kind != ast.TypeFn || len(fnTy.Args) != 2 || fnTy.ReturnType == ast.NoType {
		t.Errorf("fn(i32, i32) -> i32 parsed wrong: %+v", fnTy)
	}
	if g := f.Types[d.Params[1].Type]; g.Kind != ast.TypeFn || len(g.Args) != 0 || g.ReturnType != ast.NoType {
		t.Errorf("fn() parsed wrong: %+v", g)
	}
	// Nested generics close with `>>` without needing a space.
	if x := f.Types[d.Params[2].Type]; x.Name != "Option" || len(x.Args) != 1 || f.Types[x.Args[0]].Name != "Slice" {
		t.Errorf("Option<Slice<i32>> parsed wrong: %+v", x)
	}
	ret := f.Types[d.ReturnType]
	if ret.Kind != ast.TypeFn || len(ret.ParamModes) != 1 || ret.ParamModes[0] != ast.ModeSink {
		t.Errorf("return type fn(sink Job) -> i32 parsed wrong: %+v", ret)
	}
}

func TestSpansCoverTheirSource(t *testing.T) {
	src := sourceFixture(t, "spans")
	f := mustParse(t, src)
	body := f.Stmts[f.Decls[f.Top[0]].Body]
	let := f.Stmts[body.Stmts[0]]
	text := func(sp diag.Span) string { return src[sp.Start:sp.End] }
	if got := text(f.Exprs[let.Expr].Span); got != "alpha.beta(1, 2) + 3" {
		t.Errorf("binary expression span covers %q", got)
	}
	call := f.Exprs[f.Exprs[let.Expr].LHS]
	if got := text(call.Span); got != "alpha.beta(1, 2)" {
		t.Errorf("call span covers %q", got)
	}
}

func TestSyntaxErrors(t *testing.T) {
	cases := []struct{ name, src, want string }{
		{"top level statement", "let x = 1\n", "expected top-level declaration"},
		{"missing function name", "fn () { }\n", "expected identifier"},
		{"missing closing paren", "fn f( { }\n", "expected"},
		{"unclosed block", "fn f() {\n    let x = 1\n", "expected"},
		{"missing expression", "fn f() { let x = }\n", "expected expression"},
		{"dangling operator", "fn f() { let x = 1 + }\n", "expected expression"},
		{"bad type", "fn f(x: 5) { }\n", "expected type"},
		{"bad pattern", "fn f(e: E) { match e { 5 + 1 => { } } }\n", "expected"},
		{"struct field without type", "struct S { x }\n", "expected"},
		{"struct field with an empty default", "struct S { x: i32 = }\n", "expected expression"},
		{"enum payload unclosed", "enum E { A(i32 }\n", "expected"},
		{"trait method with body", "trait T { fn f() { } }\n", "expected"},
		{"impl with non-method", "impl S { let x = 1 }\n", "expected method declaration"},
		{"import after declaration", "fn f() { }\nimport \"std/io\"\n", "expected top-level declaration"},
		{"pattern without else", "fn f() { let E.A(v) = x }\n", "add `else { ... }`"},
		{"pattern with else on the next line", "fn f() { let E.A(v) = x\n else { return } }\n", "on the same line"},
		{"else after a name", "fn f() { let v = x else { return } }\n", "a name matches every value"},
		{"pattern after var", "fn f() { var E.A(v) = x else { return } }\n", "expected ="},
		{"import without path", "import\n", "expected string"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) { mustFail(t, tc.src, tc.want) })
	}
}

func TestErrorMessagesCarryLineAndColumn(t *testing.T) {
	_, errs := parse("fn f() {\n    let x = \n}\n")
	if !strings.Contains(errs, "t.aster:") || !strings.Contains(errs, "error:") {
		t.Fatalf("diagnostic has no location prefix:\n%s", errs)
	}
}

// The parser must always terminate and never panic, whatever prefix of a program it is given. This
// feeds it every truncation of a feature-rich source file, which is a cheap stand-in for fuzzing.
func TestTruncatedInputNeverPanicsOrHangs(t *testing.T) {
	src := `import "std/io"

@copy
pub struct P { pub x: i32, y: i32 }
enum E { A, B(i32) }
trait T { fn f(self) -> i32 }
impl T for P {
    fn f(self) -> i32 { return self.x }
}
extern "C" fn puts(s: str) -> i32
fn g<T: Ord>(sink a: T, inout b: i32, c: fn(i32) -> i32) -> Option<i32> {
    let v: i32 = a.f()? + 1 as i32
    var i = 0
    while i < 10 { i += 1; if i == 3 { continue } else { break } }
    for k in 0..v { io.println("x") }
    match v {
        E.B(n) => { return Option.Some(n) }
        _ => { }
    }
    let p = P { x: 1, y: 2 }
    apply(inout b, |x| { return x + v }, || { }, |q: i32, r| q || r)
    return Option.None
}
fn h(f: fn(i32, inout i32) -> bool, g: inout fn()) { }
`
	done := make(chan struct{})
	var panicked interface{}
	var at int
	go func() {
		defer close(done)
		defer func() { panicked = recover() }()
		for at = 0; at <= len(src); at++ {
			parse(src[:at])
		}
	}()
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatalf("parser did not terminate on the %d-byte prefix:\n%s", at, src[:at])
	}
	if panicked != nil {
		t.Fatalf("parser panicked on the %d-byte prefix: %v\n%s", at, panicked, src[:at])
	}
}

func TestClosureExpressions(t *testing.T) {
	// The lambda is the only call argument; return its expression.
	lambdaOf := func(t *testing.T, expr string) (*ast.File, ast.Expr) {
		t.Helper()
		file, id := exprOf(t, "call("+expr+")")
		call := file.Exprs[id]
		if call.Kind != ast.ExprCall || len(call.Args) != 1 {
			t.Fatalf("not a one-argument call: %+v", call)
		}
		lam := file.Exprs[call.Args[0]]
		if lam.Kind != ast.ExprLambda {
			t.Fatalf("argument is %v, want a lambda", lam.Kind)
		}
		return file, lam
	}

	t.Run("expression body", func(t *testing.T) {
		file, lam := lambdaOf(t, "|a, b| a + b")
		if len(lam.LParams) != 2 || lam.LParams[0].Name != "a" || lam.LParams[1].Name != "b" {
			t.Fatalf("params = %+v", lam.LParams)
		}
		if lam.IsBlock || shape(file, lam.RHS) != "(a + b)" {
			t.Fatalf("body = %q (block=%v)", shape(file, lam.RHS), lam.IsBlock)
		}
	})
	t.Run("the body extends as far as possible", func(t *testing.T) {
		file, lam := lambdaOf(t, "|x| x + 1 * 2")
		if got := shape(file, lam.RHS); got != "(x + (1 * 2))" {
			t.Fatalf("body = %q", got)
		}
	})
	t.Run("block body", func(t *testing.T) {
		file, lam := lambdaOf(t, "|x| { total += x }")
		if !lam.IsBlock || len(file.Stmts[lam.Body].Stmts) != 1 {
			t.Fatalf("expected a one-statement block, got %+v", lam)
		}
	})
	t.Run("no parameters", func(t *testing.T) {
		_, lam := lambdaOf(t, "|| { }")
		if len(lam.LParams) != 0 || !lam.IsBlock {
			t.Fatalf("got %+v", lam)
		}
	})
	t.Run("annotated parameter", func(t *testing.T) {
		_, lam := lambdaOf(t, "|x: i32| x")
		if lam.LParams[0].Type == ast.NoType {
			t.Fatalf("type annotation lost: %+v", lam.LParams)
		}
	})
	t.Run("logical or is still an operator", func(t *testing.T) {
		file, id := exprOf(t, "a || b")
		if got := shape(file, id); got != "(a || b)" {
			t.Fatalf("shape = %q", got)
		}
	})
	t.Run("closure argument next to other arguments", func(t *testing.T) {
		file, id := exprOf(t, "call(xs, |x| x > 2, 5)")
		call := file.Exprs[id]
		if len(call.Args) != 3 || file.Exprs[call.Args[1]].Kind != ast.ExprLambda {
			t.Fatalf("args = %+v", call.Args)
		}
		if got := shape(file, file.Exprs[call.Args[1]].RHS); got != "(x > 2)" {
			t.Fatalf("body = %q", got)
		}
	})
	mustFail(t, "fn f() { call(|x x) }", "expected |")
	mustFail(t, "fn f() { call(|1| x) }", "expected identifier")
}

func TestCaptureLists(t *testing.T) {
	file, id := exprOf(t, "[a, sink b, self] |x| x")
	if c := file.Exprs[id].Captures; len(c) != 3 || c[0].Name != "a" || c[0].Sink || c[1].Name != "b" || !c[1].Sink || c[2].Name != "self" {
		t.Fatalf("captures = %+v", c)
	}
	file, id = exprOf(t, "call(inout [n] || { n += 1 }, inout |x| x)")
	call := file.Exprs[id]
	if len(call.ArgModes) != 2 || call.ArgModes[0] != ast.ModeInout || call.ArgModes[1] != ast.ModeInout ||
		file.Exprs[call.Args[0]].Kind != ast.ExprLambda || file.Exprs[call.Args[1]].Kind != ast.ExprLambda {
		t.Fatalf("a closure lent with inout parsed as %+v", call)
	}
	mustFail(t, "fn f() { call([inout n] || n) }", "a capture is borrowed or taken with `sink`")
}

func TestCallableTypeErrors(t *testing.T) {
	mustFail(t, "fn f(g: extern \"Rust\" fn()) {}", "unsupported ABI")
	mustFail(t, "fn f(g: inout i32) {}", "`inout` in a type says how a callable is called")
}

func TestClosureTypes(t *testing.T) {
	file := mustParse(t, sourceFixture(t, "closure_types"))
	params := file.Decls[file.Top[0]].Params
	for i, want := range []struct {
		kind   ast.TypeKind
		invoke ast.ParamMode
	}{{ast.TypeFn, ast.ModeLet}, {ast.TypeFn, ast.ModeInout}, {ast.TypeFn, ast.ModeSink}, {ast.TypeCFn, ast.ModeLet}} {
		if got := file.Types[params[i].Type]; got.Kind != want.kind || got.Invoke != want.invoke {
			t.Errorf("parameter %d parsed as %+v", i, got)
		}
	}
	a := file.Types[params[0].Type]
	if len(a.Args) != 2 || a.ParamModes[1] != ast.ModeInout || a.ReturnType == ast.NoType {
		t.Fatalf("fn(i32, inout Buf) -> bool parsed as %+v", a)
	}
	if file.Types[params[1].Type].ReturnType != ast.NoType {
		t.Fatalf("inout fn() should have no return type")
	}
	if c := params[2]; c.Mode != ast.ModeSink || file.Types[c.Type].ParamModes[0] != ast.ModeSink {
		t.Fatalf("sink c: sink fn(sink File) parsed as %+v", c)
	}
	// In a parameter list, a leading mode is the parameter's; parentheses say how the callable passed is itself called.
	for i, want := range []struct{ mode, invoke ast.ParamMode }{
		{ast.ModeSink, ast.ModeLet}, {ast.ModeSink, ast.ModeSink}, {ast.ModeLet, ast.ModeInout},
		{ast.ModeInout, ast.ModeLet}, {ast.ModeSink, ast.ModeLet}, {ast.ModeLet, ast.ModeSink},
	} {
		outer := file.Types[file.Decls[file.Top[1]].Params[i].Type]
		if inner := file.Types[outer.Args[0]]; outer.ParamModes[0] != want.mode || inner.Kind != ast.TypeFn || inner.Invoke != want.invoke {
			t.Errorf("higher-order parameter %d parsed as %v %+v", i, outer.ParamModes[0], inner)
		}
	}
	// A type that is merely called Fn but has no parameter list is an ordinary named type.
	other := mustParse(t, sourceFixture(t, "named_fn_type"))
	if got := other.Types[other.Decls[other.Top[0]].Params[0].Type]; got.Kind != ast.TypeNamed || got.Name != "Fn" {
		t.Fatalf("bare Fn parsed as %+v", got)
	}
}

func TestSendableSyntax(t *testing.T) {
	file := mustParse(t, sourceFixture(t, "sendable"))
	impl := file.Decls[file.Top[0]]
	if !impl.Unsafe || impl.TraitName != "Sendable" || len(impl.Attrs) != 1 || impl.Attrs[0].Text != "only one thread holds it" {
		t.Fatalf("unsafe impl parsed as %+v", impl)
	}
	if d := file.Decls[file.Top[1]]; len(d.Attrs) != 1 || d.Attrs[0].Text != "it returns first" {
		t.Fatalf("@same_thread parsed as %+v", d.Attrs)
	}
	params := file.Decls[file.Top[2]].Params
	if a, b := file.Types[params[0].Type], file.Types[params[1].Type]; !a.Sendable || a.Invoke != ast.ModeSink || b.Sendable {
		t.Fatalf("closure types parsed as %+v and %+v", a, b)
	}
	if m := file.Decls[file.Decls[file.Top[3]].Methods[0]]; !m.Unsafe || !m.Borrow {
		t.Fatalf("unsafe borrow parsed as %+v", m)
	}
	mustFail(t, "fn f(x: @sendable i32) {}", "@sendable only applies to")
	mustFail(t, "fn f(x: @fast sink fn()) {}", "unknown attribute @fast on a type")
	mustFail(t, "unsafe struct S {}", "expected 'fn' or 'impl' after 'unsafe'")
	mustFail(t, "@derive(\"Eq\") struct S {}", "expected identifier")
}

// `borrow` is reserved for accessors and starts no type; the earlier spelling `Fn(...)` is gone.
func TestBorrowStartsNoType(t *testing.T) {
	for _, src := range []string{
		"fn f(g: borrow(i32)) {}\n",
		"fn f(g: Fn(i32)) {}\n",
		"fn f() { let borrow: i32 = 1 }\n",
	} {
		diags := &diag.Bag{}
		file := diag.NewFileSet().AddFile("neg.aster", []byte(src))
		parser.Parse(file.ID, lexer.Scan(file, diags), diags)
		if !diags.HasErrors() {
			t.Fatalf("%q parsed without an error", src)
		}
	}
}

func TestUnpack(t *testing.T) {
	file := mustParse(t, `fn f() {
    let P { a, b: _ } = sink p
    let lib.P {
        a: x
    } = make()
    let [m, _, n] = arr
}`)
	stmts := file.Stmts[file.Decls[file.Top[0]].Body].Stmts
	names := func(u *ast.Unpack) string {
		var parts []string
		for _, p := range u.Parts {
			parts = append(parts, p.Field+":"+p.Name)
		}
		return strings.Join(append(append([]string(nil), u.Qualifier...), u.Name), ".") + " " + strings.Join(parts, " ")
	}
	for i, want := range []struct {
		names       string
		array, sink bool
	}{{"P a:a b:_", false, true}, {"lib.P a:x", false, false}, {" :m :_ :n", true, false}} {
		s := file.Stmts[stmts[i]]
		if s.Kind != ast.StmtUnpack || names(s.Unpack) != want.names || s.Unpack.Array != want.array || s.Sink != want.sink {
			t.Errorf("statement %d parsed as %+v, %+v", i, s, s.Unpack)
		}
	}
	mustFail(t, "fn f() { let P { a: 1 } = p }", "expected identifier")
	mustFail(t, "fn f() { let P { a } }", "expected =")
	mustFail(t, "fn f() { let [a, b = p }", "expected ]")
}

func TestLinearSyntax(t *testing.T) {
	file := mustParse(t, "@linear struct A<@linear T, U> {}\nfn f(g: @linear @sendable sink fn(), h: sink fn()) {}")
	a := file.Decls[file.Top[0]]
	if len(a.Attrs) != 1 || a.Attrs[0].Name != "linear" || !a.TypeParams[0].Linear || a.TypeParams[1].Linear {
		t.Fatalf("@linear parsed as %+v", a)
	}
	params := file.Decls[file.Top[1]].Params
	if g, h := file.Types[params[0].Type], file.Types[params[1].Type]; !g.Linear || !g.Sendable || h.Linear {
		t.Fatalf("closure types parsed as %+v and %+v", g, h)
	}
	mustFail(t, "fn f(x: @linear i32) {}", "@linear only applies to sink fn")
	mustFail(t, "fn f(x: @linear inout fn()) {}", "only a sink fn can be @linear")
	mustFail(t, "fn f(x: @once sink fn()) {}", "unknown attribute @once on a type")
	mustFail(t, "fn f<@copy T>() {}", "unknown attribute @copy on a type parameter")
}
