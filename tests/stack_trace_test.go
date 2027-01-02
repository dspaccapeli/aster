package tests

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"
)

var traceFiles = map[string]string{
	"aster.pkg": "",
	"app/main.aster": `import "@acme/lib"
import "app/deep"
import "std/os"
import "std/thread"
import "std/vec"

struct Table<T> { rows: vec.Vec<T> }

impl<T: Clone> Table<T> {
    fn row(self, i: usize) -> T {
        return self.rows[i].clone() // row
    }
}

struct Grid { cells: vec.Vec<i32> }

impl Grid {
    borrow [i: usize](self) -> i32 {
        if i > 3 { panic("outside") }
        return self.cells[i]
    }

    fn sum(self) -> i32 {
        return self[7] + self[1] // sum
    }
}

trait Shape { fn area(self) -> i32 }
struct Square { side: i32 }
impl Shape for Square {
    fn area(self) -> i32 {
        return self.side * self.side // area
    }
}

fn total<T: Shape>(shape: T) -> i32 {
    return shape.area() + 1 // total
}

fn twice(f: fn(i32) -> i32) -> i32 {
    return f(f(1)) // twice
}

fn count(n: i32) -> i32 {
    if n == 0 { panic("deep") }
    return count(n - 1) + 1 // count
}

fn best(names: Slice<str>) -> str {
    let found = names.get(0)
    return found.expect("no names") // best
}

fn several(names: Slice<str>) -> i32 {
    let n = add( // several
        1,
        best(names).len() as i32, // argument
    )
    return n
}

fn add(a: i32, b: i32) -> i32 { return a + b }

fn main() {
    let which = os.args()[1].clone()
    let names = vec.Vec<str>.new()
    if which == "main" { panic("here") }
    if which == "std" { let s = best(names.as_slice()) } // std
    if which == "generic" { let n = Table<i32> { rows: vec.Vec<i32>.new() }.row(3) } // generic
    if which == "accessor" { let n = Grid { cells: vec.Vec<i32>.new() }.sum() } // accessor
    if which == "trait" { let n = total(Square { side: 100000 }) } // trait
    if which == "closure" {
        let n = twice(|n| { // closure
            if n == 2 { panic("two") } // two
            return n + 1
        })
    }
    if which == "expression" {
        let n = twice( // call
            |n| count(n), // expression
        )
    }
    if which == "sort" {
        var v = vec.from([3, 1])
        v.sort_by(|a, b| { // sort
            if a > 0 { panic("in sort") } // in sort
            return a - b
        })
    }
    if which == "recursion" { let n = count(50) } // recursion
    if which == "very deep" { let n = count(1000) }
    if which == "statement" { let n = several(names.as_slice()) } // statement
    if which == "package" { deep.outer() } // package
    if which == "dependency" { let n = lib.negate(-2147483647 - 1) } // dependency
    if which == "thread" {
        thread.spawn(|| { let s = best(vec.Vec<str>.new().as_slice()) }).join() // thread
    }
}
`,
	"app/deep/one.aster": "pub fn outer() {\n    inner(0) // outer\n}\n",
	"app/deep/two.aster": "fn inner(n: i32) {\n    if 1 / n == 1 { return } // inner\n}\n",
	"vendor/@acme/lib/lib.aster": "pub fn negate(a: i32) -> i32 {\n    return flip(a) // negate\n}\n\n" +
		"fn flip(a: i32) -> i32 {\n    return -a // flip\n}\n",
}

// at is the line of the trace for the line of file that ends in `// mark`.
type at struct{ file, mark, in string }

// The text after "called from:", and the panics that have none.
var traces = []struct {
	arg   string
	calls []at
}{
	{"main", nil}, // the message says it all
	{"std", []at{{"app/main.aster", "best", "best"}, {"app/main.aster", "std", "main"}}},
	{"generic", []at{{"app/main.aster", "row", "Table.row"}, {"app/main.aster", "generic", "main"}}},
	{"accessor", []at{{"app/main.aster", "sum", "Grid.sum"}, {"app/main.aster", "accessor", "main"}}},
	{"trait", []at{{"app/main.aster", "area", "Square.area"}, {"app/main.aster", "total", "total"}, {"app/main.aster", "trait", "main"}}},
	{"closure", []at{{"app/main.aster", "two", "a closure"}, {"app/main.aster", "twice", "twice"}, {"app/main.aster", "closure", "main"}}},
	{"expression", []at{{"app/main.aster", "count", "count"}, {"app/main.aster", "expression", "a closure"}, {"app/main.aster", "twice", "twice"}, {"app/main.aster", "call", "main"}}},
	{"recursion", []at{{"app/main.aster", "count", "count (50 times)"}, {"app/main.aster", "recursion", "main"}}},
	{"statement", []at{{"app/main.aster", "best", "best"}, {"app/main.aster", "several", "several"}, {"app/main.aster", "statement", "main"}}},
	{"package", []at{{"app/deep/two.aster", "inner", "inner"}, {"app/deep/one.aster", "outer", "outer"}, {"app/main.aster", "package", "main"}}},
	{"dependency", []at{{"@acme/lib/lib.aster", "flip", "flip"}, {"@acme/lib/lib.aster", "negate", "negate"}, {"app/main.aster", "dependency", "main"}}},
	{"thread", []at{{"app/main.aster", "best", "best"}, {"app/main.aster", "thread", "a closure"}}},
}

