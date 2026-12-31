package types

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"aster-lang/internal/ast"
	"aster-lang/internal/diag"
	"aster-lang/internal/pkg"
)

// Generic structs are compiled once (D3). The impl blocks of a generic struct are checked once, in the package
// that declares it, with their type parameters known only through their bounds. Each instance, such as `Vec<i32>` or
// the `Vec<T>` of a generic function, is a struct type of its own whose fields have the arguments substituted. Its
// methods are the generic ones with the arguments substituted into their signatures; they keep the generic method and
// the arguments, so that code generation can call the one compiled body with the arguments' descriptors and witnesses.

// Template is a generic struct or enum declaration together with its impl blocks.
type Template struct {
	Name string
	Pub  bool
	Copy bool // an instance is @copy if all its fields or payloads are
	Enum bool
	// Linear says that every instance is linear. One without it is if the argument for a parameter written `@linear T` is.
	Linear bool
	// Self is the struct applied to its own type parameters, as the code that drops any instance sees it.
	Self *Type
	// Impls are its impl blocks, in source order.
	Impls []*GenericImpl
	// Inferred are the structural traits it has without an impl block, for a type declared here. Their methods have no
	// declaration, and code generation writes their bodies. Lacks says why it does not have the others, by trait key.
	Inferred []*GenericImpl
	Lacks    map[string]string

	src    *ast.File // the file holding decl and impls (another package's file for an imported template)
	decl   ast.DeclID
	params []ast.TypeParam
	impls  []ast.DeclID
	// defaults are the default values of its fields, by name. An imported type has only those of its pub fields.
	defaults map[string]*pkg.ConstValue
	pkgPath  string
	home     *importedPkg // the package that declares it, or nil for the one being checked
	// inferred gives, for an imported type, the bounds of each inferred impl's type parameters, by trait key.
	inferred   map[string][]*TraitInfo
	state      int                    // 0: impls not registered yet, 1: being registered, 2: registered
	waiting    []*Type                // instances created while its impls were being registered
	LocalID    int                    // non-zero for a function-local generic struct or enum
	scopes     []map[string]*localVar // lexical bindings at a local template's declaration
	typeScopes []typeScope
}

// GenericImpl is one impl block of a generic struct, such as `impl<T: Eq> Eq for Vec<T>`.
type GenericImpl struct {
	Params  []*Type    // its type parameters, with their bounds
	Target  *Type      // the struct applied to the impl's target arguments
	Trait   *TraitInfo // the trait it implements, or nil for an inherent impl or Drop
	Drop    bool
	Asked   bool     // it has no methods, and the compiler writes them
	Methods []*FnSig // generic over Params, in source order
	Span    diag.Span
}

// inTemplate runs f with names resolved as in the declaration of tm: bindings give its type parameters (or an
// impl's), and the rest is looked up in the package that declares it.
func (c *Checker) inTemplate(tm *Template, bindings map[string]*Type, f func()) {
	savedTP, savedHome, savedFile := c.typeParams, c.home, c.file
	savedScopes, savedTypeScopes := c.scopes, c.typeScopes
	savedSelf := c.curSelf
	c.typeParams, c.home, c.file = bindings, tm.home, tm.src
	c.scopes, c.typeScopes = tm.scopes, tm.typeScopes
	c.curSelf = nil
	f()
	c.typeParams, c.home, c.file = savedTP, savedHome, savedFile
	c.scopes, c.typeScopes = savedScopes, savedTypeScopes
	c.curSelf = savedSelf
}

