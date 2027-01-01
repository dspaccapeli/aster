package tests

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"aster-lang/internal/driver"
)

// failuresOf runs the tests in src and returns their results by name.
func failuresOf(t *testing.T, src string, opts driver.TestOptions) (results map[string]driver.TestCaseResult, file string) {
	t.Helper()
	dir := writeProject(t, map[string]string{"p/p_test.aster": src})
	opts.Stdout = &strings.Builder{}
	sum, err := driver.RunTests(filepath.Join(dir, "p"), opts)
	if err != nil {
		t.Fatalf("RunTests: %v", err)
	}
	results = make(map[string]driver.TestCaseResult)
	for _, r := range sum.Results {
		results[r.Name] = r
	}
	return results, filepath.Join(dir, "p", "p_test.aster")
}

// The parts of a failure come from the test itself, so what the values look like as text does not matter.
func TestFailureDetails(t *testing.T) {
	t.Parallel()
	const src = `import "std/io"
import "std/test"

struct Name { first: str, last: str }

fn check_name(n: Name) {
    panic("bad name:\n")
}

@test
fn passes() {
    test.eq(1, 1)
    test.ne(1, 2)
}

@test
fn text_like_the_message() { test.eq("1, want 2\nassertion failed: got 3", ", want ") }

@test
fn structs() { test.eq(Name { first: "a", last: "b" }, Name { first: "a", last: "" }) }

@test
fn no_text() { test.ne("", "") }

@test
fn zero_bytes() { test.eq("a\0b", "a") }

@test
fn a_panic() { check_name(Name { first: "", last: "" }) }

@test
fn message_with_fake_locations() {
    panic("real message\npanic at fake.aster:999: fake panic\n  in fake.aster:111\ncalled from:\nlast line\n")
}

@test
fn actual_index_panic() {
    let s = "x"
    _ = s[2]
}

@test
fn exits() {
    io.println("panic at the disco")
    test.assert(false, "no")
}

@test
fn generated() {
    test.check(100, |g| {
        let s = g.text("\"é")
        let n = g.between(0, 9)
        test.assert(s.len() < 3 || n < 2, "both")
        return true
    })
}

@test
fn many_values() {
    test.check(1, |g| {
        for _ in 0..60 { _ = g.any_bool() }
        return false
    })
}

@test
fn no_values() { test.check(1, |g| false) }
`
	for _, san := range append([]string{""}, sanitizerModes()...) {
		got, file := failuresOf(t, src, driver.TestOptions{Build: testBuildOpts(t, san), Shrink: 2 * time.Minute}) // the smallest values, on a slow machine too
		for name, want := range map[string]*driver.Assertion{
			"passes":                nil,
			"text_like_the_message": {Op: "eq", Got: "1, want 2\nassertion failed: got 3", Want: ", want "},
			"structs":               {Op: "eq", Got: "Name { first: a, last: b }", Want: "Name { first: a, last:  }"},
			"no_text":               {Op: "ne"},
			"zero_bytes":            {Op: "eq", Got: "a\x00b", Want: "a"},
			"a_panic":               nil,
			"generated":             nil,
		} {
			r, ok := got[name]
			if a := r.Assertion; !ok || (a == nil) != (want == nil) || a != nil && (a.Op != want.Op || a.Got != want.Got || a.Want != want.Want) {
				t.Errorf("sanitizer %q: %s: got %+v, want %+v", san, name, a, want)
			}
		}

		if r := got["passes"]; !r.Passed || r.Panic != nil || r.Counterexample != nil {
			t.Errorf("sanitizer %q: passes: %+v", san, r)
		}
		line := func(text string) int { return strings.Count(src[:strings.Index(src, text)], "\n") + 1 }
		for name, want := range map[string]driver.Panic{
			"structs": {Message: "test.eq failed", At: driver.Place{File: file, Line: line("fn structs")}},
			"exits":   {Message: "no", At: driver.Place{File: file, Line: line("test.assert(false")}},
		} {
			if p := got[name].Panic; p == nil || p.Message != want.Message || p.At != want.At || p.In == nil || filepath.Base(p.In.File) != "test.aster" {
				t.Errorf("sanitizer %q: %s: panic %+v, want %+v", san, name, p, want)
			}
		}
		if p := got["a_panic"].Panic; p == nil || p.Message != "bad name:\n" || p.At.File != file || p.At.Line != line("fn a_panic") || p.In == nil || *p.In != (driver.Place{File: file, Line: line(`panic("bad`)}) {
			t.Errorf("sanitizer %q: a_panic: %+v", san, p)
		}

		for _, tc := range []struct {
			name, source, message string
		}{
			{"message_with_fake_locations", `panic("real message`, "real message\npanic at fake.aster:999: fake panic\n  in fake.aster:111\ncalled from:\nlast line\n"},
			{"actual_index_panic", "_ = s[2]", "index 2 out of bounds (len 1)"},
		} {
			p := got[tc.name].Panic
			if p == nil || p.Message != tc.message || p.At != (driver.Place{File: file, Line: line(tc.source)}) || p.In != nil {
				t.Errorf("sanitizer %q: %s: panic %+v", san, tc.name, p)
			}
		}

		c := got["generated"].Counterexample
		if want := []driver.GeneratedValue{{Method: "text", Value: `"\"é"`}, {Method: "between", Value: "2"}}; c == nil || !c.Shrunk || c.Run == 0 || !slices.Equal(c.Values, want) {
			t.Errorf("sanitizer %q: generated: %+v, want the values %v", san, c, want)
		}
		if c := got["many_values"].Counterexample; c == nil || !c.Truncated || len(c.Values) != 50 {
			t.Errorf("sanitizer %q: many_values: %+v", san, c)
		}
		if c := got["no_values"].Counterexample; c == nil || c.Truncated || len(c.Values) != 0 || !c.Shrunk {
			t.Errorf("sanitizer %q: no_values: %+v", san, c)
		}
	}
}

