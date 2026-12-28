package tests

import (
	"bytes"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"aster-lang/internal/diag"
	"aster-lang/internal/driver"
)

// Every place where a todo() may stand, each reached by running the program with the case's number.
const todoProgram = `import "std/io"
import "std/os"
import "std/vec"

enum AuthError { Bad(str), Expired }
struct Res { name: str, n: i64 }
impl Drop for Res { fn drop(inout self) { io.println("dropped") } }
impl Res { borrow numbers(self) -> Slice<i64> { return todo("borrowed view") } }
struct Big { v: vec.Vec<i64>, r: Res }

fn number() -> i64 { return todo() }
fn text() -> str { return todo("text") }
fn result(raw: str) -> Result<i64, AuthError> { return todo(raw) }
fn statement() -> i64 { todo("statement") }
fn nothing() { todo() }
fn owned() -> Big { return Big { v: vec.Vec<i64>.new(), r: todo("field") } }
fn keep<T>(sink x: T) -> T { return todo("generic") }
fn two(a: i64, b: str) -> i64 { return a + (b.len() as i64) }
fn noisy() -> i64 { io.println("first"); return 1 }
fn length(s: Slice<i64>) -> usize { return s.len() }
fn call(f: fn(i64) -> i64) -> i64 { return f(1) }
fn call_owned(sink f: sink fn(i64) -> i64) -> i64 { return f(1) }
fn both(a: bool) -> bool { return a && todo("lazy") }
fn consume(sink r: Res) {}
fn branch(a: bool) -> i64 {
    let r = Res { name: "a", n: 1 }
    if a {
        consume(sink r)
        todo("branch")
    }
    return r.n
}

fn main() {
    let args = os.args()
    let which = args[1]
    if which == "number" { number() }
    if which == "text" { io.println(text()) }
    if which == "result" { match result("x") { Result.Ok(_) => {}, Result.Err(_) => {} } }
    if which == "statement" { statement() }
    if which == "nothing" { nothing() }
    if which == "owned" { let b = owned() }
    if which == "generic" { let s = keep(which) }
    if which == "argument" { io.println(two(noisy(), todo("argument"))) }
    if which == "slice" { io.println(length(todo("slice"))) }
    if which == "borrowed view" { let r = Res { name: "a", n: 1 }; r.numbers() }
    if which == "lent" { io.println(call(todo("lent"))) }
    if which == "sink" { io.println(call_owned(todo("sink"))) }
    if which == "closure" { io.println(call(|x| todo("closure"))) }
    if which == "operand" { io.println(noisy() + todo("operand")) }
    if which == "let" { let r: Res = todo("let") }
    if which == "assign" {
        var r = Res { name: "a", n: 1 }
        r = todo("assign")
    }
    if which == "option" { let o: Option<Res> = Option.Some(todo("option")) }
    if which == "condition" { while todo("condition") {} }
    if which == "branch" { io.println(branch(false)); branch(true) }
    if which == "lazy" {
        io.println(both(false))
        io.println(both(true))
    }
}
`

func TestTodoPanicsWhenReached(t *testing.T) {
	t.Parallel()
	bin := filepath.Join(t.TempDir(), "app")
	root := writeProject(t, map[string]string{"app/main.aster": todoProgram})
	opts := packageOptions(t)
	opts.Output = bin
	if _, err := driver.BuildProject(root, "app", opts); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ arg, before, msg string }{
		{"number", "", "not yet implemented"},
		{"text", "", "not yet implemented: text"},
		{"result", "", "not yet implemented: x"},
		{"statement", "", "not yet implemented: statement"},
		{"nothing", "", "not yet implemented"},
		{"owned", "", "not yet implemented: field"},
		{"generic", "", "not yet implemented: generic"},
		{"argument", "first\n", "not yet implemented: argument"},
		{"slice", "", "not yet implemented: slice"},
		{"borrowed view", "", "not yet implemented: borrowed view"},
		{"lent", "", "not yet implemented: lent"},
		{"sink", "", "not yet implemented: sink"},
		{"closure", "", "not yet implemented: closure"},
		{"operand", "first\n", "not yet implemented: operand"},
		{"let", "", "not yet implemented: let"},
		{"assign", "", "not yet implemented: assign"},
		{"option", "", "not yet implemented: option"},
		{"condition", "", "not yet implemented: condition"},
		{"branch", "dropped\n1\ndropped\n", "not yet implemented: branch"},
		{"lazy", "false\n", "not yet implemented: lazy"},
	} {
		t.Run(tc.arg, func(t *testing.T) {
			out, err := exec.Command(bin, tc.arg).CombinedOutput()
			if err == nil {
				t.Fatalf("the program did not stop:\n%s", out)
			}
			want := `todo()`
			if _, m, ok := strings.Cut(tc.msg, ": "); ok && tc.arg != "result" {
				want = fmt.Sprintf("todo(%q)", m)
			} else if tc.arg == "result" {
				want = "todo(raw)"
			} else if tc.arg == "nothing" {
				want = "fn nothing()"
			}
			line := 1 + strings.Count(todoProgram[:strings.Index(todoProgram, want)], "\n")
			if start := fmt.Sprintf("%spanic at app/main.aster:%d: %s\n", tc.before, line, tc.msg); !strings.HasPrefix(string(out), start) {
				t.Errorf("got:\n%s\nwant it to start with:\n%s", out, start)
			}
		})
	}
}

