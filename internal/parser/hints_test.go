package parser_test

import (
	"strings"
	"testing"

	"aster-lang/internal/ast"
)

// Each habit gets one error, which says what to write, and no others about what follows it.
func TestRustAndGoSyntaxHints(t *testing.T) {
	for _, tc := range []struct{ name, src, want string }{
		{"let mut", "fn f() {\n    let mut x: i32 = 1\n    x = 2\n}", "as in `var x = ...`"},
		{"mut parameter", "fn f(mut x: i32) {}", "Aster has no `mut`: write `inout`"},
		{"mut self", "impl P { fn f(mut self) {} }", "Aster has no `mut`: write `inout`"},
		{"&self", "impl P { fn f(&self) -> i32 { return self.n } }", "does not borrow with `&`: leave it out"},
		{"&mut self", "impl P { fn f(&mut self) { self.n = 1 } }", "as in `inout self`"},
		{"& parameter", "fn f(x: &P, y: i32) {}", "does not borrow with `&`: leave it out"},
		{"&mut parameter", "fn f(p: &mut P, y: i32) {}", "as in `inout p: ...`"},
		{"slice", "fn f(xs: [i32]) -> i32 { return 1 }", "is `Slice<T>`"},
		{"& argument", "fn f() { g(&x, 1) }", "a plain argument is already borrowed"},
		{"&mut argument", "fn f() { g(1, &mut x.y) }", "as in `f(inout x)`"},
		{"& value", "fn f() {\n    let y = &x\n    g(y)\n}", "no references to keep in a variable"},
		{"&mut value", "fn f() {\n    let y = &mut x\n    g(y)\n}", "no references to keep in a variable"},
		{"& field", "struct S { a: &str, b: i32 }", "no reference types"},
		{"& result", "fn f(x: P) -> &mut i32 { return x }", "no reference types"},
		{"& type argument", "fn f(x: Option<&str>) {}", "no reference types"},
		{"println!", "fn f() { println!(\"{} {}\", x, 1) }", "write `io.println(x)`, with import \"std/io\""},
		{"eprint!", "fn f() { eprint!(\"x\") }", "write `io.eprint(x)`"},
		{"format!", "fn f() { let s = format!(\"{}\", x) }", "write `text.format("},
		{"vec!", "fn f() { let v = vec![1, 2] }", "write `vec.from([a, b])`"},
		{"vec! repeat", "fn f() { let v = vec![0; 3] }", "write `vec.from([a, b])`"},
		{"panic!", "fn f() { panic!(\"x\") }", "write `panic(\"...\")`"},
		{"assert!", "fn f() { assert!(x == 1, \"x\") }", "`test.assert(condition, \"...\")`"},
		{"path", "fn f() { let v = Vec::new() }", "Aster has no `::`: write `.`"},
		{"long path", "fn f() { std::fs::read(x) }", "Aster has no `::`: write `.`"},
		{"path to a struct", "fn f() { let p = geo::Point { x: 1 } }", "Aster has no `::`: write `.`"},
		{"path type", "fn f(m: std::collections::HashMap<str, i32>) {}", "Aster has no `::`: write `.`"},
		{"path pattern", "fn f() {\n    match x {\n        Option::Some(v) => g(v),\n        _ => {},\n    }\n}", "Aster has no `::`: write `.`"},
		{"path in let else", "fn f() {\n    let Option::Some(v) = x else { return }\n    g(v)\n}", "Aster has no `::`: write `.`"},
		{"path to a trait", "impl fmt::Display for P {}", "Aster has no `::`: write `.`"},
		{"path of a generic type", "fn f() { let v = Vec<i32>::new() }", "Aster has no `::`: write `.`"},
		{"turbofish on a type", "fn f() { let v = Vec::<i32>.new() }", "right after the name, as in `vec.Vec<i32>.new()`"},
		{"turbofish on a type of a package", "fn f() { let v = vec.Vec::<i32>.new() }", "right after the name"},
		{"turbofish on a call", "fn f() { let n = parse::<i32>(s) + 1 }", "a call has no type arguments"},
		{"turbofish on a method", "fn f() { let n = s.parse::<Vec<i32>>()? }", "a call has no type arguments"},
		{":=", "fn f() {\n    x := 1\n    x = 2\n}", "write `let x = ...`, or `var x = ...`"},
		{"read through *", "fn f() { let y = 2 * *x }", "no references to follow with `*`"},
		{"write through *", "fn f() {\n    *x += 1\n    g(x)\n}", "no references to follow with `*`"},
		{"lifetime of a reference", "fn f(x: &'a str, y: i32) -> i32 { return y }", "a plain parameter is already"},
		{"lifetime of &mut self", "impl P { fn f(&'a mut self) {} }", "as in `inout self`"},
		{"static reference", "struct S { a: &'static str, b: i32 }", "no reference types"},
		{"lifetime parameter", "fn f<'a>(x: str) -> str { return x }", "no lifetimes: leave `'a` out"},
		{"lifetime and type parameter", "struct S<'a, T: Eq> { x: T }", "no lifetimes: leave `'a` out"},
		{"lifetime argument", "fn f(x: S<'_, i32>) {}", "no lifetimes: leave `'_` out"},
		{"lifetime bound", "fn f<T: 'static>(x: T) {}", "no lifetimes: leave `'static` out"},
		{"lifetime after a bound", "fn f<T: Eq + 'static>(x: T) {}", "no lifetimes: leave `'static` out"},
		{"other macro", "fn f() { my_macro!(1) }", "there is no `my_macro!`: call a function"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, errs := parse(tc.src)
			if !strings.Contains(errs, tc.want) {
				t.Errorf("expected an error containing %q, got:\n%s", tc.want, errs)
			}
			if n := strings.Count(errs, "error: "); n != 1 {
				t.Errorf("expected 1 error, got %d:\n%s", n, errs)
			}
		})
	}
}

