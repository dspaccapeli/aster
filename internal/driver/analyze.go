package driver

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"aster-lang/internal/ast"
	"aster-lang/internal/borrow"
	"aster-lang/internal/diag"
	"aster-lang/internal/lexer"
	"aster-lang/internal/parser"
	"aster-lang/internal/pkg"
	"aster-lang/internal/types"
)

// AnalysisResult holds the frontend results from analyzing a file/package for IDE/LSP features.
type AnalysisResult struct {
	FileSet  *diag.FileSet
	Diags    *diag.Bag
	AST      *ast.File
	Checked  *types.CheckedFile
	Packages map[string]*pkg.Package // importPath -> discovered dependency package
	PkgPath  string
}

var (
	stdIfaceMu    sync.Mutex
	stdIfaceCache = map[string]*pkg.Interface{} // key: stdDir + "\x00" + importPath
)

// AnalyzeFile parses, type-checks, and borrow-checks srcPath using optional in-memory overlays
// (mapping cleaned absolute file paths to their unsaved contents). Unlike CheckFile, it returns
// structured diagnostics and the partial/complete CheckedFile for hover and go-to-definition.
func AnalyzeFile(srcPath string, overlays map[string][]byte, opts Options) *AnalysisResult {
	absPath, err := filepath.Abs(srcPath)
	if err != nil {
		absPath = filepath.Clean(srcPath)
	}

	readFile := func(p string) ([]byte, error) {
		if overlays != nil {
			if data, ok := overlays[p]; ok {
				return data, nil
			}
			if cleaned := filepath.Clean(p); cleaned != p {
				if data, ok := overlays[cleaned]; ok {
					return data, nil
				}
			}
		}
		return os.ReadFile(p)
	}

	fs := diag.NewFileSet()
	diags := &diag.Bag{}

	targetSrc, err := readFile(absPath)
	if err != nil {
		f := fs.AddFile(absPath, nil)
		diags.Add(diag.Span{File: f.ID}, "cannot read %s: %v", absPath, err)
		return &AnalysisResult{FileSet: fs, Diags: diags}
	}

	files := collectPackageFiles(absPath, overlays, readFile)
	var validFiles []string
	var srcs [][]byte
	var allImports []string
	importSeen := map[string]bool{}

	for _, fpath := range files {
		var data []byte
		if fpath == absPath {
			data = targetSrc
		} else {
			data, err = readFile(fpath)
			if err != nil {
				continue
			}
		}
		for _, ref := range pkg.ScanImports(fpath, data) {
			if !importSeen[ref.Path] {
				importSeen[ref.Path] = true
				allImports = append(allImports, ref.Path)
			}
		}
		if len(validFiles) > 0 {
			data = blankLeadingImports(fpath, data)
		}
		validFiles = append(validFiles, fpath)
		srcs = append(srcs, data)
	}
	sort.Strings(allImports)

	f := fs.AddFiles(validFiles, srcs)
	toks := lexer.Scan(f, diags)
	astFile := parser.Parse(f.ID, toks, diags)
	if diags.HasErrors() {
		return &AnalysisResult{FileSet: fs, Diags: diags, AST: astFile}
	}

	dir := filepath.Dir(absPath)
	stdDir, stdErr := stdDirFor(opts, dir)
	if stdErr != nil {
		diags.Add(diag.Span{File: f.ID}, "%v", stdErr)
		return &AnalysisResult{FileSet: fs, Diags: diags, AST: astFile}
	}
	entryPkg := filepath.Base(dir)
	if absStd, err := filepath.Abs(stdDir); err == nil {
		if rel, err := filepath.Rel(absStd, dir); err == nil && rel != "." && !strings.HasPrefix(rel, "..") {
			entryPkg = "std/" + filepath.ToSlash(rel)
		}
	}

	manifest, lockfile, manifestErr := loadManifestAndLock(dir)
	if manifestErr != nil {
		diags.Add(diag.Span{File: f.ID}, "%v", manifestErr)
	}

	ifaces := map[string]*pkg.Interface{}
	discoveredPkgs := map[string]*pkg.Package{}
	importsMap := map[string]*pkg.Interface{}

	// Load prelude (std/core) unless we are editing std/core itself.
	if entryPkg != pkg.Prelude {
		if _, statErr := os.Stat(filepath.Join(stdDir, "core")); statErr == nil {
			if prelude, pErr := PreludeInterface(stdDir); pErr == nil {
				ifaces[pkg.Prelude] = prelude
				importsMap[types.PreludeAlias] = prelude
				if pPkgs, dErr := pkg.Discover(stdDir, stdDir, pkg.Prelude); dErr == nil {
					for _, dp := range pPkgs {
						discoveredPkgs[dp.ImportPath] = dp
					}
				}
			}
		}
	}

	// Build a lookup from import path to its AST span for diagnostics.
	importSpans := map[string]diag.Span{}
	for _, imp := range astFile.Imports {
		if _, exists := importSpans[imp.Path]; !exists {
			importSpans[imp.Path] = imp.Span
		}
	}

	// Discover and check each imported package.
	for _, impPath := range allImports {
		if impPath == entryPkg {
			continue
		}
		if iface, ok := ifaces[impPath]; ok {
			importsMap[importAlias(impPath)] = iface
			continue
		}
		depPkgs, dErr := pkg.DiscoverWithOptions(pkg.DiscoverOptions{
			RootDir:        filepath.Dir(dir),
			StdDir:         stdDir,
			EntryPkg:       impPath,
			Manifest:       manifest,
			Lockfile:       lockfile,
			GlobalCacheDir: resolveGlobalCacheDir(opts),
		})
		if dErr != nil {
			sp := importSpans[impPath]
			if sp == (diag.Span{}) {
				sp = diag.Span{File: f.ID}
			}
			diags.Add(sp, "%v", dErr)
			continue
		}
		failed := false
		for _, dp := range depPkgs {
			discoveredPkgs[dp.ImportPath] = dp
			if _, ok := ifaces[dp.ImportPath]; ok {
				continue
			}
			if dp.Immutable && strings.HasPrefix(dp.ImportPath, "std/") {
				if cached, ok := lookupStdIface(stdDir, dp.ImportPath); ok {
					ifaces[dp.ImportPath] = cached
					continue
				}
			}
			depSrc, rErr := readPackageWithOverlays(dp, readFile)
			if rErr != nil {
				sp := importSpans[impPath]
				diags.Add(sp, "cannot read imported package %q: %v", dp.ImportPath, rErr)
				failed = true
				break
			}
			cp, cErr := checkPackage(dp, depSrc, ifaces)
			if cErr != nil {
				sp := importSpans[impPath]
				diags.Add(sp, "errors in imported package %q: %v", dp.ImportPath, strings.TrimSpace(cErr.Error()))
				failed = true
				break
			}
			ifaces[dp.ImportPath] = cp.iface
			if dp.Immutable && strings.HasPrefix(dp.ImportPath, "std/") {
				storeStdIface(stdDir, dp.ImportPath, cp.iface)
			}
		}
		if !failed {
			if iface, ok := ifaces[impPath]; ok {
				importsMap[importAlias(impPath)] = iface
			}
		}
	}

	// Register explicit import aliases if any differ from default.
	for _, imp := range astFile.Imports {
		if imp.Alias != "" {
			if iface, ok := ifaces[imp.Path]; ok {
				importsMap[imp.Alias] = iface
			}
		}
	}

	checked := types.CheckWithImports(entryPkg, astFile, importsMap, fs, diags)
	if !diags.HasErrors() {
		borrow.Check(checked, diags)
	}

	return &AnalysisResult{
		FileSet:  fs,
		Diags:    diags,
		AST:      astFile,
		Checked:  checked,
		Packages: discoveredPkgs,
		PkgPath:  entryPkg,
	}
}

