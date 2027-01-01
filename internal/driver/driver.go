package driver

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"aster-lang/internal/borrow"
	"aster-lang/internal/codegen"
	"aster-lang/internal/diag"
	"aster-lang/internal/lexer"
	"aster-lang/internal/parser"
	"aster-lang/internal/pkg"
	"aster-lang/internal/types"
)

type Options struct {
	RuntimeDir     string
	StdDir         string
	CacheDir       string
	GlobalCacheDir string // shared machine-wide cache for std/*, runtime/, and locked deps
	Output         string
	Release        bool
	LTO            bool
	CC             string
	Sanitizer      string
	// DebugStd is for work on std: it is compiled like the project's own packages, and so are dependencies and the runtime.
	// That is without optimization, into the project's cache, and from where the files are, so that a debugger leads there.
	DebugStd bool
	Args     []string // program arguments forwarded by RunFile / `aster run -- ...`
	TestMode bool     // include *_test.aster in entry package and emit test-runner main()
	// CacheOutput puts the program in the build cache (bin/ in the toolchain's cache directory) in place of Output, so
	// that running an unchanged program again does not link it again. `aster run` sets it.
	CacheOutput bool
	// Tracer is the compiler's own program. A dev build starts it as `aster trace` to print a stack trace when it panics, and
	// prints none if this is "".
	Tracer string
	// Warn is called with each of the compiler's warnings about the project's own packages, unless it is nil.
	Warn func(diag.Message)

	scanned         map[string][]pkg.ImportRef // see pkg.DiscoverOptions
	listImportError func(error)                // set only for discovery that can return a partial listing
}

// BuildReport says what a build did and where its time went.
type BuildReport struct {
	Recompiled []string
	Cached     []string
	OutputBin  string

	// Profile says how C was compiled, as CCConfig.Describe puts it.
	Profile string
	// FrontEnd is the time spent turning Aster into C: finding packages, checking them and emitting C. Cached packages
	// are only read.
	FrontEnd time.Duration
	// CCompile is the wall time of compiling C into object files. CJobs jobs run in parallel; CCompileSum adds up
	// their times.
	CCompile    time.Duration
	CCompileSum time.Duration
	CJobs       int
	// Link includes optimization and code generation when LTO is enabled.
	Link time.Duration
	// Linked is false when the program was up to date and was not linked again.
	Linked bool
	Total  time.Duration

	// Sources says where the files are that a panic names: see pkg.Package.SourceName.
	Sources map[string]string
}

type pkgMeta struct {
	SourceHash     string            `json:"source_hash"`
	DepIfaceHashes map[string]string `json:"dep_iface_hashes"`
	IfaceHash      string            `json:"iface_hash"`
	Toolchain      string            `json:"toolchain"` // see toolchainKey
	IsMain         bool              `json:"is_main,omitempty"`
	IsTest         bool              `json:"is_test,omitempty"`
	UsesUnsafe     bool              `json:"uses_unsafe,omitempty"`
	Warnings       []diag.Message    `json:"warnings,omitempty"`
	CInputs        *cInputs          `json:"c_inputs,omitempty"`
}

// identity is what a package's objects were built from: its sources, its dependencies' interfaces and the toolchain.
func (m pkgMeta) identity() string {
	m.Warnings = nil          // Diagnostics are output, not inputs to the linker.
	b, err := json.Marshal(m) // deterministic: struct fields in order, map keys sorted
	if err != nil {
		panic(err)
	}
	return pkg.HashBytes(b)
}

// appendPkgObjects adds a package's object and the objects of its C files, all built from the package's inputs.
func appendPkgObjects(objs []linkInput, identity, objPath string, cObjPaths []string) []linkInput {
	objs = append(objs, linkInput{path: objPath, identity: identity})
	for _, co := range cObjPaths {
		objs = append(objs, linkInput{path: co, identity: identity})
	}
	return objs
}

