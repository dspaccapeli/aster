package driver

import (
	"cmp"
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"aster-lang/internal/ast"
	"aster-lang/internal/diag"
	"aster-lang/internal/lexer"
	"aster-lang/internal/parser"
	"aster-lang/internal/pkg"
)

// Listing is what `aster list` shows. It is made from imports and syntax alone, so type errors do not matter to it.
type Listing struct {
	Projects []*ListedProject
	// Errors are imports that cannot be found, files that cannot be parsed and the like. What they hide is missing above.
	Errors []diag.Message
}

// ListedProject is an aster.pkg and the packages that belong to it, or those that belong to none.
type ListedProject struct {
	Name string // from aster.pkg, or ""
	Dir  string // where its aster.pkg is, and where the names of its packages start
	// Complete says that all packages of the project were looked at, without errors. Only then can something be unused.
	Complete     bool
	Packages     []*ListedPackage
	Dependencies []*ListedDependency

	manifest   *pkg.Manifest // nil if there is none, or it cannot be read
	lockfile   *pkg.Lockfile
	packages   map[string]*ListedPackage // by directory, or file for a program of one file
	deps       map[string]*ListedDependency
	listedDirs map[string]bool // directories already discovered with their tests
	failed     bool
}

// ListedPackage is a package of a project or of a dependency. Imports are the names of the packages, sorted.
type ListedPackage struct {
	Name, Dir   string
	File        string // for a file that is a program of its own beside others
	Program     bool   // it has a main
	Tests       bool   // it has *_test.aster files
	Imports     []string
	TestImports []string // what only its *_test.aster files import
}

// ListedDependency is an external package that the project imports, directly or not, or that its aster.pkg names.
type ListedDependency struct {
	Name     string
	Source   string // as aster.lock has it, or "path+" and the directory. "" if nothing says so
	Vendored bool
	Dir      string           // "" if nothing imports it
	Packages []*ListedPackage // those that the project imports, directly or not
	Uses     []ListedUse      // the first use of each thing that [allow] is about
	Allowed  []string         // what [allow] lists for it
	// NotAllowed are the names in Uses that [allow] does not cover, and Unused the entries of Allowed that cover no use. Unused
	// is nil if the project is not Complete.
	NotAllowed, Unused []string

	paths []string // what [allow] has to cover
}

// ListedUse is what a dependency uses, as [allow] calls it. Reason says what needs pkg.Unsafe.
type ListedUse struct {
	Name, Reason string
	At           diag.Range
}

type lister struct {
	Listing
	opts     Options
	base     string // where names start without an aster.pkg
	projects map[string]*ListedProject
}

// List finds the packages in a target and what they import: a file, a directory, or all packages below it with dir/...
// The error is about the target itself.
func List(target string, opts Options) (*Listing, error) {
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
	l := &lister{opts: opts, base: base, projects: make(map[string]*ListedProject)}
	switch {
	case !info.IsDir():
		l.base = filepath.Dir(filepath.Dir(base))
		l.addFile(l.project(filepath.Dir(base)), base)
	case recursive:
		if _, ok := pkg.FindProjectRoot(base); ok {
			l.project(base) // also if it has no packages
		}
		real, err := filepath.EvalSymlinks(base)
		if err != nil {
			return nil, err
		}
		l.walk(base, real, make(map[string]bool))
	default:
		l.base = filepath.Dir(base)
		l.addDir(l.project(base), base)
	}
	for _, dir := range slices.Sorted(maps.Keys(l.projects)) {
		p := l.projects[dir]
		_, whole := within(base, p.Dir)
		l.finish(p, recursive && whole)
		l.Projects = append(l.Projects, p)
	}
	diag.SortMessages(l.Errors)
	return &l.Listing, nil
}