func wantTrace(t *testing.T, calls []at) string {
	t.Helper()
	if calls == nil {
		return ""
	}
	want := "called from:\n"
	for _, c := range calls {
		src, ok := traceFiles[c.file]
		if !ok {
			src = traceFiles["vendor/"+c.file]
		}
		want += fmt.Sprintf("  %s:%d  %s\n", c.file, lineOf(t, src, "// "+c.mark+"\n"), c.in)
	}
	return want
}

// split divides the output of a program that panicked into the panic's message and the trace. Spaces that align the trace go.
func splitTrace(out string) (msg, calls string) {
	i := strings.Index(out, "called from:\n")
	if i < 0 {
		return out, ""
	}
	return out[:i], regexp.MustCompile(`(:\d+) +`).ReplaceAllString(out[i:], "$1  ")
}

func buildTraced(t *testing.T, opts options) (root string) {
	t.Helper()
	root = writeProject(t, traceFiles)
	opts.Output = filepath.Join(root, "program")
	if err := buildProject(t, root, "app", opts); err != nil {
		t.Fatal(err)
	}
	return root
}

// runTraced runs what buildTraced built, with stack traces.
func runTraced(root, arg string, env ...string) ([]byte, error) {
	cmd := exec.Command(filepath.Join(root, "program"), arg)
	cmd.Env = append(append(os.Environ(), "ASTER_TRACE=1"), env...)
	return cmd.CombinedOutput()
}

// A panic in a dev build is followed by the calls that led to it (SPEC §5.3).
func TestStackTrace(t *testing.T) {
	t.Parallel()
	for _, san := range append([]string{""}, sanitizerModes()...) {
		t.Run("sanitizer="+san, func(t *testing.T) {
			t.Parallel()
			opts := options{}
			opts.Sanitizer = san
			root := buildTraced(t, opts)
			for _, tt := range traces {
				out, _ := runTraced(root, tt.arg)
				msg, calls := splitTrace(string(out))
				if want := wantTrace(t, tt.calls); !strings.HasPrefix(msg, "panic at ") || calls != want {
					t.Errorf("%s: got\n%swant after the message\n%s", tt.arg, out, want)
				}
			}

			// Functions of std are named as well.
			out, _ := runTraced(root, "sort")
			main := traceFiles["app/main.aster"]
			want := fmt.Sprintf(`^called from:
  app/main.aster:%d  a closure
(  std/vec/vec.aster:\d+  Vec.sort\w*
)+  app/main.aster:%d  main
$`, lineOf(t, main, "// in sort"), lineOf(t, main, "// sort"))
			if _, calls := splitTrace(string(out)); !regexp.MustCompile(want).MatchString(calls) {
				t.Errorf("sort: got\n%swant a trace that matches\n%s", out, want)
			}

			// A trace has an end.
			out, _ = runTraced(root, "very deep")
			if _, calls := splitTrace(string(out)); !regexp.MustCompile(`^called from:\n  \S+  count \(\d+ times\)\n  \.\.\.\n$`).MatchString(calls) {
				t.Errorf("very deep: got\n%s", out)
			}
		})
	}
}

