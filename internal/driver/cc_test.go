package driver

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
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
// everything with -O2 and only link with LTO when LTO is enabled.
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
		rel := CCConfig{Compiler: cc, Release: true}
		for _, prebuilt := range []bool{false, true} {
			if f := rel.flags(prebuilt); !hasAll(f, "-O2") || hasAll(f, "-g") || hasAll(f, "-flto") || hasAll(f, "-flto=thin") || hasAll(f, "-flto=auto") {
				t.Errorf("%s release (no LTO): %v", cc, f)
			}
		}
		if f := rel.linkFlags(); len(f) != 0 {
			t.Errorf("%s release (no LTO) link: %v", cc, f)
		}
	}
	gcc := CCConfig{Compiler: "gcc", Release: true, LTO: true}
	if f := gcc.linkFlags(); !hasAll(f, "-O2", "-flto=auto") {
		t.Errorf("gcc release+LTO link: %v", f)
	}
	clang := CCConfig{Compiler: "clang", Release: true, LTO: true, LTOCacheDir: "/cache"}
	switch clang.lto() {
	case ltoThin:
		if f := clang.flags(false); !hasAll(f, "-flto=thin") {
			t.Errorf("ThinLTO compile: %v", f)
		}
		f := clang.linkFlags()
		if !hasAll(f, "-flto=thin") {
			t.Errorf("ThinLTO link: %v", f)
		}
		if runtime.GOOS == "darwin" && !hasAll(f, "-Xlinker", "-cache_path_lto", "/cache") {
			t.Errorf("ThinLTO link without a cache: %v", f)
		}
		if runtime.GOOS != "darwin" && !hasAll(f, "-fuse-ld=lld", "-Xlinker", "--thinlto-cache-dir=/cache") {
			t.Errorf("ThinLTO link without lld or a cache: %v", f)
		}
	case ltoFull:
		if f := clang.linkFlags(); !hasAll(f, "-flto") {
			t.Errorf("full LTO link: %v", f)
		}
	default:
		t.Errorf("clang release+LTO builds without LTO")
	}
}

// Release builds use ThinLTO only with an lld that can read clang's bitcode: clang's own, from the same LLVM release or
// a newer one. With an older lld they fall back to full LTO, which links through the default linker.
func TestThinLTONeedsMatchingLLD(t *testing.T) {
	if runtime.GOOS == "darwin" || runtime.GOOS == "windows" {
		t.Skip("macOS links ThinLTO with ld64; the fake tools are shell scripts")
	}
	for _, tc := range []struct {
		name, lldVersion string // lldVersion "" means no lld at all
		want             string
	}{
		{"same release", "Ubuntu LLD 18.1.3 (compatible with GNU linkers)", ltoThin},
		{"newer lld", "LLD 19.1.0 (compatible with GNU linkers)", ltoThin},
		{"older lld", "Debian LLD 14.0.6 (compatible with GNU linkers)", ltoFull},
		{"no lld", "", ltoFull},
		{"unreadable version", "LLD (compatible with GNU linkers)", ltoFull},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			lld := filepath.Join(dir, "ld.lld")
			progName := "ld.lld" // what clang prints when it finds no lld
			if tc.lldVersion != "" {
				writeScript(t, lld, "echo '"+tc.lldVersion+"'")
				progName = lld
			}
			clang := filepath.Join(dir, "clang")
			writeScript(t, clang, `case "$1" in
-print-prog-name=ld.lld) echo '`+progName+`' ;;
--version) echo 'Ubuntu clang version 18.1.3 (1ubuntu1)' ;;
esac`)
			t.Setenv("PATH", "/nonexistent")
			if got := (CCConfig{Compiler: clang, Release: true, LTO: true}).lto(); got != tc.want {
				t.Errorf("LTO mode %q, want %q", got, tc.want)
			}
		})
	}
	if got := llvmMajor("clang version 20.1.8 (https://github.com/llvm/llvm-project 87f0227cb601)"); got != 20 {
		t.Errorf("llvmMajor = %d, want 20", got)
	}
}