// walk lists every project manifest and package below dir. It follows directory links using their import paths and
// tracks physical ancestors to stop loops. A loop leaves the project incomplete.
func (l *lister) walk(dir, real string, ancestors map[string]bool) {
	if ancestors[real] {
		l.fail(l.project(filepath.Dir(dir)), diag.ErrorMessages(fmt.Errorf("cannot list %s: directory symlink cycle", dir)))
		return
	}
	ancestors[real] = true
	defer delete(ancestors, real)

	entries, err := os.ReadDir(dir)
	if err != nil {
		l.fail(l.project(dir), diag.ErrorMessages(err))
		return
	}
	hasSources := false
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if name == pkg.ManifestFile {
			l.project(dir)
		}
		hasSources = hasSources || strings.HasSuffix(name, ".aster")
	}
	if hasSources {
		l.addDir(l.project(dir), dir)
	}
	for _, entry := range entries {
		name := entry.Name()
		if skipPackageDir(name) {
			continue
		}
		child := filepath.Join(dir, name)
		switch {
		case entry.IsDir():
			l.walk(child, filepath.Join(real, name), ancestors)
		case entry.Type()&os.ModeSymlink != 0:
			info, err := os.Stat(child)
			if err != nil {
				if !os.IsNotExist(err) {
					l.fail(l.project(dir), diag.ErrorMessages(err))
				}
				continue
			}
			if info.IsDir() {
				target, err := filepath.EvalSymlinks(child)
				if err != nil {
					l.fail(l.project(dir), diag.ErrorMessages(err))
					continue
				}
				l.walk(child, target, ancestors)
			}
		}
	}
}

// within returns the path from dir to path, with slashes, if path is dir or in it.
func within(dir, path string) (string, bool) {
	rel, err := filepath.Rel(dir, path)
	return filepath.ToSlash(rel), err == nil && filepath.IsLocal(rel)
}

// project returns the project that dir is in.
func (l *lister) project(dir string) *ListedProject {
	root, ok := pkg.FindProjectRoot(dir)
	if !ok {
		root = l.base
	}
	p := l.projects[root]
	if p != nil {
		return p
	}
	p = &ListedProject{Dir: root, packages: make(map[string]*ListedPackage), deps: make(map[string]*ListedDependency), listedDirs: make(map[string]bool)}
	l.projects[root] = p
	if ok {
		var err error
		if p.manifest, p.lockfile, err = loadManifestAndLock(root); err != nil {
			l.fail(p, diag.ErrorMessages(diag.WithCode(diag.Manifest, fmt.Errorf("%s: %w", root, err))))
		}
	}
	if p.manifest != nil {
		p.Name = p.manifest.Name
		for _, name := range slices.Concat(slices.Collect(maps.Keys(p.manifest.Deps)), slices.Collect(maps.Keys(p.manifest.Allow))) {
			p.dependency(name)
		}
	}
	return p
}

// fail adds errors that are in the way of p. The same ones come up for each package that imports the one with the mistake.
func (l *lister) fail(p *ListedProject, msgs []diag.Message) {
	for _, m := range msgs {
		p.failed = true
		if !slices.ContainsFunc(l.Errors, func(have diag.Message) bool { return have.Rendered == m.Rendered }) {
			l.Errors = append(l.Errors, m)
		}
	}
}

// addDir adds the package in dir. If several files have a main, each is a program of its own.
func (l *lister) addDir(p *ListedProject, dir string) {
	if p.listedDirs[dir] {
		return
	}
	p.listedDirs[dir] = true
	files, _ := filepath.Glob(filepath.Join(escapeGlob(dir), "*.aster"))
	if separatePrograms(files, os.ReadFile) {
		for _, file := range files {
			l.addFile(p, file)
		}
		return
	}
	opts := l.discoveryOptions(p)
	opts.TestMode = true
	pkgs, _, entry, err := discoverProject(filepath.Dir(dir), filepath.Base(dir), opts)
	l.add(p, dir, files, "", pkgs, entry, err)
}

