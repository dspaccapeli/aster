package pkg

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"aster-lang/internal/diag"
	"aster-lang/internal/lexer"
)

// ImportAlias returns the default local name of an import path (its last "/"-separated segment).
func ImportAlias(impPath string) string {
	return impPath[strings.LastIndex(impPath, "/")+1:]
}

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
	// SourceRoot is the directory that the names of the package's files start from, and SourceBase what it is called in
	// them: "std", "@org/pkg" for a dependency, or "" for the project.
	SourceRoot, SourceBase string
	// Link lists the C libraries named by `link` in the aster.pkg of the project or dependency this package belongs to,
	// and ManifestDir is where that aster.pkg is.
	Link        []CLibrary
	ManifestDir string
	// Restricted has the imports of an external package that need the project's approval, each with the entry of `restricted`
	// it falls under. That entry is in the aster.pkg of std or of the dependency that the import leads to.
	Restricted map[string]string
	// RestrictedBy is the entry of `restricted` that the package itself falls under, or "".
	RestrictedBy string
}

// SourceName is what a panic calls one of the package's files. It does not depend on where the project, the dependency or
// the compiler is: app/main.aster, @org/pkg/file.aster, std/vec/vec.aster.
func (p *Package) SourceName(file string) string {
	rel, ok := within(p.SourceRoot, file)
	if !ok {
		return file
	}
	return path.Join(p.SourceBase, rel)
}

// within returns the path that leads from dir to file, with slashes, if file is in dir.
func within(dir, file string) (string, bool) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return "", false
	}
	if file, err = filepath.Abs(file); err != nil {
		return "", false
	}
	rel, err := filepath.Rel(dir, file)
	return filepath.ToSlash(rel), err == nil && filepath.IsLocal(rel)
}

// Prelude is the package whose Option and Result every package sees without importing it.
const Prelude = "std/core"

// DiscoverOptions configures package graph discovery.
type DiscoverOptions struct {
	RootDir        string
	StdDir         string
	EntryPkg       string
	EntryDir       string // explicit directory for EntryPkg, if set
	EntryFile      string
	Manifest       *Manifest
	Lockfile       *Lockfile
	GlobalCacheDir string
	IncludeTests   bool // include *_test.aster files in the entry package
	// OnError reports a discovery error and lets discovery continue along other edges. A graph produced with errors
	// is for inspection only. With a nil callback, discovery stops at the first error.
	OnError func(error)
	// Scanned keeps the imports of the files that were read, for the next call with the same map. It may be nil.
	Scanned map[string][]ImportRef
}

// DiscoveryError identifies the packages that caused discovery to fail.
type DiscoveryError struct {
	Dirs []string
	Err  error
}

func (e *DiscoveryError) Error() string { return e.Err.Error() }
func (e *DiscoveryError) Unwrap() error { return e.Err }

// EntryPackageError reports that discovery could not resolve the entry package's directory.
type EntryPackageError struct{ Err error }

func (e *EntryPackageError) Error() string { return e.Err.Error() }
func (e *EntryPackageError) Unwrap() error { return e.Err }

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

