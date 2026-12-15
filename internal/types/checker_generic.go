package types

import (
	"fmt"
	"sort"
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
	home    *importedPkg // the package that declares it, or nil for the one being checked
}

// instanceEnv is what the names in an instance's method mean: its type parameters are concrete, and the
// rest is looked up in the package that declares the generic struct.
type instanceEnv struct {
	bindings map[string]*Type
	home     *importedPkg
}

// within runs f with names resolved as in env.
func (c *Checker) within(env instanceEnv, f func()) {
	savedTP, savedHome, savedAllow := c.typeParams, c.home, c.allowClosureType
	c.typeParams, c.home, c.allowClosureType = env.bindings, env.home, false
	f()
	c.typeParams, c.home, c.allowClosureType = savedTP, savedHome, savedAllow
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
	tm := &Template{
		Name: d.Name, Src: c.file, Decl: did, Params: d.TypeParams, Pub: d.Pub, Copy: hasAttr(d.Attrs, "copy"),
		src: c.file, pkgPath: c.pkgPath,
	}
	c.templates[d.Name] = tm
	c.checked.Templates = append(c.checked.Templates, tm)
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
	if tm.home != nil {
		key = tm.pkgPath + "." + key
	}
	if t, ok := c.checked.NamedTypes[key]; ok {
		return t
	}
	if len(key) > maxInstanceName {
		c.diags.Add(span, "generic struct %s keeps mentioning larger instances of itself", tm.Name)
		return Invalid
	}
	// Like Option and Result, an instance belongs to no package: every package that mentions Vec<i32> means
	// the same type, and compiles its own copy of the methods.
	inst := &Type{
		Kind:      KindStruct,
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
	seen := map[string]bool{}
	c.within(instanceEnv{bindings, tm.home}, func() {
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
			if tm.Copy && ft != Invalid && !ft.IsCopy {
				c.diags.Add(span, "%s cannot be @copy because field %q of type %s is not @copy", key, f.Name, ft)
			}
			inst.Fields = append(inst.Fields, FieldInfo{Pub: f.Pub, Name: f.Name, Type: ft, Span: f.Span})
		}
	})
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
			ta, te := ta, tm.src.Types[ta]
			if te.Kind == ast.TypeNamed && len(te.Args) == 0 && te.Pkg == "" && implParams[te.Name] {
				if prev, dup := bindings[te.Name]; dup && prev != args[i] {
					ok = false
				}
				bindings[te.Name] = args[i]
				continue
			}
			// A concrete argument, as in `impl Vec<i32>`: the impl applies only to that instance.
			cl := &ast.Cloner{Src: tm.src, Dst: c.file}
			c.within(instanceEnv{home: tm.home}, func() {
				if c.resolveType(cl.Type(ta)) != args[i] {
					ok = false
				}
			})
		}
		if !ok {
			continue
		}
		bounded := false
		for _, tp := range impl.TypeParams {
			bounded = bounded || tp.Bound != ""
		}
		add := func() { c.addInstanceImpl(tm, inst, implID, instanceEnv{bindings, tm.home}) }
		switch {
		case !bounded:
			add()
		case c.boundsReady:
			c.addBoundedImpl(tm, inst, impl, bindings, add)
		default:
			c.boundedImpls = append(c.boundedImpls, func() { c.addBoundedImpl(tm, inst, impl, bindings, add) })
		}
	}
	c.syncArenas()
}

// addBoundedImpl adds an impl such as `impl<T: Eq> Vec<T>` if the type arguments have the traits it asks for.
// Otherwise the instance does without its methods, and remembers why.
func (c *Checker) addBoundedImpl(tm *Template, inst *Type, impl ast.Decl, bindings map[string]*Type, add func()) {
	missing := ""
	c.within(instanceEnv{home: tm.home}, func() {
		for _, tp := range impl.TypeParams {
			for _, b := range tp.Bounds() {
				tr := c.lookupTrait(b)
				if tr == nil {
					c.diags.Add(tp.Span, "unknown trait bound %q", b)
					missing = "-"
				} else if t := bindings[tp.Name]; t != nil && t != Invalid && !c.implements(t, tr) && missing == "" {
					missing = fmt.Sprintf("%s does not implement %s", t, tr.Name)
				}
			}
		}
	})
	if missing == "" {
		add()
		return
	}
	for _, mid := range impl.Methods {
		if inst.Unmet == nil {
			inst.Unmet = make(map[string]string)
		}
		inst.Unmet[tm.src.Decls[mid].Name] = missing
	}
}

func (c *Checker) flushBoundedImpls() {
	c.boundsReady = true
	for len(c.boundedImpls) > 0 {
		f := c.boundedImpls[0]
		c.boundedImpls = c.boundedImpls[1:]
		f()
	}
}

