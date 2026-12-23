package types_test

import (
	"fmt"
	"strings"
	"testing"

	"aster-lang/internal/ast"
	"aster-lang/internal/diag"
	"aster-lang/internal/lexer"
	"aster-lang/internal/parser"
	"aster-lang/internal/types"
)

func checkTypes(src string) string {
	fs := diag.NewFileSet()
	f := fs.AddFile("test.aster", []byte(src))
	diags := &diag.Bag{}
	toks := lexer.Scan(f, diags)
	file := parser.Parse(f.ID, toks, diags)
	types.Check(file, diags)
	return diags.Format(fs)
}

func TestUndefinedPrintFunctionHint(t *testing.T) {
	for _, name := range []string{"println", "print", "eprintln", "eprint", "unknown"} {
		t.Run(name, func(t *testing.T) {
			got := checkTypes(fmt.Sprintf(`fn main() { %s("hi") }`, name))
			if !strings.Contains(got, fmt.Sprintf("undefined function %q", name)) {
				t.Fatalf("missing undefined function diagnostic:\n%s", got)
			}
			if name == "unknown" {
				if strings.Contains(got, "did you mean") {
					t.Fatalf("unexpected hint:\n%s", got)
				}
			} else if !strings.Contains(got, fmt.Sprintf("did you mean io.%s? Add: import \"std/io\"", name)) {
				t.Fatalf("missing std/io hint:\n%s", got)
			}
		})
	}
}

func TestHardeningBTypeSoundnessRejections(t *testing.T) {
	cases := []struct {
		name string
		src  string
		want string
	}{
		{
			"@copy and Drop on generic struct",
			`@copy
struct Box<T> { x: T }
impl<T> Drop for Box<T> { fn drop(inout self) {} }
fn main() -> i32 { let b = Box<i32> { x: 1 }; return b.x }`,
			"cannot be @copy because it implements Drop",
		},
		{
			"@copy and Drop on generic enum",
			`@copy
enum Maybe<T> { One(T), None }
impl<T> Drop for Maybe<T> { fn drop(inout self) {} }
fn main() -> i32 { let m = Maybe<i32>.One(1); return 0 }`,
			"cannot be @copy because it implements Drop",
		},
		{
			"unsafe fn in trait impl",
			`trait T { fn f(self) -> i32 }
struct S { x: i32 }
impl T for S { unsafe fn f(self) -> i32 { return self.x } }
fn main() -> i32 { return 0 }`,
			"trait method \"f\" cannot be unsafe",
		},
		{
			"unsafe fn in Drop impl",
			`struct S { x: i32 }
impl Drop for S { unsafe fn drop(inout self) {} }
fn main() -> i32 { return 0 }`,
			"trait method \"drop\" cannot be unsafe",
		},
		{
			"owned closure created in unsafe block does not inherit unsafe",
			`unsafe fn danger() -> i32 { return 1 }
fn make() -> fn() -> i32 {
    unsafe { return || danger() }
}
fn main() -> i32 { return make()() }`,
			"call to unsafe function",
		},
		{
			"trait bound on generic struct declaration rejected",
			`trait T { fn f(self) -> i32 }
struct S<A: T> { a: A }
fn main() -> i32 { return 0 }`,
			"trait bounds belong on impl blocks",
		},
		{
			"trait bound on generic enum declaration rejected",
			`trait T { fn f(self) -> i32 }
enum E<A: T> { One(A) }
fn main() -> i32 { return 0 }`,
			"trait bounds belong on impl blocks",
		},
		{
			"extern C returning str rejected",
			`extern "C" fn getenv(name: str) -> str
fn main() -> i32 { return 0 }`,
			"cannot return str directly",
		},
		{
			"extern C inout parameter rejected",
			`extern "C" fn mutate(inout x: i32)
fn main() -> i32 { return 0 }`,
			"cannot use inout",
		},
		{
			"write through read-only borrow view rejected",
			`struct Bag { p: Ptr<i32> }
impl Bag {
    borrow view(self) -> Slice<i32> { unsafe { return self.p.as_slice(1) } }
}
fn main() -> i32 {
    var b = Bag { p: Ptr<i32>.null() }
    b.view()[0] = 1
    return 0
}`,
			"cannot mutate through read-only borrow accessor \"view\"",
		},
		{
			"inout through read-only borrow view rejected",
			`struct Bag { p: Ptr<i32> }
impl Bag {
    borrow view(self) -> Slice<i32> { unsafe { return self.p.as_slice(1) } }
}
fn touch(inout s: Slice<i32>) {}
fn main() -> i32 {
    var b = Bag { p: Ptr<i32>.null() }
    touch(inout b.view())
    return 0
}`,
			"cannot mutate through read-only borrow accessor \"view\"",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			errMsg := checkTypes(tc.src)
			if !strings.Contains(errMsg, tc.want) {
				t.Fatalf("got %q, want error containing %q", errMsg, tc.want)
			}
		})
	}
}

