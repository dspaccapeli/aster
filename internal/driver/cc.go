package driver

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
)

type CCConfig struct {
	Compiler  string
	Sysroot   string
	Release   bool
	LTO       bool
	Sanitizer string // optional: "thread", "address", or "undefined"
	// DebugStd says that std, dependencies and the runtime are compiled like the project's own packages (see Options).
	DebugStd bool
	// LTOCacheDir is where ThinLTO keeps the code it generated for each module, so a release link only
	// re-optimizes the modules that changed. Empty means no cache.
	LTOCacheDir string
}

// ResolveCC finds a C11 compiler: the one asked for, $CC, or clang. On macOS /usr/bin/clang is a shim that looks up the
// selected developer tools on every run, so ResolveCC looks them up itself and names their clang directly.
func ResolveCC(explicit string) CCConfig {
	if explicit != "" {
		return CCConfig{Compiler: explicit}
	}
	if envCC := os.Getenv("CC"); envCC != "" {
		return CCConfig{Compiler: envCC}
	}
	if runtime.GOOS == "darwin" {
		const commandLineTools = "/Library/Developer/CommandLineTools"
		selected := os.Getenv("DEVELOPER_DIR")
		if selected == "" {
			selected, _ = os.Readlink("/var/db/xcode_select_link") // what xcode-select -p prints
		}
		for _, dir := range []string{selected, commandLineTools} {
			if cfg, ok := developerCC(dir); ok {
				return cfg
			}
		}
	}
	return CCConfig{Compiler: "clang"}
}

// developerCC finds clang and the macOS SDK in a developer directory, either the Command Line Tools' or Xcode's.
func developerCC(dir string) (CCConfig, bool) {
	if dir == "" {
		return CCConfig{}, false
	}
	for _, at := range []struct{ clang, sdk string }{
		{"usr/bin/clang", "SDKs/MacOSX.sdk"},
		{"Toolchains/XcodeDefault.xctoolchain/usr/bin/clang", "Platforms/MacOSX.platform/Developer/SDKs/MacOSX.sdk"},
	} {
		clang, sdk := filepath.Join(dir, at.clang), filepath.Join(dir, at.sdk)
		if _, err := os.Stat(clang); err != nil {
			continue
		}
		if _, err := os.Stat(sdk); err != nil {
			continue
		}
		return CCConfig{Compiler: clang, Sysroot: sdk}, true
	}
	return CCConfig{}, false
}

// ccFamily is "clang" or "gcc": the option dialect the C compiler speaks.
type ccFamily string

var familyCache sync.Map // compiler -> ccFamily

// family tells clang from gcc by name, and asks the compiler (once per process) when the name does not say, as for
// cc or a wrapper script.
func (cfg CCConfig) family() ccFamily {
	base := strings.ToLower(filepath.Base(cfg.Compiler))
	switch {
	case strings.Contains(base, "clang"):
		return "clang"
	case strings.Contains(base, "gcc"):
		return "gcc"
	}
	if f, ok := familyCache.Load(cfg.Compiler); ok {
		return f.(ccFamily)
	}
	f := ccFamily("gcc")
	if out, err := exec.Command(cfg.Compiler, "--version").Output(); err == nil && strings.Contains(strings.ToLower(string(out)), "clang") {
		f = "clang"
	}
	familyCache.Store(cfg.Compiler, f)
	return f
}

// LTO modes. By default, release builds compile each package with -O2 and no LTO for fast builds (P1);
// --lto opts in to link-time optimization across packages.
const (
	ltoNone = ""
	// ltoThin is clang's ThinLTO with a cache: each module is optimized on its own, in parallel, and a module whose
	// inputs did not change reuses the code generated for it before, so a release rebuild costs about what the change costs.
	ltoThin = "thin"
	// ltoFull is clang's full LTO, used when no linker that can run ThinLTO with a cache is installed. It optimizes the
	// whole program on one core on every link.
	ltoFull = "full"
	// ltoGCC is gcc's LTO, partitioned over all cores (-flto=auto).
	ltoGCC = "gcc"
)

var thinLTOLinkerCache sync.Map // compiler -> bool

// hasThinLTOLinker reports whether clang has an lld that can link its ThinLTO objects: the lld that clang itself would
// run, from the same LLVM release or a newer one. An older lld cannot read newer bitcode, so it would fail every release
// link. It asks clang and lld once per process.
func (cfg CCConfig) hasThinLTOLinker() bool {
	if ok, found := thinLTOLinkerCache.Load(cfg.Compiler); found {
		return ok.(bool)
	}
	ok := false
	if out, err := exec.Command(cfg.Compiler, "-print-prog-name=ld.lld").Output(); err == nil {
		// A full path, or the bare name when clang finds no lld of its own.
		if lld, err := exec.LookPath(strings.TrimSpace(string(out))); err == nil {
			ccOut, _ := exec.Command(cfg.Compiler, "--version").Output()
			lldOut, _ := exec.Command(lld, "--version").Output()
			cc, ld := llvmMajor(string(ccOut)), llvmMajor(string(lldOut))
			ok = cc > 0 && ld >= cc
		}
	}
	thinLTOLinkerCache.Store(cfg.Compiler, ok)
	return ok
}

