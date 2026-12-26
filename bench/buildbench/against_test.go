package main

import (
	"os/exec"
	"path/filepath"
	"testing"

	"aster-lang/internal/driver"
)

// The project that -against times is the same program in Aster, Go and Rust. A small one is run, since the numbers in a
// big one overflow.
func TestAgainstTheSameProgram(t *testing.T) {
	tmp := t.TempDir()
	run := func(program string) string {
		t.Helper()
		out, err := exec.Command(program).Output()
		if err != nil {
			t.Fatal(err)
		}
		return string(out)
	}
	build := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command(args[0], args[1:]...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
	}
	const pkgs, fns = 2, 3

	aster, program := filepath.Join(tmp, "aster"), filepath.Join(tmp, "a.out")
	writeSynthetic(aster, pkgs, fns, false)
	if _, err := driver.BuildProject(aster, "app", driver.Options{Output: program}); err != nil {
		t.Fatal(err)
	}
	want := run(program)

	golang, program := filepath.Join(tmp, "go"), filepath.Join(tmp, "go.out")
	writeGo(golang, pkgs, fns)
	build(golang, "go", "build", "-o", program, "./app")
	if got := run(program); got != want {
		t.Errorf("Go prints %q, Aster %q", got, want)
	}

	if _, err := exec.LookPath("cargo"); err != nil {
		t.Skip("no cargo on PATH")
	}
	rust := filepath.Join(tmp, "rust")
	writeRust(rust, pkgs, fns)
	build(rust, "cargo", "build", "--offline", "--quiet", "--target-dir", filepath.Join(rust, "target"))
	if got := run(filepath.Join(rust, "target", "debug", "app")); got != want {
		t.Errorf("Rust prints %q, Aster %q", got, want)
	}
}
