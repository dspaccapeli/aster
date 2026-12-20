package driver

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestCDependencyFlagsOwnOutput(t *testing.T) {
	flags := []string{"-isystem", "include", "-MMD", "-MF", "old.d", "-MFjoined.d", "-MTold", "-MQ", "old target", "-MP", "-DVALUE=2"}
	want := []string{"-isystem", "include", "-DVALUE=2", "-MD", "-MF", "new.d"}
	if got, reliable := cDependencyFlags(flags, "new.d"); !reliable || !slices.Equal(got, want) {
		t.Fatalf("got %v (reliable=%v), want %v", got, reliable, want)
	}
	for _, forwarded := range [][]string{{"-Wp,-MMD,other.d"}, {"-Xpreprocessor", "-MMD", "-Xpreprocessor", "other.d"}} {
		got, reliable := cDependencyFlags(forwarded, "new.d")
		if reliable || !slices.Equal(got, slices.Concat(forwarded, []string{"-MD", "-MF", "new.d"})) {
			t.Fatalf("want preserved but unreliable forwarded flags, got %v (reliable=%v)", got, reliable)
		}
	}
}

func TestCInputStampsRequireCompleteDepfiles(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "source file.c")
	if err := os.WriteFile(src, []byte("int value;\n"), 0644); err != nil {
		t.Fatal(err)
	}
	valid := filepath.Join(dir, "valid.d")
	if err := os.WriteFile(valid, []byte("out.o: "+strings.ReplaceAll(src, " ", "\\ ")+"\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if stamps := cInputStamps([]string{valid}); len(stamps) != 1 || stamps[src] == "" {
		t.Fatalf("want source stamp, got %v", stamps)
	}
	for _, contents := range []string{"", "not a make rule", "out.o: ", "out.o: " + filepath.Join(dir, "missing.h")} {
		bad := filepath.Join(dir, "bad.d")
		if err := os.WriteFile(bad, []byte(contents), 0644); err != nil {
			t.Fatal(err)
		}
		if stamps := cInputStamps([]string{valid, bad}); stamps != nil {
			t.Fatalf("want nil for incomplete dependencies %q, got %v", contents, stamps)
		}
	}
	if stamps := cInputStamps([]string{valid, filepath.Join(dir, "missing.d")}); stamps != nil {
		t.Fatalf("want nil for a missing depfile, got %v", stamps)
	}
}
