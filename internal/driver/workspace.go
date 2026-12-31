package driver

import (
	"cmp"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"aster-lang/internal/borrow"
	"aster-lang/internal/diag"
	"aster-lang/internal/lexer"
	"aster-lang/internal/parser"
	"aster-lang/internal/pkg"
	"aster-lang/internal/types"
)

// Workspace holds the packages in a directory and everything they import, checked like `aster check` does, but with their
// syntax trees and what the checker found out about them. It is for `aster query`: no build makes one.
type Workspace struct {
	base   string // absolute; package names start from here where there is no aster.pkg
	opts   Options
	checks map[packageCheckKey]*workspaceCheck
	byKey  map[string]*WorkspacePackage
}

// WorkspacePackage is a package of a Workspace. There is one for each directory, however many packages import it.
type WorkspacePackage struct {
	*pkg.Package
	// Name says which package it is wherever it is imported: std/vec, @org/pkg/sub, or the path from the project's root.
	Name string
	// Target says that it is in the directory that was asked about, and not only imported. It has its *_test.aster files then.
	Target bool
	// Analysis has Checked if everything that the package imports could be checked. It is incomplete if there are Errors.
	Analysis *AnalysisResult
	Errors   []diag.Message
	// Blocked is the first import with errors, if that is why the package was not checked.
	Blocked *WorkspacePackage
}

type workspaceCheck struct {
	id    int
	pkg   *WorkspacePackage
	iface *pkg.Interface // nil if the package has errors
}

// LoadWorkspace loads the package in a directory, with dir/... each one in it and below, or a single file. Mistakes in the
// packages are in their Errors. The error is about the target itself.
func LoadWorkspace(target string, opts Options) (*Workspace, error) {
	base, recursive := splitRecursive(target)
	base, err := filepath.Abs(base)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(base)
	if err != nil {
		return nil, err
	}
	opts.scanned = make(map[string][]pkg.ImportRef)
	w := &Workspace{base: base, opts: opts, checks: make(map[packageCheckKey]*workspaceCheck), byKey: make(map[string]*WorkspacePackage)}
	switch {
	case !info.IsDir():
		w.base = filepath.Dir(filepath.Dir(base))
		w.loadFile(base)
	case recursive:
		dirs, err := packageDirs(base, func(dir string) bool {
			tests, others := asterFiles(dir)
			return tests || others
		})
		if err != nil {
			return nil, err
		}
		for _, dir := range dirs {
			w.loadDir(dir)
		}
	default:
		w.base = filepath.Dir(base)
		if tests, others := asterFiles(base); tests || others {
			w.loadDir(base)
		}
	}
	return w, nil
}

// Packages returns all packages, in order of name and place.
func (w *Workspace) Packages() []*WorkspacePackage {
	var all []*WorkspacePackage
	for _, p := range w.byKey {
		all = append(all, p)
	}
	slices.SortFunc(all, func(a, b *WorkspacePackage) int {
		return cmp.Or(strings.Compare(a.Name, b.Name), strings.Compare(a.Files[0], b.Files[0]))
	})
	return all
}

// Imported returns the package that from calls path, or nil.
func (w *Workspace) Imported(from *WorkspacePackage, path string) *WorkspacePackage {
	if path == from.Analysis.PkgPath {
		return from
	}
	if p := from.Analysis.Packages[path]; p != nil {
		return w.byKey[absPath(p.Dir)]
	}
	return nil
}

// Import loads a package by its import path as well, such as one of std that no package of the target imports.
func (w *Workspace) Import(path string) error {
	pkgs, _, _, err := discoverProject(w.base, path, w.opts)
	if err != nil {
		return err
	}
	w.check(pkgs, "")
	return nil
}

// loadDir loads the package in dir. If several files have a main, each is a program of its own.
func (w *Workspace) loadDir(dir string) {
	files, _ := filepath.Glob(filepath.Join(escapeGlob(dir), "*.aster"))
	mains := 0
	for _, file := range files {
		if src, err := os.ReadFile(file); err == nil && hasFnMain(file, src) {
			mains++
		}
	}
	if mains > 1 {
		for _, file := range files {
			w.loadFile(file)
		}
		return
	}
	opts := w.opts
	opts.TestMode = true
	root, name := filepath.Dir(dir), filepath.Base(dir)
	if stdDir, err := stdDirFor(opts, dir); err == nil {
		if abs, err := filepath.Abs(stdDir); err == nil {
			if rel, err := filepath.Rel(abs, dir); err == nil && rel != "." && filepath.IsLocal(rel) {
				name = "std/" + filepath.ToSlash(rel) // so that it is the package that others import
			}
		}
	}
	pkgs, _, entry, err := discoverProject(root, name, opts)
	if err != nil {
		w.addUnchecked(dir, dir, files, err)
		return
	}
	w.check(pkgs, entry)
}

func absPath(path string) string {
	if abs, err := filepath.Abs(path); err == nil {
		return abs
	}
	return path
}

