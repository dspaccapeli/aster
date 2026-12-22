package types

import (
	"fmt"
	"sort"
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
	// Self is the struct applied to its own type parameters, as the code that drops any instance sees it.
	Self *Type
	// Impls are its impl blocks, in source order.
	Impls []*GenericImpl

	src     *ast.File // the file holding decl and impls (another package's file for an imported template)
	decl    ast.DeclID
	params  []ast.TypeParam
	impls   []ast.DeclID
	pkgPath string
	home    *importedPkg // the package that declares it, or nil for the one being checked
	state   int          // 0: impls not registered yet, 1: being registered, 2: registered
	waiting []*Type      // instances created while its impls were being registered
}

// GenericImpl is one impl block of a generic struct, such as `impl<T: Eq> Eq for Vec<T>`.
type GenericImpl struct {
	Params  []*Type    // its type parameters, with their bounds
	Target  *Type      // the struct applied to the impl's target arguments
	Trait   *TraitInfo // the trait it implements, or nil for an inherent impl or Drop
	Drop    bool
	Methods []*FnSig // generic over Params, in source order
	Span    diag.Span
	// Derived is an impl written by @derive, such as `impl<T: Eq> Eq for Pair<T>`: its methods have no declaration, and
	// code generation writes their bodies.
	Derived bool
}

// inTemplate runs f with names resolved as in the declaration of tm: bindings give its type parameters (or an
// impl's), and the rest is looked up in the package that declares it.
func (c *Checker) inTemplate(tm *Template, bindings map[string]*Type, f func()) {
	savedTP, savedHome, savedAllow, savedFile := c.typeParams, c.home, c.allowClosureType, c.file
	c.typeParams, c.home, c.allowClosureType, c.file = bindings, tm.home, false, tm.src
	f()
	c.typeParams, c.home, c.allowClosureType, c.file = savedTP, savedHome, savedAllow, savedFile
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
	seen := map[string]bool{}
	what := "generic struct"
	if d.Kind == ast.DeclEnum {
		what = "generic enum"
	}
	for _, tp := range d.TypeParams {
		if seen[tp.Name] {
			c.diags.Add(tp.Span, "duplicate type parameter %q", tp.Name)
		}
		if len(tp.Bounds()) > 0 {
			c.diags.Add(tp.Span, "trait bounds belong on impl blocks, not on %s %q", what, d.Name)
		}
		seen[tp.Name] = true
	}
	tm := &Template{
		Name: d.Name, Pub: d.Pub, Copy: hasAttr(d.Attrs, "copy"), Enum: d.Kind == ast.DeclEnum,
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
		c.diags.Add(span, "%s %s expects %d type argument(s), got %d", tm.what(), tm.Name, len(tm.params), len(args))
		return Invalid
	}
	names := make([]string, len(args))
	generic := false
	for i, a := range args {
		if a.Kind == KindClosure {
			c.diags.Add(span, "a closure type cannot be a type argument")
			return Invalid
		}
		if c.noSlice(a, span, "be a type argument") == Invalid {
			return Invalid
		}
		names[i] = a.String()
		generic = generic || ContainsTypeParam(a)
	}
	name := tm.Name + "<" + strings.Join(names, ", ") + ">"
	if tm.home != nil && !tm.isPrelude() {
		name = tm.pkgPath + "." + name
	}
	key := name + typeParamKey(args...)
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
		Kind:      kind,
		OriginPkg: tm.pkgPath,
		Pub:       tm.Pub,
		Name:      name,
		BaseName:  tm.Name,
		InstArgs:  args,
		IsCopy:    tm.Copy && !generic, // in generic code every T is move-only
		Methods:   make(map[string]*FnSig),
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
				c.diags.Add(v.Span, "duplicate variant %q in enum %q", v.Name, tm.Name)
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
				c.diags.Add(f.Span, "duplicate field %q in struct %q", f.Name, tm.Name)
				continue
			}
			seen[f.Name] = true
			ft := c.resolveType(f.Type)
			if ft.Kind == KindSlice {
				c.diags.Add(f.Span, "cannot store %s inside struct %q (slices are borrowed views)", ft, tm.Name)
			}
			if !ft.IsCopy {
				inst.IsCopy = false // like Rust's derive(Copy): Pair<i32> is @copy, Pair<str> is not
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
	if c.boundsReady && c.resolvingInst == 0 && len(c.boundedImpls) > 0 {
		c.flushBoundedImpls()
	}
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

// registerGeneric registers the impl blocks of tm, once: their type parameters, targets and generic method signatures.
func (c *Checker) registerGeneric(tm *Template) {
	if tm.state != 0 {
		return
	}
	tm.state = 1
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
			c.diags.Add(gi.Span, "duplicate impl of %s for %s", what, tm.Name)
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
					c.diags.Add(m.Span, "duplicate %s on type %q", what, tm.Name)
				}
				inherent[m.Name] = true
			}
		}
		tm.Impls = append(tm.Impls, gi)
	}
	for _, attr := range tm.src.Decls[tm.decl].Attrs {
		if attr.Name != "derive" {
			continue
		}
		for _, name := range attr.Args {
			tr := c.builtinTraits[name]
			if name == "Eq" || name == "Clone" || name == "Debug" || name == "Hash" {
				if traits[tr] {
					c.diags.Add(attr.Span, "duplicate impl of %s for %s", name, tm.Name)
					continue
				}
				traits[tr] = true
				if gi := c.deriveGeneric(tm, tr, attr.Span); gi != nil {
					tm.Impls = append(tm.Impls, gi)
				}
			} else if tm.home == nil {
				c.diags.Add(attr.Span, "unsupported @derive(%s); supported: Debug, Eq, Clone, Hash", name)
			}
		}
	}
	self := make([]*Type, len(tm.params))
	for i, tp := range tm.params {
		self[i] = &Type{Kind: KindTypeParam, Name: tp.Name, TypeParamIndex: i}
	}
	tm.Self = c.instantiate(tm, self, diag.Span{})
	tm.state = 2
	for len(tm.waiting) > 0 {
		inst := tm.waiting[0]
		tm.waiting = tm.waiting[1:]
		c.addInstanceMethods(tm, inst)
	}
}

