// Package query answers `aster query`: which declarations have a name, where one is used, what a package exports, and which
// restricted capabilities a function may use. How the answers are printed is up to the command.
package query

import (
	"cmp"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"aster-lang/internal/ast"
	"aster-lang/internal/diag"
	"aster-lang/internal/driver"
	"aster-lang/internal/semantic"
)

// Kind says what a Symbol is.
type Kind string

const (
	Function Kind = "function"
	Method   Kind = "method"
	Struct   Kind = "struct"
	Enum     Kind = "enum"
	Trait    Kind = "trait"
	Const    Kind = "const"
	Field    Kind = "field"
	Variant  Kind = "variant"
)

// Symbol is a declaration that can be named from outside of functions.
type Symbol struct {
	// Name is the package, the type or trait for a member, and the name, as in std/vec.Vec.push. It has the trait too, as in
	// app.Point.Area.of, if the type has several methods of that name. A method that is called like a field ends in ().
	Name      string
	Kind      Kind
	Package   string
	Pub       bool   // other packages can use it, if they can use what it belongs to
	Trait     string // the trait whose impl a method is in, as in app.Area
	Signature string
	At        diag.Range // its name

	pkg       *driver.WorkspacePackage
	decl      ast.DeclID // of functions and methods, or else NoDecl
	span      diag.Span
	base      string // its name alone
	short     string // Name before disambiguation
	long      string // Name with the trait, or "" if there is none
	qualified string // spelling with receiver and trait import aliases
	exported  bool
	inTest    bool
}

// Index has the symbols of a workspace.
type Index struct {
	ws      *driver.Workspace
	pkgs    []*driver.WorkspacePackage
	symbols []*Symbol
	parsed  semantic.ASTCache
}

// Failure is why a query has no answer. For a name that several symbols have, Candidates are those.
type Failure struct {
	Code       diag.Code
	Text       string
	Candidates []*Symbol
}

func (f *Failure) Error() string { return f.Text }

// Unchecked says what the answer to a query may lack, since packages that matter for it have errors.
type Unchecked struct {
	Errors   []diag.Message
	Packages []string // the packages that were not checked, since one that they import has errors
}

func (u *Unchecked) add(p *driver.WorkspacePackage) {
	if p.Blocked != nil {
		if !slices.Contains(u.Packages, p.Name) {
			u.Packages = append(u.Packages, p.Name)
		}
		p = p.Blocked
	}
	for _, m := range p.Errors {
		if !slices.ContainsFunc(u.Errors, func(have diag.Message) bool { return have.Rendered == m.Rendered }) {
			u.Errors = append(u.Errors, m)
		}
	}
	diag.SortMessages(u.Errors)
	slices.Sort(u.Packages)
}

// New indexes a workspace.
func New(ws *driver.Workspace) *Index {
	ix := &Index{ws: ws, parsed: make(semantic.ASTCache)}
	ix.reindex()
	return ix
}

func (ix *Index) reindex() {
	ix.pkgs, ix.symbols = ix.ws.Packages(), nil
	for _, p := range ix.pkgs {
		ix.symbols = append(ix.symbols, declared(p)...)
	}
	count := make(map[string]int)
	for _, s := range ix.symbols {
		count[s.short]++
		if s.Trait != "" && s.pkg.Analysis.Checked != nil {
			if sig := s.pkg.Analysis.Checked.DeclSigs[s.decl]; sig != nil && sig.TraitPkg != "" {
				if from := ix.ws.Imported(s.pkg, sig.TraitPkg); from != nil {
					s.Trait = from.Name + "." + sig.TraitName
				}
			}
		}
	}
	longCount := make(map[string]int)
	for _, s := range ix.symbols {
		if count[s.short] > 1 && s.long != "" {
			s.Name = s.long
		}
		longCount[s.Name]++
	}
	for _, s := range ix.symbols {
		if longCount[s.Name] > 1 && s.Kind == Method {
			if s.qualified != "" && s.qualified != s.Name {
				s.Name = s.qualified
			} else {
				s.Name += "()"
			}
		}
	}
	slices.SortStableFunc(ix.symbols, func(a, b *Symbol) int { return cmp.Or(strings.Compare(a.Name, b.Name), compareRanges(a.At, b.At)) })
}

