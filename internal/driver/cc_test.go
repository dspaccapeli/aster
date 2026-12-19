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

func hasAll(args []string, want ...string) bool {
	set := map[string]bool{}
	for _, a := range args {
		set[a] = true
	}
	for _, w := range want {
		if !set[w] {
			return false
		}
	}
	return true
}

// Dev builds leave the project's code unoptimized and optimize what is built once per machine; release builds optimize
// everything and link with LTO.
func TestProfileFlags(t *testing.T) {
	for _, cc := range []string{"clang", "gcc"} {
		dev := CCConfig{Compiler: cc}
		if f := dev.flags(false); !hasAll(f, "-O0", "-g") {
			t.Errorf("%s dev, project code: %v", cc, f)
		}
		if f := dev.flags(true); !hasAll(f, "-O2") || hasAll(f, "-O0") {
			t.Errorf("%s dev, prebuilt code: %v", cc, f)
		}
		if f := dev.linkFlags(); len(f) != 0 {
			t.Errorf("%s dev link: %v", cc, f)
		}
		rel := CCConfig{Compiler: cc, Release: true, LTOCacheDir: "/cache"}
		for _, prebuilt := range []bool{false, true} {
			if f := rel.flags(prebuilt); !hasAll(f, "-O2") || hasAll(f, "-g") {
				t.Errorf("%s release: %v", cc, f)
			}
		}
	}
	gcc := CCConfig{Compiler: "gcc", Release: true}
	if f := gcc.linkFlags(); !hasAll(f, "-O2", "-flto=auto") {
		t.Errorf("gcc release link: %v", f)
	}
	clang := CCConfig{Compiler: "clang", Release: true, LTOCacheDir: "/cache"}
	switch clang.lto() {
	case ltoThin:
		if f := clang.flags(false); !hasAll(f, "-flto=thin") {
			t.Errorf("ThinLTO compile: %v", f)
		}
		f := clang.linkFlags()
		if !hasAll(f, "-flto=thin") {
			t.Errorf("ThinLTO link: %v", f)
		}
		if runtime.GOOS == "darwin" && !hasAll(f, "-Wl,-cache_path_lto,/cache") {
			t.Errorf("ThinLTO link without a cache: %v", f)
		}
		if runtime.GOOS != "darwin" && !hasAll(f, "-fuse-ld=lld", "-Wl,--thinlto-cache-dir=/cache") {
			t.Errorf("ThinLTO link without lld or a cache: %v", f)
		}
	case ltoFull:
		if f := clang.linkFlags(); !hasAll(f, "-flto") {
			t.Errorf("full LTO link: %v", f)
		}
	default:
		t.Errorf("clang release builds without LTO")
	}
	if f := (CCConfig{Compiler: "tcc", Release: true}).flags(false); len(f) != 0 {
		t.Errorf("tcc takes no flags: %v", f)
	}
}
