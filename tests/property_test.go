package tests

import (
	"bytes"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"aster-lang/internal/driver"
)

// runProperties runs the tests in src and returns the output of each, without its status and time.
func runProperties(t *testing.T, src string, opts driver.TestOptions) map[string]string {
	t.Helper()
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{"p/p_test.aster": src})
	var out bytes.Buffer
	opts.Stdout = &out
	sum, err := driver.RunTests(filepath.Join(dir, "p"), opts)
	if err != nil {
		t.Fatalf("RunTests: %v", err)
	}
	got := make(map[string]string)
	place := regexp.MustCompile(`(?m)^(panic at|  in) \S*/(\w+\.aster):\d+`)
	for _, r := range sum.Results {
		if r.Passed {
			got[r.Name] = "passed"
		} else {
			got[r.Name] = place.ReplaceAllString(r.Output, "$1 $2")
		}
	}
	return got
}

// A property that fails is reported with the smallest values that make it fail the same way.
func TestPropertiesShrink(t *testing.T) {
	t.Parallel()
	const src = `import "std/test"
import "std/text"
import "std/vec"

struct Point { x: i64, name: str }

fn point(inout g: test.Gen) -> Point { return Point { x: g.between(-100, 100), name: g.text("ab") } }

fn list(inout g: test.Gen) -> vec.Vec<i64> {
    var xs = vec.Vec<i64>.new()
    while g.more() { xs.push(g.any_i64()) }
    return xs
}

@test
fn holds() {
    test.check(1000, |g| {
        let n = g.between(-5, 7)
        let i = g.index(3)
        let s = g.text("é")
        return n >= -5 && n <= 7 && i < 3 && s.len() % 2 == 0
    })
}

@test
fn a_limit() { test.check(1000, |g| g.any_i64() < 1000) }

@test
fn a_limit_below_zero() { test.check(1000, |g| g.any_i64() > -1000) }

@test
fn an_end() { test.check(1000, |g| g.any_i64() != -9223372036854775807 - 1) }

@test
fn an_end_of_u64() { test.check(1000, |g| g.any_u64() < 18446744073709551615) }

@test
fn away_from_zero() { test.check(1000, |g| g.between(10, 90) < 55) }

@test
fn a_sum() {
    test.check(1000, |g| {
        var sum: i64 = 0
        for x in list(inout g) { sum = sum.wrapping_add(x) }
        return sum <= 1000
    })
}

@test
fn two_equal() {
    test.check(1000, |g| {
        let xs = list(inout g)
        for i in 1..xs.len() { if xs[i] == xs[i - 1] { return false } }
        return true
    })
}

@test
fn length_before_the_elements() {
    test.check(1000, |g| {
        var bad = false
        for _ in 0..g.between(0, 30) { if g.between(0, 100) >= 42 { bad = true } }
        return !bad
    })
}

@test
fn a_type_of_the_program() {
    test.check(1000, |g| {
        let p = point(inout g)
        return p.x > -7 || !text.contains(p.name, "ba")
    })
}

@test
fn a_message() {
    test.check(1000, |g| {
        let s = g.text("a\n\"\\é")
        test.eq(text.replace(s, "\"", ""), s)
        return true
    })
}

@test
fn text_as_it_is_written() {
    test.check(2000, |g| !text.contains(g.text("aé\0\t\\"), "é\0\t\\é"))
}

@test
fn a_panic() {
    test.check(1000, |g| {
        let xs = list(inout g)
        if xs.len() >= 3 { let _ = xs[g.index(xs.len()) + 1] }
        return true
    })
}

// The first mistake found is the one reported, although smaller values make another.
@test
fn two_mistakes() {
    test.check(1000, |g| {
        let n = g.between(0, 1000000)
        if n > 500000 { panic("large") }
        if n == 1 { panic("small") }
        return true
    })
}

fn grade(n: i64) {
    if n > 500000 { panic("large") }
    if n == 1 { panic("small") }
}

// Two mistakes in a function that one call leads to.
@test
fn two_mistakes_in_a_call() {
    test.check(1000, |g| {
        grade(g.between(0, 1000000))
        return true
    })
}

// Two mistakes that the same function of std finds.
@test
fn two_mistakes_in_std() {
    test.check(1000, |g| {
        let n = g.between(0, 1000000)
        test.assert(n <= 500000, "large")
        test.assert(n != 1, "small")
        return true
    })
}

fn limit(n: i64) {
    if n > 1000 { panic("over the limit") }
}

// One mistake, although the smallest values reach it through another call than the first ones found.
@test
fn one_mistake_from_two_calls() {
    test.check(1000, |g| {
        let n = g.between(0, 1000000)
        if n > 3000 { limit(n) }
        limit(n)
        return true
    })
}

fn count_down(n: i64) {
    if n < 1000 { return }
    if n % 7 == 0 { panic("a multiple of 7") }
    count_down(n - 1)
}

@test
fn one_mistake_in_a_recursion() {
    test.check(1000, |g| {
        count_down(g.between(0, 1000000))
        return true
    })
}

@test
fn the_second_check() {
    test.check(100, |g| g.any_bool() || true)
    test.check(100, |g| g.any_bool())
}

@test
fn nothing_made() { test.check(10, |g| false) }

@test
fn after_a_check() {
    test.check(10, |g| true)
    test.eq(1, 2)
}

@test
fn nested() {
    test.check(10, |g| {
        test.check(10, |h| true)
        return true
    })
}

@test
fn no_runs() { test.check(0, |g| true) }
`
	const isFalse = "panic at p_test.aster: the property is false\n  in property.aster"
	want := map[string]string{
		"holds":                      "passed",
		"a_limit":                    "any_i64 1000\n" + isFalse,
		"a_limit_below_zero":         "any_i64 -1000\n" + isFalse,
		"an_end":                     "any_i64 -9223372036854775808\n" + isFalse,
		"an_end_of_u64":              "any_u64 18446744073709551615\n" + isFalse,
		"away_from_zero":             "between 55\n" + isFalse,
		"a_sum":                      "any_i64 1001\n" + isFalse,
		"two_equal":                  "any_i64 0\n  any_i64 0\n" + isFalse,
		"length_before_the_elements": "between 1\n  between 42\n" + isFalse,
		"a_type_of_the_program":      "between -7\n  text \"ba\"\n" + isFalse,
		"a_message":                  "text \"\\\"\"\nassertion failed: got , want \"\npanic at p_test.aster: test.eq failed\n  in test.aster",
		"text_as_it_is_written":      "text \"é\\0\\t\\\\é\"\n" + isFalse,
		"a_panic":                    "any_i64 0\n  any_i64 0\n  any_i64 0\n  index 2\npanic at p_test.aster: index out of bounds",
		"two_mistakes":               "between 500001\npanic at p_test.aster: large",
		"two_mistakes_in_a_call":     "between 500001\npanic at p_test.aster: large\n  in p_test.aster",
		"two_mistakes_in_std":        "between 500001\npanic at p_test.aster: large\n  in test.aster",
		"one_mistake_from_two_calls": "between 1001\npanic at p_test.aster: over the limit\n  in p_test.aster",
		"one_mistake_in_a_recursion": "between 1001\npanic at p_test.aster: a multiple of 7\n  in p_test.aster",
		"the_second_check":           "any_bool false\n" + isFalse,
		"nothing_made":               "It made no values.\n" + isFalse,
		"after_a_check":              "assertion failed: got 1, want 2\npanic at p_test.aster: test.eq failed\n  in test.aster",
		"nested":                     "It made no values.\npanic at p_test.aster: test.check cannot run inside another test.check\n  in property.aster",
		"no_runs":                    "panic at p_test.aster: test.check needs at least one run\n  in property.aster",
	}
	run := regexp.MustCompile(`^test\.check failed on run \d+\. (The smallest values found:\n  )?`)
	options := func(san string) driver.TestOptions {
		return driver.TestOptions{Build: testBuildOpts(t, san), Shrink: 2 * time.Minute} // the smallest values, on a slow machine too
	}
	for _, san := range append([]string{""}, sanitizerModes()...) {
		got := runProperties(t, src, options(san))
		if len(got) != len(want) {
			t.Errorf("sanitizer %q: %d results, want %d", san, len(got), len(want))
		}
		for name, w := range want {
			if g := strings.TrimSpace(run.ReplaceAllString(got[name], "")); g != w {
				t.Errorf("sanitizer %q: %s:\n%s\nwant:\n%s", san, name, g, w)
			}
		}
	}

	// The same values each time, so a failure does not come and go.
	first := runProperties(t, src, options(""))
	for name, out := range runProperties(t, src, options("")) {
		if out != first[name] {
			t.Errorf("%s: another output the second time:\n%s\nfirst:\n%s", name, out, first[name])
		}
	}
}

