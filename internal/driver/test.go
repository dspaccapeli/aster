package driver

import (
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
)

// TestOptions configures `aster test`.
type TestOptions struct {
	Build   Options
	Filter  string        // optional substring filter on test name or "<pkg>/<name>"
	Verbose bool          // print stdout/stderr for passing tests too
	Timings bool          // include per-test and total durations in the output
	Timeout time.Duration // per-test timeout (defaults to 30s)
	Shrink  time.Duration // how long to look for smaller values that make a test fail (defaults to shrinkTime)
	Jobs    int           // parallel test workers (defaults to runtime.NumCPU())
	Stdout  io.Writer     // output sink (defaults to os.Stdout)
}

// TestCaseResult is the outcome of running one @test function.
type TestCaseResult struct {
	Pkg      string
	Name     string
	Passed   bool
	TimedOut bool
	Duration time.Duration
	Output   string
}

// TestSummary aggregates all test results across discovered targets.
type TestSummary struct {
	Results  []TestCaseResult
	Passed   int
	Failed   int
	Duration time.Duration
}

type testTarget struct {
	label    string // display label for the package or file
	isFile   bool
	filePath string
	rootDir  string
	entryPkg string
}

// RunTests discovers, compiles (one binary per package), and runs @test functions in parallel.
func RunTests(target string, opts TestOptions) (*TestSummary, error) {
	if opts.Stdout == nil {
		opts.Stdout = os.Stdout
	}
	if opts.Timeout <= 0 {
		opts.Timeout = 30 * time.Second
	}
	if opts.Shrink <= 0 {
		opts.Shrink = shrinkTime(opts.Build.Sanitizer)
	}
	if opts.Jobs <= 0 {
		opts.Jobs = runtime.NumCPU()
		if opts.Jobs < 1 {
			opts.Jobs = 1
		}
	}

	targets, err := discoverTestTargets(target)
	if err != nil {
		return nil, err
	}

	startAll := time.Now()
	summary := &TestSummary{}

	for _, tgt := range targets {
		tmpDir, err := os.MkdirTemp("", "aster-test-*")
		if err != nil {
			return summary, err
		}
		binPath := filepath.Join(tmpDir, "test_bin")
		if runtime.GOOS == "windows" {
			binPath += ".exe"
		}

		bopts := opts.Build
		bopts.TestMode = true
		bopts.Output = binPath

		if tgt.isFile {
			_, err = BuildFile(tgt.filePath, bopts)
		} else {
			_, err = BuildProject(tgt.rootDir, tgt.entryPkg, bopts)
		}
		if err != nil {
			_ = os.RemoveAll(tmpDir)
			return summary, fmt.Errorf("build tests for %s: %w", tgt.label, err)
		}

		names, err := listTestBinary(binPath)
		if err != nil {
			_ = os.RemoveAll(tmpDir)
			return summary, fmt.Errorf("list tests for %s: %w", tgt.label, err)
		}

		var selected []string
		for _, name := range names {
			if opts.Filter == "" || strings.Contains(name, opts.Filter) || strings.Contains(tgt.label+"/"+name, opts.Filter) {
				selected = append(selected, name)
			}
		}

		results := runTestBinaryParallel(binPath, tgt.label, selected, opts.Timeout, opts.Shrink, opts.Jobs)
		_ = os.RemoveAll(tmpDir)

		for _, r := range results {
			summary.Results = append(summary.Results, r)
			status := "PASS"
			if r.Passed {
				summary.Passed++
			} else {
				summary.Failed++
				status = "FAIL"
				if r.TimedOut {
					status = "TIME"
				}
			}
			fmt.Fprintf(opts.Stdout, "%s  %s :: %s%s\n", status, r.Pkg, r.Name, testTiming(r.Duration, opts.Timings))
			if r.Output != "" && (!r.Passed || opts.Verbose) {
				writeIndented(opts.Stdout, r.Output)
			}
			if r.TimedOut {
				fmt.Fprintf(opts.Stdout, "    timed out after %s\n", opts.Timeout)
			}
		}
	}

	summary.Duration = time.Since(startAll)
	if summary.Passed == 0 && summary.Failed == 0 {
		fmt.Fprintf(opts.Stdout, "no tests matched\n")
	} else if summary.Failed == 0 {
		fmt.Fprintf(opts.Stdout, "ok    %d passed%s\n", summary.Passed, testTiming(summary.Duration, opts.Timings))
	} else {
		fmt.Fprintf(opts.Stdout, "FAIL  %d passed, %d failed%s\n", summary.Passed, summary.Failed, testTiming(summary.Duration, opts.Timings))
	}
	return summary, nil
}