func (c *Checker) registerTemplate(did ast.DeclID, d ast.Decl) {
	if _, dup := c.templates[d.Name]; dup {
		c.diags.Add(d.Span, "duplicate type %q", d.Name).WithCode(diag.DuplicateName)
		return
	}
	if _, dup := c.checked.NamedTypes[d.Name]; dup {
		c.diags.Add(d.Span, "duplicate type %q", d.Name).WithCode(diag.DuplicateName)
		return
	}
	seen := map[string]bool{}
	what := "generic struct"
	if d.Kind == ast.DeclEnum {
		what = "generic enum"
	}
	for _, tp := range d.TypeParams {
		if seen[tp.Name] {
			c.diags.Add(tp.Span, "duplicate type parameter %q", tp.Name).WithCode(diag.DuplicateName)
		}
		if len(tp.Bounds()) > 0 {
			c.diags.Add(tp.Span, "trait bounds belong on impl blocks, not on %s %q", what, d.Name)
		}
		seen[tp.Name] = true
	}
	tm := &Template{
		Name: d.Name, Pub: d.Pub, Copy: hasAttr(d.Attrs, "copy"), Linear: hasAttr(d.Attrs, "linear"), Enum: d.Kind == ast.DeclEnum,
		src: c.file, decl: did, params: d.TypeParams, pkgPath: c.pkgPath,
	}
	c.templates[d.Name] = tm
	c.checked.Templates = append(c.checked.Templates, tm)
}

// what names the kind of generic type tm declares, for messages.
func (tm *Template) what() string {
	if tm.Enum {
		return "generic enum"
	}
	return "generic struct"
}