// CheckSource runs lexer -> parser -> type checker on in-memory source and returns emitted C11 on success.
func CheckSource(filename string, src []byte) (string, string, error) {
	fs := diag.NewFileSet()
	diags := &diag.Bag{}
	f := fs.AddFile(filename, src)

	toks := lexer.Scan(f, diags)
	astFile := parser.Parse(f.ID, toks, diags)
	if diags.HasErrors() {
		return "", diags.FormatErrors(fs), errors.New("syntax error")
	}

	stdDir, err := findStdDir(filename)
	if err != nil {
		return "", err.Error(), err
	}
	prelude, err := PreludeInterface(stdDir)
	if err != nil {
		return "", err.Error(), err
	}
	checked := types.CheckWithImports("main", astFile, map[string]*pkg.Interface{types.PreludeAlias: prelude}, fs, diags)
	if diags.HasErrors() {
		return "", diags.FormatErrors(fs), errors.New("type error")
	}

	drops := borrow.Check(checked, diags)
	if diags.HasErrors() {
		return "", diags.FormatErrors(fs), errors.New("borrow error")
	}

	cSrc := codegen.EmitC11("main", fs, checked, drops)
	return cSrc, "", nil
}

// BuildFile compiles a single .aster file, and the packages it imports, to a native binary.
func BuildFile(srcPath string, opts Options) (string, error) {
	rep, err := BuildFileReport(srcPath, opts)
	if err != nil {
		return "", err
	}
	return rep.OutputBin, nil
}

// BuildFileReport is BuildFile, reporting what the build did.
func BuildFileReport(srcPath string, opts Options) (*BuildReport, error) {
	start := time.Now()
	if _, err := os.Stat(srcPath); err != nil {
		return nil, fmt.Errorf("read %s: %w", srcPath, err)
	}

	outBin := opts.Output
	if outBin == "" && !opts.CacheOutput {
		base := filepath.Base(srcPath)
		outBin = strings.TrimSuffix(base, filepath.Ext(base))
	}

	// Every file depends on the prelude, std/core, so it is built as a package even when it imports nothing.
	pkgs, manifest, entryPkg, err := discoverFile(srcPath, opts)
	if err != nil {
		return nil, err
	}
	// The cache sits next to the file; its own artifacts live under a per-file subdirectory so sibling
	// standalone files share std/library objects without colliding with each other.
	opts.Output = outBin
	rep, err := buildPackages(pkgs, manifest, filepath.Dir(srcPath), entryPkg, filepath.Base(srcPath), opts, start)
	if err != nil {
		return nil, withSiblingHint(srcPath, err)
	}
	return rep, nil
}

// RunFile builds a single .aster file to the build cache, executes it, and returns its exit code.
func RunFile(srcPath string, opts Options) (int, error) {
	// The program goes in the build cache, so running it again unchanged does not link it again.
	opts.CacheOutput = true
	binPath, err := BuildFile(srcPath, opts)
	if err != nil {
		return 1, err
	}

	cmd := exec.Command(binPath, opts.Args...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.Stdin = os.Stdin
	if err := cmd.Run(); err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return exitErr.ExitCode(), nil
		}
		return 1, err
	}
	return 0, nil
}

func findRuntimeDir(srcPath string) (string, error) {
	return findToolchainSubdir(srcPath, "runtime", filepath.Join("runtime", "runtime.h"))
}

func findStdDir(srcPath string) (string, error) {
	return findToolchainSubdir(srcPath, "std", filepath.Join("std", "core", "core.aster"))
}

// TemplatesDir returns where the files are that aster init copies.
func TemplatesDir() (string, error) {
	return findToolchainSubdir("", "templates", filepath.Join("templates", "aster.pkg.tmpl"))
}

// runtimeDirFor is the runtime a build uses: the one opts name, or else the one findRuntimeDir finds.
func runtimeDirFor(opts Options, from string) (string, error) {
	if opts.RuntimeDir != "" {
		return opts.RuntimeDir, nil
	}
	return findRuntimeDir(from)
}

