package tests

import (
	"strings"
	"testing"

	"aster-lang/internal/driver"
)

const defaultsLib = `
const SECRET = 7
pub const PORT: u16 = 80
pub struct Conf { pub port: u16 = PORT + 1, pub host: str = "a text that is too long to be kept inline", pub on: bool = !false, pub n: i32 }
pub struct Sealed { pub a: i32 = 1, b: i32 = SECRET }
impl Sealed {
    pub fn new() -> Sealed { return Sealed {} }
    pub fn sum(self) -> i32 { return self.a + self.b }
}
pub struct Box<T> { pub v: T, pub n: i32 = SECRET * 2, pub name: str = "box" }
pub fn wrap<T>(sink v: T) -> Box<T> { return Box { v: v } }
`

const defaultsApp = `import "std/io"
import "std/vec"
import "lib"

const LOW: i64 = 1
@copy
struct Limits {
    low: i64 = LOW << 40, high: i32 = -2147483648
    part: f32 = -1.5
}
struct File { id: i32 }
impl Drop for File { fn drop(inout self) { io.println(self.id) } }
struct Job { file: File, retries: i32 = 3, tag: str = "none" }
fn file(id: i32) -> File { return File { id: id } }
fn show(c: lib.Conf) { io.println(c) }
fn no() -> Option<File> { return Option.None }
fn early() -> Option<Job> {
    let j = Job { tag: "t", file: no()? }
    return Option.Some(j)
}

fn main() -> i32 {
    show(lib.Conf { n: 1 })
    show(lib.Conf { n: 2, host: "h", port: 1, on: false })
    io.println(lib.Sealed.new().sum())
    let b: lib.Box<str> = lib.Box { v: "t" }
    io.println(b)
    io.println(lib.wrap(5))
    io.println(lib.Box<bool> { v: true, n: 0 })
    io.println(Limits {})
    if (Limits {}) == (Limits { part: -1.5 }) { io.println("equal") }
    var j = Job { file: file(1) }
    j.tag = "new"
    io.println(j.retries)
    io.println(j.tag)
    let jobs = vec.Vec<Job>.new().with(Job { file: file(2) }).with(sink j)
    io.println(jobs[0].tag)
    io.println(early().is_none())
    return 0
}
`

const defaultsWant = `Conf { port: 81, host: a text that is too long to be kept inline, on: true, n: 1 }
Conf { port: 1, host: h, on: false, n: 2 }
8
Box { v: t, n: 14, name: box }
Box { v: 5, n: 14, name: box }
Box { v: true, n: 0, name: box }
Limits { low: 1099511627776, high: -2147483648, part: -1.5 }
equal
3
new
none
true
1
2
`

// A struct literal may leave out the fields that have a default, also of a generic struct and of another package's.
func TestDefaultFieldValues(t *testing.T) {
	t.Parallel()
	root := writeProject(t, map[string]string{"lib/lib.aster": defaultsLib, "app/main.aster": defaultsApp})
	for _, san := range append([]string{""}, sanitizerModes()...) {
		if code, out := runSanitized(t, sanitizedPackage(t, root+"/app", san)); code != 0 || out != defaultsWant {
			t.Fatalf("%s: exit %d, output:\n%s", san, code, out)
		}
	}
	opts := packageOptions(t)
	opts.Release, opts.Output = true, root+"/bin"
	if _, err := driver.BuildProject(root, "app", opts); err != nil {
		t.Fatal(err)
	}
	if code, out := runSanitized(t, opts.Output); code != 0 || out != defaultsWant {
		t.Fatalf("release: exit %d, output:\n%s", code, out)
	}
}

func TestDefaultFieldErrors(t *testing.T) {
	t.Parallel()
	const main = "\nfn main() -> i32 { return 0 }\n"
	cases := []struct{ name, src, want string }{
		{"a call", "fn f() -> i32 { return 1 }\nstruct S { x: i32 = f() }", "a default can only use literals, operators, casts and other constants"},
		{"another field", "struct S { a: i32, b: i32 = a }", `undefined identifier "a"`},
		{"another type", `struct S { x: i32 = "a" }`, `cannot initialize "x" of type i32 with value of type str`},
		{"a constant of another type", "const N = 1\nstruct S { x: i64 = N }", `cannot initialize "x" of type i64 with value of type i32`},
		{"too large", "struct S { x: u8 = 256 }", "256 does not fit in u8"},
		{"a panic", "struct S { x: i32 = 1 / 0 }", "division by zero"},
		{"an Option of a type parameter", "struct S<T> { x: Option<T> = Option.None }", `field "x" of type Option<T> cannot have a default: a default is a constant`},
		{"a type parameter", "struct S<T> { x: T = 1 }", `field "x" of type T cannot have a default`},
		{"in a generic struct", "struct S<T> { x: T, n: i32 = true }", `cannot initialize "n" of type i32 with value of type bool`},
		{"a field without one", "struct S { a: i32 = 1, b: i32 }\nfn f() { let s = S {} }", `missing field "b" in struct literal S`},
		{"a private field with one", "import \"lib\"\nfn f() { let s = lib.Sealed { a: 1 } }", `missing field "b" in struct literal`},
		{"a private field says why", "import \"lib\"\nfn f() { let s = lib.Sealed {} }", "it is private, so only package lib can write this literal"},
		{"not after an error", "struct S { x: i32 = true }\nfn f() { let s = S {} }", `cannot initialize "x"`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := writeProject(t, map[string]string{"lib/lib.aster": defaultsLib, "app/main.aster": tc.src + main})
			err := driver.CheckProject(root, "app", packageOptions(t))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("want an error containing %q, got: %v", tc.want, err)
			}
			if n := strings.Count(err.Error(), "error:"); n != 1 {
				t.Errorf("want one error, got:\n%v", err)
			}
		})
	}
}
