package tests

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"aster-lang/internal/driver"
)

type panicLineCase struct {
	name    string
	imports string // packages, separated by spaces
	decls   string
	body    string // of the function that is run
	msg     string
	in      string // for a panic in another file, "<file>:<text of its line>"
}

const firstDecl = `fn first<T: Clone>(v: vec.Vec<T>) -> T {
    if v.is_empty() { panic("empty") } // IN
    return v[0].clone()
}
`

// A line that ends in AT is the call to name, and one that ends in IN the panic. Without AT, only the panic is named.
var panicLineCases = []panicLineCase{
	{name: "Option.expect", msg: "no players", in: "std/core/option.aster:Option.None => { panic(msg) }",
		body: "let a: Option<i32> = Option.None\n    a.expect(\"no players\") // AT"},
	{name: "Option.unwrap", imports: "std/vec", msg: "Option.unwrap: called on None", in: `std/core/option.aster:"Option.unwrap:`,
		body: "var v = vec.Vec<str>.new()\n    v.push(\"Ada\")\n    let a = v.get(0).unwrap()\n    let b = v.get(1).unwrap() // AT"},
	{name: "Result.expect", msg: "bad", in: "std/core/option.aster:Result.Err(_) => { panic(msg) }",
		body: "let a: Result<i32, str> = Result.Err(\"e\")\n    let b = a.expect(\"bad\") // AT"},
	{name: "Result.unwrap", msg: "Result.unwrap: called on Err", in: `std/core/option.aster:"Result.unwrap:`,
		body: "let a: Result<i32, str> = Result.Err(\"e\")\n    let b = a.unwrap() // AT"},
	{name: "Vec.remove", imports: "std/vec", msg: "Vec.remove: index out of bounds", in: `std/vec/vec.aster:"Vec.remove:`,
		body: "var v = vec.Vec<str>.new()\n    let b = v.remove(3) // AT"},
	{name: "Vec.insert", imports: "std/vec", msg: "Vec.insert: index out of bounds", in: `std/vec/vec.aster:"Vec.insert:`,
		body: "var v = vec.Vec<str>.new()\n    v.insert(3, \"\") // AT"},
	{name: "Vec.swap", imports: "std/vec", msg: "Vec.swap: index out of bounds", in: `std/vec/vec.aster:"Vec.swap:`,
		body: "var v = vec.Vec<str>.new()\n    v.swap(3, 1) // AT"},
	{name: "Vec.reserve", imports: "std/vec", msg: "Vec is too large", in: `std/vec/vec.aster:"Vec is too large"`,
		body: "var v = vec.Vec<i64>.new()\n    v.push(1)\n    v.reserve(18446744073709551615) // AT"},
	{name: "text.format", imports: "std/text", msg: "text.format needs as many parts as the template has {}", in: "std/text/text.aster:panic(",
		body: "let s = text.format(\"{} {}\", [\"a\"]) // AT"},
	{name: "core.split_at", imports: "std/core std/vec", msg: "split_at: mid is past the end of the slice", in: "std/core/core.aster:panic(\"split_at",
		body: "var v = vec.Vec<i32>.new()\n    core.split_at(inout v.as_slice(), 3, |a, b| {}) // AT"},
	{name: "Buffer.get", imports: "std/mem", msg: "Buffer index out of bounds", in: "std/mem/mem.aster:panic(\"Buffer index",
		body: "let b = mem.new_buffer(2)\n    let c = b.get(5) // AT"},
	{name: "Receiver.new", imports: "std/sync", msg: "a channel needs a capacity of at least 1", in: "std/sync/chan.aster:panic(",
		body: "let r = sync.Receiver<i32>.new(0) // AT"},
	{name: "test.eq", imports: "std/test", msg: "test.eq failed", in: `std/test/test.aster:"test.eq failed"`,
		body: "test.eq(1, 1)\n    test.eq(1, 2) // AT"},
	{name: "test.assert", imports: "std/test", msg: "no", in: "std/test/test.aster:    if !cond {\n        panic(msg)",
		body: "test.assert(true, \"yes\")\n    test.assert(false, \"no\") // AT"},

	{name: "a function", msg: "too much",
		decls: "fn take(have: i32, n: i32) -> i32 {\n    if n > have { panic(\"too much\") } // IN\n    return have - n\n}",
		body:  "let a = take(5, 3)\n    let b = take(a, 3) // AT"},
	{name: "a generic function", imports: "std/vec", msg: "empty", decls: firstDecl,
		body: "let a = first(vec.Vec<str>.new()) // AT"},
	{name: "called by a generic function", imports: "std/vec", msg: "empty",
		decls: firstDecl + "fn outer<T: Clone>(v: vec.Vec<T>) -> T {\n    return first(v) // AT\n}",
		body:  "let a = outer(vec.Vec<str>.new())"},
	{name: "a method with a type parameter of its own", msg: "never",
		decls: "struct Box<T> { x: T }\nimpl<T> Box<T> {\n    fn to<U>(self, f: fn(T) -> U) -> U {\n        panic(\"never\") // IN\n    }\n}",
		body:  "let b = Box<str> { x: \"a\" }\n    let n = b.to(|s| s.len()) // AT"},
	{name: "a static method", msg: "zero",
		decls: "struct Size { n: i32 }\nimpl Size {\n    fn new(n: i32) -> Size {\n        if n == 0 { panic(\"zero\") } // IN\n        return Size { n: n }\n    }\n}",
		body:  "let s = Size.new(0) // AT"},
	{name: "a view in a loop", imports: "std/vec", msg: "closed",
		decls: "struct Shelf { xs: vec.Vec<i32>, open: bool }\nimpl Shelf {\n    borrow all(self) -> Slice<i32> {\n        if !self.open { panic(\"closed\") } // IN\n        return self.xs.as_slice()\n    }\n}",
		body:  "let s = Shelf { xs: vec.Vec<i32>.new(), open: false }\n    for x in s.all() { } // AT"},
	{name: "in a match", msg: "bad",
		decls: "fn pick(o: Option<i32>) -> i32 {\n    match o {\n        Option.Some(n) => return n\n        Option.None => panic(\"bad\") // IN\n    }\n}",
		body:  "let n = 1 + pick(Option.None) // AT"},
	{name: "called by a closure", msg: "low",
		decls: "fn high(n: i32) -> i32 {\n    if n < 3 { panic(\"low\") } // IN\n    return n\n}\nfn call(f: fn() -> i32) -> i32 { return f() }",
		body:  "let n = call(|| high(1)) // AT"},
	{name: "only the direct call", msg: "deep",
		decls: "fn a() { panic(\"deep\") } // IN\nfn b() {\n    a() // AT\n}",
		body:  "b()"},
	{name: "a call of itself", msg: "end",
		decls: "fn down(n: i32) {\n    if n == 0 { panic(\"end\") } // IN\n    down(n - 1) // AT\n}",
		body:  "down(3)"},

	// These are not called at a line that says so.
	{name: "a closure", msg: "inside",
		decls: "fn call(f: fn()) { f() }",
		body:  "call(|| panic(\"inside\")) // IN"},
	{name: "a function used as a value", msg: "as a value",
		decls: "fn fail(n: i32) { panic(\"as a value\") } // IN\nfn call(f: fn(i32)) { f(1) }",
		body:  "call(fail)"},
	{name: "a function used as a C function pointer", msg: "from C",
		decls: "fn fail(n: i32) -> i32 { panic(\"from C\") } // IN\nfn call(f: extern \"C\" fn(i32) -> i32) -> i32 { unsafe { return f(1) } }",
		body:  "let n = call(fail)"},
	{name: "a method of a trait", msg: "shown",
		decls: "trait Show {\n    fn show(self)\n}\nstruct P { n: i32 }\nimpl Show for P {\n    fn show(self) { panic(\"shown\") } // IN\n}\nfn show_it<T: Show>(x: T) { x.show() }",
		body:  "show_it(P { n: 1 })"},
}