func escapeGlob(dir string) string {
	return strings.NewReplacer(`\`, `\\`, `*`, `\*`, `?`, `\?`, `[`, `\[`).Replace(dir)
}

func (w *Workspace) loadFile(file string) {
	pkgs, _, entry, err := discoverFile(file, w.opts)
	if err != nil {
		w.addUnchecked(file, filepath.Dir(file), []string{file}, err)
		return
	}
	w.check(pkgs, entry)
}

// addUnchecked adds a package whose imports cannot be found, so only its declarations are known.
func (w *Workspace) addUnchecked(key, dir string, files []string, err error) {
	p := &WorkspacePackage{
		Package: &pkg.Package{ImportPath: filepath.Base(dir), Dir: dir, Files: files, SourceRoot: w.base},
		Target:  true,
		Errors:  diag.ErrorMessages(err),
	}
	p.Name = w.nameOf(p.Package, key != dir)
	src, readErr := readPackage(p.Package)
	if readErr != nil {
		src = &packageSource{fs: diag.NewFileSet()}
		src.file = src.fs.AddFile(files[0], nil)
	}
	ignored := &diag.Bag{}
	p.Analysis = &AnalysisResult{
		FileSet: src.fs, Diags: ignored, PkgPath: p.ImportPath,
		AST: parser.Parse(src.file.ID, lexer.Scan(src.file, ignored), ignored),
	}
	w.byKey[key] = p
}

// nameOf returns WorkspacePackage.Name. alone says that p is one file out of a directory.
func (w *Workspace) nameOf(p *pkg.Package, alone bool) string {
	if p.SourceBase != "" {
		return p.ImportPath
	}
	root := w.base
	if _, ok := pkg.FindProjectRoot(p.Dir); ok {
		root = p.SourceRoot
	}
	name, err := filepath.Rel(root, p.Dir)
	if err != nil || !filepath.IsLocal(name) {
		name = p.ImportPath
	} else if name == "." {
		name = filepath.Base(p.Dir)
	}
	name = filepath.ToSlash(name)
	if alone {
		name = path.Join(name, strings.TrimSuffix(filepath.Base(p.Files[0]), ".aster"))
	}
	return name
}

// check checks packages listed dependencies first. entry is the import path of the one in the target, or "".
func (w *Workspace) check(pkgs []*pkg.Package, entry string) {
	ids := make(map[string]int)
	done := make(map[string]*workspaceCheck)
	byPath := make(map[string]*pkg.Package)
	for _, p := range pkgs {
		byPath[p.ImportPath] = p
	}
	for _, p := range pkgs {
		imports := make([]int, len(p.Imports))
		for i, dep := range p.Imports {
			imports[i] = ids[dep]
		}
		key := packageCheckKey{p.ImportPath, p.Dir, strings.Join(p.Files, "\x00"), fmt.Sprint(imports)}
		c := w.checks[key]
		if c == nil {
			c = w.checkOne(p, done, byPath)
			c.id = len(w.checks) + 1
			w.checks[key] = c
		}
		done[p.ImportPath], ids[p.ImportPath] = c, c.id

		place := absPath(p.Dir)
		if target := p.ImportPath == entry; target {
			c.pkg.Target = true
			if len(p.Files) == 1 && !w.wholeDir(p) {
				place = absPath(p.Files[0])
				c.pkg.Name = w.nameOf(p, true)
			}
		}
		if have := w.byKey[place]; have == nil || c.pkg.Target && !have.Target {
			w.byKey[place] = c.pkg
		}
	}
}

// wholeDir reports whether the one file of p is all there is in its directory.
func (w *Workspace) wholeDir(p *pkg.Package) bool {
	files, _ := filepath.Glob(filepath.Join(escapeGlob(p.Dir), "*.aster"))
	return len(files) == 1
}

// checkOne is checkPackage for a package that may have errors: it keeps what the checker found out in spite of them.
func (w *Workspace) checkOne(p *pkg.Package, done map[string]*workspaceCheck, byPath map[string]*pkg.Package) *workspaceCheck {
	wp := &WorkspacePackage{Package: p, Name: w.nameOf(p, false)}
	c := &workspaceCheck{pkg: wp}
	src, err := readPackage(p)
	if err != nil {
		wp.Errors = diag.ErrorMessages(err)
		src = &packageSource{fs: diag.NewFileSet()}
		src.file = src.fs.AddFile(p.Files[0], nil)
	}
	diags := &diag.Bag{Stage: diag.Syntax}
	file := parser.Parse(src.file.ID, lexer.Scan(src.file, diags), diags)
	res := &AnalysisResult{FileSet: src.fs, Diags: diags, AST: file, Packages: byPath, Imports: make(map[string]*pkg.Interface), PkgPath: p.ImportPath}
	wp.Analysis = res
	for _, dep := range p.Imports {
		d := done[dep]
		if d.iface == nil {
			if wp.Blocked = d.pkg; d.pkg.Blocked != nil {
				wp.Blocked = d.pkg.Blocked
			}
			break
		}
		if dep == pkg.Prelude {
			res.Imports[types.PreludeAlias] = d.iface
			if p.ImplicitPrelude {
				continue
			}
		}
		res.Imports[pkg.ImportAlias(dep)] = d.iface
	}
	switch {
	case wp.Errors != nil || wp.Blocked != nil:
	case diags.HasErrors():
		func() {
			defer func() { _ = recover() }() // the tree has holes, as in AnalyzeFile
			res.Checked = types.CheckWithImports(p.ImportPath, file, res.Imports, src.fs, &diag.Bag{})
		}()
	default:
		diags.Stage = diag.Type
		res.Checked = types.CheckWithImports(p.ImportPath, file, res.Imports, src.fs, diags)
		if !diags.HasErrors() {
			diags.Stage = diag.Ownership
			borrow.Check(res.Checked, diags)
		}
	}
	wp.Errors = append(wp.Errors, diags.Messages(src.fs, diag.SeverityError)...)
	if len(wp.Errors) == 0 && wp.Blocked == nil {
		c.iface = types.BuildInterface(p.ImportPath, res.Checked, src.fs)
		ifaces := make(map[string]*pkg.Interface)
		for path, d := range done {
			ifaces[path] = d.iface
		}
		setDeps(c.iface, ifaces)
	}
	return c
}
