package main

import (
	"path/filepath"
	"testing"

	"aster-lang/internal/driver"
)

// Every kernel builds with this compiler and std alone. Nothing is timed: this keeps the benchmarks from going stale.
func TestKernelsBuild(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", "testdata", "kernels"))
	if err != nil {
		t.Fatal(err)
	}
	names, err := kernelNames(root)
	if err != nil {
		t.Fatal(err)
	}
	out := t.TempDir()
	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			_, err := driver.BuildFile(filepath.Join(root, name, "main.aster"), driver.Options{
				Output:   filepath.Join(out, name),
				CacheDir: filepath.Join(out, "cache"), // shared, so std is compiled once
			})
			if err != nil {
				t.Error(err)
			}
		})
	}
}
