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
}

func extractPath(checked *types.CheckedFile, eid ast.ExprID, mode ast.ParamMode) accessPath {
	e := checked.File.Exprs[eid]
	if checked.ConstExprs[eid] != nil || checked.NamedCallables[eid] != nil || checked.CFnPointers[eid] != nil || checked.UnitValues[eid] {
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
		if checked.File.Exprs[e.RHS].Kind == ast.ExprRange && checked.ExprTypes[e.LHS] == types.Str {
			return accessPath{mode: mode, span: e.Span} // a part of a text is a new value
		}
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
		// What a named accessor or array.as_slice() gives is part of what it was called on.
		if sig := checked.MethodCalls[eid]; sig != nil && sig.View {
			p := extractPath(checked, checked.File.Exprs[e.LHS].LHS, mode)
			p.truncated = true
			p.span = e.Span
			return p
		}
		if checked.BuiltinMethods[eid] == "array.as_slice" {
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
	n := min(len(a.fields), len(b.fields))
	for i := 0; i < n; i++ {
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

// checkCallExclusivity reports the arguments of a call that change or move something that another one also uses. It
// returns whether there are none.
func checkCallExclusivity(diags *diag.Bag, paths []accessPath) bool {
	exclusive := true
	for i := 0; i < len(paths); i++ {
		for j := i + 1; j < len(paths); j++ {
			a, b := paths[i], paths[j]
			if a.mode == ast.ModeLet && b.mode == ast.ModeLet {
				continue
			}
			if pathsOverlap(a, b) {
				exclusive = false
				switch {
				case b.captured && a.captured:
					diags.Add(b.span, "aliasing violation: two closure arguments capture %q as %s and %s in the same call", b.root, modeWord(b.mode), modeWord(a.mode)).WithCode(diag.Aliasing).
						Label(a.span, "first closure captures %q as %s here", a.root, modeWord(a.mode))
				case b.captured:
					diags.Add(b.span, "aliasing violation: this closure captures %q as %s while it is already passed as %s in the same call", b.root, modeWord(b.mode), modeWord(a.mode)).WithCode(diag.Aliasing).
						Label(a.span, "first passed as %s here", modeWord(a.mode))
				case a.captured:
					diags.Add(b.span, "aliasing violation: cannot pass %q as %s while a closure argument already captures it as %s in the same call", b.root, modeWord(b.mode), modeWord(a.mode)).WithCode(diag.Aliasing).
						Label(a.span, "closure captures %q as %s here", a.root, modeWord(a.mode))
				default:
					diags.Add(b.span, "aliasing violation: cannot pass %q as %s while it is already passed as %s in the same call", b.root, modeWord(b.mode), modeWord(a.mode)).WithCode(diag.Aliasing).
						Label(a.span, "first passed as %s here", modeWord(a.mode))
				}
			}
		}
	}
	return exclusive
}
