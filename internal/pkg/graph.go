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
	HFiles     []string // companion .h files hashed into this package's cache key
	Imports    []string // what it imports, the prelude included
	// ImplicitPrelude says that the prelude is among Imports only because every package depends on it: the source
	// does not import it, so it has no alias there.
	ImplicitPrelude bool
}

// Prelude is the package whose Option and Result every package sees without importing it.
const Prelude = "std/core"

// Discover walks the package dependency graph starting at entryPkg, rejects import cycles,
// and returns all reachable packages in topological order (dependencies before dependents).
func Discover(rootDir, stdDir, entryPkg string) ([]*Package, error) {
	return discover(rootDir, stdDir, entryPkg, "")
}

// DiscoverFile is Discover for an entry package that consists of a single file.
func DiscoverFile(rootDir, stdDir, entryPkg, entryFile string) ([]*Package, error) {
	return discover(rootDir, stdDir, entryPkg, entryFile)
}

func discover(rootDir, stdDir, entryPkg, entryFile string) ([]*Package, error) {
	pkgs := make(map[string]*Package)
	state := make(map[string]int) // 0=unvisited, 1=visiting, 2=visited
	var stack []string
	var order []*Package

	resolveDir := func(impPath string) (string, error) {
		if strings.HasPrefix(impPath, "std/") && stdDir != "" {
			sub := strings.TrimPrefix(impPath, "std/")
			cand := filepath.Join(stdDir, filepath.FromSlash(sub))
			if info, err := os.Stat(cand); err == nil && info.IsDir() {
				return cand, nil
			}
		}
		cand := filepath.Join(rootDir, filepath.FromSlash(impPath))
		info, err := os.Stat(cand)
		if err != nil || !info.IsDir() {
			return "", fmt.Errorf("package %q not found (looked in %s)", impPath, cand)
		}
		return cand, nil
	}

	var visit func(impPath string) error
	visit = func(impPath string) error {
		switch state[impPath] {
		case 2:
			return nil
		case 1:
			// Build readable cycle path.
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

		var dir string
		var files []string
		var cFiles []string
		var hFiles []string
		if impPath == entryPkg && entryFile != "" {
			dir, files = filepath.Dir(entryFile), []string{entryFile}
		} else {
			var err error
			if dir, err = resolveDir(impPath); err != nil {
				return err
			}
			entries, err := os.ReadDir(dir)
			if err != nil {
				return fmt.Errorf("read package dir %s: %w", dir, err)
			}
			for _, e := range entries {
				if e.IsDir() {
					continue
				}
				name := e.Name()
				switch {
				case strings.HasSuffix(name, ".aster"):
					files = append(files, filepath.Join(dir, name))
				case strings.HasSuffix(name, ".c"):
					cFiles = append(cFiles, filepath.Join(dir, name))
				case strings.HasSuffix(name, ".h"):
					hFiles = append(hFiles, filepath.Join(dir, name))
				}
			}
			sort.Strings(files)
			sort.Strings(cFiles)
			sort.Strings(hFiles)
			if len(files) == 0 {
				return fmt.Errorf("package %q in %s has no .aster files", impPath, dir)
			}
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
					if _, err := resolveDir(imp); err != nil && state[imp] == 0 && imp != entryPkg {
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
			Dir:             dir,
			Files:           files,
			CFiles:          cFiles,
			HFiles:          hFiles,
			Imports:         imports,
			ImplicitPrelude: implicit,
		}
		pkgs[impPath] = p
		state[impPath] = 1
		stack = append(stack, impPath)

		for _, dep := range imports {
			if err := visit(dep); err != nil {
				return err
			}
		}

		stack = stack[:len(stack)-1]
		state[impPath] = 2
		order = append(order, p)
		return nil
	}

	if err := visit(entryPkg); err != nil {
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
	diags := &diag.Bag{}
	f := fs.AddFile(filename, src)
	toks := lexer.Scan(f, diags)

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