func (c *Checker) registerGenericImpl(tm *Template, id ast.DeclID) *GenericImpl {
	d := tm.src.Decls[id]
	gi := &GenericImpl{Span: d.Span}
	bindings := map[string]*Type{}
	ok := true
	c.inTemplate(tm, nil, func() {
		for i, tp := range d.TypeParams {
			var bounds []*TraitInfo
			for _, b := range tp.Bounds() {
				if tr := c.lookupTrait(b); tr != nil {
					bounds = append(bounds, tr)
				} else {
					c.diags.Add(tp.Span, "unknown trait bound %q", b)
				}
			}
			if bindings[tp.Name] != nil {
				c.diags.Add(tp.Span, "duplicate type parameter %q", tp.Name)
			}
			bounds, send := splitSendable(bounds)
			t := &Type{Kind: KindTypeParam, Name: tp.Name, TypeParamIndex: i, Bounds: bounds, Sendable: send}
			bindings[tp.Name] = t
			gi.Params = append(gi.Params, t)
		}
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

// deriveGeneric is the impl that @derive(tr) writes for tm: tr for every instance whose arguments have tr, as in
// `impl<A: Eq, B: Eq> Eq for Pair<A, B>`. Whether the fields have tr too is checked by checkDerived.
func (c *Checker) deriveGeneric(tm *Template, tr *TraitInfo, span diag.Span) *GenericImpl {
	gi := &GenericImpl{Trait: tr, Span: span, Derived: true}
	for i, tp := range tm.params {
		gi.Params = append(gi.Params, &Type{Kind: KindTypeParam, Name: tp.Name, TypeParamIndex: i, Bounds: []*TraitInfo{tr}})
	}
	if gi.Target = c.instantiate(tm, gi.Params, span); gi.Target == Invalid {
		return nil
	}
	for _, m := range tr.Methods {
		sig := &FnSig{
			PkgPath:    tm.pkgPath,
			Pub:        true,
			Name:       m.Name,
			OwnerType:  gi.Target,
			TraitName:  tr.Name,
			DeclID:     ast.NoDecl,
			TypeParams: gi.Params,
			Return:     m.Return,
			Span:       span,
		}
		if sig.Return == SelfType {
			sig.Return = gi.Target
		}
		for _, p := range m.Params {
			if p.Type == SelfType {
				p.Type = gi.Target
			}
			p.Span = span
			sig.Params = append(sig.Params, p)
		}
		gi.Methods = append(gi.Methods, sig)
	}
	return gi
}

// checkDerived reports the fields and payloads of a generic type declared here that lack a trait it derives, given
// that its type arguments have it.
func (c *Checker) checkDerived(tm *Template) {
	for _, gi := range tm.Impls {
		if !gi.Derived {
			continue
		}
		check := func(name string, t *Type) {
			if t != nil && t != Invalid && !c.satisfies(t, gi.Trait) {
				c.diags.Add(gi.Span, "cannot @derive(%s) for %q: %q of type %s does not implement %s", gi.Trait.Name, tm.Name, name, t, gi.Trait.Name)
			}
		}
		for _, f := range gi.Target.Fields {
			check(f.Name, f.Type)
		}
		for _, v := range gi.Target.Variants {
			check(v.Name, v.Payload)
		}
	}
}

// mentions reports whether any of ts mentions the type parameter p.
func mentions(ts []*Type, p *Type) bool {
	for _, t := range ts {
		if strings.Contains(typeParamKey(t), fmt.Sprintf("@%p", p)) {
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
		for _, p := range gi.Params {
			bounded = bounded || len(p.Bounds) > 0 || p.Sendable
		}
		switch {
		case !bounded:
			c.addInstanceImpl(gi, inst, bindings)
		case c.boundsReady && c.resolvingInst == 0:
			c.addBoundedImpl(gi, inst, bindings)
		default:
			// A recursive argument's fields may still be under construction.
			gi := gi
			c.boundedImpls = append(c.boundedImpls, func() { c.addBoundedImpl(gi, inst, bindings) })
		}
	}
}

// addBoundedImpl adds an impl such as `impl<T: Eq> Vec<T>` if the arguments have the traits it asks for. Otherwise the
// instance does without its methods, and remembers why.
func (c *Checker) addBoundedImpl(gi *GenericImpl, inst *Type, bindings []*Type) {
	missing := ""
	for i, p := range gi.Params {
		if p.Sendable && missing == "" {
			if why := whyNotSendable(bindings[i]); why != "" {
				missing = fmt.Sprintf("%s is not Sendable: %s", bindings[i], why)
			}
		}
		for _, tr := range p.Bounds {
			if t := bindings[i]; missing == "" && t != Invalid && !c.satisfies(t, tr) {
				missing = fmt.Sprintf("%s does not implement %s", t, tr.Name)
			}
		}
	}
	if missing == "" {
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

func (c *Checker) flushBoundedImpls() {
	c.boundsReady = true
	for len(c.boundedImpls) > 0 {
		f := c.boundedImpls[0]
		c.boundedImpls = c.boundedImpls[1:]
		f()
	}
}

// addInstanceImpl adds the methods of gi to inst, whose arguments bind gi's type parameters as bindings says.
func (c *Checker) addInstanceImpl(gi *GenericImpl, inst *Type, bindings []*Type) {
	methods := make(map[string]*FnSig)
	for _, g := range gi.Methods {
		s := c.instanceSig(g, inst, bindings)
		switch {
		case gi.Drop:
			inst.HasDrop, inst.DropFn = true, s
		case gi.Trait != nil:
			methods[g.Name] = s
		default:
			inst.Methods[g.Name] = s
		}
	}
	if gi.Trait == nil {
		return
	}
	key := implKey(gi.Trait, inst)
	if c.checked.TraitImpls[key] != nil {
		return
	}
	impl := &TraitImpl{PkgPath: c.pkgPath, Trait: gi.Trait, Target: inst, Methods: methods, Span: gi.Span}
	c.checked.TraitImpls[key] = impl
	c.checked.TraitImplOrder = append(c.checked.TraitImplOrder, impl)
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
	key := implKey(tr, t)
	if c.provingBounds[key] {
		return true // a type that holds itself behind a pointer
	}
	c.provingBounds[key] = true
	defer delete(c.provingBounds, key)

	tm := c.templateOf(t)
	c.registerGeneric(tm)
	for _, gi := range tm.Impls {
		bindings := make([]*Type, len(gi.Params))
		if gi.Trait != tr || !c.unify(gi.Target, t, bindings) {
			continue
		}
		ok := true
		for i, p := range gi.Params {
			if p.Sendable {
				ok = ok && bindings[i] != nil && whyNotSendable(bindings[i]) == ""
			}
			for _, need := range p.Bounds {
				ok = ok && bindings[i] != nil && c.satisfies(bindings[i], need)
			}
		}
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

// checkExportable reports what the fields and method signatures of a `pub` generic struct use that other packages
// cannot see: they resolve them when they use the struct. Method bodies are compiled here, and may use anything.
func (c *Checker) checkExportable(tm *Template) {
	if !tm.Pub {
		return
	}
	report := func(span diag.Span, what, name string) {
		c.diags.Add(span, "%s %s is pub, so its fields, payloads and method signatures cannot use the private %s %q: other packages see them", tm.what(), tm.Name, what, name)
	}
	var checkType func(tid ast.TypeID, locals map[string]bool)
	checkType = func(tid ast.TypeID, locals map[string]bool) {
		if tid == ast.NoType {
			return
		}
		te := tm.src.Types[tid]
		if te.Kind == ast.TypeNamed && te.Pkg == "" && !locals[te.Name] {
			if t := c.checked.NamedTypes[te.Name]; t != nil && t.PkgPath == c.pkgPath && !t.Pub {
				report(te.Span, "type", te.Name)
			} else if other := c.templates[te.Name]; other != nil && !other.Pub {
				report(te.Span, "type", te.Name)
			}
		}
		for _, a := range te.Args {
			checkType(a, locals)
		}
		if te.Kind == ast.TypeFn || te.Kind == ast.TypeClosure || te.Kind == ast.TypeOwned || te.Kind == ast.TypeOnce {
			checkType(te.ReturnType, locals)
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
	t, ok := c.checked.NamedTypes[name]
	return t, ok
}

func (c *Checker) lookupTrait(name string) *TraitInfo {
	if alias, bare, ok := strings.Cut(name, "."); ok {
		ip := c.imported[alias]
		if c.home != nil {
			ip = c.home.imports[alias]
		}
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
	if recv.Kind == ast.ExprIdent && recv.Text == "Ptr" {
		if len(recv.TypeArgs) > 0 {
			return c.resolvePtr(recv.TypeArgs, recv.Span)
		}
		if expected != nil && expected.Kind == KindPtr {
			return expected
		}
		c.diags.Add(recv.Span, "cannot tell which Ptr<...> this makes: write Ptr<Type>.%s(...) or use it where the type is known (a typed let, a return, an argument)", name)
		return Invalid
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
