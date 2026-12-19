package driver

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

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
	CC             string
	Sanitizer      string
	Args           []string // program arguments forwarded by RunFile / `aster run -- ...`
	TestMode       bool     // include *_test.aster in entry package and emit test-runner main()
}

type BuildReport struct {
	Recompiled []string
	Cached     []string
	OutputBin  string
}

type pkgMeta struct {
	SourceHash     string            `json:"source_hash"`
	DepIfaceHashes map[string]string `json:"dep_iface_hashes"`
	IfaceHash      string            `json:"iface_hash"`
	Toolchain      string            `json:"toolchain"` // see toolchainKey
	IsMain         bool              `json:"is_main,omitempty"`
	IsTest         bool              `json:"is_test,omitempty"`
	UsesUnsafe     bool              `json:"uses_unsafe,omitempty"`
	UnsafeReason   string            `json:"unsafe_reason,omitempty"`
}

// CheckSource runs lexer -> parser -> type checker on in-memory source and returns emitted C11 on success.
func CheckSource(filename string, src []byte) (string, string, error) {
	fs := diag.NewFileSet()
	diags := &diag.Bag{}
	f := fs.AddFile(filename, src)

	toks := lexer.Scan(f, diags)
	astFile := parser.Parse(f.ID, toks, diags)
	if diags.HasErrors() {
		return "", diags.Format(fs), errors.New("syntax error")
	}

	prelude, err := PreludeInterface(findStdDir(filename))
	if err != nil {
		return "", err.Error(), err
	}
	checked := types.CheckWithImports("main", astFile, map[string]*pkg.Interface{types.PreludeAlias: prelude}, fs, diags)
	if diags.HasErrors() {
		return "", diags.Format(fs), errors.New("type error")
	}

	drops := borrow.Check(checked, diags)
	if diags.HasErrors() {
		return "", diags.Format(fs), errors.New("borrow error")
	}

	cSrc := codegen.EmitC11("main", fs, checked, drops)
	return cSrc, "", nil
}

