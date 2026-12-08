package borrow

import (
	"aster-lang/internal/ast"
	"aster-lang/internal/diag"
)

// accessPath represents a root variable and a chain of struct field projections (e.g. s.a.b).
type accessPath struct {
	root   string
	fields []string
	mode   ast.ParamMode
	span   diag.Span
}

func extractPath(file *ast.File, eid ast.ExprID, mode ast.ParamMode) accessPath {
	e := file.Exprs[eid]
	switch e.Kind {
	case ast.ExprIdent:
		return accessPath{root: e.Text, mode: mode, span: e.Span}
	case ast.ExprField:
		p := extractPath(file, e.LHS, mode)
		if p.root != "" {
			p.fields = append(p.fields, e.Text)
			p.span = e.Span
		}
		return p
	case ast.ExprIndex:
		// Dynamic index aliases the entire base container/slice.
		p := extractPath(file, e.LHS, mode)
		p.span = e.Span
		return p
	default:
		return accessPath{mode: mode, span: e.Span}
	}
}

func pathsOverlap(a, b accessPath) bool {
	if a.root == "" || b.root == "" || a.root != b.root {
		return false
	}
	minLen := len(a.fields)
	if len(b.fields) < minLen {
		minLen = len(b.fields)
	}
	for i := 0; i < minLen; i++ {
		if a.fields[i] != b.fields[i] {
			return false
		}
	}
	return true
}

func checkCallExclusivity(diags *diag.Bag, paths []accessPath) {
	for i := 0; i < len(paths); i++ {
		for j := i + 1; j < len(paths); j++ {
			a, b := paths[i], paths[j]
			if a.mode == ast.ModeLet && b.mode == ast.ModeLet {
				continue
			}
			if pathsOverlap(a, b) {
				diags.Add(b.span, "aliasing violation: cannot pass %q as %s while it is already passed as %s in the same call", b.root, b.mode, a.mode)
			}
		}
	}
}
