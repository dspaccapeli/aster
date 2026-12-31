package types

import (
	"fmt"
	"slices"
	"strings"

	"aster-lang/internal/ast"
	"aster-lang/internal/diag"
)

// A value of a linear type must be used up on every path (D29, SPEC §4.8): something has to take it, by `sink` or by
// taking it apart, and it is never dropped for being forgotten. A struct or enum is linear if its declaration says
// @linear, and an instance of a generic one also if an argument is that the declaration takes as `@linear T`. So
// Option<Tx> is linear and Option<i32> is not. An array is if its elements are, and a sink fn if its type says so.
//
// Code that is generic over a plain T may drop a T, so no linear type can stand for it. Code that is generic over an
// `@linear T` treats every T as linear, and is compiled once for all of them, since the check needs nothing at run time.
//
// The flag follows from the declaration and the arguments alone, so it is known before any field is. That a type which
// holds something linear is linear itself is checked afterwards (validateLinear), as for @copy. Package borrow does the
// rest.

// WhyLinear says what makes t linear, as a sentence without its end.
func WhyLinear(t *Type) string {
	part := t
	for !part.LinearDecl && part.Kind != KindTypeParam && !part.isCallable() {
		inner := part.Elem
		if part.Kind != KindArray {
			i := slices.IndexFunc(part.InstArgs, func(a *Type) bool { return a.Linear })
			if i < 0 {
				break
			}
			inner = part.InstArgs[i]
		}
		part = inner
	}
	what := fmt.Sprintf("%s is @linear", part)
	if part.Kind == KindTypeParam {
		what = fmt.Sprintf("%s can be @linear", part)
	}
	if part != t {
		return fmt.Sprintf("%s can hold %s, and %s", t, part, what)
	}
	return what
}

// HowToConsume says what uses up a t: "call commit() or rollback()", with the methods that the code of package pkgPath can
// call. It completes a sentence.
func HowToConsume(t *Type, pkgPath string) string {
	const most = 4
	switch t.Kind {
	case KindFnOwned:
		return "call it or pass it on"
	case KindArray:
		return "take it apart with `let [...] = sink`, or pass it on"
	}
	var names []string
	for name, m := range t.Methods {
		if m.HasSelf() && m.Params[0].Mode == ast.ModeSink && (m.Pub || t.DeclaringPkg() == pkgPath) {
			names = append(names, name+"()")
		}
	}
	for _, tr := range t.Bounds {
		for _, m := range tr.Methods {
			if m.HasSelf() && m.Params[0].Mode == ast.ModeSink {
				names = append(names, m.Name+"()")
			}
		}
	}
	slices.Sort(names)
	if t.IsOption || t.IsResult {
		names = []string{"`match sink`"}
	}
	if len(names) > most {
		names = append(names[:most], "another method that takes it")
	}
	if n := len(names); n > 1 {
		names = []string{strings.Join(names[:n-1], ", "), names[n-1]}
	}
	if len(names) > 0 {
		verb := "call "
		if t.IsOption || t.IsResult {
			verb = "use "
		}
		return verb + strings.Join(names, " or ") + ", or pass it on"
	}
	if t.DeclaringPkg() == pkgPath && !t.HasDrop {
		return "take it apart, or pass it on"
	}
	return "pass it on"
}

// DeclaringPkg is the package whose source declares the struct or enum t.
func (t *Type) DeclaringPkg() string {
	if t.OriginPkg != "" {
		return t.OriginPkg
	}
	return t.PkgPath
}

// validateLinear checks the declaration d of the type t, or of the generic type whose own instance t is.
func (c *Checker) validateLinear(t *Type, d ast.Decl) {
	if t == nil || t == Invalid {
		return
	}
	for _, a := range d.Attrs {
		if a.Name != "linear" {
			continue
		}
		if len(a.Args) > 0 || a.Text != "" {
			c.diags.Add(a.Span, "@linear takes no arguments")
		}
		if hasAttr(d.Attrs, "copy") {
			c.diags.Add(a.Span, "type %q cannot be both @copy and @linear: a copy would have to be used up as well", d.Name)
		}
		if t.HasDrop {
			c.diags.Add(a.Span, "type %q cannot be @linear because it implements Drop: a value that has to be used up is never dropped", d.Name)
		}
	}
	if t.Linear {
		return
	}
	t.forEachMember(func(what, name string, span diag.Span, typ **Type) bool {
		if mt := *typ; mt != nil && mt.Linear {
			c.diags.Add(span, "type %q must be @linear too, because of its %s %q: %s, and what %s holds is dropped with it", d.Name, what, name, WhyLinear(mt), d.Name)
		}
		return true
	})
}

// rejectLinearArg reports a linear type that stands for type parameter param of what, which may drop its values.
func (c *Checker) rejectLinearArg(arg *Type, param, what string, span diag.Span) {
	c.diags.Add(span, "%s, but %s may drop its %s: only a parameter written `@linear %s` takes such a type", WhyLinear(arg), what, param, param).WithCode(diag.NotConsumed)
}

