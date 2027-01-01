package driver

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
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

// CheckProject checks a package directory and everything it imports, without generating code. It reports the
// errors BuildProject would, and writes nothing to disk.
func CheckProject(rootDir, entryPkg string, opts Options) error {
	pkgs, manifest, _, err := discoverProject(rootDir, entryPkg, opts)
	if err != nil {
		return err
	}
	return checkPackages(pkgs, manifest, opts.Warn)
}

// CheckFile checks a single file and everything it imports. Other files in its directory are not read,
// even if they belong to the same package.
func CheckFile(srcPath string, opts Options) error {
	if _, err := os.Stat(srcPath); err != nil {
		return err
	}
	pkgs, manifest, _, err := discoverFile(srcPath, opts)
	if err != nil {
		return err
	}
	return withSiblingHint(srcPath, checkPackages(pkgs, manifest, opts.Warn))
}

func checkPackages(pkgs []*pkg.Package, manifest *pkg.Manifest, warn func(diag.Message)) error {
	_, err := make(packageChecks).checkAll(pkgs, manifest, warn)
	return err
}

// packageChecks holds the packages checked so far, for a command that checks many with the same imports.
type packageChecks map[packageCheckKey]*packageCheck

// packageCheckKey tells apart packages by what their check depends on: the files, and what the import paths in them lead to.
type packageCheckKey struct{ path, dir, files, imports string }

// checkKey returns the key of p. ids has a number for each check of the packages before it, by import path.
func checkKey(p *pkg.Package, ids map[string]int) packageCheckKey {
	imports := make([]int, len(p.Imports))
	for i, dep := range p.Imports {
		imports[i] = ids[dep]
	}
	return packageCheckKey{p.ImportPath, p.Dir, strings.Join(p.Files, "\x00"), fmt.Sprint(imports)}
}

// packageCheck is what is kept of a checked package. Its syntax tree is not.
type packageCheck struct {
	id         int
	iface      *pkg.Interface
	usesUnsafe bool
	warnings   []diag.Message
	err        error
}

// checkAll checks packages listed dependencies first, up to the first one with errors. It returns that one with them.
func (c packageChecks) checkAll(pkgs []*pkg.Package, manifest *pkg.Manifest, warn func(diag.Message)) (*pkg.Package, error) {
	ifaces := make(map[string]*pkg.Interface)
	ids := make(map[string]int)
	for _, p := range pkgs {
		key := checkKey(p, ids)
		done := c[key]
		if done == nil {
			done = &packageCheck{id: len(c) + 1}
			c[key] = done
			if src, err := readPackage(p); err != nil {
				done.err = err
			} else if cp, err := checkPackage(p, src, ifaces); err != nil {
				done.err = err
			} else {
				done.iface, done.warnings, done.usesUnsafe = cp.iface, cp.warnings, cp.usesUnsafe
			}
		}
		if done.err != nil {
			return p, done.err
		}
		if !allowed(p, done.usesUnsafe, manifest) {
			return p, notAllowedError(pkgs, manifest)
		}
		reportWarnings(warn, p, done.warnings)
		ifaces[p.ImportPath], ids[p.ImportPath] = done.iface, done.id
	}
	return nil, nil
}

// reportWarnings passes on the warnings about a package of the project. Those about std and dependencies are for others.
func reportWarnings(warn func(diag.Message), p *pkg.Package, warnings []diag.Message) {
	if warn == nil || p.SourceBase != "" {
		return
	}
	for _, w := range warnings {
		warn(w)
	}
}

func resolveGlobalCacheDir(opts Options) string {
	dir, _ := sharedCacheDir(opts)
	return dir
}

func loadManifestAndLock(startDir string) (*pkg.Manifest, *pkg.Lockfile, error) {
	projRoot, ok := pkg.FindProjectRoot(startDir)
	if !ok {
		return nil, nil, nil
	}
	manifest, err := pkg.LoadManifest(projRoot)
	if err != nil {
		return nil, nil, err
	}
	lockfile, err := pkg.LoadLockfile(projRoot)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, nil, err
	}
	return manifest, lockfile, nil
}

func discoverProject(rootDir, entryPkg string, opts Options) ([]*pkg.Package, *pkg.Manifest, string, error) {
	stdDir, err := stdDirFor(opts, rootDir)
	if err != nil {
		return nil, nil, "", err
	}
	return discover(filepath.Join(rootDir, filepath.FromSlash(entryPkg)), opts, pkg.DiscoverOptions{
		RootDir:  rootDir,
		StdDir:   stdDir,
		EntryPkg: entryPkg,
	})
}