func TestCounterexampleOfAPropertyThatDoesNotEnd(t *testing.T) {
	t.Parallel()
	const src = `import "std/test"

@test
fn hangs() {
    test.check(100, |g| {
        let n = g.between(500, 1000)
        while n >= 500 {}
        return true
    })
}
`
	// Long enough for the program to start and draw a value on a busy machine.
	got, _ := failuresOf(t, src, driver.TestOptions{Build: testBuildOpts(t, ""), Timeout: 3 * time.Second})
	r := got["hangs"]
	if c := r.Counterexample; !r.TimedOut || c == nil || c.Shrunk || c.Flaky || len(c.Values) != 1 || c.Values[0].Method != "between" {
		t.Errorf("got %+v, with %+v", r, r.Counterexample)
	}
}

func TestCounterexampleOfAPropertyThatFailsOnce(t *testing.T) {
	t.Parallel()
	src := strings.ReplaceAll(`import "std/fs"
import "std/test"

@test
fn fails_once() {
    test.check(100, |g| {
        let n = g.between(0, 9)
        if n != 7 || fs.exists("MARK") { return true }
        _ = fs.write_file("MARK", "")
        test.eq(n, 8)
        return true
    })
}
`, "MARK", filepath.ToSlash(filepath.Join(t.TempDir(), "mark")))
	got, _ := failuresOf(t, src, driver.TestOptions{Build: testBuildOpts(t, "")})
	r := got["fails_once"]
	if c := r.Counterexample; c == nil || !c.Flaky || c.Shrunk || len(c.Values) != 0 {
		t.Errorf("counterexample: %+v", c)
	}
	// What the run said that did fail is not lost.
	if a := r.Assertion; a == nil || !reflect.DeepEqual(*a, driver.Assertion{Op: "eq", Got: "7", Want: "8"}) || r.Panic == nil || r.Panic.Message != "test.eq failed" {
		t.Errorf("assertion %+v, panic %+v", a, r.Panic)
	}
}

// A test may run a program that panics, as this one runs itself. That is not the panic of the test.
func TestFailureDetailsWithoutThoseOfOtherPrograms(t *testing.T) {
	t.Parallel()
	const src = `import "std/os"
import "std/test"

fn run_child() -> bool {
    var c = os.Command.new(os.executable().unwrap())
    c.args(["--run", "child"])
    return c.output().unwrap().exit.is_ok()
}

@test
fn child() { test.eq("of the child", "") }

@test
fn runs_it() { test.eq(run_child(), true) }

@test
fn runs_it_and_ends() {
    _ = run_child()
    os.exit(3)
}

@test
fn runs_it_for_a_property() {
    test.check(50, |g| {
        _ = run_child()
        let n = g.between(0, 9)
        if n > 6 { panic("another mistake") }
        return n < 5
    })
}
`
	got, file := failuresOf(t, src, driver.TestOptions{Build: testBuildOpts(t, ""), Shrink: 2 * time.Minute}) // as above
	line := strings.Count(src[:strings.Index(src, "fn runs_it()")], "\n") + 1
	r := got["runs_it"]
	if r.Assertion == nil || !reflect.DeepEqual(*r.Assertion, driver.Assertion{Op: "eq", Got: "false", Want: "true"}) || r.Panic == nil || r.Panic.At != (driver.Place{File: file, Line: line}) {
		t.Errorf("runs_it: assertion %+v, panic %+v", r.Assertion, r.Panic)
	}
	if r := got["runs_it_and_ends"]; r.Passed || r.Assertion != nil || r.Panic != nil {
		t.Errorf("runs_it_and_ends: %+v", r)
	}
	// Both mistakes come after the same panic of the child, but the smallest values are for the one found first.
	r = got["runs_it_for_a_property"]
	want := map[string]string{"the property is false": "5", "another mistake": "7"}
	if c := r.Counterexample; r.Panic == nil || c == nil || len(c.Values) != 1 || c.Values[0].Value != want[r.Panic.Message] {
		t.Errorf("runs_it_for_a_property: panic %+v, counterexample %+v", r.Panic, c)
	}
}

// Only a test that `aster test` runs writes a report.
func TestOtherProgramsWriteNoTestReport(t *testing.T) {
	t.Parallel()
	dir := writeProject(t, map[string]string{"p/main.aster": "import \"std/test\"\nfn main() { test.eq(1, 2) }\n"})
	opts := testBuildOpts(t, "")
	opts.Output = filepath.Join(dir, "p.bin")
	if _, err := driver.BuildProject(dir, "p", opts); err != nil {
		t.Fatal(err)
	}
	report := filepath.Join(dir, "report")
	cmd := exec.Command(opts.Output)
	cmd.Env = append(os.Environ(), "ASTER_TEST_REPORT="+report)
	if out, err := cmd.CombinedOutput(); err == nil || !strings.Contains(string(out), "test.eq failed") {
		t.Fatalf("got %v with %s", err, out)
	}
	if _, err := os.Stat(report); !os.IsNotExist(err) {
		t.Errorf("the program wrote a report: %v", err)
	}
}