func TestTodoRejectedInRelease(t *testing.T) {
	t.Parallel()
	const app = "import \"lib\"\n\nfn main() { lib.f() }\n"
	for _, tc := range []struct {
		name, lib, appTail string
		want               []string
	}{
		{"value", "pub fn f() -> i64 { return todo() }\n", "", []string{"lib.aster:1:", "a value of type i64 goes here"}},
		{"statement", "pub fn f() { todo(\"later\") }\n", "", []string{"this code is still to be written"}},
		{"every one", "pub fn f() -> i64 { return todo() }\nfn g() -> str { return todo() }\n", "fn h() -> bool { return todo() }\n", []string{"type i64", "type str", "main.aster:4:", "type bool"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			root := writeProject(t, map[string]string{"lib/lib.aster": tc.lib, "app/main.aster": app + tc.appTail})
			opts := packageOptions(t)
			opts.Output = filepath.Join(t.TempDir(), "app")
			if _, err := driver.BuildProject(root, "app", opts); err != nil {
				t.Fatalf("a dev build must work: %v", err)
			}
			// The dev build is cached, which must not hide the todo.
			opts.Release = true
			_, err := driver.BuildProject(root, "app", opts)
			if err == nil {
				t.Fatal("the release build accepted a todo()")
			}
			for _, w := range tc.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("error lacks %q:\n%v", w, err)
				}
			}
		})
	}
}

// Each todo is reported once, however often generic code is used, and again when the build is cached.
func TestTodoWarnings(t *testing.T) {
	t.Parallel()
	root := writeProject(t, map[string]string{
		"lib/lib.aster": `pub struct Box<T> { pub x: T }
impl<T> Box<T> {
    pub fn get(self) -> T { return todo("box") }
}
pub fn id<T>(sink x: T) -> T { return todo() }
`,
		"app/main.aster": `import "lib"

fn later() { todo("later") }
fn main() {
    let a = lib.id(1)
    let b = lib.id("s")
    let c = lib.Box<i64> { x: 1 }.get()
    let d = lib.Box<str> { x: "" }.get()
    let f: fn(i64) -> i64 = |x| todo()
    if a == 1 && b == "" && c == 1 && d == "" { f(1) }
    later()
}
`})
	opts := packageOptions(t)
	opts.Output = filepath.Join(t.TempDir(), "app")
	for _, build := range []string{"first", "cached"} {
		var warnings bytes.Buffer
		opts.Warn = func(m diag.Message) { warnings.WriteString(m.Rendered) }
		if _, err := driver.BuildProject(root, "app", opts); err != nil {
			t.Fatal(err)
		}
		got := warnings.String()
		for want, n := range map[string]int{
			"warning: ":                          4,
			"a value of type T goes here":        2,
			"a value of type i64 goes here":      1,
			"this code is still to be written":   1,
			"warning: not yet implemented: this": 1,
		} {
			if c := strings.Count(got, want); c != n {
				t.Errorf("%s build: %q is there %d times, want %d:\n%s", build, want, c, n, got)
			}
		}
	}

	// A release build only has the errors.
	var warnings bytes.Buffer
	opts.Warn = func(m diag.Message) { warnings.WriteString(m.Rendered) }
	opts.Release = true
	if _, err := driver.BuildProject(root, "app", opts); err == nil || warnings.Len() > 0 {
		t.Errorf("release build: error %v, warnings:\n%s", err, warnings.String())
	}
}

func TestTodoErrors(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, src, want string }{
		{"no type", "fn main() { let x = todo() }", "cannot tell which type this todo() stands for"},
		{"receiver", "fn main() { todo().len() }", "cannot tell which type this todo() stands for"},
		{"type parameter", "fn id<T>(sink x: T) {}\nfn main() { id(todo()) }", "cannot tell which type this todo() stands for"},
		{"message", "fn main() { todo(1) }", "todo expects str, got i32"},
		{"arguments", "fn main() { todo(\"a\", \"b\") }", "todo expects at most 1 argument"},
		{"constant", "const N: i64 = todo()\nfn main() {}", "constant"},
		{"inout", "fn f(inout x: i64) {}\nfn main() { f(inout todo()) }", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, msg, err := driver.CheckSource("main.aster", []byte(tc.src+"\n"))
			if err == nil {
				t.Fatal("no error")
			}
			if !strings.Contains(msg+err.Error(), tc.want) {
				t.Errorf("got %s %v, want %q", msg, err, tc.want)
			}
		})
	}
}

// A program's own function or callable named todo comes first, in a release build too.
func TestTodoOfTheProgram(t *testing.T) {
	t.Parallel()
	root := writeProject(t, map[string]string{"app/main.aster": `import "std/io"

fn todo(n: i64) -> i64 { return n + 1 }
fn call(todo: fn(str) -> str) -> str { return todo("local") }

fn main() {
    io.println(todo(1))
    io.println(call(|s| s))
}
`})
	opts := packageOptions(t)
	opts.Output = filepath.Join(t.TempDir(), "app")
	opts.Release = true
	if _, err := driver.BuildProject(root, "app", opts); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(opts.Output).CombinedOutput(); err != nil || string(out) != "2\nlocal\n" {
		t.Errorf("got %q, %v", out, err)
	}
}