// discoverFile finds the packages a single file needs. Its imports are looked up where they would be if its
// directory were built: next to that directory (and falling back to the enclosing aster.pkg project root, if one exists).
// It also returns the manifest (if any) and the name of the file's own package.
func discoverFile(srcPath string, opts Options) ([]*pkg.Package, *pkg.Manifest, string, error) {
	abs, err := filepath.Abs(srcPath)
	if err != nil {
		return nil, nil, "", err
	}
	dir := filepath.Dir(abs)
	stdDir, err := stdDirFor(opts, dir)
	if err != nil {
		return nil, nil, "", err
	}
	return discover(dir, opts, pkg.DiscoverOptions{
		RootDir:   filepath.Dir(dir),
		StdDir:    stdDir,
		EntryPkg:  filepath.Base(dir),
		EntryFile: srcPath,
	})
}

// discover finds the packages that the entry package in entryDir needs, with the manifest of its project.
func discover(entryDir string, opts Options, dopts pkg.DiscoverOptions) ([]*pkg.Package, *pkg.Manifest, string, error) {
	if dir, err := filepath.Abs(entryDir); err == nil && stdImportPath(dopts.StdDir, dir) == pkg.Prelude {
		dopts.EntryPkg = pkg.Prelude // under another name it would hide the Option that `?` is for behind one of its own
	}
	manifest, lockfile, err := loadManifestAndLock(entryDir)
	if err != nil {
		return nil, nil, "", diag.WithCode(diag.Manifest, err)
	}
	dopts.Manifest = manifest
	dopts.Lockfile = lockfile
	dopts.GlobalCacheDir = resolveGlobalCacheDir(opts)
	dopts.IncludeTests = opts.TestMode
	dopts.Scanned = opts.scanned
	dopts.OnError = opts.listImportError
	pkgs, err := pkg.DiscoverWithOptions(dopts)
	return pkgs, manifest, dopts.EntryPkg, diag.WithCode(diag.Import, err)
}

// stdDirFor is the std a build uses: the one opts name, or else the one findStdDir finds.
func stdDirFor(opts Options, from string) (string, error) {
	if opts.StdDir != "" {
		return opts.StdDir, nil
	}
	return findStdDir(from, opts)
}

// packageSource is the text of a package's files.
type packageSource struct {
	fs   *diag.FileSet
	file *diag.File
	hash string
}

// readPackage joins a package's files into one compilation unit that remembers where each file starts.
func readPackage(p *pkg.Package) (*packageSource, error) {
	return readPackageWith(p, os.ReadFile, true)
}

func readPackageWith(p *pkg.Package, readFile func(string) ([]byte, error), withHash bool) (*packageSource, error) {
	var hashInput strings.Builder
	read := func(fpath string) ([]byte, error) {
		data, err := readFile(fpath)
		if err != nil {
			return nil, err
		}
		if withHash {
			fmt.Fprintf(&hashInput, "%s\x00%s\x00", filepath.Base(fpath), data)
		}
		return data, nil
	}
	var srcs [][]byte
	for i, fpath := range p.Files {
		data, err := read(fpath)
		if err != nil {
			return nil, err
		}
		// Imports must come first, and p.Imports already lists those of every file. Blank valid leading
		// import statements in the later files using the lexer, preserving newlines so positions stay exact.
		if i > 0 {
			data = blankLeadingImports(fpath, data)
		}
		srcs = append(srcs, data)
	}
	if withHash {
		for _, fpath := range append(append([]string(nil), p.CFiles...), p.HFiles...) {
			if _, err := read(fpath); err != nil {
				return nil, err
			}
		}
	}
	fs := diag.NewFileSet()
	src := &packageSource{fs: fs, file: fs.AddFiles(p.Files, srcs)}
	if withHash {
		src.hash = pkg.HashBytes([]byte(hashInput.String()))
	}
	return src, nil
}

// blankLeadingImports replaces leading `import "..."` tokens with spaces (preserving newlines) so
// secondary package files can be concatenated without altering line/column positions or corrupting
// strings or comments that happen to contain lines starting with "import ".
func blankLeadingImports(filename string, src []byte) []byte {
	toks := lexer.ScanImports(diag.NewFileSet().AddFile(filename, src))
	out := append([]byte(nil), src...)
	i := 0
	for i < len(toks) {
		for i < len(toks) && toks[i].Kind == lexer.Semi {
			i++
		}
		if i+1 >= len(toks) || toks[i].Kind != lexer.KwImport || toks[i+1].Kind != lexer.StrLit {
			break
		}
		start := toks[i].Span.Start
		end := toks[i+1].Span.End
		for k := start; k < end && k < len(out); k++ {
			if out[k] != '\n' {
				out[k] = ' '
			}
		}
		i += 2
	}
	return out
}

