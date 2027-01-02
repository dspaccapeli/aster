package driver_test

import (
	"bytes"
	"path/filepath"
	"testing"

	"aster-lang/internal/driver"
)

// The results come in the order of the names, also when several tests run at once and a later one ends first.
func TestOutputOrderForAnyNumberOfJobs(t *testing.T) {
	root := writeProject(t, map[string]string{"app/order_test.aster": `
import "std/io"
import "std/time"

@test
fn z_quick() { io.println("quick output") }

@test
fn a_slow() {
    time.sleep(time.Duration.from_millis(50))
    io.println("slow output")
}
`})
	opts := packageOptions(t)
	opts.GlobalCacheDir = t.TempDir()
	const want = "PASS  app :: a_slow\n" +
		"    slow output\n" +
		"PASS  app :: z_quick\n" +
		"    quick output\n" +
		"ok    2 passed\n"
	for _, jobs := range []int{2, 1, 2} {
		var out bytes.Buffer
		summary, err := driver.RunTests(filepath.Join(root, "app"), driver.TestOptions{Build: opts, Stdout: &out, Verbose: true, Jobs: jobs})
		if err != nil || summary.Failed != 0 {
			t.Fatalf("jobs=%d: summary=%+v, err=%v", jobs, summary, err)
		}
		if got := out.String(); got != want {
			t.Fatalf("jobs=%d: got %q, want %q", jobs, got, want)
		}
		if got := summary.Results; len(got) != 2 || got[0].Name != "a_slow" || got[1].Name != "z_quick" {
			t.Fatalf("jobs=%d: unexpected result order: %+v", jobs, got)
		}
	}
}
