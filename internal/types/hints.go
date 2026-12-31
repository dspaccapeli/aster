package types

import (
	"fmt"

	"aster-lang/internal/ast"
	"aster-lang/internal/diag"
)

// stdTypes are types of the standard library by the names that they are looked for under: their own, without the
// package, or that of the same type in Rust.
var stdTypes = map[string]struct{ alias, path, written string }{
	"Vec":     {"vec", "std/vec", "vec.Vec<T>"},
	"Map":     {"map", "std/map", "map.Map<K, V>"},
	"HashMap": {"map", "std/map", "map.Map<K, V>"},
	"Builder": {"core", "std/core", "core.Builder"},
	"Mutex":   {"sync", "std/sync", "sync.Mutex<T>"},
	"Shared":  {"sync", "std/sync", "sync.Shared<T>"},
	"Arc":     {"sync", "std/sync", "sync.Shared<T>"},
}

// typeHint says, for the end of an error about the undefined name, which type was probably meant.
func (c *Checker) typeHint(name string) string {
	if name == "String" || name == "string" {
		return "; did you mean str, or core.Builder to put text together?" + c.importHint("core", "std/core")
	}
	t, ok := stdTypes[name]
	if !ok {
		return ""
	}
	return fmt.Sprintf("; did you mean %s?", t.written) + c.importHint(t.alias, t.path)
}

// valueHint says, for the end of an error about the undefined name of a value or function, what was probably meant.
func (c *Checker) valueHint(name string) string {
	switch name {
	case "Some":
		return "; did you mean Option.Some(...)?"
	case "None":
		return "; did you mean Option.None?"
	case "Ok", "Err":
		return fmt.Sprintf("; did you mean Result.%s(...)?", name)
	}
	return c.typeHint(name)
}

// importHint says to import the package at path, unless the file already does.
func (c *Checker) importHint(alias, path string) string {
	// Not lookupImport, which would count the import as used.
	if ip := c.imported[alias]; ip != nil && ip.path == path {
		return ""
	}
	return fmt.Sprintf(" Add: import %q", path)
}

// missingReturn reports that body, of the function or closure at span that the format describes, can reach its end
// without returning. In Rust the last expression of a block is its value, so the error points out such expressions.
func (c *Checker) missingReturn(span diag.Span, body ast.StmtID, format string, args ...any) {
	d := c.diags.Add(span, "%s, but it can reach its end without returning: add a `return` or `panic`", fmt.Sprintf(format, args...)).WithCode(diag.MissingReturn)
	c.labelLastExprs(d, body)
}

// labelLastExprs labels the expressions with a value that sid can end with.
func (c *Checker) labelLastExprs(d *diag.Diag, sid ast.StmtID) {
	if sid == ast.NoStmt || c.checked.Diverges(sid) {
		return
	}
	s := c.file.Stmts[sid]
	switch s.Kind {
	case ast.StmtExpr:
		if c.checked.ExprTypes[s.Expr] != Unit {
			d.Label(s.Span, "a block has no value of its own: if this is the result, write `return` before it")
		}
	case ast.StmtBlock:
		if len(s.Stmts) > 0 {
			c.labelLastExprs(d, s.Stmts[len(s.Stmts)-1])
		}
	case ast.StmtIf:
		if s.ElseBody != ast.NoStmt {
			c.labelLastExprs(d, s.Body)
			c.labelLastExprs(d, s.ElseBody)
		}
	case ast.StmtMatch:
		for _, arm := range s.Arms {
			c.labelLastExprs(d, arm.Body)
		}
	}
}

// plainType resolves the name of a type that takes no arguments, or returns nil.
func (c *Checker) plainType(name string) *Type {
	if name == "Self" {
		if c.curSelf != nil {
			return c.curSelf
		}
		return SelfType
	}
	if tp, ok := c.typeParams[name]; ok {
		return tp
	}
	if t := LookupPrimitive(name); t != nil {
		return t
	}
	t, _ := c.lookupNamedType(name)
	return t
}
