package driver

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
)

type CCConfig struct {
	Compiler  string
	Sysroot   string
	Release   bool
	Sanitizer string // optional: "thread", "address", or "undefined"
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

func isTCC(compiler string) bool {
	return filepath.Base(compiler) == "tcc"
}

// ccFamily is "clang", "gcc" or "tcc": the option dialect the C compiler speaks.
type ccFamily string

var familyCache sync.Map // compiler -> ccFamily

// family tells clang from gcc by name, and asks the compiler (once per process) when the name does not say, as for
// cc or a wrapper script.
func (cfg CCConfig) family() ccFamily {
	if isTCC(cfg.Compiler) {
		return "tcc"
	}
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

// LTO modes. Every release build links with link-time optimization: without it, generic std code such as Vec and Map
// cannot be inlined into the packages that use it.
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

var versionRE = regexp.MustCompile(`\b(\d+)\.\d+\.\d+`)

// llvmMajor finds the major version in `clang --version` or `ld.lld --version` output, such as 18 in
// "Ubuntu clang version 18.1.3" or "LLD 18.1.3 (compatible with GNU linkers)". It returns 0 when there is none.
func llvmMajor(versionOutput string) int {
	m := versionRE.FindStringSubmatch(versionOutput)
	if m == nil {
		return 0
	}
	n, _ := strconv.Atoi(m[1])
	return n
}

// lto returns the link-time optimization mode of the configuration.
func (cfg CCConfig) lto() string {
	if !cfg.Release {
		return ltoNone
	}
	switch cfg.family() {
	case "tcc":
		return ltoNone
	case "gcc":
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

// flags returns the options for compiling C11 source files. tcc takes none of them. prebuilt marks code that is built
// once per machine (see optFlags).
func (cfg CCConfig) flags(prebuilt bool) []string {
	if isTCC(cfg.Compiler) {
		return nil
	}
	args := []string{"-std=c11", "-fwrapv", "-fno-strict-aliasing"}
	args = append(args, cfg.optFlags(prebuilt)...)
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
	if isTCC(cfg.Compiler) {
		return nil
	}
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
	if isTCC(cfg.Compiler) {
		return nil
	}
	var args []string
	switch cfg.lto() {
	case ltoThin:
		args = append(args, "-O2", "-flto=thin")
		if runtime.GOOS != "darwin" {
			args = append(args, "-fuse-ld=lld")
		}
		if cfg.LTOCacheDir != "" {
			if runtime.GOOS == "darwin" {
				args = append(args, "-Wl,-cache_path_lto,"+cfg.LTOCacheDir, "-Wl,-prune_after_lto,604800")
			} else {
				// Entries unused for a week go, and the cache stays under 1 GiB.
				args = append(args, "-Wl,--thinlto-cache-dir="+cfg.LTOCacheDir,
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
	if isTCC(cfg.Compiler) {
		return name
	}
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
	} else {
		s = "dev: -O0 -g; std and dependencies -O2"
	}
	if cfg.Sanitizer != "" {
		s += ", " + cfg.Sanitizer + " sanitizer"
	}
	return s + ", " + name
}

// run runs the C compiler in dir, or in the working directory if dir is empty. what names the step in the error.
func (cfg CCConfig) run(what, dir string, args []string) error {
	compiler := cfg.Compiler
	if dir != "" && strings.ContainsRune(compiler, filepath.Separator) {
		// A path such as ./mycc starts from the working directory, not from dir.
		if abs, err := filepath.Abs(compiler); err == nil {
			compiler = abs
		}
	}
	cmd := exec.Command(compiler, args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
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
	return fmt.Errorf("C compiler %q not found: Aster compiles to C and needs a C11 compiler such as clang or gcc.\n"+
		"%s\n"+
		"To use another C compiler, pass --cc=<compiler> or set $CC.", compiler, install)
}

// CompileC compiles C11 source files (a program and the runtime's) into a native executable.
func CompileC(cfg CCConfig, cFiles []string, includeDir, outBin string) error {
	args := append(cfg.flags(false), cfg.linkFlags()...)
	args = append(args, "-I", includeDir)
	args = append(args, cFiles...)
	return cfg.run("C compilation", "", append(args, "-lpthread", "-o", outBin))
}

// CompileToObject compiles a single C11 translation unit into a `.o` object file. prebuilt marks code that is built once
// per machine: std, locked dependencies and the runtime. cflags are those of the installed C libraries it uses. The
// compiler runs in dir, from which relative paths start, or in the working directory if dir is empty.
func CompileToObject(cfg CCConfig, dir, cFile string, includeDirs, cflags []string, outObj string, prebuilt bool) error {
	args := cfg.flags(prebuilt)
	// Aster headers use quoted includes. A generated sqlite3.h must never satisfy <sqlite3.h>.
	include := "-iquote"
	if isTCC(cfg.Compiler) {
		include = "-I"
	}
	for _, inc := range includeDirs {
		args = append(args, include, inc)
	}
	args = append(args, cflags...)
	return cfg.run("C object compilation", dir, append(args, "-c", cFile, "-o", outObj))
}

// LinkObjects links one or more `.o` files, and the installed C libraries libFlags name, into a native executable.
func LinkObjects(cfg CCConfig, objFiles, libFlags []string, outBin string) error {
	args := append(cfg.linkFlags(), objFiles...)
	args = append(args, libFlags...) // after the objects: some linkers only look back for what needs them
	return cfg.run("linking", "", append(args, "-lpthread", "-o", outBin))
}