// BuildFile compiles a single .aster file, and the packages it imports, to a native binary.
func BuildFile(srcPath string, opts Options) (string, error) {
	src, err := os.ReadFile(srcPath)
	if err != nil {
		return "", fmt.Errorf("read %s: %w", srcPath, err)
	}

	outBin := opts.Output
	if outBin == "" {
		base := filepath.Base(srcPath)
		outBin = strings.TrimSuffix(base, filepath.Ext(base))
	}

	// Every file depends on the prelude, std/core, so it is built as a package even when it imports nothing.
	if _, err := os.Stat(filepath.Join(stdDirFor(opts, srcPath), "core")); err == nil || len(pkg.ScanImports(srcPath, src)) > 0 {
		pkgs, manifest, entryPkg, err := discoverFile(srcPath, opts)
		if err != nil {
			return "", err
		}
		// The cache sits next to the file; its own artifacts live under a per-file subdirectory so sibling
		// standalone files share std/library objects without colliding with each other.
		opts.Output = outBin
		if _, err := buildPackages(pkgs, manifest, filepath.Dir(srcPath), entryPkg, filepath.Base(srcPath), opts); err != nil {
			return "", withSiblingHint(srcPath, err)
		}
		return outBin, nil
	}

	cSrc, diagText, err := CheckSource(srcPath, src)
	if err != nil {
		return "", withSiblingHint(srcPath, errors.New(diagText))
	}

	runtimeDir := opts.RuntimeDir
	if runtimeDir == "" {
		runtimeDir = findRuntimeDir(srcPath)
	}

	tmpDir, err := os.MkdirTemp("", "aster-build-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmpDir)

	cFile := filepath.Join(tmpDir, "main.c")
	if err := os.WriteFile(cFile, []byte(cSrc), 0644); err != nil {
		return "", err
	}

	ccCfg := ResolveCC(opts.CC)
	ccCfg.Release = opts.Release
	ccCfg.Sanitizer = opts.Sanitizer
	if err := CompileC(ccCfg, append([]string{cFile}, runtimeSources(runtimeDir)...), runtimeDir, outBin); err != nil {
		return "", err
	}
	return outBin, nil
}

// RunFile builds a single .aster file to a temp binary, executes it, and returns its exit code.
func RunFile(srcPath string, opts Options) (int, error) {
	tmpDir, err := os.MkdirTemp("", "aster-run-*")
	if err != nil {
		return 1, err
	}
	defer os.RemoveAll(tmpDir)

	opts.Output = filepath.Join(tmpDir, "app")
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

func findRuntimeDir(srcPath string) string {
	return findToolchainSubdir(srcPath, "runtime", filepath.Join("runtime", "runtime.h"))
}

func findStdDir(srcPath string) string {
	return findToolchainSubdir(srcPath, "std", filepath.Join("std", "core", "core.aster"))
}

// findToolchainSubdir locates a compiler-shipped directory ("runtime" or "std") by checking:
// $ASTER_HOME, the working directory and its parents, srcPath and its parents, and the aster
// binary's own directory (resolving symlinks) and its parent.
func findToolchainSubdir(srcPath, sub, sentinel string) string {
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
			return d
		}
	}
	if wd, err := os.Getwd(); err == nil {
		for dir := wd; ; dir = filepath.Dir(dir) {
			if d, ok := has(dir); ok {
				return d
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
				return d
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
			return d
		}
		if d, ok := has(filepath.Dir(exeDir)); ok {
			return d
		}
	}
	return sub
}

// BuildProject compiles a multi-package project in topological order using `.iface` + `.h` + `.o` caching.
func BuildProject(rootDir, entryPkg string, opts Options) (*BuildReport, error) {
	pkgs, manifest, resolvedEntry, err := discoverProject(rootDir, entryPkg, opts)
	if err != nil {
		return nil, err
	}
	buildRoot := rootDir
	if manifest != nil {
		buildRoot = manifest.Dir
	}
	return buildPackages(pkgs, manifest, buildRoot, resolvedEntry, "", opts)
}

// buildPackages compiles and links packages listed dependencies first. Unless opts say otherwise, the local cache
// and the program go in dir, while immutable std/*, runtime/, and locked dependencies share the global cache.
// When singleFile is non-empty, the entry package's own cached artifacts are isolated by filename so sibling
// standalone files never overwrite each other.
func buildPackages(pkgs []*pkg.Package, manifest *pkg.Manifest, dir, entryPkg, singleFile string, opts Options) (*BuildReport, error) {
	runtimeDir := opts.RuntimeDir
	if runtimeDir == "" {
		runtimeDir = findRuntimeDir(dir)
	}
	baseCacheDir := opts.CacheDir
	if baseCacheDir == "" {
		baseCacheDir = filepath.Join(dir, ".aster-cache")
	}

	ccCfg := ResolveCC(opts.CC)
	ccCfg.Release = opts.Release
	ccCfg.Sanitizer = opts.Sanitizer

	toolchain, err := toolchainKey(ccCfg, runtimeDir)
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
	if gBase := resolveGlobalCacheDir(opts); gBase != "" && gBase != opts.CacheDir {
		globDir = filepath.Join(gBase, "build", toolchain[:16])
		globIncDir = filepath.Join(globDir, "include")
		if err := os.MkdirAll(globIncDir, 0755); err != nil {
			return nil, err
		}
	}

	allowedUnsafe := manifest.AllowUnsafeSet()
	ifaces := make(map[string]*pkg.Interface)
	ifaceHashes := make(map[string]string)
	allDepHashes := make(map[string]map[string]string) // package -> interface+header hashes of all it depends on
	var objFiles []string
	var jobs []compileJob
	var metas []pendingMeta
	report := &BuildReport{}

	for _, p := range pkgs {
		isMain := p.ImportPath == entryPkg
		stem := codegen.SanitizePkgName(p.ImportPath)
		pkgCacheDir := cacheDir
		pkgIncDir := incDir
		if p.Immutable && !isMain {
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

		// Types reach a package through its imports' signatures too, so it depends on the interfaces of
		// everything it imports directly or indirectly.
		depHashes := make(map[string]string, len(p.Imports))
		var deps []*pkg.Interface
		for _, dep := range p.Imports {
			deps = append(deps, ifaces[dep])
			depHashes[dep] = ifaceHashes[dep]
			for indirect, h := range allDepHashes[dep] {
				depHashes[indirect] = h
			}
		}
		allDepHashes[p.ImportPath] = depHashes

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
			mapsEqual(meta.DepIfaceHashes, depHashes) &&
			allObjsExist && fileExists(ifacePath) && fileExists(headerPath) {
			if err := checkAllowUnsafe(p, meta.UsesUnsafe, meta.UnsafeReason, allowedUnsafe); err != nil {
				return nil, err
			}
			ifaceBytes, err := os.ReadFile(ifacePath)
			if err == nil {
				if decoded, err := pkg.DecodeInterface(ifaceBytes); err == nil {
					decoded.Deps = deps
					ifaces[p.ImportPath] = decoded
					ifaceHashes[p.ImportPath] = meta.IfaceHash
					objFiles = append(objFiles, objPath)
					objFiles = append(objFiles, cObjPaths...)
					report.Cached = append(report.Cached, p.ImportPath)
					continue
				}
			}
		}

		// Cache miss: check against the imported interfaces, emit .h/.c, compile .o.
		cp, err := checkPackage(p, src, ifaces)
		if err != nil {
			return nil, err
		}
		if err := checkAllowUnsafe(p, cp.usesUnsafe, cp.unsafeReason, allowedUnsafe); err != nil {
			return nil, err
		}
		var depHeaders []string
		for _, dep := range p.Imports {
			depHeaders = append(depHeaders, codegen.SanitizePkgName(dep)+".h")
		}
		ifaceBytes, err := pkg.EncodeInterface(cp.iface)
		if err != nil {
			return nil, err
		}

		var headerC, sourceC string
		if isMain && opts.TestMode {
			headerC, sourceC = codegen.EmitTestPackage(p.ImportPath, src.fs, cp.checked, cp.drops, depHeaders)
		} else {
			headerC, sourceC = codegen.EmitPackage(p.ImportPath, src.fs, cp.checked, cp.drops, depHeaders, isMain)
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
		if err := writeFileAtomic(ifacePath, ifaceBytes, 0644); err != nil {
			return nil, err
		}
		if err := writeFileAtomic(headerPath, []byte(headerC), 0644); err != nil {
			return nil, err
		}
		if err := writeFileAtomic(cPath, []byte(sourceC), 0644); err != nil {
			return nil, err
		}

		var incDirs []string
		if pkgIncDir != incDir && pkgIncDir != globIncDir {
			incDirs = append(incDirs, pkgIncDir)
		}
		incDirs = append(incDirs, runtimeDir, incDir)
		if globIncDir != incDir {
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
			UnsafeReason:   cp.unsafeReason,
		}
		metaBytes, err := json.MarshalIndent(meta, "", "  ")
		if err != nil {
			return nil, err
		}
		pkgIdx := len(metas)
		metas = append(metas, pendingMeta{metaPath: metaPath, metaBytes: metaBytes})
		jobs = append(jobs, compileJob{cFile: cPath, incDirs: incDirs, outObj: objPath, pkgIdx: pkgIdx})
		if len(p.CFiles) > 0 {
			cIncDirs := append([]string{p.Dir}, incDirs...)
			for i, cf := range p.CFiles {
				jobs = append(jobs, compileJob{cFile: cf, incDirs: cIncDirs, outObj: cObjPaths[i], pkgIdx: pkgIdx})
			}
		}

		ifaces[p.ImportPath] = cp.iface
		ifaceHashes[p.ImportPath] = ifaceHash
		objFiles = append(objFiles, objPath)
		objFiles = append(objFiles, cObjPaths...)
		report.Recompiled = append(report.Recompiled, p.ImportPath)
	}

	for _, src := range runtimeSources(runtimeDir) {
		stem := strings.TrimSuffix(filepath.Base(src), ".c")
		obj := filepath.Join(globDir, "runtime_"+stem+".o")
		keyPath := obj + ".key"
		if key, err := os.ReadFile(keyPath); err != nil || string(key) != toolchain || !fileExists(obj) {
			_ = os.Remove(keyPath)
			jobs = append(jobs, compileJob{
				cFile:   src,
				incDirs: []string{runtimeDir},
				outObj:  obj,
				pkgIdx:  -1,
				keyPath: keyPath,
				keyData: []byte(toolchain),
			})
		}
		objFiles = append(objFiles, obj)
	}

	if len(jobs) > 0 {
		errs := compileJobsParallel(ccCfg, jobs)
		pkgFailed := make([]bool, len(metas))
		var firstErr error
		for i, err := range errs {
			if err != nil {
				if firstErr == nil {
					firstErr = err
				}
				if jobs[i].pkgIdx >= 0 {
					pkgFailed[jobs[i].pkgIdx] = true
				}
			} else if jobs[i].keyPath != "" {
				if werr := writeFileAtomic(jobs[i].keyPath, jobs[i].keyData, 0644); werr != nil && firstErr == nil {
					firstErr = werr
				}
			}
		}
		for idx, m := range metas {
			if pkgFailed[idx] {
				continue
			}
			if werr := writeFileAtomic(m.metaPath, m.metaBytes, 0644); werr != nil && firstErr == nil {
				firstErr = werr
			}
		}
		if firstErr != nil {
			return nil, firstErr
		}
	}

	outBin := opts.Output
	if outBin == "" {
		outBin = filepath.Join(dir, codegen.SanitizePkgName(entryPkg))
	}
	if err := LinkObjects(ccCfg, objFiles, outBin); err != nil {
		return nil, err
	}
	report.OutputBin = outBin
	return report, nil
}

type compileJob struct {
	cFile   string
	incDirs []string
	outObj  string
	pkgIdx  int // index into pendingMeta slice, or -1 for runtime object
	keyPath string
	keyData []byte
}

type pendingMeta struct {
	metaPath  string
	metaBytes []byte
}

func compileJobsParallel(cfg CCConfig, jobs []compileJob) []error {
	errs := make([]error, len(jobs))
	if len(jobs) == 1 {
		errs[0] = compileToObjectAtomic(cfg, jobs[0].cFile, jobs[0].incDirs, jobs[0].outObj)
		return errs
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
				j := jobs[i]
				errs[i] = compileToObjectAtomic(cfg, j.cFile, j.incDirs, j.outObj)
			}
		}()
	}
	wg.Wait()
	return errs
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

func mapsEqual(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// writeFileAtomic writes data to a temporary file in the same directory and renames it into place.
func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	if _, err := f.Write(data); err != nil {
		f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Chmod(perm); err != nil {
		f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// compileToObjectAtomic compiles cFile into a temp object in outObj's directory and renames it into place.
func compileToObjectAtomic(cfg CCConfig, cFile string, includeDirs []string, outObj string) error {
	f, err := os.CreateTemp(filepath.Dir(outObj), ".tmp-*.o")
	if err != nil {
		return err
	}
	tmp := f.Name()
	_ = f.Close()
	if err := CompileToObject(cfg, cFile, includeDirs, tmp); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, outObj); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}
