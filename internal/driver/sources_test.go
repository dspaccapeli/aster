package driver

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"aster-lang/internal/pkg"
)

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

func TestLockedNameFlags(t *testing.T) {
	compiler := func(command string) string {
		path := filepath.Join(t.TempDir(), "gcc")
		if err := os.WriteFile(path, []byte("#!/bin/sh\n"+command+"\n"), 0755); err != nil {
			t.Fatal(err)
		}
		return path
	}
	current, old := compiler("exit 0"), compiler(`case "$*" in *-fmacro-prefix-map*) exit 1;; esac`)
	const debug, macro = "-fdebug-prefix-map=@acme/lib/=/src/1234/", "-fmacro-prefix-map=/src/1234/=@acme/lib/"
	for _, tc := range []struct {
		what, compiler, root string
		cFiles, hFiles       []string
		want                 []string
	}{
		{"C", current, "/src/1234", []string{"/src/1234/lib.c"}, nil, []string{debug, macro}},
		{"a C header", current, "/src/1234", nil, []string{"/src/1234/lib.h"}, []string{debug, macro}},
		{"no C", current, "/src/1234", nil, nil, []string{debug}},
		{"C and an old compiler", old, "/src/1234", []string{"/src/1234/lib.c"}, nil, []string{debug}},
		// clang and older gcc take what is before the first "=" for the old name.
		{"= in the path", current, "/a=b/1234", []string{"/a=b/1234/lib.c"}, nil, []string{"-fdebug-prefix-map=@acme/lib/=/a=b/1234/"}},
	} {
		p := &pkg.Package{ImportPath: "@acme/lib", DepName: "@acme/lib", SourceRoot: tc.root, CFiles: tc.cFiles, HFiles: tc.hFiles}
		if got := lockedNameFlags(CCConfig{Compiler: tc.compiler}, p); !slices.Equal(got, tc.want) {
			t.Errorf("%s: got %q, want %q", tc.what, got, tc.want)
		}
	}
}
