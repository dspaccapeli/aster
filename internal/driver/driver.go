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

	checked := types.Check(astFile, diags)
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

// BuildFile compiles a single .aster file to a native binary.
func BuildFile(srcPath string, opts Options) (string, error) {
	src, err := os.ReadFile(srcPath)
	if err != nil {
		return "", fmt.Errorf("read %s: %w", srcPath, err)
	}

	cSrc, diagText, err := CheckSource(srcPath, src)
	if err != nil {
		return "", fmt.Errorf("%s", diagText)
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

	outBin := opts.Output
	if outBin == "" {
		base := filepath.Base(srcPath)
		ext := filepath.Ext(base)
		outBin = base[:len(base)-len(ext)]
	}

	ccCfg := ResolveCC(opts.CC)
	ccCfg.Release = opts.Release
	ccCfg.Sanitizer = opts.Sanitizer
	if err := CompileC(ccCfg, cFile, runtimeDir, outBin); err != nil {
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
	if _, err := os.Stat("std/core/core.aster"); err == nil {
		abs, _ := filepath.Abs("std")
		return abs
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
	stdDir := opts.StdDir
	if stdDir == "" {
		stdDir = findStdDir(rootDir)
	}
	pkgs, err := pkg.Discover(rootDir, stdDir, entryPkg)
	if err != nil {
		return nil, err
	}

	runtimeDir := opts.RuntimeDir
	if runtimeDir == "" {
		runtimeDir = findRuntimeDir(rootDir)
	}
	cacheDir := opts.CacheDir
	if cacheDir == "" {
		cacheDir = filepath.Join(rootDir, ".aster-cache")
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

		// Read and hash package source files.
		var combined strings.Builder
		var hashInput strings.Builder
		for _, fpath := range p.Files {
			data, err := os.ReadFile(fpath)
			if err != nil {
				return nil, err
			}
			hashInput.WriteString(fpath)
			hashInput.WriteByte(0)
			hashInput.Write(data)
			hashInput.WriteByte(0)

			// For multi-file packages, keep imports at top by stripping `import` lines from subsequent files.
			if combined.Len() == 0 {
				combined.Write(data)
			} else {
				combined.WriteByte('\n')
				for _, line := range strings.Split(string(data), "\n") {
					if strings.HasPrefix(strings.TrimSpace(line), "import ") {
						continue
					}
					combined.WriteString(line)
					combined.WriteByte('\n')
				}
			}
		}
		srcHash := pkg.HashBytes([]byte(hashInput.String()))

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
			meta.SourceHash == srcHash &&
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

		// Cache miss: parse, type-check against imported .iface files, borrow-check, emit .h/.c, compile .o.
		fs := diag.NewFileSet()
		diags := &diag.Bag{}
		f := fs.AddFile(p.Files[0], []byte(combined.String()))
		toks := lexer.Scan(f, diags)
		astFile := parser.Parse(f.ID, toks, diags)
		if diags.HasErrors() {
			return nil, fmt.Errorf("%s", diags.Format(fs))
		}

		impMap := make(map[string]*pkg.Interface, len(p.Imports))
		var depHeaders []string
		for _, dep := range p.Imports {
			alias := dep
			if idx := strings.LastIndex(alias, "/"); idx >= 0 {
				alias = alias[idx+1:]
			}
			impMap[alias] = ifaces[dep]
			depHeaders = append(depHeaders, codegen.SanitizePkgName(dep)+".h")
		}

		checked := types.CheckWithImports(p.ImportPath, astFile, impMap, diags)
		if diags.HasErrors() {
			return nil, fmt.Errorf("%s", diags.Format(fs))
		}

		drops := borrow.Check(checked, diags)
		if diags.HasErrors() {
			return nil, fmt.Errorf("%s", diags.Format(fs))
		}

		iface := types.BuildInterface(p.ImportPath, checked)
		ifaceBytes, err := pkg.EncodeInterface(iface)
		if err != nil {
			return nil, err
		}
		ifaceHash := pkg.HashBytes(ifaceBytes)

		headerC, sourceC := codegen.EmitPackage(p.ImportPath, fs, checked, drops, depHeaders, p.ImportPath == entryPkg)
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
			SourceHash:     srcHash,
			DepIfaceHashes: depHashes,
			IfaceHash:      ifaceHash,
			Toolchain:      toolchain,
		}
		if metaBytes, err := json.MarshalIndent(meta, "", "  "); err == nil {
			_ = os.WriteFile(metaPath, metaBytes, 0644)
		}

		iface.Deps = deps
		ifaces[p.ImportPath] = iface
		ifaceHashes[p.ImportPath] = ifaceHash
		objFiles = append(objFiles, objPath)
		report.Recompiled = append(report.Recompiled, p.ImportPath)
	}

	outBin := opts.Output
	if outBin == "" {
		outBin = filepath.Join(rootDir, codegen.SanitizePkgName(entryPkg))
	}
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