var macroPrefixMapCache sync.Map // compiler -> bool

// hasMacroPrefixMap reports whether the compiler knows -fmacro-prefix-map, which came with gcc 8 and clang 10. It asks
// once per process.
func (cfg CCConfig) hasMacroPrefixMap() bool {
	if ok, found := macroPrefixMapCache.Load(cfg.Compiler); found {
		return ok.(bool)
	}
	ok := exec.Command(cfg.Compiler, "-fmacro-prefix-map=a=b", "-E", "-x", "c", os.DevNull).Run() == nil
	macroPrefixMapCache.Store(cfg.Compiler, ok)
	return ok
}

func isWordChar(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_'
}

func scanDigits(s string, i int) int {
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	return i
}

// llvmMajor finds the major version in `clang --version`, `gcc --version`, or `ld.lld --version` output, such as 18 in
// "Ubuntu clang version 18.1.3" or "LLD 18.1.3 (compatible with GNU linkers)". It returns 0 when there is none.
func llvmMajor(versionOutput string) int {
	for i := 0; i < len(versionOutput); i++ {
		if versionOutput[i] < '0' || versionOutput[i] > '9' {
			continue
		}
		if i > 0 && isWordChar(versionOutput[i-1]) {
			continue
		}
		endMajor := scanDigits(versionOutput, i)
		if endMajor >= len(versionOutput) || versionOutput[endMajor] != '.' {
			i = endMajor - 1
			continue
		}
		endMinor := scanDigits(versionOutput, endMajor+1)
		if endMinor == endMajor+1 || endMinor >= len(versionOutput) || versionOutput[endMinor] != '.' {
			continue
		}
		endPatch := scanDigits(versionOutput, endMinor+1)
		if endPatch == endMinor+1 {
			continue
		}
		n, _ := strconv.Atoi(versionOutput[i:endMajor])
		return n
	}
	return 0
}

// lto returns the link-time optimization mode of the configuration.
func (cfg CCConfig) lto() string {
	if !cfg.Release || !cfg.LTO {
		return ltoNone
	}
	if cfg.family() == "gcc" {
		return ltoGCC
	}
	// Apple's ld64 runs ThinLTO itself; elsewhere ThinLTO with a cache needs an lld that matches clang.
	if runtime.GOOS == "darwin" || cfg.hasThinLTOLinker() {
		return ltoThin
	}
	return ltoFull
}

// optFlags returns the optimization and debug-info options of one translation unit. In dev builds, prebuilt code (std,
// locked dependencies and the runtime, which are compiled once per machine and cached) is optimized while the
// project's own packages are not, so dev builds stay fast and dev binaries do not crawl through unoptimized std code.
func (cfg CCConfig) optFlags(prebuilt bool) []string {
	switch {
	case cfg.Release:
		return []string{"-O2"}
	case prebuilt:
		if cfg.family() == "gcc" {
			return []string{"-O2", "-g1"}
		}
		return []string{"-O2", "-gline-tables-only"} // keeps file:line in backtraces and sanitizer reports
	default:
		return []string{"-O0", "-g"}
	}
}

// flags returns the options for compiling C11 source files. prebuilt marks code that is built once per machine (see
// optFlags).
func (cfg CCConfig) flags(prebuilt bool) []string {
	args := []string{"-std=c11", "-fwrapv", "-fno-strict-aliasing"}
	args = append(args, cfg.optFlags(prebuilt)...)
	if !cfg.Release {
		args = append(args, "-DASTER_TRACE") // panics print a stack trace: see runtime/trace.c
	}
	switch cfg.lto() {
	case ltoThin:
		args = append(args, "-flto=thin")
	case ltoFull:
		args = append(args, "-flto")
	case ltoGCC:
		args = append(args, "-flto=auto")
	}
	return append(args, cfg.sharedFlags()...)
}

// sharedFlags returns the options that compiling and linking share.
func (cfg CCConfig) sharedFlags() []string {
	var args []string
	if cfg.Sysroot != "" {
		args = append(args, "-isysroot", cfg.Sysroot)
	}
	if cfg.Sanitizer != "" {
		args = append(args, "-fsanitize="+cfg.Sanitizer)
		if cfg.Sanitizer == "undefined" {
			args = append(args, "-fno-sanitize-recover=undefined")
		}
	}
	return args
}

