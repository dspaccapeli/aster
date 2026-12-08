package pkg

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"aster-lang/internal/diag"
	"aster-lang/internal/lexer"
)

// Package represents a directory of .aster source files forming one compilation unit.
type Package struct {
	ImportPath string
	Dir        string
	Files      []string
	Imports    []string
}

// Discover walks the package dependency graph starting at entryPkg, rejects import cycles,
// and returns all reachable packages in topological order (dependencies before dependents).
func Discover(rootDir, stdDir, entryPkg string) ([]*Package, error) {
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

		dir, err := resolveDir(impPath)
		if err != nil {
			return err
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			return fmt.Errorf("read package dir %s: %w", dir, err)
		}
		var files []string
		for _, e := range entries {
			if !e.IsDir() && strings.HasSuffix(e.Name(), ".aster") {
				files = append(files, filepath.Join(dir, e.Name()))
			}
		}
		sort.Strings(files)
		if len(files) == 0 {
			return fmt.Errorf("package %q in %s has no .aster files", impPath, dir)
		}

		impSet := make(map[string]bool)
		var imports []string
		for _, fpath := range files {
			src, err := os.ReadFile(fpath)
			if err != nil {
				return err
			}
			for _, imp := range scanImports(fpath, src) {
				if !impSet[imp] {
					impSet[imp] = true
					imports = append(imports, imp)
				}
			}
		}
		sort.Strings(imports)

		p := &Package{
			ImportPath: impPath,
			Dir:        dir,
			Files:      files,
			Imports:    imports,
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

// scanImports extracts leading `import "..."` strings from a source file using the lexer.
func scanImports(filename string, src []byte) []string {
	fs := diag.NewFileSet()
	diags := &diag.Bag{}
	f := fs.AddFile(filename, src)
	toks := lexer.Scan(f, diags)

	var imps []string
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
			imps = append(imps, toks[i+1].Text)
			i += 2
		} else {
			break
		}
	}
	return imps
}