func TestRustSyntaxIsReadAsWhatItStandsFor(t *testing.T) {
	file, _ := parse("fn f(x: &mut P, y: &P) {\n    let mut z = 1\n    g(&mut z, &y)\n}")
	fn := file.Decls[file.Top[0]]
	if fn.Params[0].Mode != ast.ModeInout || fn.Params[1].Mode != ast.ModeLet {
		t.Errorf("parameter modes: %v, %v", fn.Params[0].Mode, fn.Params[1].Mode)
	}
	stmts := file.Stmts[fn.Body].Stmts
	if kind := file.Stmts[stmts[0]].Kind; kind != ast.StmtVar {
		t.Errorf("`let mut` gave a statement of kind %v", kind)
	}
	call := file.Exprs[file.Stmts[stmts[1]].Expr]
	if call.ArgModes[0] != ast.ModeInout || call.ArgModes[1] != ast.ModeLet {
		t.Errorf("argument modes: %v", call.ArgModes)
	}
}

func TestMutIsAnOrdinaryName(t *testing.T) {
	mustParse(t, "fn f(mut: i32) -> i32 {\n    let y = mut & mut\n    var mut = y\n    mut = !mut\n    return g(mut, !(mut))\n}")
}

func TestRustPathsAndLifetimesAreReadAsWhatTheyStandFor(t *testing.T) {
	file, _ := parse("fn f<'a, 'b: 'a, T: 'a + Eq>(x: &'a std::vec::Vec<'b, T>) {\n    y := 1\n    Vec::<i32>::new()\n}")
	fn := file.Decls[file.Top[0]]
	if tps := fn.TypeParams; len(tps) != 1 || tps[0].Name != "T" || tps[0].Bound != "Eq" {
		t.Errorf("type parameters: %+v", fn.TypeParams)
	}
	if typ := file.Types[fn.Params[0].Type]; typ.Pkg != "vec" || typ.Name != "Vec" || len(typ.Args) != 1 {
		t.Errorf("parameter type: %+v", typ)
	}
	stmts := file.Stmts[fn.Body].Stmts
	if decl := file.Stmts[stmts[0]]; decl.Kind != ast.StmtVar || decl.Name != "y" {
		t.Errorf("`:=` gave %+v", decl)
	}
	callee := file.Exprs[file.Exprs[file.Stmts[stmts[1]].Expr].LHS]
	if callee.Kind != ast.ExprField || callee.Text != "new" || len(file.Exprs[callee.LHS].TypeArgs) != 1 {
		t.Errorf("`Vec::<i32>::new` gave %+v", callee)
	}
}

// A line that starts with an operator goes on with the line before, so it gets no hint about references.
func TestOperatorAtTheStartOfALineIsNoReference(t *testing.T) {
	for _, op := range []string{"*", "&"} {
		mustFail(t, "fn f() {\n    let x = a\n        "+op+" b\n}", "expected expression, got "+op)
	}
}
