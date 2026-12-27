package tests

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// TestStdReadmeCoversAllPackages verifies that every std/* package directory is documented in std/README.md
// and that std/README.md does not document removed std/* packages.
func TestStdReadmeCoversAllPackages(t *testing.T) {
	entries, err := os.ReadDir("../std")
	if err != nil {
		t.Fatalf("read std/: %v", err)
	}
	readmeBytes, err := os.ReadFile("../std/README.md")
	if err != nil {
		t.Fatalf("read std/README.md: %v", err)
	}
	readme := string(readmeBytes)

	headingRe := regexp.MustCompile("(?m)^## `std/([a-z0-9_]+)`\\s*$")
	documented := make(map[string]bool)
	for _, m := range headingRe.FindAllStringSubmatch(readme, -1) {
		documented[m[1]] = true
	}

	dirs := make(map[string]bool)
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		name := e.Name()
		dirs[name] = true
		if !documented[name] {
			t.Errorf("std/%s is missing a '## `std/%s`' section in std/README.md", name, name)
		}
	}

	for name := range documented {
		if !dirs[name] {
			t.Errorf("std/README.md documents std/%s, but directory std/%s does not exist", name, name)
		}
	}
}

// TestCLIHelpCoversAllSubcommands verifies that every user-facing subcommand dispatched in cmd/aster/main.go
// (excluding internal hidden ones like "trace" and flag/help/version aliases) appears in `aster --help` output.
func TestCLIHelpCoversAllSubcommands(t *testing.T) {
	fset := token.NewFileSet()
	mainPath := filepath.Join("..", "cmd", "aster", "main.go")
	f, err := parser.ParseFile(fset, mainPath, nil, 0)
	if err != nil {
		t.Fatalf("parse %s: %v", mainPath, err)
	}

	// Internal hidden commands and help/version aliases that are intentionally not listed as separate subcommands.
	skip := map[string]bool{
		"-h":        true,
		"--help":    true,
		"help":      true,
		"-v":        true,
		"--version": true,
		"version":   true,
		"trace":     true,
	}

	var subcommands []string
	for _, decl := range f.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Name.Name != "run" || fn.Body == nil {
			continue
		}
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			sw, ok := n.(*ast.SwitchStmt)
			if !ok {
				return true
			}
			ident, ok := sw.Tag.(*ast.Ident)
			if !ok || ident.Name != "cmd" {
				return true
			}
			for _, stmt := range sw.Body.List {
				cc, ok := stmt.(*ast.CaseClause)
				if !ok {
					continue
				}
				for _, expr := range cc.List {
					lit, ok := expr.(*ast.BasicLit)
					if !ok || lit.Kind != token.STRING {
						continue
					}
					val, err := strconv.Unquote(lit.Value)
					if err != nil || skip[val] {
						continue
					}
					subcommands = append(subcommands, val)
				}
			}
			return false
		})
	}

	if len(subcommands) == 0 {
		t.Fatalf("found no subcommands in switch cmd in %s", mainPath)
	}

	cmd := exec.Command("go", "run", "../cmd/aster", "--help")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go run ../cmd/aster --help failed: %v\n%s", err, out)
	}
	help := string(out)

	for _, sub := range subcommands {
		re := regexp.MustCompile(`(?m)^\s+aster\s+` + regexp.QuoteMeta(sub) + `\b`)
		if !re.MatchString(help) {
			t.Errorf("subcommand %q in cmd/aster/main.go is missing from `aster --help` output:\n%s", sub, help)
		}
	}
}