func TestLLVMMajor(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		out  string
		want int
	}{
		{"ubuntu clang", "Ubuntu clang version 18.1.3 (1ubuntu1)\nTarget: x86_64-pc-linux-gnu\n", 18},
		{"upstream clang", "clang version 20.1.8 (https://github.com/llvm/llvm-project 87f0227cb601)", 20},
		{"apple clang", "Apple clang version 16.0.0 (clang-1600.0.26.6)\nTarget: arm64-apple-darwin24.0.0\n", 16},
		{"ubuntu gcc", "gcc (Ubuntu 13.3.0-6ubuntu2~24.04) 13.3.0\nCopyright (C) 2023 Free Software Foundation, Inc.\n", 13},
		{"homebrew gcc", "gcc-14 (Homebrew GCC 14.2.0_1) 14.2.0", 14},
		{"lld", "LLD 18.1.3 (compatible with GNU linkers)", 18},
		{"debian lld", "Debian LLD 14.0.6 (compatible with GNU linkers)", 14},
		{"no version", "LLD (compatible with GNU linkers)", 0},
		{"empty", "", 0},
		{"two components only", "clang version 18.1", 0},
		{"non-word-boundary prefix", "foo18.1.3", 0},
		{"v-prefixed", "v18.1.3", 0},
		{"bad triple before good triple", "build 1.2.a clang version 19.0.1", 19},
		{"start of string", "17.0.6-rc1", 17},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := llvmMajor(tc.out); got != tc.want {
				t.Errorf("llvmMajor(%q) = %d, want %d", tc.out, got, tc.want)
			}
		})
	}
}

func writeScript(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0755); err != nil {
		t.Fatal(err)
	}
}

// A C compiler that does not exist is reported as such, with how to install one or choose another.
func TestMissingCCSaysHowToInstallOne(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "a.c")
	if err := os.WriteFile(src, []byte("int x;\n"), 0644); err != nil {
		t.Fatal(err)
	}
	compilers := []string{"aster-no-such-cc", filepath.Join(dir, "missing", "cc")}
	if runtime.GOOS != "windows" {
		// What /usr/bin/clang does on a Mac without developer tools.
		shim := filepath.Join(dir, "clang")
		script := "#!/bin/sh\necho 'xcrun: error: invalid active developer path (/Library/Developer/CommandLineTools), missing xcrun at: /Library/Developer/CommandLineTools/usr/bin/xcrun' >&2\nexit 1\n"
		if err := os.WriteFile(shim, []byte(script), 0755); err != nil {
			t.Fatal(err)
		}
		compilers = append(compilers, shim)
	}
	install := "sudo apt install clang"
	if runtime.GOOS == "darwin" {
		install = "xcode-select --install"
	}
	for _, cc := range compilers {
		err := CompileToObject(CCConfig{Compiler: cc}, src, nil, nil, filepath.Join(dir, "a.o"), false)
		if err == nil {
			t.Fatalf("%s: compiled", cc)
		}
		for _, want := range []string{cc, "not found", install, "--cc=", "$CC"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("%s: the error does not say %q:\n%v", cc, want, err)
			}
		}
	}
}

func TestLTORequiresRelease(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "main.aster")
	if err := os.WriteFile(src, []byte("fn main() {}\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := BuildFile(src, Options{LTO: true}); err == nil || !strings.Contains(err.Error(), "--lto") {
		t.Fatalf("expected --lto without --release error, got %v", err)
	}
}

func TestToolchainKeySeparatesLTO(t *testing.T) {
	if got := (CCConfig{Compiler: "clang", Release: true, LTO: false}).Describe(); strings.Contains(got, "LTO") {
		t.Errorf("plain release Describe() should not mention LTO: %q", got)
	}
	if got := (CCConfig{Compiler: "clang", Release: true, LTO: true}).Describe(); !strings.Contains(got, "LTO") {
		t.Errorf("release+LTO Describe() should mention LTO: %q", got)
	}
}
