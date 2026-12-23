package pkg

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"aster-lang/internal/diag"
	"aster-lang/internal/lexer"
)

// Package represents a directory of .aster source files (and optional companion .c/.h files) forming one compilation unit.
type Package struct {
	ImportPath string
	Dir        string
	Files      []string
	CFiles     []string // companion .c files compiled and linked with this package
	HFiles     []string // absolute paths so generated C can include local headers from the build cache
	Imports    []string // what it imports, the prelude included
	// ImplicitPrelude says that the prelude is among Imports only because every package depends on it: the source
	// does not import it, so it has no alias there.
	ImplicitPrelude bool
	// DepName is "@org/pkg" when this package (or a subpackage of it) comes from an external dependency,
	// or "" for local project packages and compiler-shipped std/* packages.
	DepName string
	// Immutable is true for std/* and content-addressed locked dependencies (git/url), which may be
	// cached in the machine-wide shared build cache.
	Immutable bool
	// SourceRoot is set for std/* and locked dependencies, whose import paths say what their sources are wherever they
	// are: it is the directory of the "std" or "@org/pkg" that ImportPath starts with. It is "" for the project's own,
	// vendored and path packages.
	SourceRoot string
	// Link lists the installed C libraries named by `link` in the aster.pkg of the project or dependency this package
	// belongs to.
	Link []CLibrary
}

// SourceName names one of the package's files by its import path, as std/vec/vec.aster.
func (p *Package) SourceName(file string) string {
	return p.ImportPath + "/" + filepath.Base(file)
}

// Prelude is the package whose Option and Result every package sees without importing it.
const Prelude = "std/core"

// DiscoverOptions configures package graph discovery.
type DiscoverOptions struct {
	RootDir        string
	StdDir         string
	EntryPkg       string
	EntryFile      string
	Manifest       *Manifest
	Lockfile       *Lockfile
	GlobalCacheDir string
	IncludeTests   bool // include *_test.aster files in the entry package
}

// Discover walks the package dependency graph starting at entryPkg, rejects import cycles,
// and returns all reachable packages in topological order (dependencies before dependents).
func Discover(rootDir, stdDir, entryPkg string) ([]*Package, error) {
	return DiscoverWithOptions(DiscoverOptions{
		RootDir:  rootDir,
		StdDir:   stdDir,
		EntryPkg: entryPkg,
	})
}

func isDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// DiscoverWithOptions resolves the package DAG using 3-way resolution:
//  1. std/<name> -> compiler-shipped standard library
//  2. @<org>/<name>[/<subpkg>] -> vendor/, aster.pkg path dep, or locked global cache
//  3. bare path -> local package relative to RootDir
func DiscoverWithOptions(opts DiscoverOptions) ([]*Package, error) {
	pkgs := make(map[string]*Package)
	state := make(map[string]int) // 0=unvisited, 1=visiting, 2=visited
	var stack []string
	var order []*Package

	type resolved struct {
		dir       string
		depName   string
		depRoot   string // the dependency's own root, which may hold its aster.pkg
		srcRoot   string // see Package.SourceRoot
		immutable bool
	}

	// Track path-based dependency manifests so transitive path deps also resolve.
	depDirs := make(map[string]string)

	resolveScoped := func(impPath string) (resolved, error) {
		depName, subPath, ok := SplitScopedImport(impPath)
		if !ok {
			return resolved{}, fmt.Errorf("invalid scoped import %q (expected @org/pkg or @org/pkg/subpkg)", impPath)
		}
		subRel := filepath.FromSlash(subPath)

		// 1. Check vendor/@org/pkg when a project manifest is present.
		if opts.Manifest != nil {
			vendorBase := filepath.Join(opts.Manifest.Dir, "vendor", filepath.FromSlash(depName))
			if isDir(vendorBase) {
				cand := filepath.Join(vendorBase, subRel)
				if isDir(cand) {
					return resolved{dir: cand, depName: depName, depRoot: vendorBase, immutable: false}, nil
				}
				return resolved{}, fmt.Errorf("package %q not found in vendored %s (looked in %s)", impPath, depName, cand)
			}
		}

		// 2. Check root manifest [deps] for a path dependency.
		if opts.Manifest != nil {
			if spec, ok := opts.Manifest.Deps[depName]; ok && spec.Path != "" {
				base := spec.Path
				if !filepath.IsAbs(base) {
					base = filepath.Join(opts.Manifest.Dir, filepath.FromSlash(base))
				}
				base = filepath.Clean(base)
				depDirs[depName] = base
				cand := filepath.Join(base, subRel)
				if isDir(cand) {
					return resolved{dir: cand, depName: depName, depRoot: base, immutable: false}, nil
				}
				return resolved{}, fmt.Errorf("package %q not found (looked in %s)", impPath, cand)
			}
		}

		// 3. Check transitive path dependencies from already-resolved path deps.
		if base, ok := depDirs[depName]; ok {
			cand := filepath.Join(base, subRel)
			if isDir(cand) {
				return resolved{dir: cand, depName: depName, depRoot: base, immutable: false}, nil
			}
			return resolved{}, fmt.Errorf("package %q not found (looked in %s)", impPath, cand)
		}

		// 4. Check locked remote dependency (git / url) in aster.lock + global cache (strictly offline).
		if opts.Manifest == nil {
			return resolved{}, fmt.Errorf("scoped import %q requires an %s manifest in the project root", impPath, ManifestFile)
		}
		if opts.Lockfile != nil {
			if locked, ok := opts.Lockfile.Packages[depName]; ok && locked.SHA256 != "" {
				cacheDir := opts.GlobalCacheDir
				if cacheDir == "" {
					var err error
					if cacheDir, err = GlobalCacheDir(); err != nil {
						return resolved{}, err
					}
				}
				base := filepath.Join(cacheDir, "src", locked.SHA256)
				if !isDir(base) {
					return resolved{}, fmt.Errorf("dependency %q is locked (sha256 %s) but not in the local cache; run \"aster fetch\"", depName, locked.SHA256[:min(12, len(locked.SHA256))])
				}
				cand := filepath.Join(base, subRel)
				if isDir(cand) {
					return resolved{dir: cand, depName: depName, depRoot: base, srcRoot: base, immutable: true}, nil
				}
				return resolved{}, fmt.Errorf("package %q not found in %s (looked in %s)", impPath, depName, cand)
			}
		}

		if _, declared := opts.Manifest.Deps[depName]; declared {
			return resolved{}, fmt.Errorf("dependency %q is declared in %s but not fetched; run \"aster fetch\"", depName, ManifestFile)
		}
		return resolved{}, fmt.Errorf("dependency %q is not declared in %s", depName, ManifestFile)
	}

	// Register transitive path deps declared inside a resolved path dependency's aster.pkg.
	registerPathDeps := func(m *Manifest) {
		for name, spec := range m.Deps {
			if spec.Path == "" {
				continue
			}
			if opts.Manifest != nil {
				if _, overridden := opts.Manifest.Deps[name]; overridden {
					continue
				}
			}
			if _, seen := depDirs[name]; seen {
				continue
			}
			base := spec.Path
			if !filepath.IsAbs(base) {
				base = filepath.Join(m.Dir, filepath.FromSlash(base))
			}
			depDirs[name] = filepath.Clean(base)
		}
	}

	manifests := make(map[string]*Manifest) // one manifest per dependency, shared by its packages
	manifestOf := func(res resolved) (*Manifest, error) {
		if res.depRoot == "" {
			if res.immutable || opts.Manifest == nil {
				return &Manifest{}, nil // std/*, or no project
			}
			return opts.Manifest, nil
		}
		if m := manifests[res.depRoot]; m != nil {
			return m, nil
		}
		m, err := LoadManifest(res.depRoot)
		if errors.Is(err, os.ErrNotExist) {
			m = &Manifest{}
		} else if err != nil {
			return nil, fmt.Errorf("dependency %q: %w", res.depName, err)
		}
		if depDirs[res.depName] == res.depRoot {
			registerPathDeps(m)
		}
		manifests[res.depRoot] = m
		return m, nil
	}

	resolveDir := func(impPath string) (resolved, error) {
		if strings.HasPrefix(impPath, "std/") && opts.StdDir != "" {
			sub := strings.TrimPrefix(impPath, "std/")
			cand := filepath.Join(opts.StdDir, filepath.FromSlash(sub))
			if isDir(cand) {
				return resolved{dir: cand, srcRoot: opts.StdDir, immutable: true}, nil
			}
		}
		if strings.HasPrefix(impPath, "@") {
			return resolveScoped(impPath)
		}
		cand := filepath.Join(opts.RootDir, filepath.FromSlash(impPath))
		if isDir(cand) {
			return resolved{dir: cand}, nil
		}
		if opts.Manifest != nil && opts.Manifest.Dir != opts.RootDir {
			alt := filepath.Join(opts.Manifest.Dir, filepath.FromSlash(impPath))
			if isDir(alt) {
				return resolved{dir: alt}, nil
			}
		}
		return resolved{}, fmt.Errorf("package %q not found (looked in %s)", impPath, cand)
	}

	var visit func(impPath string) error
	visit = func(impPath string) error {
		switch state[impPath] {
		case 2:
			return nil
		case 1:
			cycle := append([]string{}, stack...)
			cycle = append(cycle, impPath)
			for i, s := range cycle {
				if s == impPath {
					cycle = cycle[i:]
					break
				}
			}
			return fmt.Errorf("import cycle detected: %s", strings.Join(cycle, " -> "))
		}

		var res resolved
		var files []string
		var cFiles []string
		var hFiles []string
		if impPath == opts.EntryPkg && opts.EntryFile != "" {
			res.dir, files = filepath.Dir(opts.EntryFile), []string{opts.EntryFile}
		} else {
			var err error
			if res, err = resolveDir(impPath); err != nil {
				return err
			}
			entries, err := os.ReadDir(res.dir)
			if err != nil {
				return fmt.Errorf("read package dir %s: %w", res.dir, err)
			}
			for _, e := range entries {
				if e.IsDir() {
					continue
				}
				name := e.Name()
				switch {
				case strings.HasSuffix(name, ".aster"):
					if strings.HasSuffix(name, "_test.aster") && !(opts.IncludeTests && impPath == opts.EntryPkg) {
						continue
					}
					files = append(files, filepath.Join(res.dir, name))
				case strings.HasSuffix(name, ".c"):
					cFiles = append(cFiles, filepath.Join(res.dir, name))
				case strings.HasSuffix(name, ".h"):
					header, err := filepath.Abs(filepath.Join(res.dir, name))
					if err != nil {
						return err
					}
					hFiles = append(hFiles, header)
				}
			}
			sort.Strings(files)
			sort.Strings(cFiles)
			sort.Strings(hFiles)
			if len(files) == 0 {
				return fmt.Errorf("package %q in %s has no .aster files", impPath, res.dir)
			}
		}

		manifest, err := manifestOf(res)
		if err != nil {
			return err
		}
		impSet := make(map[string]bool)
		var imports []string
		for _, fpath := range files {
			src, err := os.ReadFile(fpath)
			if err != nil {
				return err
			}
			for _, ref := range ScanImports(fpath, src) {
				imp := ref.Path
				if !impSet[imp] {
					if _, err := resolveDir(imp); err != nil && state[imp] == 0 && imp != opts.EntryPkg {
						return ref.errorf("%v", err)
					}
					impSet[imp] = true
					imports = append(imports, imp)
				}
			}
		}
		implicit := false
		if impPath != Prelude && !impSet[Prelude] {
			if _, err := resolveDir(Prelude); err == nil {
				imports, implicit = append(imports, Prelude), true
			}
		}
		sort.Strings(imports)

		p := &Package{
			ImportPath:      impPath,
			Dir:             res.dir,
			Files:           files,
			CFiles:          cFiles,
			HFiles:          hFiles,
			Imports:         imports,
			ImplicitPrelude: implicit,
			DepName:         res.depName,
			Immutable:       res.immutable,
			SourceRoot:      res.srcRoot,
			Link:            manifest.Link,
		}
		pkgs[impPath] = p
		state[impPath] = 1
		stack = append(stack, impPath)

		for _, dep := range imports {
			if err := visit(dep); err != nil {
				return err
			}
			if !pkgs[dep].Immutable {
				p.Immutable = false
			}
		}

		stack = stack[:len(stack)-1]
		state[impPath] = 2
		order = append(order, p)
		return nil
	}

	if err := visit(opts.EntryPkg); err != nil {
		return nil, err
	}
	return order, nil
}

// ImportRef is an `import` in a source file.
type ImportRef struct {
	Path string
	span diag.Span
	fs   *diag.FileSet
}

func (r ImportRef) errorf(format string, args ...any) error {
	diags := &diag.Bag{}
	diags.Add(r.span, format, args...)
	return errors.New(diags.Format(r.fs))
}

// ScanImports extracts the leading `import "..."` lines of a source file using the lexer.
func ScanImports(filename string, src []byte) []ImportRef {
	fs := diag.NewFileSet()
	toks := lexer.ScanImports(fs.AddFile(filename, src))

	var imps []ImportRef
	i := 0
	for i < len(toks) {
		if toks[i].Kind == lexer.Semi {
			i++
			continue
		}
		if toks[i].Kind != lexer.KwImport {
			break
		}
		if i+1 < len(toks) && toks[i+1].Kind == lexer.StrLit {
			imps = append(imps, ImportRef{Path: toks[i+1].Text, span: toks[i+1].Span, fs: fs})
			i += 2
		} else {
			break
		}
	}
	return imps
}