// findToolchainSubdir locates a compiler-shipped directory ("runtime", "std" or "templates"), the first that holds sentinel of:
//  1. $ASTER_HOME
//  2. the working directory and its parents
//  3. srcPath and its parents
//  4. the aster binary's own directory (resolving symlinks) and its parent
//
// So an installed compiler uses the files that were installed with it. In a checkout of the compiler's repository, edits
// to its std/ and runtime/ take effect without rebuilding the compiler.
func findToolchainSubdir(srcPath, sub, sentinel string) (string, error) {
	has := func(base string) (string, bool) {
		if base == "" {
			return "", false
		}
		if _, err := os.Stat(filepath.Join(base, sentinel)); err == nil {
			abs, err := filepath.Abs(filepath.Join(base, sub))
			if err == nil {
				return abs, true
			}
			return filepath.Join(base, sub), true
		}
		return "", false
	}

	if home := os.Getenv("ASTER_HOME"); home != "" {
		if d, ok := has(home); ok {
			return d, nil
		}
	}
	if wd, err := os.Getwd(); err == nil {
		for dir := wd; ; dir = filepath.Dir(dir) {
			if d, ok := has(dir); ok {
				return d, nil
			}
			if filepath.Dir(dir) == dir {
				break
			}
		}
	}
	if srcPath != "" {
		dir := srcPath
		if info, err := os.Stat(dir); err == nil && !info.IsDir() {
			dir = filepath.Dir(dir)
		}
		for i := 0; i < 6; i++ {
			if d, ok := has(dir); ok {
				return d, nil
			}
			parent := filepath.Dir(dir)
			if parent == dir {
				break
			}
			dir = parent
		}
	}
	if exe, err := os.Executable(); err == nil {
		if resolved, err := filepath.EvalSymlinks(exe); err == nil {
			exe = resolved
		}
		exeDir := filepath.Dir(exe)
		if d, ok := has(exeDir); ok {
			return d, nil
		}
		if d, ok := has(filepath.Dir(exeDir)); ok {
			return d, nil
		}
	}
	return "", fmt.Errorf("cannot find %s, which is installed with aster\n"+
		"Install Aster again, or set ASTER_HOME to a folder that has std, runtime and templates", sub)
}

// BuildProject compiles a multi-package project in topological order using `.iface` + `.h` + `.o` caching. Unless opts
// say otherwise, the program goes in the entry package's directory and is named after it.
func BuildProject(rootDir, entryPkg string, opts Options) (*BuildReport, error) {
	start := time.Now()
	pkgs, manifest, resolvedEntry, err := discoverProject(rootDir, entryPkg, opts)
	if err != nil {
		return nil, err
	}
	buildRoot := rootDir
	if manifest != nil {
		buildRoot = manifest.Dir
	}
	if opts.Output == "" {
		// Not next to the package's directory, which already has that name there.
		entryDir := filepath.Join(rootDir, filepath.FromSlash(entryPkg))
		opts.Output = filepath.Join(entryDir, codegen.SanitizePkgName(filepath.Base(entryDir)))
	}
	return buildPackages(pkgs, manifest, buildRoot, resolvedEntry, "", opts, start)
}