// checkedPackage is a package that has passed every check and is ready for code generation.
type checkedPackage struct {
	checked    *types.CheckedFile
	drops      *borrow.DropPlan
	iface      *pkg.Interface
	usesUnsafe bool
	warnings   []diag.Message
}

// checkPackage parses, type-checks and borrow-checks a package against the interfaces of its imports, which
// ifaces must already hold. Both `aster check` and `aster build` go through here, so they report the same errors.
func checkPackage(p *pkg.Package, src *packageSource, ifaces map[string]*pkg.Interface) (*checkedPackage, error) {
	diags := &diag.Bag{Stage: diag.Syntax}
	toks := lexer.Scan(src.file, diags)
	astFile := parser.Parse(src.file.ID, toks, diags)
	if diags.HasErrors() {
		return nil, diags.Err(src.fs)
	}

	checked, drops := checkTree(p.ImportPath, astFile, importsOf(p, ifaces), src.fs, diags)
	if drops == nil {
		return nil, &checkError{err: diags.Err(src.fs), undefined: checked.UndefinedNames}
	}
	if diags.HasErrors() {
		return nil, diags.Err(src.fs)
	}
	iface := interfaceOf(p, checked, src.fs, ifaces)
	return &checkedPackage{
		checked:    checked,
		drops:      drops,
		iface:      iface,
		usesUnsafe: usesUnsafe(p, astFile),
		warnings:   diags.Messages(src.fs, diag.SeverityWarning),
	}, nil
}

// importsOf returns the interfaces that a package sees, by the names that it has for them.
func importsOf(p *pkg.Package, ifaces map[string]*pkg.Interface) map[string]*pkg.Interface {
	imports := make(map[string]*pkg.Interface, len(p.Imports))
	for _, dep := range p.Imports {
		if dep == pkg.Prelude {
			imports[types.PreludeAlias] = ifaces[dep]
			if p.ImplicitPrelude {
				continue
			}
		}
		imports[pkg.ImportAlias(dep)] = ifaces[dep]
	}
	return imports
}

// checkTree type-checks the syntax tree of a package, and borrow-checks it if it has no errors up to then. Or else there is no
// DropPlan. What the type checker found out is there in any case.
func checkTree(path string, file *ast.File, imports map[string]*pkg.Interface, fs *diag.FileSet, diags *diag.Bag) (*types.CheckedFile, *borrow.DropPlan) {
	diags.Stage = diag.Type
	checked := types.CheckWithImports(path, file, imports, fs, diags)
	if diags.HasErrors() {
		return checked, nil
	}
	diags.Stage = diag.Ownership
	return checked, borrow.Check(checked, diags)
}

// checkBrokenTree is checkTree after syntax errors, for editors and queries. The tree has holes, so what the checker says about
// it is of no use, and it can even fail, but it finds out much of what they need.
func checkBrokenTree(path string, file *ast.File, imports map[string]*pkg.Interface, fs *diag.FileSet) (checked *types.CheckedFile) {
	defer func() { _ = recover() }()
	return types.CheckWithImports(path, file, imports, fs, &diag.Bag{})
}

// interfaceOf returns what other packages see of a package without errors.
func interfaceOf(p *pkg.Package, checked *types.CheckedFile, fs *diag.FileSet, ifaces map[string]*pkg.Interface) *pkg.Interface {
	iface := types.BuildInterface(p.ImportPath, checked, fs)
	setDeps(iface, ifaces)
	return iface
}

func releaseTodoMessages(checked *types.CheckedFile, fs *diag.FileSet) []diag.Message {
	diags := &diag.Bag{Stage: diag.Todo}
	for _, t := range checked.Todos {
		diags.Add(t.Span, "a release build cannot have a todo(): %s", t.Missing())
	}
	return diags.Messages(fs, diag.SeverityError)
}

// rejectReleaseTodos checks the remaining packages after a release build has found its first todo(),
// so all placeholders can be reported without compiling a program that cannot be shipped.
func rejectReleaseTodos(first []diag.Message, remaining []*pkg.Package, ifaces map[string]*pkg.Interface) error {
	diagnostics := &diag.Error{Messages: first}
	for _, p := range remaining {
		src, err := readPackage(p)
		if err != nil {
			diagnostics.Messages = append(diagnostics.Messages, diag.ErrorMessages(err)...)
			return diagnostics
		}
		cp, err := checkPackage(p, src, ifaces)
		if err != nil {
			diagnostics.Messages = append(diagnostics.Messages, diag.ErrorMessages(err)...)
			var ce *checkError
			if errors.As(err, &ce) {
				return &checkError{err: diagnostics, undefined: ce.undefined} // for withSiblingHint
			}
			return diagnostics
		}
		diagnostics.Messages = append(diagnostics.Messages, releaseTodoMessages(cp.checked, src.fs)...)
		ifaces[p.ImportPath] = cp.iface
	}
	return diagnostics
}