func TestPropertyThatDoesNotEnd(t *testing.T) {
	t.Parallel()
	const src = `import "std/test"

@test
fn hangs() {
    test.check(100, |g| {
        let n = g.between(0, 1000)
        while n > 500 {}
        return true
    })
}
`
	// Long enough for the program to start and draw a value on a busy machine.
	got := runProperties(t, src, driver.TestOptions{Build: testBuildOpts(t, ""), Timeout: 3 * time.Second})
	if !regexp.MustCompile(`^test\.check failed on run \d+\. The values:\n  between \d+\n$`).MatchString(got["hangs"]) {
		t.Errorf("got:\n%s", got["hangs"])
	}
}

// A property that fails once only is reported as such, with what it said the first time.
func TestPropertyThatDependsOnSomethingElse(t *testing.T) {
	t.Parallel()
	src := `import "std/fs"
import "std/test"

@test
fn fails_once() {
    test.check(100, |g| {
        if g.between(0, 9) != 7 || fs.exists("MARK") { return true }
        let _ = fs.write_file("MARK", "")
        panic("only once")
    })
}
`
	src = strings.ReplaceAll(src, "MARK", filepath.ToSlash(filepath.Join(t.TempDir(), "mark")))
	got := runProperties(t, src, driver.TestOptions{Build: testBuildOpts(t, "")})["fails_once"]
	if !strings.Contains(got, "only once") || !strings.Contains(got, "but not when it ran again with the same values") {
		t.Errorf("got:\n%s", got)
	}
}

