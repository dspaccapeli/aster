package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFmtInPlaceCheckAndList(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "main.aster")
	unformatted := "fn   main(){\nlet  x=1+2\n}\n"
	want := "fn main() {\n    let x = 1 + 2\n}\n"
	if err := os.WriteFile(path, []byte(unformatted), 0o644); err != nil {
		t.Fatal(err)
	}

	// --check reports unformatted file and exits 1 without modifying it.
	var out, errBuf bytes.Buffer
	if code := run([]string{"fmt", "--check", path}, &out, &errBuf); code != 1 {
		t.Fatalf("fmt --check: got exit %d, want 1 (stderr: %s)", code, errBuf.String())
	}
	if !strings.Contains(out.String(), path) {
		t.Fatalf("fmt --check stdout: got %q, want %q", out.String(), path)
	}
	gotBytes, _ := os.ReadFile(path)
	if string(gotBytes) != unformatted {
		t.Fatalf("fmt --check modified file")
	}

	// --list prints file path and exits 0.
	out.Reset()
	errBuf.Reset()
	if code := run([]string{"fmt", "--list", path}, &out, &errBuf); code != 0 {
		t.Fatalf("fmt --list: got exit %d, want 0 (stderr: %s)", code, errBuf.String())
	}
	if !strings.Contains(out.String(), path) {
		t.Fatalf("fmt --list stdout: got %q, want %q", out.String(), path)
	}

	// Default formats in place.
	out.Reset()
	errBuf.Reset()
	if code := run([]string{"fmt", path}, &out, &errBuf); code != 0 {
		t.Fatalf("fmt: got exit %d, want 0 (stderr: %s)", code, errBuf.String())
	}
	gotBytes, _ = os.ReadFile(path)
	if string(gotBytes) != want {
		t.Fatalf("formatted file mismatch:\n--- got ---\n%s--- want ---\n%s", string(gotBytes), want)
	}

	// --check now exits 0.
	out.Reset()
	errBuf.Reset()
	if code := run([]string{"fmt", "--check", path}, &out, &errBuf); code != 0 {
		t.Fatalf("fmt --check after format: got exit %d, want 0", code)
	}
}

func TestFmtStdinAndRecursive(t *testing.T) {
	var out, errBuf bytes.Buffer
	in := strings.NewReader("fn   f()->i32{return  1}\n")
	if code := runFmtCmd([]string{"-"}, in, &out, &errBuf); code != 0 {
		t.Fatalf("fmt -: got exit %d (stderr: %s)", code, errBuf.String())
	}
	if want := "fn f() -> i32 { return 1 }\n"; out.String() != want {
		t.Fatalf("fmt - stdout: got %q, want %q", out.String(), want)
	}

	dir := t.TempDir()
	sub := filepath.Join(dir, "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	p1 := filepath.Join(dir, "a.aster")
	p2 := filepath.Join(sub, "b.aster")
	_ = os.WriteFile(p1, []byte("fn a(){\n}\n"), 0o644)
	_ = os.WriteFile(p2, []byte("fn b(){\n}\n"), 0o644)

	out.Reset()
	errBuf.Reset()
	if code := run([]string{"fmt", dir + "/..."}, &out, &errBuf); code != 0 {
		t.Fatalf("fmt recursive: got exit %d (stderr: %s)", code, errBuf.String())
	}
	for _, p := range []string{p1, p2} {
		b, _ := os.ReadFile(p)
		if !strings.Contains(string(b), "() {}") {
			t.Fatalf("%s was not formatted: %q", p, string(b))
		}
	}
}