func discoverTestTargets(target string) ([]testTarget, error) {
	if target == "" {
		target = "."
	}
	recursive := false
	base := target
	if target == "./..." || target == "..." {
		recursive = true
		base = "."
	} else if strings.HasSuffix(target, "/...") || strings.HasSuffix(target, string(filepath.Separator)+"...") {
		recursive = true
		base = strings.TrimSuffix(strings.TrimSuffix(target, "/..."), string(filepath.Separator)+"...")
		if base == "" {
			base = "."
		}
	}

	absBase, err := filepath.Abs(base)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(absBase)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		if recursive {
			return nil, fmt.Errorf("cannot use ... on file %q", target)
		}
		if !strings.HasSuffix(absBase, "_test.aster") {
			return nil, fmt.Errorf("test file %q must end with _test.aster", target)
		}
		return []testTarget{{
			label:    filepath.Base(absBase),
			isFile:   true,
			filePath: absBase,
		}}, nil
	}

	var dirs []string
	if !recursive {
		if hasTestFiles(absBase) {
			dirs = append(dirs, absBase)
		} else {
			return nil, fmt.Errorf("no *_test.aster files in %s (use ./... to search subdirectories)", target)
		}
	} else {
		err = filepath.WalkDir(absBase, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if !d.IsDir() {
				return nil
			}
			name := d.Name()
			if path != absBase && (strings.HasPrefix(name, ".") || name == "vendor" || name == "node_modules" || name == "target") {
				return filepath.SkipDir
			}
			if hasTestFiles(path) {
				dirs = append(dirs, path)
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
		if len(dirs) == 0 {
			return nil, fmt.Errorf("no *_test.aster files found under %s", target)
		}
	}

	targets := make([]testTarget, 0, len(dirs))
	for _, dir := range dirs {
		rel, err := filepath.Rel(absBase, dir)
		if err != nil || rel == "." {
			rel = filepath.Base(dir)
		}
		targets = append(targets, testTarget{
			label:    filepath.ToSlash(rel),
			rootDir:  filepath.Dir(dir),
			entryPkg: filepath.Base(dir),
		})
	}
	slices.SortFunc(targets, func(a, b testTarget) int {
		if order := strings.Compare(a.label, b.label); order != 0 {
			return order
		}
		return strings.Compare(a.rootDir, b.rootDir)
	})
	return targets, nil
}

func hasTestFiles(dir string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), "_test.aster") {
			return true
		}
	}
	return false
}

func listTestBinary(binPath string) ([]string, error) {
	out, err := exec.Command(binPath, "--list").CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("%w: %s", err, strings.TrimSpace(string(out)))
	}
	var names []string
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			names = append(names, line)
		}
	}
	slices.Sort(names)
	return names, nil
}

func runTestBinaryParallel(binPath, pkgLabel string, names []string, timeout, shrink time.Duration, jobs int) []TestCaseResult {
	results := make([]TestCaseResult, len(names))
	if len(names) == 0 {
		return results
	}
	if jobs > len(names) {
		jobs = len(names)
	}
	work := make(chan int, len(names))
	for i := range names {
		work <- i
	}
	close(work)

	var wg sync.WaitGroup
	for w := 0; w < jobs; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for idx := range work {
				results[idx] = runTest(binPath, names[idx], recordPath(binPath, idx), timeout, shrink)
				results[idx].Pkg = pkgLabel
			}
		}()
	}
	wg.Wait()
	return results
}

func writeIndented(w io.Writer, s string) {
	for _, line := range strings.Split(strings.TrimRight(s, "\n"), "\n") {
		fmt.Fprintf(w, "    %s\n", line)
	}
}

func testTiming(d time.Duration, timings bool) string {
	if !timings {
		return ""
	}
	return " (" + formatTestDuration(d) + ")"
}

func formatTestDuration(d time.Duration) string {
	if d < time.Millisecond {
		return fmt.Sprintf("%dus", d.Microseconds())
	}
	if d < time.Second {
		return fmt.Sprintf("%.1fms", float64(d.Microseconds())/1000.0)
	}
	return fmt.Sprintf("%.2fs", d.Seconds())
}