// noteDerives records the traits a type derives, so that bounds can be decided before the impls exist.
func (c *Checker) noteDerives(d ast.Decl) {
	t := c.checked.NamedTypes[d.Name]
	if t == nil {
		return
	}
	for _, attr := range d.Attrs {
		for _, name := range attr.Args {
			if attr.Name == "derive" {
				if c.derives[t] == nil {
					c.derives[t] = make(map[string]bool)
				}
				c.derives[t][name] = true
			}
		}
	}
}

// implements reports whether t has trait tr, counting impls that are declared but not registered yet.
func (c *Checker) implements(t *Type, tr *TraitInfo) bool {
	if c.checked.LookupTraitImpl(tr.Key(), t) != nil || tr.PkgPath == "" && c.derives[t][tr.Name] {
		return true
	}
	if t.InstArgs == nil {
		return false
	}
	key := TraitImplKey{Trait: tr.Key(), Target: t.String()}
	if c.provingBounds[key] {
		return true // a type that holds itself behind a pointer
	}
	c.provingBounds[key] = true
	defer delete(c.provingBounds, key)

	tm := c.templateOf(t)
	for _, id := range tm.impls {
		impl := tm.src.Decls[id]
		if impl.TraitName == "" || len(impl.TargetArgs) != len(t.InstArgs) {
			continue
		}
		ok := true
		c.within(instanceEnv{home: tm.home}, func() {
			if ok = c.lookupTrait(impl.TraitName) == tr; !ok {
				return
			}
			bounds := make(map[string][]string)
			for _, tp := range impl.TypeParams {
				bounds[tp.Name] = tp.Bounds()
			}
			for i, ta := range impl.TargetArgs {
				bs, isParam := bounds[tm.src.Types[ta].Name]
				if !isParam {
					ok = false // a concrete argument: such an impl has no bounds and is registered by now
				}
				for _, b := range bs {
					want := c.lookupTrait(b)
					ok = ok && want != nil && c.implements(t.InstArgs[i], want)
				}
			}
		})
		if ok {
			return true
		}
	}
	return false
}

func (c *Checker) templateOf(t *Type) *Template {
	if t.OriginPkg == c.pkgPath {
		return c.templates[t.BaseName]
	}
	return c.byPath[t.OriginPkg].templates[t.BaseName]
}

// addInstanceImpl clones one impl block for an instance and registers its methods.
func (c *Checker) addInstanceImpl(tm *Template, inst *Type, implID ast.DeclID, env instanceEnv) {
	cl := &ast.Cloner{Src: tm.src, Dst: c.file}
	newID := cl.Decl(implID)
	c.file.Decls[newID].Name = inst.Name
	c.file.Decls[newID].TypeParams = nil
	c.file.Decls[newID].TargetArgs = nil
	c.file.Top = append(c.file.Top, newID)
	d := c.file.Decls[newID]
	for _, mid := range d.Methods {
		c.declEnv[mid] = env
	}
	c.within(env, func() { c.registerMethods(d, inst) })
	c.pendingBodies = append(c.pendingBodies, d.Methods...)
	c.syncArenas()
}

// checkExportable reports what a `pub` generic struct uses that other packages cannot see. Every package
// compiles the methods of its own instances, so they may use only what is `pub`.
func (c *Checker) checkExportable(tm *Template) {
	if !tm.Pub {
		return
	}
	report := func(span diag.Span, what, name string) {
		c.diags.Add(span, "generic struct %s is pub, so it cannot use the private %s %q: packages that use %s compile its methods themselves", tm.Name, what, name, tm.Name)
	}
	checkType := func(name string, span diag.Span) {
		if t := c.checked.NamedTypes[name]; t != nil && t.PkgPath == c.pkgPath && !t.Pub {
			report(span, "type", name)
		} else if other := c.templates[name]; other != nil && !other.Pub {
			report(span, "type", name)
		}
	}
	for i, id := range append([]ast.DeclID{tm.Decl}, tm.impls...) {
		// A clone in a file of its own holds exactly the nodes this declaration uses.
		used := &ast.File{}
		cl := &ast.Cloner{Src: tm.src, Dst: used}
		d := used.Decls[cl.Decl(id)]
		locals := make(map[string]bool)
		checkBounds := func(tps []ast.TypeParam) {
			for _, tp := range tps {
				locals[tp.Name] = true
				for _, b := range tp.Bounds() {
					if tr := c.checked.Traits[b]; tr != nil && tr.PkgPath == c.pkgPath && !tr.Pub {
						report(tp.Span, "trait", b)
					}
				}
			}
		}
		checkBounds(d.TypeParams)
		if tr := c.checked.Traits[d.TraitName]; i > 0 && tr != nil && tr.PkgPath == c.pkgPath && !tr.Pub {
			report(d.Span, "trait", d.TraitName)
		}
		for _, m := range used.Decls {
			for _, p := range m.Params {
				locals[p.Name] = true
			}
		}
		for _, s := range used.Stmts {
			locals[s.Name] = true
			for _, arm := range s.Arms {
				locals[arm.Pattern.Binding] = true
			}
		}
		for _, e := range used.Exprs {
			for _, p := range e.LParams {
				locals[p.Name] = true
			}
		}
		for _, t := range used.Types {
			if t.Kind == ast.TypeNamed && t.Pkg == "" && !locals[t.Name] {
				checkType(t.Name, t.Span)
			}
		}
		for _, e := range used.Exprs {
			switch {
			case e.Kind == ast.ExprStructLit && e.Pkg == "":
				checkType(e.Text, e.Span)
			case e.Kind == ast.ExprIdent && !locals[e.Text]:
				if sig := c.checked.Fns[e.Text]; sig != nil && !sig.Pub {
					report(e.Span, "function", e.Text)
				} else if k := c.consts[e.Text]; k != nil && !k.decl.Pub {
					report(e.Span, "constant", e.Text)
				} else {
					checkType(e.Text, e.Span)
				}
			}
		}
	}
}