// Without a panic too, as when AddressSanitizer ends the process.
func TestPropertyWithAMemoryError(t *testing.T) {
	t.Parallel()
	if !hasSanitizer(t, "address") {
		t.Skip("set ASTER_TEST_SANITIZERS=1 to run")
	}
	const src = `import "std/test"

@test
fn writes_too_far() {
    test.check(1000, |g| {
        let n = g.between(0, 10) as usize
        unsafe {
            let p = Ptr<i64>.alloc(10)
            p.add(n).write(1)
            p.free()
        }
        return true
    })
}
`
	got := runProperties(t, src, driver.TestOptions{Build: testBuildOpts(t, "address")})["writes_too_far"]
	if !strings.Contains(got, "The smallest values found:\n  between 10\n") || !strings.Contains(got, "heap-buffer-overflow") {
		t.Errorf("got:\n%s", got)
	}
}

func hasSanitizer(t *testing.T, name string) bool {
	t.Helper()
	for _, m := range sanitizerModes() {
		if m == name {
			return true
		}
	}
	return false
}

// testdata/std_properties has the rules that std keeps for all values.
func TestStdProperties(t *testing.T) {
	t.Parallel()
	for _, san := range append([]string{""}, sanitizerModes()...) {
		var out bytes.Buffer
		sum, err := driver.RunTests("testdata/std_properties", driver.TestOptions{Build: testBuildOpts(t, san), Stdout: &out})
		if err != nil {
			t.Fatalf("sanitizer %q: %v", san, err)
		}
		if sum.Failed > 0 || sum.Passed == 0 {
			t.Errorf("sanitizer %q:\n%s", san, out.String())
		}
	}
}
