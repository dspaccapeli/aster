package driver

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"aster-lang/internal/pkg"
)

func TestCNameFlags(t *testing.T) {
	compiler := func(command string) string {
		path := filepath.Join(t.TempDir(), "gcc")
		if err := os.WriteFile(path, []byte("#!/bin/sh\n"+command+"\n"), 0755); err != nil {
			t.Fatal(err)
		}
		return path
	}
	current, old := compiler("exit 0"), compiler(`case "$*" in *-fmacro-prefix-map*) exit 1;; esac`)
	for _, tc := range []struct {
		what, compiler, root, base string
		cFiles, hFiles             []string
		want                       []string
	}{
		{"a dependency's C", current, "/src/1234", "@acme/lib", []string{"/src/1234/lib.c"}, nil, []string{"-fmacro-prefix-map=/src/1234/=@acme/lib/"}},
		{"the project's C header", current, "/home/me/app", "", nil, []string{"/home/me/app/app/x.h"}, []string{"-fmacro-prefix-map=/home/me/app/="}},
		{"a project in /", current, "/", "", []string{"/app/x.c"}, nil, []string{"-fmacro-prefix-map=/="}},
		{"no C", current, "/src/1234", "@acme/lib", nil, nil, nil},
		{"an old compiler", old, "/src/1234", "@acme/lib", []string{"/src/1234/lib.c"}, nil, nil},
		{"= in the path", current, "/a=b/1234", "@acme/lib", []string{"/a=b/1234/lib.c"}, nil, nil},
	} {
		p := &pkg.Package{SourceRoot: tc.root, SourceBase: tc.base, CFiles: tc.cFiles, HFiles: tc.hFiles}
		if got := cNameFlags(CCConfig{Compiler: tc.compiler}, p); !slices.Equal(got, tc.want) {
			t.Errorf("%s: got %q, want %q", tc.what, got, tc.want)
		}
	}
}
