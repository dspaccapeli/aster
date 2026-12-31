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
		{"use", "use std::collections::HashMap;\nimport \"std/io\"\nfn f() {}", "write `import \"std/map\"`"},
		{"use after an import", "import \"std/io\"\nuse std::fs::{\n    self,\n    File\n};\nfn f() {}", "write `import \"std/fs\"`"},
		{"pub use", "pub use other::Thing\nfn f() {}", "Aster has no `use`"},
		{"derive", "#[derive(Debug, Clone)]\nstruct P { x: i32 }", "a struct or enum has Eq, Hash, Clone"},
		{"derive Copy", "fn g() {}\n#[derive(Clone, Copy)]\npub struct P { x: i32 }", "write `@copy`"},
		{"test attribute", "#[test]\nfn f() {}", "write `@test`"},
		{"attribute of a file", "#![allow(dead_code)]\nimport \"std/io\"\nfn f() {}", "leave it out"},
		{"attributes inside", "enum E {\n    #[default]\n    A,\n}", "leave it out"},
		{"attribute of a statement", "fn f() {\n    #[allow(unused)]\n    let x = 1\n}", "leave it out"},
		{"if as a value", "fn f() {\n    let y = if x == 1 { 1 } else if z { 2 } else { P { a: 3 } }\n    g(y)\n}", "`if` is a statement"},
		{"match as a value", "fn f() -> i32 {\n    return match x { 1 => 2, _ => 3 } + 1\n}", "`match` is a statement"},
		{"if as an argument", "fn f() { g(if x { 1 } else { 2 }, 3) }", "`if` is a statement"},
		{"if let", "fn f() {\n    if let Option.Some(v) = x { g(v) } else if y { h() } else { i() }\n}", "`let Option.Some(v) = x else { return }`"},
		{"if let Ok", "fn f() { if let Ok(value) = x { g(value) } }", "`let Result.Ok(value) = x else { return }`"},
		{"if let qualified", "fn f() { if let pkg.Event.Ready(value) = x { g(value) } }", "`match x { pkg.Event.Ready(value) => { ... }, _ => { ... } }`"},
		{"while let", "fn f() {\n    while let Some(v) = xs.pop() { g(v) }\n}", "`while true { let Option.Some(v) = x else { break } ... }`"},
		{"while let Err", "fn f() { while let Err(error) = x { g(error) } }", "`while true { let Result.Err(error) = x else { break } ... }`"},
		{"for with a counter", "fn f() {\n    for i := 0; i < n; i++ {\n        g(i)\n    }\n}", "write `for i in 0..n { ... }`"},
		{"for with range", "fn f() {\n    for i := range xs { g(i) }\n}", "write `for x in xs { ... }`"},
		{"for with an index", "fn f() {\n    for i, x := range xs { g(i, x) }\n}", "`for i in 0..xs.len() { ... }`"},
		{"for without end", "fn f() {\n    for { break }\n}", "`while true { ... }`"},
		{"loop", "fn f() {\n    loop {\n        break\n    }\n}", "write `while true { ... }`"},
		{"++", "fn f() {\n    x.n++\n    g()\n}", "write `x += 1`"},
		{"--", "fn f() { x-- }", "write `x -= 1`"},
		{"..=", "fn f() {\n    for i in 0..=n { g(i) }\n}", "write `0..n + 1`"},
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
			// Code that is still being typed must not make the parser panic or loop.
			for end := range tc.src {
				parse(tc.src[:end])
				parse(tc.src[end:])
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

func TestWordsOfOtherLanguagesAreOrdinaryNames(t *testing.T) {
	mustParse(t, "fn use(loop: i32, range: i32) -> i32 {\n    let x = loop--range\n    for i in 0..range { use(loop, i) }\n    return loop - -x\n}")
	mustParse(t, "fn f(mut: i32) -> i32 {\n    let y = mut & mut\n    var mut = y\n    mut = !mut\n    return g(mut, !(mut))\n}")
	mustParse(t, "struct loop { value: i32 }\nfn f() { loop {\n    value: 1\n}.show() }")
	mustParse(t, "struct loop {}\nfn f() { loop {}.show() }")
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