// instantiate returns the struct or enum type for tm applied to args, creating it on first use. The arguments may mention type
// parameters, as `Vec<T>` does inside a generic function.
func (c *Checker) instantiate(tm *Template, args []*Type, span diag.Span) *Type {
	if len(args) != len(tm.params) {
		c.diags.Add(span, "%s %s expects %d type argument(s), got %d", tm.what(), tm.Name, len(tm.params), len(args)).WithCode(diag.ArgumentCount)
		return Invalid
	}
	names := make([]string, len(args))
	generic, linear := false, tm.Linear
	for i, a := range args {
		linear = linear || a.Linear
		if a.Linear && !tm.params[i].Linear {
			c.rejectLinearArg(a, tm.params[i].Name, tm.what()+" "+strconv.Quote(tm.Name), span)
			return Invalid
		}
		if a.Kind == KindFnLent {
			c.diags.Add(span, "%s is only lent for a call here, so it cannot be a type argument", a).WithCode(diag.BorrowEscapes)
			return Invalid
		}
		if c.noSlice(a, span, "be a type argument") == Invalid {
			return Invalid
		}
		names[i] = a.String()
		generic = generic || ContainsTypeParam(a) || ContainsSelf(a)
	}
	name := tm.Name + "<" + strings.Join(names, ", ") + ">"
	if tm.home != nil && !tm.isPrelude() {
		name = tm.pkgPath + "." + name
	}
	key := name + typeParamKey(args...)
	if tm.LocalID > 0 {
		key = fmt.Sprintf("#LO%d:%s", tm.LocalID, key)
	}
	if t, ok := c.checked.NamedTypes[key]; ok {
		return t
	}
	if len(name) > maxInstanceName {
		c.diags.Add(span, "%s %s keeps mentioning larger instances of itself", tm.what(), tm.Name)
		return Invalid
	}
	// Like Option and Result, an instance belongs to no package: every package that mentions Vec<i32> means the same
	// type. One whose arguments mention type parameters is in TypeOrder too, for its C struct when its layout does not
	// depend on them.
	kind := KindStruct
	if tm.Enum {
		kind = KindEnum
	}
	inst := &Type{
		Kind:          kind,
		OriginPkg:     tm.pkgPath,
		OriginLocalID: tm.LocalID,
		Pub:           tm.Pub,
		Name:          name,
		BaseName:      tm.Name,
		InstArgs:      args,
		IsCopy:        tm.Copy && !generic && !linear, // generic and linear values are move-only
		Methods:       make(map[string]*FnSig),
		Linear:        linear,
		LinearDecl:    tm.Linear,
	}
	c.checked.NamedTypes[key] = inst
	c.checked.TypeOrder = append(c.checked.TypeOrder, inst)
	if tm.isPrelude() {
		// `?` needs to know them: it returns None, or the same Err, early.
		inst.IsOption, inst.IsResult, inst.Elem = tm.Name == "Option", tm.Name == "Result", args[0]
		if inst.IsResult {
			inst.ErrType = args[1]
		}
	}

	bindings := make(map[string]*Type, len(args))
	for i, tp := range tm.params {
		bindings[tp.Name] = args[i]
	}
	seen := map[string]bool{}
	c.resolvingInst++
	c.inTemplate(tm, bindings, func() {
		for _, v := range c.file.Decls[tm.decl].Variants {
			if seen[v.Name] {
				c.diags.Add(v.Span, "duplicate variant %q in enum %q", v.Name, tm.Name).WithCode(diag.DuplicateName)
				continue
			}
			seen[v.Name] = true
			var payload *Type
			if v.Payload != ast.NoType {
				payload = c.noSlice(c.resolveType(v.Payload), v.Span, "be stored in an enum")
				if !payload.IsCopy {
					inst.IsCopy = false
				}
			}
			inst.Variants = append(inst.Variants, VariantInfo{Name: v.Name, Payload: payload, Span: v.Span})
		}
		for _, f := range c.file.Decls[tm.decl].Fields {
			if seen[f.Name] {
				c.diags.Add(f.Span, "duplicate field %q in struct %q", f.Name, tm.Name).WithCode(diag.DuplicateName)
				continue
			}
			seen[f.Name] = true
			ft := c.resolveType(f.Type)
			if ft.Kind == KindSlice {
				c.diags.Add(f.Span, "cannot store %s inside struct %q (slices are borrowed views)", ft, tm.Name).WithCode(diag.BorrowEscapes)
			}
			if !ft.IsCopy {
				inst.IsCopy = false // Pair<i32> is @copy, Pair<str> is not
			}
			inst.Fields = append(inst.Fields, FieldInfo{Pub: f.Pub, Name: f.Name, Type: ft, Span: f.Span})
		}
	})
	c.resolvingInst--
	// An instance created while another's parts are resolved, such as Option<G<T>> inside G<T>, is checked once the
	// outermost one is complete: until then the cycle through it cannot be seen.
	c.unchecked = append(c.unchecked, inst)
	if c.fieldsReady && c.resolvingInst == 0 {
		for len(c.unchecked) > 0 {
			t := c.unchecked[len(c.unchecked)-1]
			c.unchecked = c.unchecked[:len(c.unchecked)-1]
			c.checkLayout(t)
		}
	}
	// Methods wait until traits are registered, if that has not happened yet.
	if c.implsReady {
		c.addInstanceMethods(tm, inst)
	} else {
		c.pendingImpls = append(c.pendingImpls, func() { c.addInstanceMethods(tm, inst) })
	}
	c.flushIfSettled()
	return inst
}

// Written are the impls whose methods the compiler writes: those that were inferred, and those that ask for it.
func (tm *Template) Written() []*GenericImpl {
	impls := slices.Clone(tm.Inferred)
	for _, gi := range tm.Impls {
		if gi.Asked {
			impls = append(impls, gi)
		}
	}
	return impls
}

func (c *Checker) flushPendingImpls() {
	c.implsReady = true
	for len(c.pendingImpls) > 0 {
		f := c.pendingImpls[0]
		c.pendingImpls = c.pendingImpls[1:]
		f()
	}
}

