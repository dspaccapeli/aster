package driver

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// The selected developer tools are used, whether they are Xcode's or the Command Line Tools'.
func TestResolveCCUsesSelectedDeveloperTools(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("only macOS has selectable developer tools")
	}
	t.Setenv("CC", "")
	for _, layout := range []struct{ name, clang, sdk string }{
		{"Command Line Tools", "usr/bin/clang", "SDKs/MacOSX.sdk"},
		{"Xcode", "Toolchains/XcodeDefault.xctoolchain/usr/bin/clang", "Platforms/MacOSX.platform/Developer/SDKs/MacOSX.sdk"},
	} {
		t.Run(layout.name, func(t *testing.T) {
			dir := t.TempDir()
			want := CCConfig{Compiler: filepath.Join(dir, layout.clang), Sysroot: filepath.Join(dir, layout.sdk)}
			if err := os.MkdirAll(filepath.Dir(want.Compiler), 0755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(want.Compiler, nil, 0755); err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(want.Sysroot, 0755); err != nil {
				t.Fatal(err)
			}
			t.Setenv("DEVELOPER_DIR", dir)
			if got := ResolveCC(""); got != want {
				t.Fatalf("got %+v, want %+v", got, want)
			}
		})
	}
	t.Setenv("CC", "mycc")
	if got := ResolveCC(""); got.Compiler != "mycc" {
		t.Fatalf("$CC is ignored: got %+v", got)
	}
}