// linkFlags returns the options for linking. With LTO the optimizer and code generator run at link time, so the
// optimization level is passed again.
func (cfg CCConfig) linkFlags() []string {
	var args []string
	switch cfg.lto() {
	case ltoThin:
		args = append(args, "-O2", "-flto=thin")
		if runtime.GOOS != "darwin" {
			args = append(args, "-fuse-ld=lld")
		}
		if cfg.LTOCacheDir != "" {
			// -Xlinker, since -Wl would split a path at its commas.
			if runtime.GOOS == "darwin" {
				args = append(args, "-Xlinker", "-cache_path_lto", "-Xlinker", cfg.LTOCacheDir, "-Wl,-prune_after_lto,604800")
			} else {
				// Entries unused for a week go, and the cache stays under 1 GiB.
				args = append(args, "-Xlinker", "--thinlto-cache-dir="+cfg.LTOCacheDir,
					"-Wl,--thinlto-cache-policy=prune_after=168h:cache_size_bytes=1g")
			}
		}
	case ltoFull:
		args = append(args, "-O2", "-flto")
	case ltoGCC:
		args = append(args, "-O2", "-flto=auto")
	}
	return append(args, cfg.sharedFlags()...)
}

// Describe says in a few words how the configuration compiles, for the line a build prints.
func (cfg CCConfig) Describe() string {
	name := filepath.Base(cfg.Compiler)
	var s string
	if cfg.Release {
		s = "release: -O2"
		switch cfg.lto() {
		case ltoThin:
			s += ", ThinLTO"
		case ltoFull:
			s += ", full LTO (install clang's lld for cached ThinLTO)"
		case ltoGCC:
			s += ", LTO"
		}
	} else if cfg.DebugStd {
		s = "dev: -O0 -g, also std and dependencies"
	} else {
		s = "dev: -O0 -g; std and dependencies -O2"
	}
	if cfg.Sanitizer != "" {
		s += ", " + cfg.Sanitizer + " sanitizer"
	}
	return s + ", " + name
}

// run runs the C compiler. what names the step in the error.
func (cfg CCConfig) run(what string, args []string) error {
	out, err := exec.Command(cfg.Compiler, args...).CombinedOutput()
	// On a Mac without developer tools, /usr/bin/clang is a shim that only says so.
	if errors.Is(err, exec.ErrNotFound) || errors.Is(err, fs.ErrNotExist) ||
		err != nil && strings.Contains(string(out), "xcrun: error: invalid active developer path") {
		return missingCCError(cfg.Compiler)
	}
	if err != nil {
		return fmt.Errorf("%s failed (%s): %v\n%s", what, cfg.Compiler, err, out)
	}
	return nil
}

// missingCCError says that the C compiler does not exist and how to install one. Aster does not bundle a C compiler:
// it would make the download many times larger.
func missingCCError(compiler string) error {
	install := "Install clang or gcc with your package manager, for example: sudo apt install clang"
	if runtime.GOOS == "darwin" {
		install = "Install Apple's command line tools, which include clang: xcode-select --install"
	}
	return fmt.Errorf("the C compiler %q not found: Aster compiles to C and needs a C11 compiler such as clang or gcc\n"+
		"%s\n"+
		"To use another C compiler, pass --cc=<compiler> or set $CC", compiler, install)
}

// CompileC compiles C11 source files (a program and the runtime's) into a native executable.
func CompileC(cfg CCConfig, cFiles []string, includeDir, outBin string) error {
	args := append(cfg.flags(false), cfg.linkFlags()...)
	args = append(args, "-I", includeDir)
	args = append(args, cFiles...)
	return cfg.run("C compilation", append(args, "-lpthread", "-o", outBin))
}

// CompileToObject compiles a single C11 translation unit into a `.o` object file. prebuilt marks code that is built once
// per machine: std, locked dependencies and the runtime. cflags are those of the installed C libraries it uses.
func CompileToObject(cfg CCConfig, cFile string, includeDirs, cflags []string, outObj string, prebuilt bool) error {
	args := cfg.flags(prebuilt)
	// Aster headers use quoted includes. A generated sqlite3.h must never satisfy <sqlite3.h>.
	for _, inc := range includeDirs {
		args = append(args, "-iquote", inc)
	}
	args = append(args, cflags...)
	return cfg.run("C object compilation", append(args, "-c", cFile, "-o", outObj))
}

// LinkObjects links one or more `.o` files, and the installed C libraries libFlags name, into a native executable.
func LinkObjects(cfg CCConfig, objFiles, libFlags []string, outBin string) error {
	args := append(cfg.linkFlags(), objFiles...)
	args = append(args, libFlags...) // after the objects: some linkers only look back for what needs them
	return cfg.run("linking", append(args, "-lpthread", "-o", outBin))
}