// registerGeneric registers the impl blocks of tm, once: their type parameters, targets and generic method signatures.
func (c *Checker) registerGeneric(tm *Template) {
	if tm.state != 0 {
		return
	}
	tm.state = 1
	c.registering++
	inherent := map[string]bool{}
	traits := map[*TraitInfo]bool{}
	drop := false
	for _, id := range tm.impls {
		gi := c.registerGenericImpl(tm, id)
		if gi == nil {
			continue
		}
		if gi.Trait != nil && traits[gi.Trait] || gi.Drop && drop {
			what := "Drop"
			if gi.Trait != nil {
				what = gi.Trait.Name
			}
			c.diags.Add(gi.Span, "duplicate impl of %s for %s", what, tm.Name).WithCode(diag.DuplicateName)
			continue
		}
		traits[gi.Trait] = gi.Trait != nil
		if gi.Drop && tm.Copy {
			c.diags.Add(gi.Span, "type %q cannot be @copy because it implements Drop", tm.Name)
			tm.Copy = false
		}
		drop = drop || gi.Drop
		if gi.Trait == nil && !gi.Drop {
			for _, m := range gi.Methods {
				if inherent[m.Name] {
					what := "method " + fmt.Sprintf("%q", m.Name)
					if m.Borrow {
						what = "borrow accessor"
					}
					c.diags.Add(m.Span, "duplicate %s on type %q", what, tm.Name).WithCode(diag.DuplicateName)
				}
				inherent[m.Name] = true
			}
		}
		tm.Impls = append(tm.Impls, gi)
	}
	c.templateSelf(tm)
	tm.state = 2
	for len(tm.waiting) > 0 {
		inst := tm.waiting[0]
		tm.waiting = tm.waiting[1:]
		c.addInstanceMethods(tm, inst)
	}
	c.registering--
	c.flushIfSettled()
}

// templateSelf is the instance with the template's own unbound type parameters.
func (c *Checker) templateSelf(tm *Template) *Type {
	if tm.Self == nil {
		tm.Self = Invalid // the template may need one of its own defaults while resolving a field type
		args := make([]*Type, len(tm.params))
		for i, tp := range tm.params {
			args[i] = &Type{Kind: KindTypeParam, Name: tp.Name, TypeParamIndex: i, Linear: tp.Linear}
		}
		tm.Self = c.instantiate(tm, args, diag.Span{})
	}
	return tm.Self
}

func (c *Checker) registerGenericImpl(tm *Template, id ast.DeclID) *GenericImpl {
	d := tm.src.Decls[id]
	gi := &GenericImpl{Span: d.Span}
	bindings := map[string]*Type{}
	ok := true
	c.inTemplate(tm, bindings, func() {
		gi.Params = c.addTypeParams(d.TypeParams, 0)
	})
	if len(d.TargetArgs) != len(tm.params) {
		c.diags.Add(d.Span, "impl for %s %s must name its %d type argument(s)", tm.what(), tm.Name, len(tm.params))
		return nil
	}
	args := make([]*Type, len(d.TargetArgs))
	c.inTemplate(tm, bindings, func() {
		for i, ta := range d.TargetArgs {
			if args[i] = c.resolveType(ta); args[i] == Invalid {
				ok = false
			}
		}
	})
	if !ok {
		return nil
	}
	for _, p := range gi.Params {
		if !mentions(args, p) {
			c.diags.Add(d.Span, "type parameter %s of this impl does not appear in %s<...>", p.Name, tm.Name)
			return nil
		}
	}
	if gi.Target = c.instantiate(tm, args, d.Span); gi.Target == Invalid {
		return nil
	}
	c.inTemplate(tm, bindings, func() { c.addMethods(d, gi.Target, gi) })
	if gi.Drop {
		for _, p := range gi.Params {
			if len(p.Bounds) > 0 || p.Sendable {
				c.diags.Add(d.Span, "Drop for a generic type cannot have bounds: every %s is dropped the same way", tm.Name)
				break
			}
		}
	}
	return gi
}

// mentions reports whether any of ts mentions the type parameter p.
func mentions(ts []*Type, p *Type) bool {
	for _, t := range ts {
		if anyType(t, func(x *Type) bool { return x == p }) {
			return true
		}
	}
	return false
}