func compareRanges(a, b diag.Range) int {
	return cmp.Or(strings.Compare(a.File, b.File), a.Start.Line-b.Start.Line, a.Start.Column-b.Start.Column)
}

// load makes sure that the package path of std or a dependency is there, also if nothing imports it.
func (ix *Index) load(path string) {
	if !strings.HasPrefix(path, "std/") && !strings.HasPrefix(path, "@") || slices.ContainsFunc(ix.pkgs, func(p *driver.WorkspacePackage) bool { return p.Name == path }) {
		return
	}
	if ix.ws.Import(path) == nil { // or else the name is not found
		ix.reindex()
	}
}

// ends reports whether name is query, or ends with it after a dot or a slash.
func ends(name, query string) bool {
	rest, ok := strings.CutSuffix(name, query)
	return ok && query != "" && (rest == "" || strings.HasSuffix(rest, ".") || strings.HasSuffix(rest, "/"))
}

// Symbols returns the symbols called name, which can be as short as `push` or as long as `std/vec.Vec.push`. With () at its end
// it is only for functions and methods. Those with exactly this name go before those that only end with it, and those before
// the ones that do so with their trait.
func (ix *Index) Symbols(name string) ([]*Symbol, Unchecked) {
	var u Unchecked
	found := ix.find(name, func(*Symbol) bool { return true })
	for _, p := range ix.pkgs {
		u.add(p)
	}
	return found, u
}

// find is Symbols for those that want accepts.
func (ix *Index) find(name string, want func(*Symbol) bool) []*Symbol {
	slash := strings.LastIndex(name, "/")
	if dot := strings.Index(name[slash+1:], "."); slash >= 0 && dot >= 0 {
		ix.load(name[:slash+1+dot])
	}
	bare, called := strings.CutSuffix(name, "()")
	var ranks [4][]*Symbol
	for _, s := range ix.symbols {
		if called && !isFunction(s) || !want(s) {
			continue
		}
		have := strings.TrimSuffix(s.Name, "()")
		switch {
		case s.Name == name:
			ranks[0] = append(ranks[0], s)
		case have == bare || s.short == bare || s.long == bare && bare != "":
			ranks[1] = append(ranks[1], s)
		case ends(have, bare) || ends(s.short, bare):
			ranks[2] = append(ranks[2], s)
		case ends(s.long, bare):
			ranks[3] = append(ranks[3], s)
		}
	}
	for _, r := range ranks {
		if r != nil {
			return r
		}
	}
	return nil
}

func isFunction(s *Symbol) bool { return s.Kind == Function || s.Kind == Method }

// In returns the symbols that a package declares.
func (ix *Index) In(p *driver.WorkspacePackage) []*Symbol {
	var in []*Symbol
	for _, s := range ix.symbols {
		if s.pkg == p {
			in = append(in, s)
		}
	}
	return in
}

// one returns the only symbol called name among those that want accepts, which is all of them or only functions.
func (ix *Index) one(name string, want func(*Symbol) bool) (*Symbol, error) {
	found := ix.find(name, want)
	switch {
	case len(found) == 1:
		return found[0], nil
	case len(found) > 1:
		return nil, &Failure{Code: diag.AmbiguousName, Text: fmt.Sprintf("%d declarations are called %q: use the full name of one", len(found), name), Candidates: found}
	}
	if all := ix.find(name, func(*Symbol) bool { return true }); len(all) > 0 {
		return nil, &Failure{Code: diag.UndefinedName, Text: fmt.Sprintf("%s is not a function, but this: %s", all[0].Name, all[0].Signature)}
	}
	return nil, NotFound(name)
}