func importAlias(impPath string) string {
	return impPath[strings.LastIndex(impPath, "/")+1:]
}

func lookupStdIface(stdDir, impPath string) (*pkg.Interface, bool) {
	stdIfaceMu.Lock()
	defer stdIfaceMu.Unlock()
	iface, ok := stdIfaceCache[stdDir+"\x00"+impPath]
	return iface, ok
}

func storeStdIface(stdDir, impPath string, iface *pkg.Interface) {
	stdIfaceMu.Lock()
	defer stdIfaceMu.Unlock()
	stdIfaceCache[stdDir+"\x00"+impPath] = iface
}

// collectPackageFiles determines whether absPath belongs to a multi-file package directory
// or should be analyzed as a standalone file.
func collectPackageFiles(absPath string, overlays map[string][]byte, readFile func(string) ([]byte, error)) []string {
	dir := filepath.Dir(absPath)
	fileSet := map[string]bool{absPath: true}

	if entries, err := os.ReadDir(dir); err == nil {
		for _, e := range entries {
			if !e.IsDir() && strings.HasSuffix(e.Name(), ".aster") {
				fileSet[filepath.Join(dir, e.Name())] = true
			}
		}
	}
	for p := range overlays {
		if filepath.Dir(p) == dir && strings.HasSuffix(p, ".aster") {
			fileSet[p] = true
		}
	}

	if len(fileSet) == 1 {
		return []string{absPath}
	}

	candidates := make([]string, 0, len(fileSet))
	for p := range fileSet {
		candidates = append(candidates, p)
	}
	sort.Strings(candidates)

	// If more than one file in the directory defines `fn main`, treat absPath as a standalone file
	// (e.g., a directory of example or test programs).
	mainCount := 0
	for _, p := range candidates {
		data, err := readFile(p)
		if err != nil {
			continue
		}
		if hasFnMain(p, data) {
			mainCount++
		}
	}
	if mainCount > 1 {
		return []string{absPath}
	}
	return candidates
}

func hasFnMain(filename string, src []byte) bool {
	fs := diag.NewFileSet()
	f := fs.AddFile(filename, src)
	toks := lexer.Scan(f, &diag.Bag{})
	for i := 0; i+1 < len(toks); i++ {
		if toks[i].Kind == lexer.KwFn && toks[i+1].Kind == lexer.Ident && toks[i+1].Text == "main" {
			return true
		}
	}
	return false
}

func readPackageWithOverlays(p *pkg.Package, readFile func(string) ([]byte, error)) (*packageSource, error) {
	var srcs [][]byte
	for i, fpath := range p.Files {
		data, err := readFile(fpath)
		if err != nil {
			return nil, err
		}
		if i > 0 {
			data = blankLeadingImports(fpath, data)
		}
		srcs = append(srcs, data)
	}
	fs := diag.NewFileSet()
	return &packageSource{fs: fs, file: fs.AddFiles(p.Files, srcs)}, nil
}
