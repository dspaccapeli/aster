package driver

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"aster-lang/internal/pkg"
)

func TestCompareVersions(t *testing.T) {
	older := [][2]string{
		{"1.9", "1.10"}, {"1.2", "1.2.1"}, {"2.0", "10"}, {"1.0a", "1.0b"}, {"1.a", "1.1"}, {"", "1"}, {"3.0.9", "3.1"},
		{"1.2.3", "1.2.3-1"}, {"1.99999999999999999999", "2.0"},
	}
	for _, v := range older {
		if compareVersions(v[0], v[1]) != -1 || compareVersions(v[1], v[0]) != 1 {
			t.Errorf("want %q before %q", v[0], v[1])
		}
	}
	for _, v := range [][2]string{{"1.0", "1.0"}, {"1.01", "1.1"}, {"1.2", "1-2"}, {"", ""}} {
		if compareVersions(v[0], v[1]) != 0 {
			t.Errorf("want %q and %q equal", v[0], v[1])
		}
	}
}

func TestReadPC(t *testing.T) {
	first, second := t.TempDir(), t.TempDir()
	write := func(dir, name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name+".pc"), []byte(text), 0644); err != nil {
			t.Fatal(err)
		}
	}
	write(first, "top", `# A comment.
prefix = /opt/top
libdir=${prefix}/lib
Name: top
Version: 2.4.1
Requires: base >= 1.0, loop
Requires.private: hidden
Cflags: -I${prefix}/include -I/usr/include \
  -DTOP="a b" # more
Libs: -L${libdir} -L/usr/lib -ltop
`)
	write(second, "top", "Version: 1\nLibs: -lwrong\n") // the first directory has another
	write(second, "base", "Version: 1.5\nCflags: -I/opt/base\nLibs: -lbase\n")
	write(second, "loop", "Version: 1\nRequires: base top\nLibs: -lloop\n")
	write(second, "hidden", "Version: 1\nCflags: -DHIDDEN\nLibs: -lhidden\n")
	write(second, "here", "Version: 1\nCflags: -I${pcfiledir}/../include\nLibs: '-L/my libs' -lhere $$x\n")
	write(second, "picky", "Version: 1\nRequires: base >= 9\n")
	write(second, "orphan", "Version: 1\nRequires: nowhere\n")
	write(second, "broken", "Version: 1\nLibs: -L${nothing}\n")
	dirs := []string{filepath.Join(first, "missing"), first, second}
	real, err := filepath.EvalSymlinks(second)
	if err != nil {
		t.Fatal(err)
	}

	// A library's own flags come before those of what it needs, and base after loop, which needs it too.
	flags := []struct {
		lib          pkg.CLibrary
		cflags, libs []string
	}{
		{pkg.CLibrary{Name: "top"}, []string{"-I/opt/top/include", "-DTOP=a b", "-I/opt/base", "-DHIDDEN"}, []string{"-L/opt/top/lib", "-ltop", "-lloop", "-lbase"}},
		{pkg.CLibrary{Name: "here"}, []string{"-I" + real + "/../include"}, []string{"-L/my libs", "-lhere", "$x"}},
		{pkg.CLibrary{Name: "base", MinVersion: "1.5", BelowVersion: "1.6"}, []string{"-I/opt/base"}, []string{"-lbase"}},
	}
	for _, tc := range flags {
		got, err := readPC(tc.lib, dirs)
		if err != nil || !slices.Equal(got.cflags, tc.cflags) || !slices.Equal(got.ldflags, tc.libs) {
			t.Errorf("%s: got %q %q, %v; want %q %q", tc.lib.Name, got.cflags, got.ldflags, err, tc.cflags, tc.libs)
		}
	}

	fails := []struct {
		lib  pkg.CLibrary
		want string
	}{
		{pkg.CLibrary{Name: "base", MinVersion: "1.10"}, "base >= 1.10 is needed, found 1.5"},
		{pkg.CLibrary{Name: "base", BelowVersion: "1.5"}, "base < 1.5 is needed, found 1.5"},
		{pkg.CLibrary{Name: "picky"}, "picky needs base >= 9, found 1.5"},
		{pkg.CLibrary{Name: "orphan"}, "orphan needs nowhere, which is not installed"},
		{pkg.CLibrary{Name: "broken"}, "unknown variable"},
	}
	for _, tc := range fails {
		if _, err := readPC(tc.lib, dirs); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: want error with %q, got %v", tc.lib.Name, tc.want, err)
		}
	}
	if _, err := readPC(pkg.CLibrary{Name: "nowhere"}, dirs); !errors.Is(err, errNoPC) {
		t.Errorf("want errNoPC, got %v", err)
	}
}