// addInstanceMethods gives inst the methods of every impl block of tm that applies to it.
func (c *Checker) addInstanceMethods(tm *Template, inst *Type) {
	c.registerGeneric(tm)
	if tm.state == 1 {
		tm.waiting = append(tm.waiting, inst)
		return
	}
	for _, gi := range tm.Impls {
		bindings := make([]*Type, len(gi.Params))
		if !c.unify(gi.Target, inst, bindings) {
			continue // an impl for another instance, such as `impl Vec<i32>`
		}
		if gi.Trait == sendableTrait {
			c.vouchForInstance(gi, inst, bindings)
			continue
		}
		bounded := false
		for i, p := range gi.Params {
			// A Drop is for every instance: the compiler never runs it for a linear one, but the code of the type itself
			// that has emptied such a value may.
			bounded = bounded || len(p.Bounds) > 0 || p.Sendable || bindings[i].Linear && !p.Linear && !gi.Drop
		}
		switch {
		case !bounded:
			c.addInstanceImpl(gi, inst, bindings)
		default:
			// Until things settle, a recursive argument's fields or impls may still be under construction.
			c.boundedImpls = append(c.boundedImpls, func() { c.addBoundedImpl(gi, inst, bindings) })
		}
	}
	c.boundedImpls = append(c.boundedImpls, func() { c.addInferredImpls(tm, inst) })
}

// try is CheckedFile.Try.
func (c *Checker) try(f func()) bool {
	cf := c.checked
	types, impls, diagMark, errs := len(cf.TypeOrder), len(cf.TraitImplOrder), len(c.diags.Diags), c.diags.ErrorCount()
	undo := len(cf.undo)
	f()
	if c.diags.ErrorCount() == errs {
		return true
	}
	c.diags.Diags = c.diags.Diags[:diagMark]
	gone := make(map[*Type]bool)
	for _, t := range cf.TypeOrder[types:] {
		gone[t] = true
	}
	maps.DeleteFunc(cf.NamedTypes, func(_ string, t *Type) bool { return gone[t] })
	maps.DeleteFunc(cf.TraitImpls, func(_ TraitImplKey, impl *TraitImpl) bool { return gone[impl.Target] })
	cf.TypeOrder, cf.TraitImplOrder = cf.TypeOrder[:types], cf.TraitImplOrder[:impls]
	for _, f := range cf.undo[undo:] {
		f() // they may mention what is gone
	}
	cf.undo = cf.undo[:undo]
	return false
}

// addBoundedImpl adds an impl such as `impl<T: Eq> Vec<T>` if the arguments have the traits it asks for. Otherwise the
// instance does without its methods, and remembers why.
func (c *Checker) addBoundedImpl(gi *GenericImpl, inst *Type, bindings []*Type) {
	ok, missing := c.boundsHold(gi, bindings)
	if ok {
		c.addInstanceImpl(gi, inst, bindings)
		return
	}
	for _, m := range gi.Methods {
		if inst.Unmet == nil {
			inst.Unmet = make(map[string]string)
		}
		inst.Unmet[m.Name] = missing
	}
}

// flushIfSettled adds the impls that waited, unless a type, an impl or a verdict they may depend on is being worked out:
// whoever works it out calls this at the end.
func (c *Checker) flushIfSettled() {
	if !c.boundsReady || c.resolvingInst > 0 || c.registering > 0 || len(c.deciding) > 0 {
		return
	}
	outermost := !c.flushing // otherwise the impl that is being added may be one of the unfilled
	c.flushing = true
	for len(c.boundedImpls) > 0 || outermost && len(c.unfilled) > 0 {
		if len(c.boundedImpls) > 0 {
			f := c.boundedImpls[0]
			c.boundedImpls = c.boundedImpls[1:]
			f()
			continue
		}
		key := c.unfilled[0]
		c.unfilled = c.unfilled[1:]
		if impl := c.checked.TraitImpls[key]; impl != nil {
			c.checked.Methods(impl)
		}
	}
	if outermost {
		c.flushing = false
	}
}