func (l *lister) addFile(p *ListedProject, file string) {
	dir := filepath.Dir(file)
	alone := file
	if all, _ := filepath.Glob(filepath.Join(escapeGlob(dir), "*.aster")); len(all) == 1 {
		alone = ""
	}
	pkgs, _, entry, err := discoverFile(file, l.discoveryOptions(p))
	l.add(p, dir, []string{file}, alone, pkgs, entry, err)
}

func (l *lister) discoveryOptions(p *ListedProject) Options {
	opts := l.opts
	opts.listImportError = func(err error) {
		l.fail(p, diag.ErrorMessages(diag.WithCode(diag.Import, err)))
	}
	return opts
}

// add records the target package and the packages that discovery could find. alone is its file if the directory has others.
func (l *lister) add(p *ListedProject, dir string, files []string, alone string, pkgs []*pkg.Package, entry string, err error) {
	if err != nil && (p.manifest != nil || !p.failed) { // otherwise it is the error about aster.pkg again
		l.fail(p, diag.ErrorMessages(err))
	}
	names := make(map[string]string)
	for _, q := range pkgs {
		names[q.ImportPath] = q.ImportPath
		if q.SourceBase == "" {
			names[q.ImportPath] = l.nameOf(p, q.Dir)
		}
	}
	l.addLocal(p, dir, files, alone, names)
	for _, q := range pkgs {
		switch {
		case q.DepName != "":
			l.addExternal(p, q)
		case q.SourceBase == "" && q.ImportPath != entry:
			local := absPath(q.Dir)
			if hasTestFiles(local) {
				// Resolve tests as an entry package, as `aster test` does. Mixing other
				// packages' test edges into this graph could introduce artificial cycles.
				l.addDir(p, local)
			} else {
				l.addLocal(p, local, q.Files, "", names)
			}
		}
	}
}

// nameOf returns what the package in dir is called: its path from the project's root, or std/vec.
func (l *lister) nameOf(p *ListedProject, dir string) string {
	dir = absPath(dir)
	if stdDir, err := stdDirFor(l.opts, dir); err == nil {
		if name := stdImportPath(stdDir, dir); name != "" {
			return name
		}
	}
	name, ok := within(p.Dir, dir)
	if !ok || name == "." {
		name = filepath.Base(dir)
	}
	return name
}

// addLocal adds a package of the project itself.
func (l *lister) addLocal(p *ListedProject, dir string, files []string, alone string, names map[string]string) {
	key := cmp.Or(alone, dir)
	if p.packages[key] != nil || len(files) == 0 {
		return
	}
	lp := &ListedPackage{Name: l.nameOf(p, dir), Dir: dir, File: alone}
	if alone != "" {
		lp.Name = path.Join(lp.Name, strings.TrimSuffix(filepath.Base(alone), ".aster"))
	}
	p.packages[key] = lp

	imports, testImports := make(map[string]bool), make(map[string]bool)
	fs, diags := diag.NewFileSet(), &diag.Bag{Stage: diag.Syntax}
	for _, name := range files {
		src, err := os.ReadFile(name)
		if err != nil {
			l.fail(p, diag.ErrorMessages(err))
			continue
		}
		file := fs.AddFile(name, src)
		tree := parser.Parse(file.ID, lexer.Scan(file, diags), diags)
		into := imports
		if strings.HasSuffix(name, "_test.aster") {
			lp.Tests, into = true, testImports
		} else if hasMain(tree) {
			lp.Program = true
		}
		for _, imp := range tree.Imports {
			into[cmp.Or(names[imp.Path], imp.Path)] = true
		}
	}
	maps.DeleteFunc(testImports, func(name string, _ bool) bool { return imports[name] })
	lp.Imports, lp.TestImports = slices.Sorted(maps.Keys(imports)), slices.Sorted(maps.Keys(testImports))
	l.fail(p, diags.Messages(fs, diag.SeverityError))
}

