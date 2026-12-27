package driver_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"aster-lang/internal/driver"
)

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
		StdDir:     stdDir,
		WarnWriter: &warns,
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