// hasPackageDir reports whether sub, a path with slashes, is a directory below base, or "" for base itself. It has to be
// spelled as on disk: macOS finds std/fs as std/FS too, which would be another package, and not one in `restricted`.
func hasPackageDir(base, sub string) bool {
	if sub != "" {
		for _, name := range strings.Split(sub, "/") {
			entries, err := os.ReadDir(base)
			if err != nil || !slices.ContainsFunc(entries, func(e fs.DirEntry) bool { return e.Name() == name }) {
				return false
			}
			base = filepath.Join(base, name)
		}
	}
	return isDir(base)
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
	report := func(err error) bool {
		if opts.OnError == nil {
			return false
		}
		opts.OnError(err)
		return true
	}

	type resolved struct {
		dir       string
		depName   string
		depRoot   string // the root of std, or the dependency's own, which may hold its aster.pkg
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
				if hasPackageDir(vendorBase, subPath) {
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
				if hasPackageDir(base, subPath) {
					return resolved{dir: cand, depName: depName, depRoot: base, immutable: false}, nil
				}
				return resolved{}, fmt.Errorf("package %q not found (looked in %s)", impPath, cand)
			}
		}

		// 3. Check transitive path dependencies from already-resolved path deps.
		if base, ok := depDirs[depName]; ok {
			cand := filepath.Join(base, subRel)
			if hasPackageDir(base, subPath) {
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
				if hasPackageDir(base, subPath) {
					return resolved{dir: cand, depName: depName, depRoot: base, immutable: true}, nil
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

	// The manifests of std and the dependencies, shared by their packages. One directory can be a dependency under two names.
	type manifestKey struct{ depName, depRoot string }
	manifests := make(map[manifestKey]*Manifest)
	manifestOf := func(res resolved) (*Manifest, error) {
		if res.depRoot == "" {
			if opts.Manifest == nil {
				return &Manifest{}, nil // no project
			}
			return opts.Manifest, nil
		}
		key := manifestKey{res.depName, res.depRoot}
		if m := manifests[key]; m != nil {
			return m, nil
		}
		name, what := res.depName, fmt.Sprintf("dependency %q", res.depName)
		if name == "" {
			name, what = "std", "the standard library"
		}
		m, err := LoadManifest(res.depRoot)
		if errors.Is(err, os.ErrNotExist) && res.depName != "" {
			m = &Manifest{}
		} else if err != nil {
			return nil, fmt.Errorf("%s: %w", what, err) // also if std has none, since it says what is restricted
		}
		for _, entry := range m.Restricted {
			// An entry that leads nowhere would restrict nothing, so it is an error, not only useless.
			sub, below := strings.CutPrefix(entry, name+"/")
			if entry != name && !below || below && !hasPackageDir(res.depRoot, sub) {
				return nil, fmt.Errorf("%s: %s: restricted: it has no package %q", what, ManifestFile, entry)
			}
		}
		if depDirs[res.depName] == res.depRoot {
			registerPathDeps(m)
		}
		manifests[key] = m
		return m, nil
	}

	resolveDir := func(impPath string) (resolved, error) {
		if impPath == opts.EntryPkg && opts.EntryDir != "" {
			if !isDir(opts.EntryDir) {
				return resolved{}, fmt.Errorf("package %q not found (looked in %s)", impPath, opts.EntryDir)
			}
			return resolved{dir: opts.EntryDir}, nil
		}
		if strings.HasPrefix(impPath, "std/") && opts.StdDir != "" {
			sub := strings.TrimPrefix(impPath, "std/")
			if hasPackageDir(opts.StdDir, sub) {
				return resolved{dir: filepath.Join(opts.StdDir, filepath.FromSlash(sub)), depRoot: opts.StdDir, immutable: true}, nil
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

	// sourceRoot returns SourceRoot and SourceBase of a package. A project starts where its aster.pkg is. Without one, it
	// starts where imports are looked up, and a file that is built on its own has just its name.
	sourceRoot := func(impPath string, res resolved) (root, base string) {
		if res.depName != "" {
			return res.depRoot, res.depName
		}
		if _, ok := within(opts.StdDir, res.dir); ok && opts.StdDir != "" {
			return opts.StdDir, "std"
		}
		if opts.Manifest != nil {
			if _, ok := within(opts.Manifest.Dir, res.dir); ok {
				return opts.Manifest.Dir, ""
			}
		}
		if impPath == opts.EntryPkg && opts.EntryFile != "" {
			return res.dir, ""
		}
		return opts.RootDir, ""
	}

	restrictedBy := make(map[string]string) // import path -> the entry of `restricted` it falls under
	var visit func(impPath string) error
	visit = func(impPath string) (err error) {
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
			var dirs []string
			for _, name := range cycle[:len(cycle)-1] {
				dirs = append(dirs, pkgs[name].Dir)
			}
			return &DiscoveryError{Dirs: dirs, Err: fmt.Errorf("import cycle detected: %s", strings.Join(cycle, " -> "))}
		}

		var res resolved
		defer func() {
			if _, attributed := err.(*DiscoveryError); err != nil && !attributed && res.dir != "" {
				err = &DiscoveryError{Dirs: []string{res.dir}, Err: err}
			}
		}()
		var files []string
		var cFiles []string
		var hFiles []string
		if impPath == opts.EntryPkg && opts.EntryFile != "" {
			res.dir, files = filepath.Dir(opts.EntryFile), []string{opts.EntryFile}
		} else {
			if res, err = resolveDir(impPath); err != nil {
				if impPath == opts.EntryPkg {
					return &EntryPackageError{Err: err}
				}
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
					if strings.HasSuffix(name, "_test.aster") && (!opts.IncludeTests || impPath != opts.EntryPkg) {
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
		restrictedBy[impPath] = coveredBy(manifest.Restricted, impPath)
		impSet := make(map[string]bool)
		var imports []string
		var unresolved []string
		checkImport := func(ref ImportRef) error {
			imp := ref.Path
			// One package has one path, or it would be compiled twice and [allow] would know only one of them.
			if !fs.ValidPath(imp) {
				return ref.errorf("invalid import path %q: it has an empty, \".\" or \"..\" part", imp)
			}
			target, err := resolveDir(imp)
			if err != nil && state[imp] == 0 && imp != opts.EntryPkg {
				return ref.errorf("%v", err)
			}
			// A path into the project can lead back to the dependency's own files, as part of the project then.
			if res.depName != "" && target.depRoot == "" {
				return ref.errorf("dependency %q cannot import %q from the project, only packages of std and \"@org/pkg\" ones", res.depName, imp)
			}
			return nil
		}
		for _, fpath := range files {
			refs, scanned := opts.Scanned[fpath]
			if !scanned {
				src, err := os.ReadFile(fpath)
				if err != nil {
					if report(err) {
						continue
					}
					return err
				}
				refs = ScanImports(fpath, src)
				if opts.Scanned != nil {
					opts.Scanned[fpath] = refs
				}
			}
			for _, ref := range refs {
				imp := ref.Path
				if impSet[imp] {
					continue
				}
				impSet[imp] = true
				if err := checkImport(ref); err != nil {
					if !report(err) {
						return err
					}
					unresolved = append(unresolved, imp)
					continue
				}
				imports = append(imports, imp)
			}
		}
		implicit := false
		if impPath != Prelude && !impSet[Prelude] {
			if _, err := resolveDir(Prelude); err == nil {
				imports, implicit = append(imports, Prelude), true
			}
		}
		sort.Strings(imports)

		root, base := sourceRoot(impPath, res)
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
			SourceRoot:      root,
			SourceBase:      base,
			Link:            manifest.Link,
			ManifestDir:     manifest.Dir,
			RestrictedBy:    restrictedBy[impPath],
		}
		pkgs[impPath] = p
		state[impPath] = 1
		stack = append(stack, impPath)

		for _, dep := range imports {
			if err := visit(dep); err != nil {
				if report(err) {
					continue
				}
				return err
			}
			if !pkgs[dep].Immutable {
				p.Immutable = false
			}
			if entry := restrictedBy[dep]; entry != "" && p.DepName != "" && p.DepName != pkgs[dep].DepName {
				if p.Restricted == nil {
					p.Restricted = make(map[string]string)
				}
				p.Restricted[dep] = entry
			}
		}

		if len(unresolved) > 0 {
			p.Imports = append(p.Imports, unresolved...)
			sort.Strings(p.Imports)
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
	diags := &diag.Bag{Stage: diag.Import}
	diags.Add(r.span, format, args...)
	return diags.Err(r.fs)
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