func hasMain(file *ast.File) bool {
	return slices.ContainsFunc(file.Top, func(did ast.DeclID) bool {
		return file.Decls[did].Kind == ast.DeclFn && file.Decls[did].Name == "main"
	})
}

// dependency returns the dependency called name, and adds it if it is new.
func (p *ListedProject) dependency(name string) *ListedDependency {
	d := p.deps[name]
	if d == nil {
		d = &ListedDependency{Name: name}
		p.deps[name] = d
	}
	return d
}

// addExternal adds a package of a dependency and what it uses.
func (l *lister) addExternal(p *ListedProject, q *pkg.Package) {
	d := p.dependency(q.DepName)
	if slices.ContainsFunc(d.Packages, func(have *ListedPackage) bool { return have.Name == q.ImportPath }) {
		return
	}
	d.Dir = absPath(q.SourceRoot)
	imports := slices.DeleteFunc(slices.Clone(q.Imports), func(name string) bool { return q.ImplicitPrelude && name == pkg.Prelude })
	d.Packages = append(d.Packages, &ListedPackage{Name: q.ImportPath, Dir: absPath(q.Dir), Imports: imports})

	fs, diags := diag.NewFileSet(), &diag.Bag{Stage: diag.Syntax}
	uses, err := findUses(q, fs, diags)
	if err != nil {
		l.fail(p, diag.ErrorMessages(err))
	}
	l.fail(p, diags.Messages(fs, diag.SeverityError))
	for _, u := range uses {
		d.paths = append(d.paths, u.path)
		if !p.manifest.Allows(d.Name, u.path) && !slices.Contains(d.NotAllowed, u.name) {
			d.NotAllowed = append(d.NotAllowed, u.name)
		}
		if !slices.ContainsFunc(d.Uses, func(have ListedUse) bool { return have.Name == u.name }) {
			d.Uses = append(d.Uses, ListedUse{Name: u.name, Reason: u.what, At: fs.Range(u.at)})
		}
	}
}

// finish sorts what was found in p. whole says that all its packages were looked for.
func (l *lister) finish(p *ListedProject, whole bool) {
	byName := func(a, b *ListedPackage) int {
		return cmp.Or(strings.Compare(a.Name, b.Name), strings.Compare(a.File, b.File))
	}
	p.Complete = whole && !p.failed
	p.Packages = slices.SortedFunc(maps.Values(p.packages), byName)
	for _, name := range slices.Sorted(maps.Keys(p.deps)) {
		d := p.deps[name]
		slices.SortFunc(d.Packages, byName)
		slices.SortFunc(d.Uses, func(a, b ListedUse) int { return pkg.CompareCapabilities(a.Name, b.Name) })
		slices.SortFunc(d.NotAllowed, pkg.CompareCapabilities)
		p.setSource(d)
		if p.manifest != nil {
			d.Allowed = slices.SortedFunc(slices.Values(p.manifest.Allow[name]), pkg.CompareCapabilities)
			if p.Complete {
				d.Unused = append([]string{}, p.manifest.UnusedAllows(name, d.paths)...)
				slices.SortFunc(d.Unused, pkg.CompareCapabilities)
			}
		}
		p.Dependencies = append(p.Dependencies, d)
	}
}

// setSource says where d comes from. What is in vendor/ goes before all else, as in a build.
func (p *ListedProject) setSource(d *ListedDependency) {
	if p.manifest == nil {
		return
	}
	info, err := os.Stat(filepath.Join(p.Dir, "vendor", filepath.FromSlash(d.Name)))
	d.Vendored = err == nil && info.IsDir()
	spec, declared := p.manifest.Deps[d.Name]
	switch {
	case declared:
		d.Source = spec.Source()
	case p.lockfile != nil && p.lockfile.Packages[d.Name].Source != "":
		d.Source = p.lockfile.Packages[d.Name].Source
	case d.Dir != "" && !d.Vendored: // named by the aster.pkg of another dependency
		d.Source = pkg.DepSpec{Path: d.Dir}.Source()
	}
}