// `panic(msg)` names the line that called the function it is in, and then its own (SPEC §5.3).
func TestPanicNamesTheCall(t *testing.T) {
	t.Parallel()
	files := map[string]string{}
	var imports, calls strings.Builder
	want := map[string]string{}
	// expect notes what case arg prints, whose source is file.
	expect := func(arg, file string, c panicLineCase) {
		src := files[file]
		in := ""
		if stdFile, text, ok := strings.Cut(c.in, ":"); ok {
			in = fmt.Sprintf("%s:%d", stdFile, lineOf(t, readFile(t, "../"+stdFile), text)+strings.Count(text, "\n"))
		} else {
			in = fmt.Sprintf("%s:%d", file, lineOf(t, src, "// IN"))
		}
		want[arg] = fmt.Sprintf("panic at %s: %s\n", in, c.msg)
		if strings.Contains(src, "// AT") {
			want[arg] = fmt.Sprintf("panic at %s:%d: %s\n  in %s\n", file, lineOf(t, src, "// AT"), c.msg, in)
		}
	}
	for i, c := range panicLineCases {
		var src strings.Builder
		for _, path := range strings.Fields(c.imports) {
			fmt.Fprintf(&src, "import %q\n", path)
		}
		fmt.Fprintf(&src, "%s\npub fn run() {\n    %s\n}\n", c.decls, c.body)
		file := fmt.Sprintf("c%d/c.aster", i)
		files[file] = src.String()
		fmt.Fprintf(&imports, "import \"c%d\"\n", i)
		fmt.Fprintf(&calls, "    if arg == %q { c%d.run() }\n", c.name, i)
		expect(c.name, file, c)
	}
	files["lib/lib.aster"] = `pub fn check(n: i32) -> i32 {
    if n < 0 { panic("negative") } // IN
    return n
}
pub fn pointer() -> extern "C" fn(i32) -> i32 { return check }
`
	files["app/main.aster"] = imports.String() + `import "lib"
import "std/os"
fn same(a: extern "C" fn(i32) -> i32, b: extern "C" fn(i32) -> i32) -> bool { return a == b }
fn main() {
    let arg = os.args()[1].clone()
` + calls.String() + `    if arg == "another package" { let n = lib.check(-1) } // AT
    if arg == "one pointer" && same(lib.check, lib.pointer()) { os.exit(7) }
    if arg == "main" { panic("here") } // MAIN
}
`
	main := files["app/main.aster"]
	want["another package"] = fmt.Sprintf("panic at app/main.aster:%d: negative\n  in lib/lib.aster:2\n", lineOf(t, main, "// AT"))
	want["main"] = fmt.Sprintf("panic at app/main.aster:%d: here\n", lineOf(t, main, "// MAIN"))

	for _, release := range []bool{false, true} {
		t.Run(map[bool]string{false: "dev", true: "release"}[release], func(t *testing.T) {
			t.Parallel()
			root := writeProject(t, files)
			opts := packageOptions(t)
			opts.Release, opts.Output = release, filepath.Join(root, "program")
			if _, err := driver.BuildProject(root, "app", opts); err != nil {
				t.Fatal(err)
			}
			for arg, w := range want {
				out, _ := exec.Command(opts.Output, arg).CombinedOutput()
				if got := string(out); !strings.HasSuffix(got, w) || strings.Count(got, "panic at") != 1 {
					t.Errorf("%s: got\n%swant\n%s", arg, got, w)
				}
			}
			// A function has one address, whichever package takes it.
			one := exec.Command(opts.Output, "one pointer")
			if out, err := one.CombinedOutput(); one.ProcessState.ExitCode() != 7 {
				t.Errorf("a C function pointer from two packages: %v, want exit code 7\n%s", err, out)
			}
		})
	}
}
