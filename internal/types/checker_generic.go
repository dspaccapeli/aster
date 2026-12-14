package types

import (
	"strings"

	"aster-lang/internal/ast"
	"aster-lang/internal/diag"
)

// Generic structs are templates that are instantiated by monomorphization: `Vec<i32>` is an ordinary
// struct type whose fields have the type arguments substituted, and each `impl<T> Vec<T>` block is
// cloned and checked once per instance with `T` bound to the argument, so an instance is
// indistinguishable from a hand-written struct for ownership, drops and code generation.
// Template bodies are only checked where they are instantiated, so they are checked like C++
// templates: a body that calls a method on `T` fails for a type argument that lacks it.

// Template is a generic struct declaration together with its impl blocks.
type Template struct {
	Name   string
	Src    *ast.File // the file holding Decl and Impls (another package's file for an imported template)
	Decl   ast.DeclID
	Params []ast.TypeParam
	Impls  []ast.DeclID
	Pub    bool
	Copy   bool

	src     *ast.File
	impls   []ast.DeclID
	pkgPath string
}

func (c *Checker) registerTemplate(did ast.DeclID, d ast.Decl) {
	if _, dup := c.templates[d.Name]; dup {
		c.diags.Add(d.Span, "duplicate type %q", d.Name)
		return
	}
	if _, dup := c.checked.NamedTypes[d.Name]; dup {
		c.diags.Add(d.Span, "duplicate type %q", d.Name)
		return
	}
	if len(d.Attrs) > 0 && !hasAttr(d.Attrs, "copy") {
		c.diags.Add(d.Span, "attributes other than @copy are not supported on generic structs yet")
	}
	seen := map[string]bool{}
	for _, tp := range d.TypeParams {
		if seen[tp.Name] {
			c.diags.Add(tp.Span, "duplicate type parameter %q", tp.Name)
		}
		seen[tp.Name] = true
	}
	c.templates[d.Name] = &Template{
		Name: d.Name, Src: c.file, Decl: did, Params: d.TypeParams, Pub: d.Pub, Copy: hasAttr(d.Attrs, "copy"),
		src: c.file, pkgPath: c.pkgPath,
	}
}

// instantiate returns the struct type for tm applied to args, creating it on first use.
func (c *Checker) instantiate(tm *Template, args []*Type, span diag.Span) *Type {
	if len(args) != len(tm.Params) {
		c.diags.Add(span, "generic struct %s expects %d type argument(s), got %d", tm.Name, len(tm.Params), len(args))
		return Invalid
	}
	names := make([]string, len(args))
	for i, a := range args {
		if ContainsTypeParam(a) {
			c.diags.Add(span, "generic struct %s cannot be instantiated with %s, a type parameter of a generic function, yet", tm.Name, a)
			return Invalid
		}
		if a.Kind == KindClosure {
			c.diags.Add(span, "a closure type cannot be a type argument")
			return Invalid
		}
		if c.noSlice(a, span, "be a type argument") == Invalid {
			return Invalid
		}
		names[i] = a.String()
	}
	key := tm.Name + "<" + strings.Join(names, ", ") + ">"
	if t, ok := c.checked.NamedTypes[key]; ok {
		return t
	}
	if len(key) > maxInstanceName {
		c.diags.Add(span, "generic struct %s keeps mentioning larger instances of itself", tm.Name)
		return Invalid
	}
	inst := &Type{
		Kind:      KindStruct,
		PkgPath:   c.pkgPath,
		OriginPkg: tm.pkgPath,
		Pub:       tm.Pub,
		Name:      key,
		BaseName:  tm.Name,
		InstArgs:  args,
		IsCopy:    tm.Copy,
		Methods:   make(map[string]*FnSig),
	}
	c.checked.NamedTypes[key] = inst
	c.checked.TypeOrder = append(c.checked.TypeOrder, inst)

	bindings := make(map[string]*Type, len(args))
	for i, tp := range tm.Params {
		bindings[tp.Name] = args[i]
	}

	// Fields: clone the declaration into this file and resolve it with the parameters bound.
	cl := &ast.Cloner{Src: tm.src, Dst: c.file}
	declCopy := c.file.Decls[cl.Decl(tm.Decl)]
	savedTP, savedAllow := c.typeParams, c.allowClosureType
	c.typeParams, c.allowClosureType = bindings, false
	seen := map[string]bool{}
	for _, f := range declCopy.Fields {
		if seen[f.Name] {
			c.diags.Add(f.Span, "duplicate field %q in struct %q", f.Name, tm.Name)
			continue
		}
		seen[f.Name] = true
		ft := c.resolveType(f.Type)
		if ft.Kind == KindSlice {
			c.diags.Add(f.Span, "cannot store %s inside struct %q (slices are borrowed views)", ft, tm.Name)
		}
		inst.Fields = append(inst.Fields, FieldInfo{Pub: f.Pub, Name: f.Name, Type: ft, Span: f.Span})
	}
	c.typeParams, c.allowClosureType = savedTP, savedAllow
	if c.fieldsReady {
		c.checkLayout(inst)
	}

	// Impl blocks: cloned per instance. They wait for traits to be registered if that has not happened.
	register := func() { c.instantiateImpls(tm, inst, args) }
	if c.implsReady {
		register()
	} else {
		c.pendingImpls = append(c.pendingImpls, register)
	}
	c.syncArenas()
	return inst
}