// setDeps gives iface the interfaces of the packages that it mentions, which ifaces must already hold.
func setDeps(iface *pkg.Interface, ifaces map[string]*pkg.Interface) {
	iface.Deps = nil
	for _, path := range iface.Mentions {
		iface.Deps = append(iface.Deps, ifaces[path])
	}
}

// addSeen adds to seen the hashes of iface and of what a package that imports it sees through it.
func addSeen(seen map[string]string, iface *pkg.Interface, hashes map[string]string) {
	if _, done := seen[iface.PkgPath]; done {
		return
	}
	seen[iface.PkgPath] = hashes[iface.PkgPath]
	for _, dep := range iface.Deps {
		addSeen(seen, dep, hashes)
	}
}

// PreludeInterface checks the prelude, std/core in stdDir, and returns its interface, for checking source that is not
// part of a package build. The result is kept for the next call with the same directory.
func PreludeInterface(stdDir string) (*pkg.Interface, error) {
	preludeMu.Lock()
	defer preludeMu.Unlock()
	if iface, ok := preludeCache[stdDir]; ok {
		return iface, nil
	}
	pkgs, err := pkg.Discover(stdDir, stdDir, pkg.Prelude)
	if err != nil {
		return nil, err
	}
	p := pkgs[len(pkgs)-1]
	src, err := readPackage(p)
	if err != nil {
		return nil, err
	}
	cp, err := checkPackage(p, src, map[string]*pkg.Interface{})
	if err != nil {
		return nil, err
	}
	preludeCache[stdDir] = cp.iface
	return cp.iface, nil
}

var (
	preludeMu    sync.Mutex
	preludeCache = map[string]*pkg.Interface{}
)

// checkError is a front-end diagnostic error that also carries any unresolved names from type checking,
// so single-file checks can suggest the enclosing package directory without parsing diagnostic text.
type checkError struct {
	err       *diag.Error
	undefined []string
}

func (e *checkError) Error() string { return e.err.Error() }
func (e *checkError) Unwrap() error { return e.err }

// withSiblingHint adds a note to an error about a name that another file in the same directory declares: the
// file is part of a package, and has to be checked or built together with it.
func withSiblingHint(srcPath string, err error) error {
	if err == nil {
		return nil
	}
	var ce *checkError
	if !errors.As(err, &ce) || len(ce.undefined) == 0 {
		return err
	}
	missing := make(map[string]bool, len(ce.undefined))
	for _, name := range ce.undefined {
		missing[name] = true
	}
	dir := filepath.Dir(srcPath)
	siblings, _ := filepath.Glob(filepath.Join(dir, "*.aster"))
	for _, sib := range siblings {
		if filepath.Base(sib) == filepath.Base(srcPath) {
			continue
		}
		data, readErr := os.ReadFile(sib)
		if readErr != nil {
			continue
		}
		toks := lexer.Scan(diag.NewFileSet().AddFile(sib, data), &diag.Bag{})
		for i := 0; i+1 < len(toks); i++ {
			switch toks[i].Kind {
			case lexer.KwFn, lexer.KwStruct, lexer.KwEnum, lexer.KwTrait, lexer.KwConst:
				if name := toks[i+1].Text; toks[i+1].Kind == lexer.Ident && missing[name] {
					return noteAbout(ce.err, name, fmt.Sprintf("%q is declared in %s. To use the whole package, pass its directory: %s", name, sib, dir))
				}
			}
		}
	}
	return err
}

// noteAbout returns err with a note on the first of its messages that mentions name, or else on the last.
func noteAbout(err *diag.Error, name, note string) error {
	msgs := slices.Clone(err.Messages)
	i := slices.IndexFunc(msgs, func(m diag.Message) bool { return strings.Contains(m.Text, strconv.Quote(name)) })
	if i < 0 {
		i = len(msgs) - 1
	}
	msgs[i].Notes = append(slices.Clone(msgs[i].Notes), note)
	msgs[i].Rendered += "note: " + note + "\n"
	return &diag.Error{Messages: msgs}
}

// stdImportPath returns the import path of the package in dir if it is one of std, or "".
func stdImportPath(stdDir, dir string) string {
	abs, err := filepath.Abs(stdDir)
	if err != nil {
		return ""
	}
	rel, err := filepath.Rel(abs, dir)
	if err != nil || rel == "." || !filepath.IsLocal(rel) {
		return ""
	}
	return "std/" + filepath.ToSlash(rel)
}