// NotFound is the Failure for a name that no symbol has.
func NotFound(name string) *Failure {
	return &Failure{Code: diag.UndefinedName, Text: fmt.Sprintf("no declaration is called %q", name)}
}

// References returns the symbol called name, and where the packages of the target use it.
func (ix *Index) References(name string) (*Symbol, []Use, Unchecked, error) {
	sym, err := ix.one(name, func(*Symbol) bool { return true })
	if err != nil {
		_, u := ix.Symbols(name)
		return nil, nil, u, err
	}
	var u Unchecked
	var uses []Use
	def := semantic.Location{Files: sym.pkg.Analysis.FileSet, Span: sym.span}
	for _, p := range ix.pkgs {
		res := p.Analysis
		if !p.Target || !mentions(p, sym.base) {
			continue
		}
		u.add(p)
		if res.Checked == nil {
			continue
		}
		r := semantic.NewResolver(res, func(path string) (*diag.FileSet, *ast.File) { return ix.parsed.Parse(path, nil) })
		spans, _ := r.References(def, sym.base)
		for _, sp := range spans {
			uses = append(uses, Use{At: res.FileSet.Range(sp), Line: strings.TrimSpace(res.FileSet.LineText(sp))})
		}
	}
	slices.SortFunc(uses, func(a, b Use) int { return compareRanges(a.At, b.At) })
	return sym, uses, u, nil
}

// Use is a place where a symbol is used.
type Use struct {
	At   diag.Range
	Line string // the line of source it is on
}

// mentions reports whether a package has name in its text, without which it cannot refer to it.
func mentions(p *driver.WorkspacePackage, name string) bool {
	if name == semantic.IndexAccessor {
		return true
	}
	f := p.Analysis.FileSet.File(p.Analysis.AST.FileID)
	return f != nil && strings.Contains(string(f.Src), name)
}

// Exports returns the name of the package that path means and what other packages can use of it, in the order of the source.
// path is an import path, the end of one, or a directory that starts with a dot or slash.
func (ix *Index) Exports(path string) (string, []*Symbol, Unchecked, error) {
	ix.load(path)
	var exact, dirs, found []*driver.WorkspacePackage
	for _, p := range ix.pkgs {
		switch {
		case p.Name == path:
			exact = append(exact, p)
		case isPath(path) && sameDir(p.Dir, path):
			dirs = append(dirs, p)
		case ends(p.Name, path):
			found = append(found, p)
		}
	}
	if exact != nil {
		found = exact
	} else if dirs != nil {
		found = dirs
		if slices.ContainsFunc(dirs, func(p *driver.WorkspacePackage) bool { return p.Target }) {
			found = slices.DeleteFunc(dirs, func(p *driver.WorkspacePackage) bool { return !p.Target })
		}
	}
	if len(found) == 0 {
		return "", nil, Unchecked{}, &Failure{Code: diag.Import, Text: fmt.Sprintf("no package is called %q", path)}
	}
	if len(found) > 1 {
		var names []string
		for _, p := range found {
			names = append(names, fmt.Sprintf("%s (%s)", p.Name, p.Dir))
		}
		return "", nil, Unchecked{}, &Failure{Code: diag.AmbiguousName, Text: fmt.Sprintf("several packages are called %q: %s", path, strings.Join(names, ", "))}
	}
	p := found[0]
	var u Unchecked
	u.add(p)
	var exported []*Symbol
	for _, s := range ix.In(p) {
		if s.exported && !s.inTest {
			exported = append(exported, s)
		}
	}
	slices.SortStableFunc(exported, func(a, b *Symbol) int { return compareRanges(a.At, b.At) })
	return p.Name, exported, u, nil
}

func isPath(s string) bool { return strings.HasPrefix(s, ".") || filepath.IsAbs(s) }

func sameDir(a, b string) bool {
	x, err := os.Stat(a)
	if err != nil {
		return false
	}
	y, err := os.Stat(b)
	return err == nil && os.SameFile(x, y)
}