// addInstanceImpl adds the methods of gi to inst, whose arguments bind gi's type parameters as bindings says.
func (c *Checker) addInstanceImpl(gi *GenericImpl, inst *Type, bindings []*Type) {
	if gi.Trait == nil {
		for _, g := range gi.Methods {
			s := c.instanceSig(g, inst, bindings)
			if gi.Drop {
				inst.HasDrop, inst.DropFn = true, s
			} else {
				inst.Methods[g.Name] = s
			}
		}
		return
	}
	fill := func() map[string]*FnSig {
		methods := make(map[string]*FnSig)
		for _, g := range gi.Methods {
			methods[g.Name] = c.instanceSig(g, inst, bindings)
		}
		return methods
	}
	key := implKey(gi.Trait, inst)
	if c.checked.TraitImpls[key] != nil {
		return
	}
	c.checked.addImpl(key, &TraitImpl{PkgPath: c.pkgPath, Trait: gi.Trait, Target: inst, fill: fill, Span: gi.Span, IsBuiltin: inst.Kind == KindArray})
}

// instanceSig is generic method g as a method of inst: its signature with the arguments substituted.
func (c *Checker) instanceSig(g *FnSig, inst *Type, bindings []*Type) *FnSig {
	s := *g
	// A method's own type parameters, after the type's, stay to be inferred at each call.
	s.OwnerType, s.Generic, s.TypeArgs, s.TypeParams = inst, g, bindings, g.TypeParams[len(bindings):]
	s.Params = make([]ParamInfo, len(g.Params))
	for i, p := range g.Params {
		p.Type = c.checked.Substitute(p.Type, bindings)
		s.Params[i] = p
	}
	s.Return = c.checked.Substitute(g.Return, bindings)
	s.PlaceType = c.checked.Substitute(g.PlaceType, bindings)
	return &s
}

func (c *Checker) templateOf(t *Type) *Template {
	if t.OriginLocalID > 0 {
		return c.localTmpls[t.OriginLocalID]
	}
	if t.OriginPkg == c.pkgPath {
		return c.templates[t.BaseName]
	}
	return c.byPath[t.OriginPkg].templates[t.BaseName]
}

// checkExportable reports what the fields and method signatures of a `pub` generic struct use that other packages
// cannot see: they resolve them when they use the struct. Method bodies are compiled here, and may use anything.
func (c *Checker) checkExportable(tm *Template) {
	if !tm.Pub {
		return
	}
	report := func(span diag.Span, what, name string) {
		c.diags.Add(span, "%s %s is pub, so its fields, payloads and method signatures cannot use the private %s %q: other packages see them", tm.what(), tm.Name, what, name)
	}
	checkTypeName := func(span diag.Span, name string) {
		if t := c.checked.NamedTypes[name]; t != nil && t.PkgPath == c.pkgPath && !t.Pub {
			report(span, "type", name)
		} else if other := c.templates[name]; other != nil && !other.Pub {
			report(span, "type", name)
		}
	}
	var checkType func(tid ast.TypeID, locals map[string]bool)
	checkType = func(tid ast.TypeID, locals map[string]bool) {
		if tid == ast.NoType {
			return
		}
		te := tm.src.Types[tid]
		if te.Kind == ast.TypeNamed && te.Pkg == "" && !locals[te.Name] {
			checkTypeName(te.Span, te.Name)
		}
		for _, a := range te.Args {
			checkType(a, locals)
		}
		if te.Kind == ast.TypeFn || te.Kind == ast.TypeCFn {
			checkType(te.ReturnType, locals)
		}
		if te.Kind == ast.TypeArray && te.LenExpr != ast.NoExpr {
			tm.src.AnyExpr(te.LenExpr, func(_ ast.ExprID, e ast.Expr) bool {
				switch {
				case e.Kind == ast.ExprIdent:
					if cd := c.consts[e.Text]; cd != nil && !cd.decl.Pub {
						report(e.Span, "constant", e.Text)
					}
				case e.Kind == ast.ExprStructLit && e.Pkg == "":
					checkTypeName(e.Span, e.Text)
				}
				for _, a := range e.TypeArgs {
					checkType(a, locals)
				}
				return false
			})
		}
	}
	checkBounds := func(tps []ast.TypeParam, locals map[string]bool) {
		for _, tp := range tps {
			locals[tp.Name] = true
			for _, b := range tp.Bounds() {
				if tr := c.checked.Traits[b]; tr != nil && tr.PkgPath == c.pkgPath && !tr.Pub {
					report(tp.Span, "trait", b)
				}
			}
		}
	}
	d := tm.src.Decls[tm.decl]
	locals := map[string]bool{}
	checkBounds(d.TypeParams, locals)
	for _, f := range d.Fields {
		checkType(f.Type, locals)
	}
	for _, v := range d.Variants {
		checkType(v.Payload, locals)
	}
	for _, id := range tm.impls {
		impl := tm.src.Decls[id]
		locals := map[string]bool{}
		checkBounds(impl.TypeParams, locals)
		if tr := c.checked.Traits[impl.TraitName]; tr != nil && tr.PkgPath == c.pkgPath && !tr.Pub {
			report(impl.Span, "trait", impl.TraitName)
		}
		for _, ta := range impl.TargetArgs {
			checkType(ta, locals)
		}
		for _, mid := range impl.Methods {
			m := tm.src.Decls[mid]
			locals := maps.Clone(locals)
			checkBounds(m.TypeParams, locals)
			for _, p := range m.Params {
				checkType(p.Type, locals)
			}
			checkType(m.ReturnType, locals)
		}
	}
}

