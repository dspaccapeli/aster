package driver_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"aster-lang/internal/driver"
)

// An unchanged program is not linked again, in dev or release; a changed one, or one whose binary was replaced or
// removed, is.
func TestUnchangedProgramIsNotRelinked(t *testing.T) {
	for _, release := range []bool{false, true} {
		name := "dev"
		if release {
			name = "release"
		}
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			writeBenchProject(t, root, 2, 3)
			opts := benchOpts(t, root, release)
			opts.GlobalCacheDir = filepath.Join(root, ".global-cache")
			build := func(step string, wantLinked bool) *driver.BuildReport {
				t.Helper()
				rep, err := driver.BuildProject(root, "app", opts)
				if err != nil {
					t.Fatalf("%s: %v", step, err)
				}
				if rep.Linked != wantLinked {
					t.Fatalf("%s: linked = %v, want %v", step, rep.Linked, wantLinked)
				}
				if _, err := os.Stat(rep.OutputBin); err != nil {
					t.Fatalf("%s: no program: %v", step, err)
				}
				return rep
			}
			build("first build", true)
			build("nothing changed", false)
			writeFile(t, filepath.Join(root, "lib0", "lib0.aster"), libSource(0, 3, 7))
			build("library changed", true)
			build("nothing changed again", false)
			if err := os.Remove(opts.Output); err != nil {
				t.Fatal(err)
			}
			build("program removed", true)
			writeFile(t, opts.Output, "not a program")
			future := time.Now().Add(time.Hour)
			_ = os.Chtimes(opts.Output, future, future)
			build("program replaced", true)
			opts.Output = filepath.Join(root, "elsewhere")
			build("another output", true)
		})
	}
}

// `aster run` keeps the program in the build cache, separately for dev and release, so running it again links nothing.
func TestCachedOutputIsReused(t *testing.T) {
	root := t.TempDir()
	writeBenchProject(t, root, 1, 2)
	opts := benchOpts(t, root, false)
	opts.GlobalCacheDir = filepath.Join(root, ".global-cache")
	opts.Output = ""
	opts.CacheOutput = true
	first, err := driver.BuildProject(root, "app", opts)
	if err != nil {
		t.Fatal(err)
	}
	again, err := driver.BuildProject(root, "app", opts)
	if err != nil {
		t.Fatal(err)
	}
	if again.Linked || again.OutputBin != first.OutputBin {
		t.Fatalf("second run: linked = %v, program %s, want the cached %s", again.Linked, again.OutputBin, first.OutputBin)
	}
	opts.Release = true
	rel, err := driver.BuildProject(root, "app", opts)
	if err != nil {
		t.Fatal(err)
	}
	if rel.OutputBin == first.OutputBin {
		t.Fatalf("dev and release share the cached program %s", rel.OutputBin)
	}
}

// The report accounts for the build's time: its phases add up to no more than the whole.
func TestBuildReportTimings(t *testing.T) {
	root := t.TempDir()
	writeBenchProject(t, root, 2, 3)
	opts := benchOpts(t, root, false)
	rep, err := driver.BuildProject(root, "app", opts)
	if err != nil {
		t.Fatal(err)
	}
	if rep.FrontEnd <= 0 || rep.CCompile <= 0 || rep.Link <= 0 || rep.CJobs == 0 || rep.Profile == "" {
		t.Fatalf("missing timings: %+v", rep)
	}
	if sum := rep.FrontEnd + rep.CCompile + rep.Link; sum > rep.Total {
		t.Fatalf("phases (%v) exceed the total (%v)", sum, rep.Total)
	}
	if rep.CCompileSum < rep.CCompile && rep.CJobs > 1 {
		t.Fatalf("summed compile time %v below its wall time %v", rep.CCompileSum, rep.CCompile)
	}
}
