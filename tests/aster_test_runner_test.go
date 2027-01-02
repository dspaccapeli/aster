package tests

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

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
	if err := checkProject(t, tmp, "app", options{}); err != nil {
		t.Fatalf("CheckProject failed: %v", err)
	}
	bopts := options{}
	bopts.Output = filepath.Join(tmp, "app_bin")
	if err := buildProject(t, tmp, "app", bopts); err != nil {
		t.Fatalf("BuildProject failed: %v", err)
	}

	// Run aster test, plain and under the sanitizers.
	for _, san := range append([]string{""}, sanitizerModes()...) {
		sum := runTests(t, appDir, testOptions{Build: options{Sanitizer: san}})
		if sum.Passed != 2 || sum.Failed != 0 {
			t.Fatalf("sanitizer %q: want 2 passed, 0 failed, got %+v", san, sum)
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
	out := testOutput(t, filepath.Join(tmp, "..."), testOptions{})
	for _, want := range []string{"assertion failed: got 4, want 5", "boom", "FAIL  3 passed, 2 failed\n"} {
		if !strings.Contains(out, want) {
			t.Fatalf("expected %q in output:\n%s", want, out)
		}
	}

	// --filter runs only matching tests.
	if out := testOutput(t, filepath.Join(tmp, "..."), testOptions{Filter: "passes_"}); !strings.HasSuffix(out, "ok    2 passed\n") {
		t.Fatalf("filter: want 2 passed, got:\n%s", out)
	}

	// Single-file *_test.aster target works too.
	if out := testOutput(t, filepath.Join(tmp, "pkg_b", "b_test.aster"), testOptions{}); !strings.HasSuffix(out, "ok    1 passed\n") {
		t.Fatalf("single file: want 1 passed, got:\n%s", out)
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
	sum := runTests(t, filepath.Join(tmp, "slow_test.aster"), testOptions{Timeout: 150 * time.Millisecond})
	if sum.Failed != 1 || len(sum.Tests) != 1 || sum.Tests[0].Status != "timeout" {
		t.Fatalf("expected 1 timed-out test, got %+v", sum)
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
	all := filepath.Join(project, "...")
	opts := testOptions{Verbose: true}
	for range 3 {
		if got := testOutput(t, all, opts); got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	}
	if got := runTests(t, all, opts).Tests; len(got) != 3 || got[0].Name != "child" || got[1].Name != "a_slow" || got[2].Name != "z_quick" {
		t.Fatalf("unexpected result order: %+v", got)
	}
	opts.Timings = true
	if got := testOutput(t, all, opts); !strings.Contains(got, "zzz :: a_slow (") || !strings.Contains(got, "ok    3 passed (") {
		t.Fatalf("missing requested timings:\n%s", got)
	}

	writeFiles(t, project, map[string]string{"zzz/same_test.aster": "@test\nfn child() {}\n"})
	got := runTests(t, all, testOptions{}).Tests
	if len(got) != 4 || got[0].Package != "." || got[1].Package != "." || got[2].Package != "aaa" || got[3].Package != "zzz" {
		t.Fatalf("with a same-named child: unexpected package labels or order: %+v", got)
	}
}
