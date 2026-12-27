package tests

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"aster-lang/internal/driver"
	"aster-lang/internal/pkg"
)

// Sanitizer runs are opt-in: set ASTER_TEST_SANITIZERS=1 (and CC if the default compiler lacks the
// sanitizer runtimes, e.g. CC=gcc). When it is set, an unsupported toolchain makes the build fail,
// so a CI job that sets it cannot silently skip the checks.
//
//	ASTER_TEST_SANITIZERS=1 go test ./tests
func sanitizerModes() []string {
	if os.Getenv("ASTER_TEST_SANITIZERS") == "1" {
		return []string{"address", "thread", "undefined"}
	}
	return nil
}

func hasSanitizerReport(out string) bool {
	return strings.Contains(out, "Sanitizer") || strings.Contains(out, "runtime error:")
}

func requireSanitizers(t *testing.T) []string {
	t.Helper()
	modes := sanitizerModes()
	if len(modes) == 0 {
		t.Skip("set ASTER_TEST_SANITIZERS=1 to run under AddressSanitizer and ThreadSanitizer")
	}
	return modes
}

// runSanitized runs a binary and returns its exit code and combined output. A binary that hangs is killed and fails the
// test: the AddressSanitizer of Apple clang 17 deadlocks on macOS 26 before main, and would otherwise be left running.
func runSanitized(t *testing.T, bin string) (int, string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	out, err := exec.CommandContext(ctx, bin).CombinedOutput()
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		t.Fatalf("%s did not finish in 2 minutes; if every AddressSanitizer test does this, try another C compiler (CC=...)\n%s", bin, out)
	}
	if err == nil {
		return 0, string(out)
	}
	if ee, ok := err.(*exec.ExitError); ok {
		return ee.ExitCode(), string(out)
	}
	t.Fatalf("running %s: %v", bin, err)
	return -1, ""
}

// runInEveryMode builds the entry package "app" of a project as a dev build, for release and under each sanitizer, and wants
// it to exit with 0 and print want each time.
func runInEveryMode(t *testing.T, files map[string]string, want string) {
	t.Helper()
	root := writeProject(t, files)
	run := func(name string, change func(*driver.Options)) {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			opts := packageOptions(t)
			opts.Output = filepath.Join(t.TempDir(), "app")
			change(&opts)
			if _, err := driver.BuildProject(root, "app", opts); err != nil {
				t.Fatal(err)
			}
			if exit, out := runSanitized(t, opts.Output); exit != 0 || out != want {
				t.Fatalf("exit %d, got:\n%s\nwant:\n%s", exit, out, want)
			}
		})
	}
	run("dev", func(*driver.Options) {})
	run("release", func(o *driver.Options) { o.Release = true })
	for _, san := range sanitizerModes() {
		run(san, func(o *driver.Options) { o.Sanitizer = san })
	}
}

// sanitizedProgram builds src as the entry package "app" (so it may import std packages).
func sanitizedProgram(t *testing.T, src, san string) string {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, "app")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "main.aster"), []byte(src), 0644); err != nil {
		t.Fatal(err)
	}
	return sanitizedPackage(t, dir, san)
}

func sanitizedPackage(t *testing.T, pkgDir, san string) string {
	t.Helper()
	abs, err := filepath.Abs(pkgDir)
	if err != nil {
		t.Fatal(err)
	}
	rt, _ := filepath.Abs("../runtime")
	std, _ := filepath.Abs("../std")
	globalCache, err := pkg.GlobalCacheDir()
	if err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(t.TempDir(), "app")
	if _, err := driver.BuildProject(filepath.Dir(abs), filepath.Base(abs), driver.Options{
		RuntimeDir:     rt,
		StdDir:         std,
		CacheDir:       filepath.Join(t.TempDir(), "cache"),
		GlobalCacheDir: globalCache,
		Output:         bin,
		Sanitizer:      san,
	}); err != nil {
		t.Fatalf("build %s with -fsanitize=%s failed (is it supported by your C compiler? try CC=gcc):\n%v", pkgDir, san, err)
	}
	return bin
}