// The lookups below resolve a bare name, or the alias of an import, in the package whose source is being
// checked: this one, or the one that declares the generic struct being instantiated.

func (c *Checker) lookupTemplate(name string) *Template {
	var tm *Template
	if c.home != nil {
		tm = c.home.templates[name]
	} else {
		for i := len(c.typeScopes) - 1; i >= 0; i-- {
			sc := c.typeScopes[i]
			if lt := sc.templates[name]; lt != nil {
				return lt
			}
			if sc.types[name] != nil {
				return nil
			}
		}
		tm = c.templates[name]
	}
	if tm == nil && preludeNames[name] && c.prelude != nil {
		if _, shadowed := c.lookupNamedType(name); !shadowed {
			tm = c.prelude.templates[name]
		}
	}
	return tm
}

// PreludeAlias is the alias under which CheckWithImports receives the prelude's interface.
const PreludeAlias = ""

// preludeNames are the names of the prelude that every package sees without importing it.
var preludeNames = map[string]bool{"Option": true, "Result": true}

// isPrelude reports whether tm is Option or Result, which belong to every package.
func (tm *Template) isPrelude() bool {
	return tm.pkgPath == pkg.Prelude && preludeNames[tm.Name]
}

func (c *Checker) lookupNamedType(name string) (*Type, bool) {
	if c.home != nil {
		t, ok := c.home.types[name]
		return t, ok
	}
	for i := len(c.typeScopes) - 1; i >= 0; i-- {
		sc := c.typeScopes[i]
		if t, ok := sc.types[name]; ok {
			return t, true
		}
		if sc.templates[name] != nil {
			return nil, false
		}
	}
	t, ok := c.checked.NamedTypes[name]
	return t, ok
}

func (c *Checker) lookupTrait(name string) *TraitInfo {
	if alias, bare, ok := strings.Cut(name, "."); ok {
		ip, _ := c.lookupImport(alias)
		if ip == nil || alias == PreludeAlias {
			return nil
		}
		return ip.traits[bare]
	}
	if c.home == nil {
		return c.checked.Traits[name]
	}
	if tr := c.home.traits[name]; tr != nil {
		return tr
	}
	// A bare name is also how traits of imported packages are written.
	for _, alias := range slices.Sorted(maps.Keys(c.home.imports)) {
		if tr := c.home.imports[alias].traits[name]; tr != nil {
			return tr
		}
	}
	return c.builtinTraits[name]
}