// Where there can be no trace, the panic's message is all that a program prints.
func TestNoStackTrace(t *testing.T) {
	t.Parallel()
	message := fmt.Sprintf("panic at app/main.aster:%d: no names\n  in std/core/option.aster:%d\n",
		lineOf(t, traceFiles["app/main.aster"], "// best"), lineOf(t, readFile(t, "../std/core/option.aster"), "panic(msg)"))
	run := func(t *testing.T, root string, env ...string) string {
		t.Helper()
		out, err := runTraced(root, "std", env...)
		if err == nil {
			t.Error("the program did not panic")
		}
		return string(out)
	}
	dev := options{}

	t.Run("release", func(t *testing.T) {
		t.Parallel()
		opts := dev
		opts.Release = true
		root := buildTraced(t, opts)
		if out := run(t, root); out != message {
			t.Errorf("got\n%swant\n%s", out, message)
		}
		if strings.Contains(readFile(t, filepath.Join(root, "program")), "called from") || strings.Contains(readFile(t, filepath.Join(root, "program")), compiler(t)) {
			t.Error("a release program names the compiler")
		}
	})
	t.Run("without the compiler", func(t *testing.T) {
		t.Parallel()
		opts := dev
		opts.Compiler = copyCompiler(t)
		root := buildTraced(t, opts)
		if err := os.Remove(opts.Compiler); err != nil {
			t.Fatal(err)
		}
		if out := run(t, root); out != message {
			t.Errorf("got\n%swant\n%s", out, message)
		}
	})
	t.Run("turned off", func(t *testing.T) {
		t.Parallel()
		if out := run(t, buildTraced(t, dev), "ASTER_TRACE=0"); out != message {
			t.Errorf("got\n%swant\n%s", out, message)
		}
	})
	t.Run("sources that changed", func(t *testing.T) {
		t.Parallel()
		root := buildTraced(t, dev)
		main := filepath.Join(root, "app", "main.aster")
		writeFile(t, main, strings.Replace(readFile(t, main), "fn best(", "fn better(", 1))
		_, got := splitTrace(run(t, root))
		want := strings.Replace(wantTrace(t, traces[1].calls), "  best\n", "\n", 1) // the function has no name that is sure
		if got != want {
			t.Errorf("got\n%swant\n%s", got, want)
		}
	})
	t.Run("without the build's cache", func(t *testing.T) {
		if runtime.GOOS != "darwin" {
			t.Skip("the program has its debug information")
		}
		t.Parallel()
		root := buildTraced(t, dev)
		if err := os.RemoveAll(filepath.Join(root, ".aster-cache")); err != nil {
			t.Fatal(err)
		}
		if out := run(t, root); out != message {
			t.Errorf("got\n%swant\n%s", out, message)
		}
	})
}

// A program is linked again when the compiler that it starts is another one.
func TestStackTraceOfAnotherCompiler(t *testing.T) {
	t.Parallel()
	root := writeProject(t, map[string]string{"app/main.aster": "fn main() {}\n"})
	opts := options{}
	opts.Output = filepath.Join(root, "program")
	compilers := []string{copyCompiler(t), copyCompiler(t)}
	for _, opts.Compiler = range compilers {
		if err := buildProject(t, root, "app", opts); err != nil {
			t.Fatal(err)
		}
		program := readFile(t, opts.Output)
		for _, name := range compilers {
			if got := strings.Contains(program, name); got != (name == opts.Compiler) {
				t.Errorf("built by %q: names %q: %v", opts.Compiler, name, got)
			}
		}
	}
}

// copyCompiler puts a copy of the compiler in a folder of its own and returns its path.
func copyCompiler(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "aster")
	if err := os.WriteFile(path, []byte(readFile(t, compiler(t))), 0755); err != nil {
		t.Fatal(err)
	}
	return path
}

// `aster test` prints the trace of the values that it shows, and not one for each that it tried.
func TestStackTraceOfAProperty(t *testing.T) {
	t.Parallel()
	const src = `import "std/test"

fn grade(n: i64) {
    if n > 500000 { panic("large") }
}

@test
fn grades() {
    test.check(1000, |g| {
        grade(g.between(0, 1000000)) // call
        return true
    })
}
`
	got := runProperties(t, src, testOptions{Build: options{Trace: true}, Shrink: 2 * time.Minute})["grades"]
	msg, calls := splitTrace(got)
	if !strings.Contains(msg, "between 500001\n") || strings.Count(got, "called from:") != 1 {
		t.Errorf("got\n%s", got)
	}
	want := fmt.Sprintf(`^called from:
  p/p_test.aster:%d  a closure
(  std/test/property.aster:\d+  \w+
)+  p/p_test.aster:%d  grades
$`, lineOf(t, src, "// call"), lineOf(t, src, "test.check("))
	if !regexp.MustCompile(want).MatchString(calls) {
		t.Errorf("got\n%swant a trace that matches\n%s", calls, want)
	}
}
