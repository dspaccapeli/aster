package driver

import (
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// IsRecursive reports whether a command's target is all packages below a directory, as ./... is.
func IsRecursive(target string) bool {
	_, recursive := splitRecursive(target)
	return recursive
}

// splitRecursive takes the /... off a target.
func splitRecursive(target string) (base string, recursive bool) {
	if target == "..." {
		return ".", true
	}
	for _, suffix := range []string{"/...", string(filepath.Separator) + "..."} {
		if base, ok := strings.CutSuffix(target, suffix); ok {
			if base == "" {
				base = "."
			}
			return base, true
		}
	}
	return target, false
}

// packageDirs returns base and the directories below it for which has is true, sorted. It leaves out hidden directories and
// those with other people's packages.
func packageDirs(base string, has func(dir string) bool) ([]string, error) {
	var dirs []string
	err := filepath.WalkDir(base, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			return nil
		}
		name := d.Name()
		if path != base && skipPackageDir(name) {
			return filepath.SkipDir
		}
		if has(path) {
			dirs = append(dirs, path)
		}
		return nil
	})
	slices.Sort(dirs)
	return dirs, err
}

func skipPackageDir(name string) bool {
	return strings.HasPrefix(name, ".") || name == "vendor" || name == "node_modules" || name == "target"
}

// packageLabel is what the output calls the package in dir, which is base or below it.
func packageLabel(base, dir string) string {
	rel, err := filepath.Rel(base, dir)
	if err != nil || rel == "." {
		rel = filepath.Base(dir)
	}
	return filepath.ToSlash(rel)
}

func hasTestFiles(dir string) bool {
	tests, _ := asterFiles(dir)
	return tests
}

// asterFiles reports whether dir has *_test.aster files, and whether it has other .aster files.
func asterFiles(dir string) (tests, others bool) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false, false
	}
	for _, e := range entries {
		switch {
		case e.IsDir():
		case strings.HasSuffix(e.Name(), "_test.aster"):
			tests = true
		case strings.HasSuffix(e.Name(), ".aster"):
			others = true
		}
	}
	return tests, others
}