// buildPackages compiles and links packages listed dependencies first. The program goes to opts.Output, or in the cache
// with opts.CacheOutput. Unless opts say otherwise, the local cache goes in dir, while immutable std/*, runtime/, and
// locked dependencies share the global cache.
// When singleFile is non-empty, the entry package's own cached artifacts are isolated by filename so sibling
// standalone files never overwrite each other.
// start is when the build began, for the report's timings.
func buildPackages(pkgs []*pkg.Package, manifest *pkg.Manifest, dir, entryPkg, singleFile string, opts Options, start time.Time) (*BuildReport, error) {
	runtimeDir, err := runtimeDirFor(opts, dir)
	if err != nil {
		return nil, err
	}
	if opts.DebugStd && opts.Release {
		return nil, errors.New("--debug-std is for dev builds, so it cannot be combined with --release")
	}
	if opts.LTO && !opts.Release {
		return nil, errors.New("--lto is for release builds, so it must be combined with --release")
	}
	baseCacheDir := opts.CacheDir
	if baseCacheDir == "" {
		baseCacheDir = filepath.Join(dir, ".aster-cache")
	}
	if err := os.MkdirAll(baseCacheDir, 0755); err == nil {
		defer lockCache(baseCacheDir)()
	}

	ccCfg := ResolveCC(opts.CC)
	ccCfg.Release = opts.Release
	ccCfg.LTO = opts.LTO
	ccCfg.Sanitizer = opts.Sanitizer
	ccCfg.DebugStd = opts.DebugStd

	sources, err := runtimeSources(runtimeDir)
	if err != nil {
		return nil, err
	}
	toolchain, err := toolchainKey(ccCfg, runtimeDir, sources)
	if err != nil {
		return nil, err
	}
	// Key both local and shared global cache directories by toolchain so toggling --release, --cc, or sanitizers reuses prior builds.
	cacheDir := filepath.Join(baseCacheDir, toolchain[:16])
	incDir := filepath.Join(cacheDir, "include")
	if err := os.MkdirAll(incDir, 0755); err != nil {
		return nil, err
	}

	globDir := cacheDir
	globIncDir := incDir
	sourcesDir := baseCacheDir
	if gBase := resolveGlobalCacheDir(opts); gBase != "" && gBase != opts.CacheDir && !opts.DebugStd {
		sourcesDir = gBase
		globDir = filepath.Join(gBase, "build", toolchain[:16])
		globIncDir = filepath.Join(globDir, "include")
		if err := os.MkdirAll(globIncDir, 0755); err != nil {
			return nil, fmt.Errorf("cannot write to the cache in %s: %w\n"+
				"Set ASTER_CACHE_DIR to a directory you can write to", gBase, err)
		}
	}

	// ThinLTO's cache of generated code sits with the machine-wide objects: most of a program's code is std's.
	ccCfg.LTOCacheDir = filepath.Join(globDir, "lto")

	toolchainSrc, err := newToolchainSources(pkgs, runtimeDir, sourcesDir, opts.DebugStd)
	if err != nil {
		return nil, err
	}
	tracer := opts.Tracer
	if opts.Release {
		tracer = ""
	}
	libs := make(cLibs)
	ifaces := make(map[string]*pkg.Interface)
	ifaceHashes := make(map[string]string)
	var objFiles []linkInput
	var jobs []compileJob
	var metas []pendingMeta
	report := &BuildReport{Profile: ccCfg.Describe(), Sources: make(map[string]string)}

	for i, p := range pkgs {
		for _, file := range slices.Concat(p.Files, p.CFiles) {
			if abs, err := filepath.Abs(file); err == nil {
				report.Sources[p.SourceName(file)] = abs
			}
		}
		isMain := p.ImportPath == entryPkg
		prebuilt := p.Immutable && !isMain && !opts.DebugStd
		stem := codegen.SanitizePkgName(p.ImportPath)
		pkgCacheDir := cacheDir
		pkgIncDir := incDir
		if prebuilt {
			pkgCacheDir = globDir
			pkgIncDir = globIncDir
		} else if isMain && opts.TestMode {
			sub := stem
			if singleFile != "" {
				sub = codegen.SanitizePkgName(singleFile)
			}
			pkgCacheDir = filepath.Join(cacheDir, "tests", sub)
			pkgIncDir = pkgCacheDir
			if err := os.MkdirAll(pkgCacheDir, 0755); err != nil {
				return nil, err
			}
		} else if isMain && singleFile != "" {
			pkgCacheDir = filepath.Join(cacheDir, "files", codegen.SanitizePkgName(singleFile))
			pkgIncDir = pkgCacheDir
			if err := os.MkdirAll(pkgCacheDir, 0755); err != nil {
				return nil, err
			}
		}
		ifacePath := filepath.Join(pkgCacheDir, stem+".iface")
		metaPath := filepath.Join(pkgCacheDir, stem+".meta.json")
		headerPath := filepath.Join(pkgIncDir, stem+".h")
		cPath := filepath.Join(pkgCacheDir, stem+".c")
		objPath := filepath.Join(pkgCacheDir, stem+".o")
		var cObjPaths []string
		for _, cf := range p.CFiles {
			cStem := strings.TrimSuffix(filepath.Base(cf), ".c")
			cObjPaths = append(cObjPaths, filepath.Join(pkgCacheDir, stem+"_c_"+codegen.SanitizePkgName(cStem)+".o"))
		}

		src, err := readPackage(p)
		if err != nil {
			return nil, err
		}

		if !prebuilt {
			// Debug information leads to the package's files, so its objects are out of date when they move.
			dir, err := filepath.Abs(p.Dir)
			if err != nil {
				return nil, err
			}
			src.hash = pkg.HashBytes([]byte(fmt.Sprintf("%s %q %q", src.hash, dir, p.SourceName(dir))))
		}

		if isMain && tracer != "" {
			src.hash = pkg.HashBytes([]byte(src.hash + " " + tracer)) // its main function names it
		}

		libCflags, err := libs.cflags(p)
		if err != nil {
			return nil, err
		}
		if len(p.Link) > 0 {
			// aster.pkg is not among the package's files, but its objects depend on what it says about C libraries.
			src.hash = pkg.HashBytes([]byte(fmt.Sprintf("%s %q %q", src.hash, p.Link, libCflags)))
		}

		// Types reach a package through its imports' signatures too, so it depends on the interfaces of the packages that
		// it imports and of those they mention. It sees no others: neither the checker nor the C compiler reads them.
		depHashes := make(map[string]string, len(p.Imports))
		for _, dep := range p.Imports {
			addSeen(depHashes, ifaces[dep], ifaceHashes)
		}

		// Check incremental cache.
		allObjsExist := fileExists(objPath)
		for _, co := range cObjPaths {
			if !fileExists(co) {
				allObjsExist = false
				break
			}
		}
		if meta, ok := readPkgMeta(metaPath); ok &&
			meta.SourceHash == src.hash &&
			meta.Toolchain == toolchain &&
			meta.IsMain == isMain &&
			meta.IsTest == (isMain && opts.TestMode) &&
			maps.Equal(meta.DepIfaceHashes, depHashes) &&
			meta.CInputs.unchanged(toolchainSrc.found) &&
			allObjsExist && fileExists(ifacePath) && fileExists(headerPath) {
			if !allowed(p, meta.UsesUnsafe, manifest) {
				return nil, notAllowedError(pkgs, manifest)
			}
			ifaceBytes, err := os.ReadFile(ifacePath)
			if err == nil {
				if decoded, err := pkg.DecodeInterface(ifaceBytes); err == nil {
					setDeps(decoded, ifaces)
					ifaces[p.ImportPath] = decoded
					ifaceHashes[p.ImportPath] = meta.IfaceHash
					objFiles = appendPkgObjects(objFiles, meta.identity(), objPath, cObjPaths)
					report.Cached = append(report.Cached, p.ImportPath)
					reportWarnings(opts.Warn, p, meta.Warnings)
					continue
				}
			}
		}

		// Cache miss: check against the imported interfaces, emit .h/.c, compile .o.
		cp, err := checkPackage(p, src, ifaces)
		if err != nil {
			return nil, err
		}
		if opts.Release && len(cp.checked.Todos) != 0 {
			ifaces[p.ImportPath] = cp.iface
			return nil, rejectReleaseTodos(releaseTodoMessages(cp.checked, src.fs), pkgs[i+1:], ifaces)
		}
		if !allowed(p, cp.usesUnsafe, manifest) {
			return nil, notAllowedError(pkgs, manifest)
		}
		reportWarnings(opts.Warn, p, cp.warnings)

		for _, t := range cp.iface.Templates {
			for i := range t.Source {
				t.Source[i].File = p.SourceName(t.Source[i].File) // so that the interface is the same wherever the package is
			}
		}

		// From here on, p is what the C compiler reads.
		compiled, err := toolchainSrc.compiled()
		if err != nil {
			return nil, err
		}
		root := p.SourceRoot
		if prebuilt && p.SourceBase == "std" {
			root = compiled["std"]
		}
		files := p.Files
		if p, err = packageAt(p, root); err != nil {
			return nil, err
		}
		src.fs.Rename(files, p.Files)

		perType := opts.Release
		var headerC, sourceC string
		if isMain && opts.TestMode {
			headerC, sourceC = codegen.EmitTestPackage(p, cp.iface, perType, tracer, src.fs, cp.checked, cp.drops)
		} else {
			headerC, sourceC = codegen.EmitPackage(p, cp.iface, perType, tracer, src.fs, cp.checked, cp.drops, isMain)
		}
		setDeps(cp.iface, ifaces)
		ifaceBytes, err := pkg.EncodeInterface(cp.iface)
		if err != nil {
			return nil, err
		}
		// Hash both the .iface and the emitted .h: editing a private struct embedded in a pub struct
		// changes the C layout in .h without changing .iface, and dependents must recompile.
		depSig := make([]byte, 0, len(ifaceBytes)+1+len(headerC))
		depSig = append(depSig, ifaceBytes...)
		depSig = append(depSig, 0)
		depSig = append(depSig, headerC...)
		ifaceHash := pkg.HashBytes(depSig)

		// The record vouches for the files replaced below. Remove it first, so that a build that fails
		// halfway does not leave an old record next to new files.
		if err := os.Remove(metaPath); err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		if err := pkg.WriteFileAtomic(ifacePath, ifaceBytes, 0644); err != nil {
			return nil, err
		}
		// C dependency files track this header's stamp too. Preserve it when its contents agree.
		if old, err := os.ReadFile(headerPath); err != nil || string(old) != headerC {
			if err := pkg.WriteFileAtomic(headerPath, []byte(headerC), 0644); err != nil {
				return nil, err
			}
		}
		if err := pkg.WriteFileAtomic(cPath, []byte(sourceC), 0644); err != nil {
			return nil, err
		}

		var incDirs []string
		if pkgIncDir != incDir && pkgIncDir != globIncDir {
			incDirs = append(incDirs, pkgIncDir)
		}
		incDirs = append(incDirs, compiled["runtime"])
		if !prebuilt { // which uses no package of the project, and must not read a file that an old build left there
			incDirs = append(incDirs, incDir)
		}
		if prebuilt || globIncDir != incDir {
			incDirs = append(incDirs, globIncDir)
		}

		meta := pkgMeta{
			SourceHash:     src.hash,
			DepIfaceHashes: depHashes,
			IfaceHash:      ifaceHash,
			Toolchain:      toolchain,
			IsMain:         isMain,
			IsTest:         isMain && opts.TestMode,
			UsesUnsafe:     cp.usesUnsafe,
		}
		if p.SourceBase == "" {
			meta.Warnings = cp.warnings
		}
		pending := pendingMeta{metaPath: metaPath, meta: meta, firstObj: len(objFiles), reliableDeps: true}
		cFlags := slices.Concat(libCflags, cNameFlags(ccCfg, p))
		// Track transitive includes for both wrappers and companion C, even without link.
		depFlags := func(obj string) []string {
			depFile := obj + ".d"
			pending.depFiles = append(pending.depFiles, depFile)
			flags, reliable := cDependencyFlags(cFlags, depFile)
			pending.reliableDeps = pending.reliableDeps && reliable
			return flags
		}
		var cflags []string
		if codegen.CallsC(cp.checked) {
			cflags = depFlags(objPath)
		}
		pkgIdx := len(metas)
		jobs = append(jobs, compileJob{cFile: cPath, incDirs: incDirs, cflags: cflags, outObj: objPath, pkgIdx: pkgIdx, prebuilt: prebuilt})
		for i, cf := range p.CFiles {
			flags := append([]string{"-I", p.Dir, "-I", compiled["runtime"]}, depFlags(cObjPaths[i])...)
			jobs = append(jobs, compileJob{cFile: cf, incDirs: incDirs, cflags: flags, outObj: cObjPaths[i], pkgIdx: pkgIdx, prebuilt: prebuilt})
		}
		// If the compiler produces no dependency file, an old one must not vouch for the new object.
		for _, depFile := range pending.depFiles {
			if err := os.Remove(depFile); err != nil && !errors.Is(err, os.ErrNotExist) {
				return nil, err
			}
		}

		ifaces[p.ImportPath] = cp.iface
		ifaceHashes[p.ImportPath] = ifaceHash
		objFiles = appendPkgObjects(objFiles, "", objPath, cObjPaths) // identified once compiled
		pending.endObj = len(objFiles)
		metas = append(metas, pending)
		report.Recompiled = append(report.Recompiled, p.ImportPath)
	}

	for _, src := range sources {
		stem := strings.TrimSuffix(filepath.Base(src), ".c")
		obj := filepath.Join(globDir, "runtime_"+stem+".o")
		keyPath := obj + ".key"
		if key, err := os.ReadFile(keyPath); err != nil || string(key) != toolchain || !fileExists(obj) {
			_ = os.Remove(keyPath)
			compiled, err := toolchainSrc.compiled()
			if err != nil {
				return nil, err
			}
			jobs = append(jobs, compileJob{
				cFile:    filepath.Join(compiled["runtime"], filepath.Base(src)),
				incDirs:  []string{compiled["runtime"]},
				outObj:   obj,
				pkgIdx:   -1,
				keyPath:  keyPath,
				keyData:  []byte(toolchain),
				prebuilt: !opts.DebugStd,
			})
		}
		objFiles = append(objFiles, linkInput{path: obj, identity: "runtime " + toolchain})
	}

	report.FrontEnd = time.Since(start)
	report.CJobs = len(jobs)
	if len(jobs) > 0 {
		compiled, err := toolchainSrc.compiled()
		if err != nil {
			return nil, err
		}
		ccStart := time.Now()
		errs, sum := compileJobsParallel(ccCfg, jobs)
		report.CCompile, report.CCompileSum = time.Since(ccStart), sum
		pkgFailed := make([]bool, len(metas))
		var firstErr error
		for i, err := range errs {
			if err != nil {
				if firstErr == nil {
					firstErr = diag.WithCode(diag.CCompiler, libs.withInstallHint(ccCfg, errorAt(err, compiled, toolchainSrc.found), withHeaderHint))
				}
				if jobs[i].pkgIdx >= 0 {
					pkgFailed[jobs[i].pkgIdx] = true
				}
			} else if jobs[i].keyPath != "" {
				if werr := pkg.WriteFileAtomic(jobs[i].keyPath, jobs[i].keyData, 0644); werr != nil && firstErr == nil {
					firstErr = werr
				}
			}
		}
		for idx, m := range metas {
			if pkgFailed[idx] {
				continue
			}
			if len(m.depFiles) > 0 && m.reliableDeps {
				m.meta.CInputs = readCInputs(m.depFiles, compiled)
			}
			cacheable := len(m.depFiles) == 0 || m.meta.CInputs != nil
			identity := m.meta.identity()
			for i := m.firstObj; i < m.endObj; i++ {
				objFiles[i].identity = identity
				if !cacheable {
					// The link cache can still identify an uncached object by its contents.
					data, err := os.ReadFile(objFiles[i].path)
					if err != nil {
						return nil, err
					}
					objFiles[i].identity = pkg.HashBytes(data)
				}
			}
			if !cacheable {
				continue
			}
			metaBytes, err := json.MarshalIndent(m.meta, "", "  ")
			if err != nil {
				return nil, err
			}
			if werr := pkg.WriteFileAtomic(m.metaPath, metaBytes, 0644); werr != nil && firstErr == nil {
				firstErr = werr
			}
		}
		if firstErr != nil {
			return nil, firstErr
		}
	}

	outBin := opts.Output
	if opts.CacheOutput {
		name := codegen.SanitizePkgName(entryPkg)
		if singleFile != "" {
			name = codegen.SanitizePkgName(singleFile)
		}
		if opts.TestMode {
			name += "_test"
		}
		outBin = filepath.Join(cacheDir, "bin", name)
	}
	linkStart := time.Now()
	libFlags, err := libs.linkFlags(pkgs)
	if err != nil {
		return nil, err
	}
	linked, err := linkIfChanged(ccCfg, toolchain, cacheDir, objFiles, libFlags, outBin)
	if err != nil {
		return nil, diag.WithCode(diag.Linker, libs.withInstallHint(ccCfg, err, withLinkHint))
	}
	report.Link, report.Linked = time.Since(linkStart), linked
	report.OutputBin = outBin
	report.Total = time.Since(start)
	return report, nil
}

