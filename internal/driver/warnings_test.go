package driver_test

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"aster-lang/internal/diag"
	"aster-lang/internal/driver"
)

func TestCachedBuildEmitsWarnings(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "main.aster")
	if err := os.WriteFile(src, []byte("fn main() { let unused = 42 }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var warnings bytes.Buffer
	opts := driver.Options{
		GlobalCacheDir: filepath.Join(dir, "global"),
		Output:         filepath.Join(dir, "app"),
		Warn:           func(m diag.Message) { warnings.WriteString(m.Rendered) },
	}
	if _, err := driver.BuildFileReport(src, opts); err != nil {
		t.Fatal(err)
	}
	want := warnings.String()
	if !strings.Contains(want, `warning: unused variable "unused"`) {
		t.Fatalf("missing warning on first build: %q", want)
	}
	warnings.Reset()
	report, err := driver.BuildFileReport(src, opts)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(report.Cached, filepath.Base(dir)) || warnings.String() != want {
		t.Fatalf("cached packages %v, warnings %q, want cached entry package with %q", report.Cached, warnings.String(), want)
	}
}

func TestCheckFileEmitsWarnings(t *testing.T) {
	dir := t.TempDir()
	srcPath := filepath.Join(dir, "main.aster")
	src := `
import "std/io"

fn main() {
    let unused = 42
}
`
	if err := os.WriteFile(srcPath, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	stdDir, err := filepath.Abs(filepath.Join("..", "..", "std"))
	if err != nil {
		t.Fatal(err)
	}
	var warns bytes.Buffer
	opts := driver.Options{
		StdDir: stdDir,
		Warn:   func(m diag.Message) { warns.WriteString(m.Rendered) },
	}
	if err := driver.CheckFile(srcPath, opts); err != nil {
		t.Fatalf("CheckFile failed on warning-only file: %v", err)
	}
	got := warns.String()
	if !strings.Contains(got, `warning: unused import "std/io"`) {
		t.Errorf("expected unused import warning, got:\n%s", got)
	}
	if !strings.Contains(got, `warning: unused variable "unused"`) {
		t.Errorf("expected unused variable warning, got:\n%s", got)
	}
	if strings.Contains(got, "std/") && !strings.Contains(got, `unused import "std/io"`) {
		t.Errorf("unexpected std warnings leaked:\n%s", got)
	}
}