// checkUnpack checks a let that takes a struct or an array apart. All of the value is taken at once, so that nothing of it
// is left behind, and each part becomes a variable or is dropped.
func (c *Checker) checkUnpack(sid ast.StmtID, s ast.Stmt) {
	u := s.Unpack
	t := c.checkExpr(s.Expr, nil)
	value := c.file.Exprs[s.Expr]
	c.checked.StmtTypes[sid] = t
	parts := make([]*Type, len(u.Parts))
	for i := range parts {
		parts[i] = Invalid
	}
	c.checked.UnpackTypes[sid] = parts
	switch {
	case t == Invalid:
	case u.Array:
		c.unpackArray(u, t, parts)
	default:
		c.unpackStruct(u, t, parts)
	}
	switch {
	case t == Invalid:
	case s.Sink && value.Kind != ast.ExprIdent:
		c.diags.Add(value.Span, "sink takes a variable here; the let owns a value that is not one already")
	case s.Sink && t.IsCopy:
		c.diags.Add(value.Span, "%s is copied, not moved: write it without 'sink'", t).WithCode(diag.ArgumentMode)
	case !s.Sink && !t.IsCopy && value.Kind == ast.ExprIdent && c.checked.ConstExprs[s.Expr] == nil:
		c.diags.Add(value.Span, "this takes %q, which cannot be used after it: write `= sink %s`", value.Text, value.Text).WithCode(diag.ArgumentMode)
	}
	for i, part := range u.Parts {
		if part.Name == "_" && parts[i].Linear {
			c.diags.Add(part.Span, "this would drop the %s: %s; give it a name and %s", parts[i], WhyLinear(parts[i]), HowToConsume(parts[i], c.sourcePkg())).WithCode(diag.NotConsumed)
		}
		c.defineVar(part.Name, localVar{typ: parts[i], span: part.Span, checkUnused: true})
	}
}

func (c *Checker) unpackArray(u *ast.Unpack, t *Type, parts []*Type) {
	switch {
	case t.Kind != KindArray:
		c.diags.Add(u.Span, "`[...]` takes an array apart, not %s", t).WithCode(diag.TypeMismatch)
	case int64(len(parts)) != t.ArrayLen:
		c.diags.Add(u.Span, "%s has %d element(s), but %d are named here: name each, or write `_` to drop one", t, t.ArrayLen, len(parts)).WithCode(diag.TypeMismatch)
	default:
		for i := range parts {
			parts[i] = t.Elem
		}
	}
}

func (c *Checker) unpackStruct(u *ast.Unpack, t *Type, parts []*Type) {
	name := strings.Join(append(slices.Clone(u.Qualifier), u.Name), ".")
	named := t.Kind == KindStruct && (u.Name == t.BaseName || u.Name == t.Name)
	if len(u.Qualifier) > 0 {
		ip, ok := c.lookupImport(u.Qualifier[0])
		named = named && ok && ip.path == t.DeclaringPkg()
	} else {
		named = named && t.DeclaringPkg() == c.sourcePkg()
	}
	if !named {
		c.diags.Add(u.Span, "%q does not name the struct that this takes apart, which is %s", name, t).WithCode(diag.TypeMismatch)
		return
	}
	switch own := t.DeclaringPkg() == c.sourcePkg(); {
	case t.LinearDecl && !own:
		c.diags.Add(u.Span, "only package %q can take %s apart, since it is @linear: %s", t.DeclaringPkg(), t, HowToConsume(t, c.sourcePkg())).WithCode(diag.NotExported)
		return
	case t.HasDrop && !own:
		c.diags.Add(u.Span, "only package %q can take %s apart, since it implements Drop, which would not run", t.DeclaringPkg(), t).WithCode(diag.NotExported)
		return
	case t.HasDrop:
		c.requireUnsafeOp(fmt.Sprintf("taking %s apart, whose Drop then does not run,", t), u.Span)
	}
	seen := make(map[string]bool, len(parts))
	for i, part := range u.Parts {
		f, _ := t.FieldByName(part.Field)
		switch {
		case f == nil:
			c.diags.Add(part.Span, "struct %s has no field %q", t, part.Field).WithCode(diag.NoSuchMember)
			continue
		case seen[part.Field]:
			c.diags.Add(part.Span, "field %q is named twice", part.Field).WithCode(diag.DuplicateName)
		case !c.fieldVisible(t, f):
			c.diags.Add(part.Span, "field %q of struct %s is private to package %q", part.Field, t, t.DeclaringPkg()).WithCode(diag.NotExported)
		}
		seen[part.Field] = true
		parts[i] = f.Type
	}
	var missing []string
	private := false
	for i := range t.Fields {
		if f := &t.Fields[i]; !seen[f.Name] {
			missing = append(missing, fmt.Sprintf("%q", f.Name))
			private = private || !c.fieldVisible(t, f)
		}
	}
	switch {
	case private:
		c.diags.Add(u.Span, "%s cannot be taken apart here: it has private fields", t).WithCode(diag.NotExported)
	case len(missing) > 0:
		c.diags.Add(u.Span, "this does not say what becomes of %s of %s: name each field, or write `field: _` to drop it", strings.Join(missing, ", "), t).WithCode(diag.MissingField)
	}
}