func (c *Checker) lookupFn(name string) (*FnSig, bool) {
	if c.home != nil {
		sig, ok := c.importedFn(c.home, name)
		return sig, ok
	}
	if v, _, ok := c.resolveLocal(name); ok {
		if v.fnSig != nil {
			return v.fnSig, true
		}
		return nil, false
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
	if ok {
		c.usedImports[alias] = true
	}
	return ip, ok
}

// sourcePkg is the package whose source is being checked.
func (c *Checker) sourcePkg() string {
	if c.home != nil {
		return c.home.path
	}
	return c.pkgPath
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
	if expected != nil && (expected.Kind == KindStruct || expected.Kind == KindEnum) && expected.InstArgs != nil && c.templateOf(expected) == tm {
		return expected
	}
	c.diags.Add(e.Span, "cannot tell which %s<...> this builds: write %s<Type> { ... } or use it where the type is known (a typed let, a return, an argument)", tm.Name, tm.Name).WithCode(diag.CannotInfer)
	return Invalid
}

// staticCallTarget returns the type named by the receiver of `Receiver.f(...)` when that is a type
// rather than a value: a plain struct, or a generic struct with explicit or expected arguments, of this
// package or (as in `vec.Vec<i32>`) another one, or a Ptr with such arguments. It returns nil when the receiver is not
// a type name.
func (c *Checker) staticCallTarget(recv ast.Expr, name string, expected *Type) *Type {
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
	if recv.Kind == ast.ExprIdent && recv.Text == "Self" && c.curSelf != nil {
		return c.curSelf
	}
	if recv.Kind == ast.ExprIdent && c.typeParams != nil {
		if tp, ok := c.typeParams[recv.Text]; ok {
			return tp
		}
	}
	if recv.Kind == ast.ExprIdent && recv.Text == "Ptr" {
		if len(recv.TypeArgs) > 0 {
			return c.resolvePtr(recv.TypeArgs, recv.Span)
		}
		if expected != nil && expected.Kind == KindPtr {
			return expected
		}
		c.diags.Add(recv.Span, "cannot tell which Ptr<...> this makes: write Ptr<Type>.%s(...) or use it where the type is known (a typed let, a return, an argument)", name).WithCode(diag.CannotInfer)
		return Invalid
	}
	if recv.Kind == ast.ExprIdent {
		if _, isPkg := c.lookupImport(recv.Text); !isPkg {
			if pt := LookupPrimitive(recv.Text); pt != nil {
				if pt == Unit && !c.hasStaticMethod(pt, name) {
					return nil // unit also names a receiver value
				}
				return pt
			}
		}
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
	if tm != nil && tm.Enum {
		c.registerGeneric(tm)
		if v, _ := tm.Self.VariantByName(name); v != nil {
			return nil // a variant, as in Either<i32, str>.Left(4)
		}
	}
	if tm != nil {
		return c.genericInstanceFor(tm, recv, expected)
	}
	if t != nil && t.Kind == KindStruct {
		return t
	}
	if t != nil && t.Kind == KindEnum {
		if !c.ensureMembers(t) {
			return nil // let the variant checker diagnose the cycle
		}
		if v, _ := t.VariantByName(name); v != nil {
			return nil // an enum variant constructor
		}
		return t
	}
	return nil
}

func (c *Checker) hasStaticMethod(t *Type, name string) bool {
	if sig := t.Methods[name]; sig != nil {
		return !sig.HasSelf()
	}
	for _, impl := range c.checked.implsOf[t] {
		if sig := c.checked.Methods(impl)[name]; sig != nil && !sig.HasSelf() {
			return true
		}
	}
	return false
}

// fieldVisible reports whether the code being checked may name field f of struct t: a private field
// belongs to the package that declares the struct.
func (c *Checker) fieldVisible(t *Type, f *FieldInfo) bool {
	return f.Pub || t.DeclaringPkg() == c.sourcePkg()
}
