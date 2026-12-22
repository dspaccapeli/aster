package borrow

import (
	"aster-lang/internal/ast"
	"aster-lang/internal/diag"
	"aster-lang/internal/types"
)

// accessPath represents a root variable and a chain of struct field projections (e.g. s.a.b).
type accessPath struct {
	root   string
	fields []string
	mode   ast.ParamMode
	span   diag.Span
	// truncated is set once extraction passes through an index, `?`, or borrow view: trailing
	// fields belong to the element/payload, not to the container, so they must not narrow root.
	truncated bool
	// captured is set when the access comes from a closure argument capturing the variable rather
	// than from an argument that names it, so diagnostics can say so.
	captured bool
	// thread is set when the access lends a borrow fn to something that may run it on another thread.
	thread bool
}

func extractPath(checked *types.CheckedFile, eid ast.ExprID, mode ast.ParamMode) accessPath {
	e := checked.File.Exprs[eid]
	if checked.ConstExprs[eid] != nil {
		return accessPath{mode: mode, span: e.Span} // a value with no storage to share
	}
	switch e.Kind {
	case ast.ExprIdent:
		return accessPath{root: e.Text, mode: mode, span: e.Span}
	case ast.ExprField:
		p := extractPath(checked, e.LHS, mode)
		if p.root != "" {
			if !p.truncated {
				p.fields = append(p.fields, e.Text)
			}
			p.span = e.Span
		}
		return p
	case ast.ExprIndex:
		// Dynamic index aliases the entire base container/slice.
		p := extractPath(checked, e.LHS, mode)
		p.truncated = true
		p.span = e.Span
		return p
	case ast.ExprTry:
		// The payload of `o?` is part of o.
		p := extractPath(checked, e.LHS, mode)
		p.truncated = true
		p.span = e.Span
		return p
	case ast.ExprCall:
		// A view is part of what it was taken from.
		if sig := checked.MethodCalls[eid]; sig != nil && sig.View {
			p := extractPath(checked, checked.File.Exprs[e.LHS].LHS, mode)
			p.truncated = true
			p.span = e.Span
			return p
		}
	}
	return accessPath{mode: mode, span: e.Span}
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

// modeWord names how an argument is passed in a diagnostic: the default read-only borrow has no keyword.
func modeWord(m ast.ParamMode) string {
	if m == ast.ModeLet {
		return "read-only"
	}
	return m.String()
}

func checkCallExclusivity(diags *diag.Bag, paths []accessPath) {
	for i := 0; i < len(paths); i++ {
		for j := i + 1; j < len(paths); j++ {
			a, b := paths[i], paths[j]
			if a.mode == ast.ModeLet && b.mode == ast.ModeLet {
				continue
			}
			if pathsOverlap(a, b) {
				switch {
				case a.thread || b.thread:
					diags.Add(b.span, "%q may run on two threads at once here, but a borrow fn may change what it captured: take an owned fn, which only reads its captures, or use it once", b.root)
				case b.captured && a.captured:
					diags.Add(b.span, "aliasing violation: two closure arguments capture %q as %s and %s in the same call", b.root, modeWord(b.mode), modeWord(a.mode))
				case b.captured:
					diags.Add(b.span, "aliasing violation: this closure captures %q as %s while it is already passed as %s in the same call", b.root, modeWord(b.mode), modeWord(a.mode))
				case a.captured:
					diags.Add(b.span, "aliasing violation: cannot pass %q as %s while a closure argument already captures it as %s in the same call", b.root, modeWord(b.mode), modeWord(a.mode))
				default:
					diags.Add(b.span, "aliasing violation: cannot pass %q as %s while it is already passed as %s in the same call", b.root, modeWord(b.mode), modeWord(a.mode))
				}
			}
		}
	}
}
