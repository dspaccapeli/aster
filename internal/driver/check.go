package driver

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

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
	pkgs, err := pkg.Discover(rootDir, stdDirFor(opts, rootDir), entryPkg)
	if err != nil {
		return err
	}
	return checkPackages(pkgs)
}

// CheckFile checks a single file and everything it imports. Other files in its directory are not read,
// even if they belong to the same package.
func CheckFile(srcPath string, opts Options) error {
	src, err := os.ReadFile(srcPath)
	if err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Join(stdDirFor(opts, srcPath), "core")); err != nil && len(pkg.ScanImports(srcPath, src)) == 0 {
		if _, diagText, err := CheckSource(srcPath, src); err != nil {
			return withSiblingHint(srcPath, errors.New(diagText))
		}
		return nil
	}
	pkgs, _, err := discoverFile(srcPath, opts)
	if err != nil {
		return err
	}
	return withSiblingHint(srcPath, checkPackages(pkgs))
}

func checkPackages(pkgs []*pkg.Package) error {
	ifaces := make(map[string]*pkg.Interface)
	for _, p := range pkgs {
		src, err := readPackage(p)
		if err != nil {
			return err
		}
		cp, err := checkPackage(p, src, ifaces)
		if err != nil {
			return err
		}
		ifaces[p.ImportPath] = cp.iface
	}
	return nil
}

// discoverFile finds the packages a single file needs. Its imports are looked up where they would be if its
// directory were built: next to that directory. It also returns the name of the file's own package.
func discoverFile(srcPath string, opts Options) ([]*pkg.Package, string, error) {
	abs, err := filepath.Abs(srcPath)
	if err != nil {
		return nil, "", err
	}
	dir := filepath.Dir(abs)
	entryPkg := filepath.Base(dir)
	pkgs, err := pkg.DiscoverFile(filepath.Dir(dir), stdDirFor(opts, dir), entryPkg, srcPath)
	return pkgs, entryPkg, err
}

func stdDirFor(opts Options, from string) string {
	if opts.StdDir != "" {
		return opts.StdDir
	}
	return findStdDir(from)
}

// packageSource is the text of a package's files.
type packageSource struct {
	fs   *diag.FileSet
	file *diag.File
	hash string
}

// readPackage joins a package's files into one compilation unit that remembers where each file starts.
func readPackage(p *pkg.Package) (*packageSource, error) {
	var hashInput strings.Builder
	var srcs [][]byte
	for i, fpath := range p.Files {
		data, err := os.ReadFile(fpath)
		if err != nil {
			return nil, err
		}
		hashInput.WriteString(fpath)
		hashInput.WriteByte(0)
		hashInput.Write(data)
		hashInput.WriteByte(0)

		// Imports must come first, and p.Imports already lists those of every file. Blank valid leading
		// import statements in the later files using the lexer, preserving newlines so positions stay exact.
		if i > 0 {
			data = blankLeadingImports(fpath, data)
		}
		srcs = append(srcs, data)
	}
	for _, fpath := range append(append([]string(nil), p.CFiles...), p.HFiles...) {
		data, err := os.ReadFile(fpath)
		if err != nil {
			return nil, err
		}
		hashInput.WriteString(fpath)
		hashInput.WriteByte(0)
		hashInput.Write(data)
		hashInput.WriteByte(0)
	}
	fs := diag.NewFileSet()
	return &packageSource{fs: fs, file: fs.AddFiles(p.Files, srcs), hash: pkg.HashBytes([]byte(hashInput.String()))}, nil
}

// blankLeadingImports replaces leading `import "..."` tokens with spaces (preserving newlines) so
// secondary package files can be concatenated without altering line/column positions or corrupting
// strings or comments that happen to contain lines starting with "import ".
func blankLeadingImports(filename string, src []byte) []byte {
	fs := diag.NewFileSet()
	f := fs.AddFile(filename, src)
	toks := lexer.Scan(f, &diag.Bag{})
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
	checked *types.CheckedFile
	drops   *borrow.DropPlan
	iface   *pkg.Interface
}

// checkPackage parses, type-checks and borrow-checks a package against the interfaces of its imports, which
// ifaces must already hold. Both `aster check` and `aster build` go through here, so they report the same errors.
func checkPackage(p *pkg.Package, src *packageSource, ifaces map[string]*pkg.Interface) (*checkedPackage, error) {
	diags := &diag.Bag{}
	toks := lexer.Scan(src.file, diags)
	astFile := parser.Parse(src.file.ID, toks, diags)
	if diags.HasErrors() {
		return nil, errors.New(diags.Format(src.fs))
	}

	imports := make(map[string]*pkg.Interface, len(p.Imports))
	var deps []*pkg.Interface
	for _, dep := range p.Imports {
		if dep == pkg.Prelude {
			imports[types.PreludeAlias] = ifaces[dep]
			if p.ImplicitPrelude {
				deps = append(deps, ifaces[dep])
				continue
			}
		}
		imports[dep[strings.LastIndex(dep, "/")+1:]] = ifaces[dep]
		deps = append(deps, ifaces[dep])
	}
	checked := types.CheckWithImports(p.ImportPath, astFile, imports, src.fs, diags)
	if diags.HasErrors() {
		return nil, errors.New(diags.Format(src.fs))
	}
	drops := borrow.Check(checked, diags)
	if diags.HasErrors() {
		return nil, errors.New(diags.Format(src.fs))
	}
	iface := types.BuildInterface(p.ImportPath, checked, src.fs)
	iface.Deps = deps
	return &checkedPackage{checked: checked, drops: drops, iface: iface}, nil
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

var undefinedName = regexp.MustCompile(`error: (?:undefined (?:identifier|function)|unknown (?:type|struct|trait|trait bound)|impl target type) "(\w+)"`)

// withSiblingHint adds a note to an error about a name that another file in the same directory declares: the
// file is part of a package, and has to be checked or built together with it.
func withSiblingHint(srcPath string, err error) error {
	if err == nil {
		return nil
	}
	missing := make(map[string]bool)
	for _, m := range undefinedName.FindAllStringSubmatch(err.Error(), -1) {
		missing[m[1]] = true
	}
	if len(missing) == 0 {
		return err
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
					return fmt.Errorf("%s\nnote: %q is declared in %s. To use the whole package, pass its directory: %s",
						strings.TrimRight(err.Error(), "\n"), name, sib, dir)
				}
			}
		}
	}
	return err
}