func TestHardeningBSelfInCompoundTypesAndMethodBodies(t *testing.T) {
	src := `
enum Maybe<T> { Some(T), None }

trait Cloneable {
    fn copy_maybe(self) -> Maybe<Self>
}

@copy
struct Counter { n: i32 }

impl Counter {
    fn next(self) -> Maybe<Self> {
        let copy: Self = Counter { n: self.n + 1 }
        return Maybe.Some(copy)
    }
}

impl Cloneable for Counter {
    fn copy_maybe(self) -> Maybe<Self> {
        return self.next()
    }
}

fn main() -> i32 {
    let c = Counter { n: 41 }
    match c.copy_maybe() {
        Maybe.Some(v) => { return v.n }
        Maybe.None => { return 0 }
    }
}
`
	if errMsg := checkTypes(src); errMsg != "" {
		t.Fatalf("unexpected error:\n%s", errMsg)
	}
}

func TestHardeningBClonerPreservesCallableReturnTypes(t *testing.T) {
	src := `
struct Holder {
    a: inout fn(i32) -> i64,
    b: extern "C" fn(bool) -> i32,
}
`
	fs := diag.NewFileSet()
	f := fs.AddFile("test.aster", []byte(src))
	diags := &diag.Bag{}
	file := parser.Parse(f.ID, lexer.Scan(f, diags), diags)
	if diags.HasErrors() {
		t.Fatalf("parse error:\n%s", diags.Format(fs))
	}
	dst := &ast.File{}
	cloner := ast.Cloner{Src: file, Dst: dst}
	clonedDecl := cloner.Decl(file.Top[0])
	d := dst.Decls[clonedDecl]
	if len(d.Fields) != 2 {
		t.Fatalf("expected 2 fields, got %d", len(d.Fields))
	}
	t0 := dst.Types[d.Fields[0].Type]
	t1 := dst.Types[d.Fields[1].Type]
	if t0.Kind != ast.TypeFn || t0.Invoke != ast.ModeInout || dst.Types[t0.ReturnType].Name != "i64" {
		t.Fatalf("cloned inout fn return type lost: %+v -> %+v", t0, dst.Types[t0.ReturnType])
	}
	if t1.Kind != ast.TypeCFn || dst.Types[t1.ReturnType].Name != "i32" {
		t.Fatalf("cloned extern \"C\" fn return type lost: %+v -> %+v", t1, dst.Types[t1.ReturnType])
	}
}

func TestUnsafeNamedFnToGenericClosureSingleDiagnostic(t *testing.T) {
	src := `
unsafe fn bad(x: i32) -> i32 { return x }
fn apply<T>(f: fn(T) -> T, sink x: T) -> T { return f(x) }
fn main() -> i32 {
    return apply(bad, 1)
}
`
	fs := diag.NewFileSet()
	f := fs.AddFile("test.aster", []byte(src))
	diags := &diag.Bag{}
	file := parser.Parse(f.ID, lexer.Scan(f, diags), diags)
	types.Check(file, diags)
	if len(diags.Diags) != 1 {
		t.Fatalf("expected 1 diagnostic, got %d:\n%s", len(diags.Diags), diags.Format(fs))
	}
	if !strings.Contains(diags.Diags[0].Msg, `unsafe function "bad" cannot be used as a value`) {
		t.Fatalf("unexpected diagnostic: %s", diags.Diags[0].Msg)
	}
}

func TestTestAttrValidation(t *testing.T) {
	cases := []struct {
		name     string
		filename string
		src      string
		want     string
	}{
		{
			"disallowed outside *_test.aster",
			"app.aster",
			"@test\nfn foo() {}\n",
			"@test is only allowed in *_test.aster files",
		},
		{
			"no arguments on @test",
			"foo_test.aster",
			"@test(fast)\nfn foo() {}\n",
			"@test does not take arguments",
		},
		{
			"no params",
			"foo_test.aster",
			"@test\nfn foo(x: i32) {}\n",
			"cannot take parameters",
		},
		{
			"no return value",
			"foo_test.aster",
			"@test\nfn foo() -> i32 { return 0 }\n",
			"cannot return a value",
		},
		{
			"not generic",
			"foo_test.aster",
			"@test\nfn foo<T>() {}\n",
			"cannot be generic",
		},
		{
			"not unsafe",
			"foo_test.aster",
			"@test\nunsafe fn foo() {}\n",
			"cannot be unsafe",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fs := diag.NewFileSet()
			f := fs.AddFile(tc.filename, []byte(tc.src))
			diags := &diag.Bag{}
			file := parser.Parse(f.ID, lexer.Scan(f, diags), diags)
			types.CheckWithImports("main", file, nil, fs, diags)
			got := diags.Format(fs)
			if !strings.Contains(got, tc.want) {
				t.Fatalf("got diagnostics:\n%s\nwant substring: %q", got, tc.want)
			}
		})
	}
}
