package driver

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"aster-lang/internal/pkg"
)

func TestAbsIncludeFlags(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	if err := os.Mkdir("inc", 0755); err != nil {
		t.Fatal(err)
	}
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	inc := filepath.Join(wd, "inc")
	flags := []string{"-Iinc", "-I", "inc", "-isystem", "inc", "-isysteminc", "-I/usr/../usr/include", "-I=/x", "-Inone", "-DX=inc", "inc"}
	want := []string{"-I" + inc, "-I", inc, "-isystem", inc, "-isystem" + inc, "-I/usr/../usr/include", "-I=/x", "-Inone", "-DX=inc", "inc"}
	before := slices.Clone(flags)
	if got := absIncludeFlags(flags); !slices.Equal(got, want) {
		t.Errorf("got  %q\nwant %q", got, want)
	}
	if !slices.Equal(flags, before) {
		t.Errorf("the flags it was given are now %q", flags)
	}
}

// A C compiler that is given by a relative path runs in other directories too.
func TestRelativeCompilerInOtherDirectory(t *testing.T) {
	t.Chdir(t.TempDir())
	other := t.TempDir()
	if err := os.WriteFile("mycc", []byte("#!/bin/sh\npwd > ran\n"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := CompileToObject(CCConfig{Compiler: "./mycc"}, other, "a.c", nil, nil, "a.o", false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(other, "ran")); err != nil {
		t.Errorf("the compiler did not run in the directory: %v", err)
	}
}

// clang and older gcc take what is before the first "=" for the old name.
func TestLockedNamesInCacheWithEqualsSign(t *testing.T) {
	p := &pkg.Package{ImportPath: "@acme/lib", DepName: "@acme/lib", SourceRoot: "/a=b/src/1234"}
	want := []string{"-fdebug-prefix-map=@acme/lib/=/a=b/src/1234/"}
	if got := lockedNameFlags(CCConfig{Compiler: "clang"}, p); !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}
