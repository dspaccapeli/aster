package driver

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"aster-lang/internal/diag"
	"aster-lang/internal/pkg"
)

// CheckOptions configures CheckPackages.
type CheckOptions struct {
	Build Options // Warn is not used: the summary has the warnings
	Tests bool    // also check packages together with their *_test.aster files, as `aster test` builds them
}

// CheckSummary is what CheckPackages found.
type CheckSummary struct {
	Diagnostics []diag.Message // errors and warnings
	// NotChecked lists the directories of packages that import one with errors, so that nothing is known about them.
	NotChecked []string
}

// OK reports whether every package was checked and has no errors.
func (s *CheckSummary) OK() bool {
	return len(s.NotChecked) == 0 && !slices.ContainsFunc(s.Diagnostics, func(m diag.Message) bool { return m.Severity == diag.SeverityError.String() })
}

// CheckPackages checks the package in a directory, or with dir/... each one in it and below, and everything they import. Each
// package is checked once, however many import it, and one with errors does not keep the others from being checked.
// Nothing is written to disk. The error is about the target itself.
func CheckPackages(target string, opts CheckOptions) (*CheckSummary, error) {
	base, recursive := splitRecursive(target)
	base, err := filepath.Abs(base)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(base)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("%s is not a directory", target)
	}
	dirs := []string{base}
	if recursive {
		dirs, err = packageDirs(base, func(dir string) bool {
			tests, others := asterFiles(dir)
			return others || tests && opts.Tests
		})
		if err != nil {
			return nil, err
		}
		if len(dirs) == 0 {
			return nil, fmt.Errorf("no .aster files found under %s", target)
		}
	}

	opts.Build.scanned = make(map[string][]pkg.ImportRef)
	c := checkRun{opts: opts.Build, checks: make(packageChecks), seen: make(map[string]bool)}
	for _, dir := range dirs {
		tests, others := asterFiles(dir)
		ok := true
		if others || !tests || !opts.Tests {
			ok = c.check(dir, false)
		}
		if ok && tests && opts.Tests { // after the package on its own, which must not need what the tests declare
			c.check(dir, true)
		}
	}
	diag.SortMessages(c.summary.Diagnostics)
	return &c.summary, nil
}

// checkRun is a run of CheckPackages.
type checkRun struct {
	opts    Options
	checks  packageChecks
	summary CheckSummary
	seen    map[string]bool // the diagnostics so far, since several packages can lead to the same one
}

func (c *checkRun) add(m diag.Message) {
	if !c.seen[m.Rendered] {
		c.seen[m.Rendered] = true
		c.summary.Diagnostics = append(c.summary.Diagnostics, m)
	}
}

// check checks the package in dir and what it imports. It reports whether they have no errors.
func (c *checkRun) check(dir string, tests bool) bool {
	opts := c.opts
	opts.TestMode = tests
	pkgs, manifest, entry, err := discoverProject(filepath.Dir(dir), filepath.Base(dir), opts)
	reached := isAbout(err, dir)
	if err == nil {
		var failed *pkg.Package
		failed, err = c.checks.checkAll(pkgs, manifest, c.add)
		reached = failed == nil || failed.ImportPath == entry
	}
	for _, m := range diag.ErrorMessages(err) {
		c.add(m)
	}
	if !reached {
		c.summary.NotChecked = append(c.summary.NotChecked, dir)
	}
	return err == nil
}

// isAbout reports whether an error in finding packages is about the one in dir, and not about a package that it imports.
func isAbout(err error, dir string) bool {
	var discovery *pkg.DiscoveryError
	return !errors.As(err, &discovery) || slices.Contains(discovery.Dirs, dir)
}