type compileJob struct {
	cFile    string
	incDirs  []string
	cflags   []string // of the installed C libraries the file uses
	outObj   string
	pkgIdx   int // index into pendingMeta slice, or -1 for runtime object
	keyPath  string
	keyData  []byte
	prebuilt bool // std, a locked dependency or the runtime: built once per machine (see CCConfig.optFlags)
}

type pendingMeta struct {
	metaPath         string
	meta             pkgMeta
	depFiles         []string // where the C compiler lists the inputs of the package's C compilation
	reliableDeps     bool     // false when a library directly forwards dependency options to the preprocessor
	firstObj, endObj int      // the package's range of objects to link
}

// compileJobsParallel runs the jobs on all cores. It returns each job's error and the jobs' times added up.
func compileJobsParallel(cfg CCConfig, jobs []compileJob) ([]error, time.Duration) {
	errs := make([]error, len(jobs))
	times := make([]time.Duration, len(jobs))
	runJob := func(i int) {
		j := jobs[i]
		s := time.Now()
		errs[i] = compileToObjectAtomic(cfg, j.cFile, j.incDirs, j.cflags, j.outObj, j.prebuilt)
		times[i] = time.Since(s)
	}
	sum := func() time.Duration {
		var d time.Duration
		for _, t := range times {
			d += t
		}
		return d
	}
	if len(jobs) == 1 {
		runJob(0)
		return errs, sum()
	}
	workers := runtime.GOMAXPROCS(0)
	if workers < 1 {
		workers = 1
	}
	if workers > len(jobs) {
		workers = len(jobs)
	}
	ch := make(chan int, len(jobs))
	for i := range jobs {
		ch <- i
	}
	close(ch)
	var wg sync.WaitGroup
	wg.Add(workers)
	for w := 0; w < workers; w++ {
		go func() {
			defer wg.Done()
			for i := range ch {
				runJob(i)
			}
		}()
	}
	wg.Wait()
	return errs, sum()
}

func readPkgMeta(path string) (pkgMeta, bool) {
	var m pkgMeta
	data, err := os.ReadFile(path)
	if err != nil {
		return m, false
	}
	if err := json.Unmarshal(data, &m); err != nil {
		return m, false
	}
	return m, true
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// compileToObjectAtomic compiles cFile into a temp object in outObj's directory and renames it into place.
func compileToObjectAtomic(cfg CCConfig, cFile string, includeDirs, cflags []string, outObj string, prebuilt bool) error {
	f, err := os.CreateTemp(filepath.Dir(outObj), ".tmp-*.o")
	if err != nil {
		return err
	}
	f.Close()
	defer os.Remove(f.Name()) // does nothing once it is renamed
	if err := CompileToObject(cfg, cFile, includeDirs, cflags, f.Name(), prebuilt); err != nil {
		return err
	}
	return os.Rename(f.Name(), outObj)
}
