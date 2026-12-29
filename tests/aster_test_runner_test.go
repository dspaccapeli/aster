package tests

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"aster-lang/internal/driver"
)

func testBuildOpts(t *testing.T, san string) driver.Options {
	t.Helper()
	opts := packageOptions(t)
	opts.Sanitizer = san
	return opts
}

func writeFiles(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for rel, content := range files {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestAsterTestWhiteBoxMainAndBuildExclusion(t *testing.T) {
	t.Parallel()
	tmp := t.TempDir()
	writeFiles(t, tmp, map[string]string{
		"app/math.aster": `
fn helper_add(a: i32, b: i32) -> i32 { return a + b }
pub fn double_add(a: i32, b: i32) -> i32 { return helper_add(a, b) * 2 }
fn main() -> i32 { return 0 }
`,
		"app/math_test.aster": `
import "std/test"
import "std/vec"

struct Pair { a: i32, b: i32 }

@test
fn whitebox_private_helper() {
    test.eq(helper_add(2, 3), 5)
    test.eq(double_add(2, 3), 10)
    test.ne(double_add(1, 1), 5)
    test.assert(true, "should pass")
}

@test
fn struct_and_vec_drop() {
    var xs = vec.Vec<str>.new()
    xs.push("alpha")
    xs.push("beta")
    test.eq(xs.len(), 2 as usize)
    test.eq(Pair { a: 1, b: 2 }, Pair { a: 1, b: 2 })
}
`,
	})

	appDir := filepath.Join(tmp, "app")

	// Normal build & check must ignore *_test.aster and compile fn main cleanly.
	if err := driver.CheckProject(tmp, "app", testBuildOpts(t, "")); err != nil {
		t.Fatalf("CheckProject failed: %v", err)
	}
	bopts := testBuildOpts(t, "")
	bopts.Output = filepath.Join(tmp, "app_bin")
	if _, err := driver.BuildProject(tmp, "app", bopts); err != nil {
		t.Fatalf("BuildProject failed: %v", err)
	}

	// Run aster test, plain and under the sanitizers.
	for _, san := range append([]string{""}, sanitizerModes()...) {
		var out bytes.Buffer
		sum, err := driver.RunTests(appDir, driver.TestOptions{
			Build:  testBuildOpts(t, san),
			Stdout: &out,
		})
		if err != nil {
			t.Fatalf("sanitizer %q: RunTests error: %v\noutput:\n%s", san, err, out.String())
		}
		if sum.Passed != 2 || sum.Failed != 0 {
			t.Fatalf("sanitizer %q: got %d passed, %d failed; want 2 passed, 0 failed\noutput:\n%s", san, sum.Passed, sum.Failed, out.String())
		}
	}
}

func TestAsterTestPanicIsolationFilterAndRecursive(t *testing.T) {
	t.Parallel()
	tmp := t.TempDir()
	writeFiles(t, tmp, map[string]string{
		"pkg_a/a_test.aster": `
import "std/test"

@test
fn passes_first() {
    test.eq(1 + 1, 2)
}

@test
fn fails_eq() {
    test.eq(2 + 2, 5)
}

@test
fn fails_panic() {
    panic("boom")
}

@test
fn passes_after_failures() {
    test.assert(3 > 1, "still runs after panics")
}
`,
		"pkg_b/b_test.aster": `
import "std/test"

@test
fn b_only() {
    test.eq("hi", "hi")
}
`,
	})

	// Recursive ./... discovers both pkg_a and pkg_b; panics do not abort other tests.
	var out bytes.Buffer
	sum, err := driver.RunTests(filepath.Join(tmp, "..."), driver.TestOptions{Build: testBuildOpts(t, ""), Stdout: &out})
	if err != nil {
		t.Fatalf("RunTests ./... error: %v", err)
	}
	if sum.Passed != 3 || sum.Failed != 2 {
		t.Fatalf("got %d passed, %d failed; want 3 passed, 2 failed\noutput:\n%s", sum.Passed, sum.Failed, out.String())
	}
	if !strings.Contains(out.String(), "assertion failed: got 4, want 5") {
		t.Fatalf("expected got/want message in output:\n%s", out.String())
	}
	if !strings.Contains(out.String(), "boom") {
		t.Fatalf("expected panic message in output:\n%s", out.String())
	}

	// --filter runs only matching tests.
	out.Reset()
	sum, err = driver.RunTests(filepath.Join(tmp, "..."), driver.TestOptions{
		Build:  testBuildOpts(t, ""),
		Filter: "passes_",
		Stdout: &out,
	})
	if err != nil {
		t.Fatalf("RunTests --filter error: %v", err)
	}
	if sum.Passed != 2 || sum.Failed != 0 {
		t.Fatalf("filter: got %d passed, %d failed; want 2 passed, 0 failed\noutput:\n%s", sum.Passed, sum.Failed, out.String())
	}

	// Single-file *_test.aster target works too.
	out.Reset()
	sum, err = driver.RunTests(filepath.Join(tmp, "pkg_b", "b_test.aster"), driver.TestOptions{Build: testBuildOpts(t, ""), Stdout: &out})
	if err != nil {
		t.Fatalf("RunTests single file error: %v", err)
	}
	if sum.Passed != 1 || sum.Failed != 0 {
		t.Fatalf("single file: got %d passed, %d failed\noutput:\n%s", sum.Passed, sum.Failed, out.String())
	}
}

func TestAsterTestTimeout(t *testing.T) {
	t.Parallel()
	tmp := t.TempDir()
	writeFiles(t, tmp, map[string]string{
		"slow_test.aster": `
import "std/time"

@test
fn hangs() {
    time.sleep(time.Duration.from_secs(5))
}
`,
	})
	var out bytes.Buffer
	sum, err := driver.RunTests(filepath.Join(tmp, "slow_test.aster"), driver.TestOptions{
		Build:   testBuildOpts(t, ""),
		Timeout: 150 * time.Millisecond,
		Stdout:  &out,
	})
	if err != nil {
		t.Fatalf("RunTests timeout error: %v", err)
	}
	if sum.Failed != 1 || len(sum.Results) != 1 || !sum.Results[0].TimedOut {
		t.Fatalf("expected 1 timed-out test, got %+v\noutput:\n%s", sum, out.String())
	}
}

func TestAsterTestOutputOrder(t *testing.T) {
	t.Parallel()
	project := filepath.Join(t.TempDir(), "zzz")
	writeFiles(t, project, map[string]string{
		"root_test.aster": `
import "std/io"
import "std/time"

@test
fn z_quick() { io.println("quick output") }

@test
fn a_slow() {
    time.sleep(time.Duration.from_millis(50))
    io.println("slow output")
}
`,
		"aaa/a_test.aster": "@test\nfn child() {}\n",
	})
	const want = "PASS  aaa :: child\n" +
		"PASS  zzz :: a_slow\n" +
		"    slow output\n" +
		"PASS  zzz :: z_quick\n" +
		"    quick output\n" +
		"ok    3 passed\n"
	var out bytes.Buffer
	opts := driver.TestOptions{Build: testBuildOpts(t, ""), Stdout: &out, Verbose: true}
	for _, jobs := range []int{2, 1, 2} {
		out.Reset()
		opts.Jobs = jobs
		summary, err := driver.RunTests(filepath.Join(project, "..."), opts)
		if err != nil || summary.Failed != 0 {
			t.Fatalf("jobs=%d: summary=%+v, err=%v", jobs, summary, err)
		}
		if got := out.String(); got != want {
			t.Fatalf("jobs=%d: got %q, want %q", jobs, got, want)
		}
		got := summary.Results
		if len(got) != 3 || got[0].Name != "child" || got[1].Name != "a_slow" || got[2].Name != "z_quick" {
			t.Fatalf("jobs=%d: unexpected result order: %+v", jobs, got)
		}
	}
	out.Reset()
	opts.Timings = true
	if _, err := driver.RunTests(filepath.Join(project, "..."), opts); err != nil {
		t.Fatal(err)
	}
	if got := out.String(); !strings.Contains(got, "zzz :: a_slow (") || !strings.Contains(got, "ok    3 passed (") {
		t.Fatalf("missing requested timings:\n%s", got)
	}

	writeFiles(t, project, map[string]string{"zzz/same_test.aster": "@test\nfn child() {}\n"})
	out.Reset()
	opts.Timings = false
	sum, err := driver.RunTests(filepath.Join(project, "..."), opts)
	if err != nil || len(sum.Results) != 4 {
		t.Fatalf("with a same-named child: summary=%+v, err=%v", sum, err)
	}
	if sum.Results[0].Pkg != "." || sum.Results[1].Pkg != "." || sum.Results[2].Pkg != "aaa" || sum.Results[3].Pkg != "zzz" {
		t.Fatalf("unexpected package labels or order: %+v", sum.Results)
	}
}
