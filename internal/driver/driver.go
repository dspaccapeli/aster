package driver

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"aster-lang/internal/borrow"
	"aster-lang/internal/codegen"
	"aster-lang/internal/diag"
	"aster-lang/internal/lexer"
	"aster-lang/internal/parser"
	"aster-lang/internal/pkg"
	"aster-lang/internal/types"
)

type Options struct {
	RuntimeDir string
	StdDir     string
	CacheDir   string
	Output     string
	Release    bool
	CC         string
	Sanitizer  string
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
		pkgs, entryPkg, err := discoverFile(srcPath, opts)
		if err != nil {
			return "", err
		}
		// The cache sits next to the file, apart from the one its whole package would use.
		opts.Output = outBin
		if _, err := buildPackages(pkgs, filepath.Dir(srcPath), entryPkg, opts); err != nil {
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

	cmd := exec.Command(binPath)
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
	if _, err := os.Stat("runtime/runtime.h"); err == nil {
		abs, _ := filepath.Abs("runtime")
		return abs
	}
	dir := filepath.Dir(srcPath)
	for i := 0; i < 6; i++ {
		cand := filepath.Join(dir, "runtime", "runtime.h")
		if _, err := os.Stat(cand); err == nil {
			abs, _ := filepath.Abs(filepath.Dir(cand))
			return abs
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return "runtime"
}

func findStdDir(srcPath string) string {
	// From the working directory and its parents (the repository, when run from it or its tests), then from the source.
	if wd, err := os.Getwd(); err == nil {
		for dir := wd; ; dir = filepath.Dir(dir) {
			if _, err := os.Stat(filepath.Join(dir, "std", "core", "core.aster")); err == nil {
				return filepath.Join(dir, "std")
			}
			if filepath.Dir(dir) == dir {
				break
			}
		}
	}
	dir := srcPath
	if info, err := os.Stat(dir); err == nil && !info.IsDir() {
		dir = filepath.Dir(dir)
	}
	for i := 0; i < 6; i++ {
		cand := filepath.Join(dir, "std", "core", "core.aster")
		if _, err := os.Stat(cand); err == nil {
			abs, _ := filepath.Abs(filepath.Join(dir, "std"))
			return abs
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return "std"
}

// BuildProject compiles a multi-package project in topological order using `.iface` + `.h` + `.o` caching.
func BuildProject(rootDir, entryPkg string, opts Options) (*BuildReport, error) {
	pkgs, err := pkg.Discover(rootDir, stdDirFor(opts, rootDir), entryPkg)
	if err != nil {
		return nil, err
	}
	return buildPackages(pkgs, rootDir, entryPkg, opts)
}

// buildPackages compiles and links packages listed dependencies first. Unless opts say otherwise, the cache
// and the program go in dir.
func buildPackages(pkgs []*pkg.Package, dir, entryPkg string, opts Options) (*BuildReport, error) {
	runtimeDir := opts.RuntimeDir
	if runtimeDir == "" {
		runtimeDir = findRuntimeDir(dir)
	}
	cacheDir := opts.CacheDir
	if cacheDir == "" {
		cacheDir = filepath.Join(dir, ".aster-cache")
	}
	incDir := filepath.Join(cacheDir, "include")
	if err := os.MkdirAll(incDir, 0755); err != nil {
		return nil, err
	}

	ccCfg := ResolveCC(opts.CC)
	ccCfg.Release = opts.Release
	ccCfg.Sanitizer = opts.Sanitizer

	toolchain, err := toolchainKey(ccCfg, runtimeDir)
	if err != nil {
		return nil, err
	}

	ifaces := make(map[string]*pkg.Interface)
	ifaceHashes := make(map[string]string)
	allDepHashes := make(map[string]map[string]string) // package -> interface hashes of all it depends on
	var objFiles []string
	report := &BuildReport{}

	for _, p := range pkgs {
		stem := codegen.SanitizePkgName(p.ImportPath)
		ifacePath := filepath.Join(cacheDir, stem+".iface")
		metaPath := filepath.Join(cacheDir, stem+".meta.json")
		headerPath := filepath.Join(incDir, stem+".h")
		cPath := filepath.Join(cacheDir, stem+".c")
		objPath := filepath.Join(cacheDir, stem+".o")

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
		if meta, ok := readPkgMeta(metaPath); ok &&
			meta.SourceHash == src.hash &&
			meta.Toolchain == toolchain &&
			mapsEqual(meta.DepIfaceHashes, depHashes) &&
			fileExists(objPath) && fileExists(ifacePath) && fileExists(headerPath) {
			ifaceBytes, err := os.ReadFile(ifacePath)
			if err == nil {
				if decoded, err := pkg.DecodeInterface(ifaceBytes); err == nil {
					decoded.Deps = deps
					ifaces[p.ImportPath] = decoded
					ifaceHashes[p.ImportPath] = meta.IfaceHash
					objFiles = append(objFiles, objPath)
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
		var depHeaders []string
		for _, dep := range p.Imports {
			depHeaders = append(depHeaders, codegen.SanitizePkgName(dep)+".h")
		}
		ifaceBytes, err := pkg.EncodeInterface(cp.iface)
		if err != nil {
			return nil, err
		}
		ifaceHash := pkg.HashBytes(ifaceBytes)

		headerC, sourceC := codegen.EmitPackage(p.ImportPath, src.fs, cp.checked, cp.drops, depHeaders, p.ImportPath == entryPkg)
		// The record vouches for the files replaced below. Remove it first, so that a build that fails
		// halfway does not leave an old record next to new files.
		if err := os.Remove(metaPath); err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		if err := os.WriteFile(ifacePath, ifaceBytes, 0644); err != nil {
			return nil, err
		}
		if err := os.WriteFile(headerPath, []byte(headerC), 0644); err != nil {
			return nil, err
		}
		if err := os.WriteFile(cPath, []byte(sourceC), 0644); err != nil {
			return nil, err
		}

		if err := CompileToObject(ccCfg, cPath, []string{runtimeDir, incDir}, objPath); err != nil {
			return nil, err
		}

		meta := pkgMeta{
			SourceHash:     src.hash,
			DepIfaceHashes: depHashes,
			IfaceHash:      ifaceHash,
			Toolchain:      toolchain,
		}
		if metaBytes, err := json.MarshalIndent(meta, "", "  "); err == nil {
			_ = os.WriteFile(metaPath, metaBytes, 0644)
		}

		ifaces[p.ImportPath] = cp.iface
		ifaceHashes[p.ImportPath] = ifaceHash
		objFiles = append(objFiles, objPath)
		report.Recompiled = append(report.Recompiled, p.ImportPath)
	}

	outBin := opts.Output
	if outBin == "" {
		outBin = filepath.Join(dir, codegen.SanitizePkgName(entryPkg))
	}
	rtObjs, err := runtimeObjects(ccCfg, runtimeDir, cacheDir, toolchain)
	if err != nil {
		return nil, err
	}
	objFiles = append(objFiles, rtObjs...)
	if err := LinkObjects(ccCfg, objFiles, outBin); err != nil {
		return nil, err
	}
	report.OutputBin = outBin
	return report, nil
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