// A deliberately leaking program proves the harness can see leaks at all. Without this control, a
// toolchain whose AddressSanitizer has no leak detector (Apple's clang, for one) would make every
// "no leaks" assertion below pass vacuously.
const leakySource = `
import "std/mem"

fn leak() {
    unsafe { let p = mem.alloc(64) }
}

// Clobber the stack so the lost pointer is not still sitting in a live frame, where the leak
// checker would conservatively treat it as reachable.
fn noise(n: i32) -> i32 {
    if n == 0 {
        return 0
    }
    return noise(n - 1) + 1
}

fn main() -> i32 {
    leak()
    let x = noise(50)
    return 0
}
`

func TestSanitizerHarnessDetectsLeaks(t *testing.T) {
	t.Parallel()
	requireSanitizers(t)
	bin := sanitizedProgram(t, leakySource, "address")
	code, out := runSanitized(t, bin)
	if code == 0 {
		t.Skip("this toolchain's AddressSanitizer does not report leaks, so the leak assertions below are weaker here")
	}
	if !strings.Contains(out, "LeakSanitizer") && !strings.Contains(out, "AddressSanitizer") {
		t.Fatalf("leaky program failed (exit %d) but not with a sanitizer report:\n%s", code, out)
	}
}

// Deterministic Drop must free exactly what was allocated: no leaks (moves skip the drop), no double
// frees (each value is dropped once), and no use after free (drop runs after the last use).
const dropSource = `
import "std/mem"

struct Owner {
    buf: mem.Buffer,
}

enum Slot {
    Empty,
    Full(mem.Buffer),
}

fn make(n: usize) -> Owner {
    return Owner { buf: mem.new_buffer(n) }
}

fn consume(sink o: Owner) -> usize {
    return o.buf.len()
}

fn pass_through(sink o: Owner) -> Owner {
    return o
}

fn main() -> i32 {
    var a = make(16)
    a.buf.set(0, 7)
    let b = make(32)
    let c = pass_through(make(8))
    let slot = Slot.Full(mem.new_buffer(12))   // payload of an imported droppable type
    let n = consume(sink a)               // a moved: freed inside consume
    var r = make(4)
    r = make(5)                      // old buffer dropped on reassignment
    r.buf.resize(64)
    var i = 0
    while i < 3 {
        let tmp = make(10)           // dropped at the end of every iteration
        if i == 1 {
            i += 1
            continue                 // continue also drops tmp
        }
        i += 1
    }
    if n == 16 && b.buf.len() == 32 && c.buf.len() == 8 && r.buf.len() == 64 {
        return 42
    }
    return 1
}
`

// Regression: drop glue for a struct field or enum payload whose type comes from another package
// called a drop helper named after the *current* package, so the program failed to link.
func TestDropGlueForImportedFieldAndPayloadTypesLinksAndRuns(t *testing.T) {
	t.Parallel()
	bin := sanitizedProgram(t, dropSource, "")
	if code, out := runSanitized(t, bin); code != 42 {
		t.Fatalf("expected exit 42, got %d:\n%s", code, out)
	}
}

func TestDeterministicDropIsLeakAndDoubleFreeFreeUnderASan(t *testing.T) {
	t.Parallel()
	requireSanitizers(t)
	bin := sanitizedProgram(t, dropSource, "address")
	code, out := runSanitized(t, bin)
	if code != 42 {
		t.Fatalf("expected exit 42 under AddressSanitizer, got %d:\n%s", code, out)
	}
	if hasSanitizerReport(out) {
		t.Fatalf("sanitizer report:\n%s", out)
	}
}

func TestExamplesRunCleanUnderSanitizers(t *testing.T) {
	t.Parallel()
	modes := requireSanitizers(t)
	examples := []struct {
		dir  string
		code int
	}{
		{"../examples/pipeline", 0},
		{"../examples/generics_traits", 0},
		{"../examples/closures", 0},
		{"../examples/parallel_workers/app", 0},
	}
	for _, san := range modes {
		for _, ex := range examples {
			t.Run(san+"/"+filepath.Base(ex.dir), func(t *testing.T) {
				t.Parallel()
				bin := sanitizedPackage(t, ex.dir, san)
				code, out := runSanitized(t, bin)
				if code != ex.code {
					t.Fatalf("exit %d, want %d:\n%s", code, ex.code, out)
				}
				if hasSanitizerReport(out) {
					t.Fatalf("sanitizer report:\n%s", out)
				}
			})
		}
	}
}