// The lookups below resolve a bare name, or the alias of an import, in the package whose source is being
// checked: this one, or the one that declares the generic struct being instantiated.

func (c *Checker) lookupTemplate(name string) *Template {
	if c.home != nil {
		return c.home.templates[name]
	}
	return c.templates[name]
}

func (c *Checker) lookupNamedType(name string) (*Type, bool) {
	if c.home != nil {
		t, ok := c.home.types[name]
		return t, ok
	}
	t, ok := c.checked.NamedTypes[name]
	return t, ok
}

func (c *Checker) lookupTrait(name string) *TraitInfo {
	if c.home == nil {
		return c.checked.Traits[name]
	}
	if tr := c.home.traits[name]; tr != nil {
		return tr
	}
	// A bare name is also how traits of imported packages are written.
	for _, alias := range sortedKeys(c.home.imports) {
		if tr := c.home.imports[alias].traits[name]; tr != nil {
			return tr
		}
	}
	return c.builtinTraits[name]
}

func (c *Checker) lookupFn(name string) (*FnSig, bool) {
	if c.home != nil {
		sig, ok := c.home.fns[name]
		return sig, ok
	}
	sig, ok := c.checked.Fns[name]
	return sig, ok
}

func (c *Checker) lookupConst(name string, span diag.Span) (k *Constant, ok bool) {
	if c.home != nil {
		k, ok = c.home.consts[name]
		return k, ok
	}
	if c.consts[name] == nil {
		return nil, false
	}
	return c.constant(name, span), true
}

func (c *Checker) lookupImport(alias string) (*importedPkg, bool) {
	if c.home != nil {
		ip, ok := c.home.imports[alias]
		return ip, ok
	}
	ip, ok := c.imported[alias]
	return ip, ok
}

// sourcePkg is the package whose source is being checked.
func (c *Checker) sourcePkg() string {
	if c.home != nil {
		return c.home.path
	}
	return c.pkgPath
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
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
	if expected != nil && expected.Kind == KindStruct && expected.InstArgs != nil && c.templateOf(expected) == tm {
		return expected
	}
	c.diags.Add(e.Span, "cannot tell which %s<...> this builds: write %s<Type> { ... } or use it where the type is known (a typed let, a return, an argument)", tm.Name, tm.Name)
	return Invalid
}

// staticCallTarget returns the type named by the receiver of `Receiver.f(...)` when that is a type
// rather than a value: a plain struct, or a generic struct with explicit or expected arguments, of this
// package or (as in `vec.Vec<i32>`) another one. It returns nil when the receiver is not a type name.
func (c *Checker) staticCallTarget(recv ast.Expr, expected *Type) *Type {
	root := recv
	if recv.Kind == ast.ExprField {
		root = c.file.Exprs[recv.LHS]
	}
	if root.Kind != ast.ExprIdent {
		return nil
	}
	if _, _, isLocal := c.resolveLocal(root.Text); isLocal {
		return nil
	}
	var tm *Template
	var t *Type
	if recv.Kind == ast.ExprField {
		ip, ok := c.lookupImport(root.Text)
		if !ok {
			return nil
		}
		tm, t = ip.templates[recv.Text], ip.types[recv.Text]
	} else {
		tm = c.lookupTemplate(recv.Text)
		t, _ = c.lookupNamedType(recv.Text)
	}
	if tm != nil {
		return c.genericInstanceFor(tm, recv, expected)
	}
	if t != nil && t.Kind == KindStruct {
		return t
	}
	return nil
}

// fieldVisible reports whether the code being checked may name field f of struct t: a private field
// belongs to the package that declares the struct.
func (c *Checker) fieldVisible(t *Type, f *FieldInfo) bool {
	return f.Pub || c.declaringPkg(t) == c.sourcePkg()
}

// declaringPkg returns the package whose source declares t.
func (c *Checker) declaringPkg(t *Type) string {
	if t.OriginPkg != "" {
		return t.OriginPkg
	}
	return t.PkgPath
}