func (c *Checker) flushPendingImpls() {
	c.implsReady = true
	for len(c.pendingImpls) > 0 {
		f := c.pendingImpls[0]
		c.pendingImpls = c.pendingImpls[1:]
		f()
	}
}

func (c *Checker) instantiateImpls(tm *Template, inst *Type, args []*Type) {
	for _, implID := range tm.impls {
		impl := tm.src.Decls[implID]
		bindings := map[string]*Type{}
		ok := true
		if len(impl.TargetArgs) != len(args) {
			c.diags.Add(impl.Span, "impl for generic struct %s must name its %d type argument(s)", tm.Name, len(args))
			continue
		}
		implParams := map[string]bool{}
		for _, tp := range impl.TypeParams {
			implParams[tp.Name] = true
		}
		for i, ta := range impl.TargetArgs {
			te := tm.src.Types[ta]
			if te.Kind == ast.TypeNamed && len(te.Args) == 0 && te.Pkg == "" && implParams[te.Name] {
				if prev, dup := bindings[te.Name]; dup && prev != args[i] {
					ok = false
				}
				bindings[te.Name] = args[i]
				continue
			}
			// A concrete argument, as in `impl Vec<i32>`: the impl applies only to that instance.
			cl := &ast.Cloner{Src: tm.src, Dst: c.file}
			savedTP := c.typeParams
			c.typeParams = nil
			want := c.resolveType(cl.Type(ta))
			c.typeParams = savedTP
			if want != args[i] {
				ok = false
			}
		}
		if !ok {
			continue
		}
		cl := &ast.Cloner{Src: tm.src, Dst: c.file}
		newID := cl.Decl(implID)
		c.file.Decls[newID].Name = inst.Name
		c.file.Decls[newID].TypeParams = nil
		c.file.Decls[newID].TargetArgs = nil
		c.file.Top = append(c.file.Top, newID)
		d := c.file.Decls[newID]
		for _, mid := range d.Methods {
			c.declBind[mid] = bindings
		}
		savedTP := c.typeParams
		c.typeParams = bindings
		c.registerImpl(d)
		c.typeParams = savedTP
		c.pendingBodies = append(c.pendingBodies, d.Methods...)
	}
	c.syncArenas()
}

// syncArenas extends the per-expression and per-statement tables after the AST grew.
func (c *Checker) syncArenas() {
	for len(c.checked.ExprTypes) < len(c.file.Exprs) {
		c.checked.ExprTypes = append(c.checked.ExprTypes, nil)
	}
	for len(c.checked.StmtTypes) < len(c.file.Stmts) {
		c.checked.StmtTypes = append(c.checked.StmtTypes, nil)
	}
}

// genericInstanceFor picks the instance a struct literal of a generic struct builds: the one named by
// explicit arguments (`Vec<i32> { ... }`) or the one the literal is expected to have.
func (c *Checker) genericInstanceFor(tm *Template, e ast.Expr, expected *Type) *Type {
	if len(e.TypeArgs) > 0 {
		args := make([]*Type, len(e.TypeArgs))
		for i, a := range e.TypeArgs {
			if args[i] = c.resolveType(a); args[i] == Invalid {
				return Invalid
			}
		}
		return c.instantiate(tm, args, e.Span)
	}
	if expected != nil && expected.Kind == KindStruct && expected.BaseName == tm.Name && expected.InstArgs != nil {
		return expected
	}
	c.diags.Add(e.Span, "cannot tell which %s<...> this builds: write %s<Type> { ... } or use it where the type is known (a typed let, a return, an argument)", tm.Name, tm.Name)
	return Invalid
}

// staticCallTarget returns the type named by the receiver of `Receiver.f(...)` when that is a type
// rather than a value: a plain struct, or a generic struct with explicit or expected arguments.
// It returns nil when the receiver is not a type name.
func (c *Checker) staticCallTarget(recv ast.Expr, expected *Type) *Type {
	if recv.Kind != ast.ExprIdent {
		return nil
	}
	if _, isLocal, _ := c.resolveLocalOK(recv.Text); isLocal {
		return nil
	}
	if tm := c.templates[recv.Text]; tm != nil {
		return c.genericInstanceFor(tm, recv, expected)
	}
	if t, ok := c.checked.NamedTypes[recv.Text]; ok && t.Kind == KindStruct {
		return t
	}
	return nil
}

func (c *Checker) resolveLocalOK(name string) (localVar, bool, int) {
	v, idx, ok := c.resolveLocal(name)
	return v, ok, idx
}

// fieldVisible reports whether code in the current function may name field f of struct t. A private
// field belongs to its declaring package; an instance of an imported generic struct is declared in
// the importer's file but owned by the template's package, so only the instance's own methods (and
// code in that package) see its private fields.
func (c *Checker) fieldVisible(t *Type, f *FieldInfo) bool {
	if f.Pub || t.PkgPath == "" {
		return true
	}
	origin := t.PkgPath
	if t.OriginPkg != "" {
		origin = t.OriginPkg
		if c.curFn != nil && c.curFn.OwnerType == t {
			return true
		}
	}
	return origin == c.pkgPath && t.PkgPath == c.pkgPath
}
