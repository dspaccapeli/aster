package types

import (
	"fmt"
	"slices"
	"strings"

	"aster-lang/internal/ast"
	"aster-lang/internal/diag"
	"aster-lang/internal/pkg"
)

// Eq, Hash, Clone and core.Display are structural traits: a struct or enum implements each of them when everything it
// holds does (SPEC §6.1). An impl that its package writes comes first, and a type with a Drop of its own gets none of
// them, since it may stand for something that comparing or copying its fields does not compare or copy, as a file
// descriptor does.
//
// Whether a declaration has a trait is decided here, once per declaration and trait, after every explicit impl is
// known. The answer goes in the package's interface, so importers do not work it out again. A decision that needs
// itself, as Eq for `struct Node { children: Vec<Node> }` does, is no: only what can be shown without assuming it
// counts. All parts have to have the trait, so everything that led to such a circle is no as well, whichever of its
// types is looked at first.

func builtinTrait(name string, ret *Type, params ...ParamInfo) *TraitInfo {
	m := &FnSig{
		Name:      strings.ToLower(name),
		TraitName: name,
		Params:    append([]ParamInfo{{Mode: ast.ModeLet, IsSelf: true, Name: "self", Type: SelfType}}, params...),
		Return:    ret,
	}
	return &TraitInfo{Name: name, Methods: []*FnSig{m}}
}

func (c *Checker) registerBuiltinTraits() {
	eq := builtinTrait("Eq", Bool, ParamInfo{Mode: ast.ModeLet, Name: "other", Type: SelfType})
	clone := builtinTrait("Clone", SelfType)
	hash := builtinTrait("Hash", U64)
	for _, tr := range []*TraitInfo{eq, clone, hash} {
		c.checked.Traits[tr.Name] = tr
		c.checked.TraitOrder = append(c.checked.TraitOrder, tr)
		c.builtinTraits[tr.Name] = tr
	}
	c.checked.Traits["Sendable"] = sendableTrait
	c.builtinTraits["Sendable"] = sendableTrait

	for _, pt := range []*Type{Unit, Bool, I8, I16, I32, I64, Isize, U8, U16, U32, U64, Usize, F32, F64, Str} {
		c.registerSynthesizedImpl(eq, pt, diag.Span{}).IsBuiltin = true
		c.registerSynthesizedImpl(clone, pt, diag.Span{}).IsBuiltin = true
		// Floats have no Hash: NaN is not equal to itself, so it could never be found again.
		if pt != F32 && pt != F64 {
			c.registerSynthesizedImpl(hash, pt, diag.Span{}).IsBuiltin = true
		}
	}
}

// findStructuralTraits lists the structural traits, once this package's traits are known. Source that is checked
// without std/core has no Display.
func (c *Checker) findStructuralTraits() {
	c.structural = []*TraitInfo{c.builtinTraits["Eq"], c.builtinTraits["Hash"], c.builtinTraits["Clone"]}
	if display := c.preludeTrait("Display"); display != nil {
		c.structural = append(c.structural, display)
	}
}

// preludeTrait is the trait that std/core declares as name, whether or not this package imports it, or nil if the source
// is checked without std/core. A trait of the same name in another package is a different one.
func (c *Checker) preludeTrait(name string) *TraitInfo {
	if c.pkgPath == pkg.Prelude {
		return c.checked.Traits[name]
	}
	if c.prelude == nil {
		return nil
	}
	return c.prelude.traits[name]
}

// preludeFn is the function that std/core declares as name.
func (c *Checker) preludeFn(name string) *FnSig {
	if c.pkgPath == pkg.Prelude {
		return c.checked.Fns[name]
	}
	sig, _ := c.importedFn(c.prelude, name)
	return sig
}

// registerSynthesizedImpl adds the impl of tr for target whose methods code generation writes.
func (c *Checker) registerSynthesizedImpl(tr *TraitInfo, target *Type, span diag.Span) *TraitImpl {
	fill := func() map[string]*FnSig {
		methods := make(map[string]*FnSig)
		for _, tm := range tr.Methods {
			methods[tm.Name] = c.synthesizedSig(tr, tm, target, span)
		}
		return methods
	}
	impl := &TraitImpl{PkgPath: c.pkgPath, Trait: tr, Target: target, fill: fill, Synthesized: true, Span: span}
	c.checked.addImpl(implKey(tr, target), impl)
	return impl
}

// synthesizedSig is method m of trait tr as a method of target that has no declaration.
func (c *Checker) synthesizedSig(tr *TraitInfo, m *FnSig, target *Type, span diag.Span) *FnSig {
	sig := &FnSig{
		Pub:       true,
		Name:      m.Name,
		OwnerType: target,
		TraitName: tr.Name,
		TraitPkg:  tr.PkgPath,
		DeclID:    ast.NoDecl,
		Return:    c.checked.SubstituteSelf(m.Return, target),
		Span:      span,
	}
	for _, p := range m.Params {
		p.Type = c.checked.SubstituteSelf(p.Type, target)
		p.Span = span
		sig.Params = append(sig.Params, p)
	}
	return sig
}

// structuralKey names a decision: about trait for the declared type typ, or for the generic one tm.
type structuralKey struct {
	typ   *Type
	tm    *Template
	trait *TraitInfo
}

// verdict is whether a declaration has a structural trait.
type verdict struct {
	done bool
	ok   bool
	why  string       // if not ok: completes "T does not implement Trait: ..."
	impl *GenericImpl // if ok, for a generic declaration
}

// decision is a verdict being worked out.
type decision struct {
	verdict *verdict
	part    string // the field or variant being looked at, such as Node.children
	circle  string // if the verdict needs itself: the parts it does so through
}

const onlyExplicit = "only an explicit impl can provide it"

// structuralVerdict decides whether the declaration typ or tm, which has no explicit impl of tr, implements it.
func (c *Checker) structuralVerdict(typ *Type, tm *Template, tr *TraitInfo) *verdict {
	key := structuralKey{typ, tm, tr}
	if v := c.verdicts[key]; v != nil {
		if !v.done {
			c.noteCircle(v)
		}
		return v
	}
	v := &verdict{}
	c.verdicts[key] = v
	d := &decision{verdict: v}
	c.deciding = append(c.deciding, d)
	c.decide(d, key)
	v.done = true
	c.deciding = c.deciding[:len(c.deciding)-1]
	c.flushIfSettled()
	return v
}

// noteCircle records, for every decision from v's on, that it needs itself.
func (c *Checker) noteCircle(v *verdict) {
	first := slices.IndexFunc(c.deciding, func(d *decision) bool { return d.verdict == v })
	circle := c.deciding[first:]
	for i, d := range circle {
		if d.circle != "" {
			continue
		}
		var parts []string
		for j := range circle {
			if part := circle[(i+j)%len(circle)].part; part != "" {
				parts = append(parts, part)
			}
		}
		d.circle = strings.Join(parts, " and ")
	}
}

// decide works out d, the decision that key names.
func (c *Checker) decide(d *decision, key structuralKey) {
	v, tr := d.verdict, key.trait
	eq, hash := c.builtinTraits["Eq"], c.builtinTraits["Hash"]
	t, name := key.typ, ""
	hasDrop, ownEq := false, false
	linear := key.tm != nil && key.tm.Linear || t != nil && t.LinearDecl
	if tm := key.tm; tm != nil {
		if tm.home != nil {
			// Its package decided. The interface says what it found.
			if bounds, ok := tm.inferred[tr.Key()]; ok {
				v.ok, v.impl = true, c.inferredImpl(tm, tr, bounds)
			}
			v.why = tm.Lacks[tr.Key()]
			return
		}
		name = tm.Name
		hasDrop = slices.ContainsFunc(tm.Impls, func(gi *GenericImpl) bool { return gi.Drop })
		ownEq = tm.implOf(eq) != nil
	} else {
		name = t.Name
		hasDrop = t.HasDrop
		impl := c.checked.LookupTraitImpl(eq.Key(), t)
		ownEq = impl != nil && !impl.Synthesized
	}
	switch {
	case hasDrop:
		v.why = "it has a Drop of its own, so " + onlyExplicit
		return
	case linear:
		v.why = "it is @linear, so " + onlyExplicit
		return
	case tr == hash && ownEq:
		v.why = "it has an Eq of its own, which its Hash must agree with, so " + onlyExplicit
		return
	case tr == hash:
		if ev := c.structuralVerdict(key.typ, key.tm, eq); !ev.ok {
			v.why = "it does not implement Eq, which Hash needs" + because(ev.why)
			return
		}
	}

	given := "" // what a generic impl knows of its type parameters
	if key.tm != nil {
		bounds := []*TraitInfo{tr}
		if tr == hash {
			bounds = []*TraitInfo{eq, hash}
		}
		if v.impl = c.inferredImpl(key.tm, tr, bounds); v.impl == nil {
			return
		}
		t = v.impl.Target
		var ps []string
		for _, p := range v.impl.Params {
			ps = append(ps, p.Name+": "+boundNames(bounds))
		}
		given = " when only " + strings.Join(ps, ", ") + " is known"
	}

	missing, inCircle := "", false
	part := func(what, member string, pt *Type) {
		if missing != "" || pt == nil {
			return
		}
		d.part = name + "." + member
		known := d.circle
		d.circle = ""
		ok, why := c.has(pt, tr)
		if d.circle != "" {
			inCircle = true // look on: a part that lacks the trait for good is the better reason
		} else {
			d.circle = known
			if !ok {
				if !ContainsTypeParam(pt) {
					given = ""
				}
				missing = fmt.Sprintf("its %s %q of type %s does not implement %s%s%s", what, member, pt, tr.Name, given, because(why))
			}
		}
	}
	t.forEachMember(func(what, name string, _ diag.Span, typ **Type) bool {
		part(what, name, *typ)
		return true
	})
	switch {
	case missing != "":
		v.why = missing
	case inCircle:
		v.why = fmt.Sprintf("that would depend on itself, through %s, so %s", d.circle, onlyExplicit)
	default:
		v.ok = true
	}
	if !v.ok {
		v.impl = nil
	}
}

func because(why string) string {
	if why == "" {
		return ""
	}
	return ": " + why
}

func boundNames(bounds []*TraitInfo) string {
	names := make([]string, len(bounds))
	for i, b := range bounds {
		names[i] = b.Name
	}
	return strings.Join(names, " + ")
}

// inferredImpl is the impl of tr that a generic type gets: for every instance whose type arguments all have bounds, as
// in `impl<A: Eq, B: Eq> Eq for Pair<A, B>`.
func (c *Checker) inferredImpl(tm *Template, tr *TraitInfo, bounds []*TraitInfo) *GenericImpl {
	span := tm.src.Decls[tm.decl].Span
	gi := &GenericImpl{Trait: tr, Span: span}
	for i, tp := range tm.params {
		gi.Params = append(gi.Params, &Type{Kind: KindTypeParam, Name: tp.Name, TypeParamIndex: i, Bounds: bounds, Linear: tp.Linear})
	}
	if gi.Target = c.instantiate(tm, gi.Params, span); gi.Target == Invalid {
		return nil
	}
	for _, m := range tr.Methods {
		sig := c.synthesizedSig(tr, m, gi.Target, span)
		sig.PkgPath, sig.TypeParams = tm.pkgPath, gi.Params
		gi.Methods = append(gi.Methods, sig)
	}
	return gi
}

// inferImpls decides every structural trait of the types declared here and adds the impls they get.
func (c *Checker) inferImpls() {
	if c.preludeTrait("Display") != nil {
		c.checked.PushSyntax = c.preludeFn("push_syntax")
	}
	for _, did := range c.file.Top {
		d := c.file.Decls[did]
		if d.Kind != ast.DeclStruct && d.Kind != ast.DeclEnum {
			continue
		}
		if tm := c.templates[d.Name]; tm != nil && tm.decl == did {
			for _, tr := range c.structural {
				if tm.implOf(tr) != nil {
					continue
				}
				if v := c.structuralVerdict(nil, tm, tr); v.ok {
					tm.Inferred = append(tm.Inferred, v.impl)
				} else {
					tm.Lacks = withReason(tm.Lacks, tr, v.why)
				}
			}
			continue
		}
		t := c.checked.NamedTypes[d.Name]
		if t == nil || len(d.TypeParams) > 0 {
			continue // a duplicate, already reported
		}
		for _, tr := range c.structural {
			if c.checked.LookupTraitImpl(tr.Key(), t) != nil {
				continue
			}
			if v := c.structuralVerdict(t, nil, tr); v.ok {
				c.registerSynthesizedImpl(tr, t, d.Span)
			} else {
				t.Lacks = withReason(t.Lacks, tr, v.why)
			}
		}
	}
}

func withReason(m map[string]string, tr *TraitInfo, why string) map[string]string {
	if m == nil {
		m = make(map[string]string)
	}
	m[tr.Key()] = why
	return m
}

// has reports whether t has trait tr. If it does not, why completes "t does not implement tr: ...", or is empty when
// there is nothing to add. It does not depend on which instances have been given their methods so far.
func (c *Checker) has(t *Type, tr *TraitInfo) (ok bool, why string) {
	switch {
	case t == nil || t.Kind == KindInvalid:
		return true, "" // already reported
	case t.Kind == KindTypeParam:
		return t.HasBound(tr), ""
	case c.checked.LookupTraitImpl(tr.Key(), t) != nil:
		c.checked.Methods(c.checked.LookupTraitImpl(tr.Key(), t)) // so that code generation knows the types they mention
		return true, ""
	case t.Kind == KindArray:
		if slices.Contains(c.structural, tr) || tr == c.preludeTrait("Encode") || tr == c.preludeTrait("Decode") {
			ok, why := c.has(t.Elem, tr)
			if ok {
				c.ensureArrayImpl(t, tr)
				return true, ""
			}
			return false, fmt.Sprintf("its element type %s does not implement %s%s", t.Elem, tr.Name, because(why))
		}
		return false, ""
	case t.Kind != KindStruct && t.Kind != KindEnum:
		return false, ""
	case t.InstArgs != nil:
		ok, why := c.instanceHas(t, tr)
		if ok {
			c.unfilled = append(c.unfilled, implKey(tr, t)) // as above, once it has the impl
		}
		return ok, why
	case t.Imported || !slices.Contains(c.structural, tr):
		return false, t.Lacks[tr.Key()]
	}
	v := c.structuralVerdict(t, nil, tr)
	return v.ok, v.why
}

func (c *Checker) ensureArrayImpl(t *Type, tr *TraitInfo) {
	if tr == c.preludeTrait("Decode") {
		c.checked.ReadArray = c.preludeFn("read_array")
	}
	if c.checked.LookupTraitImpl(tr.Key(), t) != nil {
		return // the signatures of its element's methods mention it, and asked for it
	}
	if !ContainsTypeParam(t) {
		impl := c.registerSynthesizedImpl(tr, t, diag.Span{})
		impl.IsBuiltin = true
		c.checked.Methods(impl)
		return
	}

	// All [T; N] of a given trait and length share one method, taking T's descriptor
	// and trait witness just like the inferred methods of a generic struct.
	for _, gi := range c.checked.ArrayImpls {
		if gi.Trait == tr && gi.Target.ArrayLen == t.ArrayLen {
			c.addArrayImpl(gi, t)
			return
		}
	}
	elem := &Type{Kind: KindTypeParam, Name: "T", Bounds: []*TraitInfo{tr}}
	target := c.checked.InternArray(elem, t.ArrayLen)
	gi := &GenericImpl{Trait: tr, Target: target, Params: []*Type{elem}}
	c.checked.ArrayImpls = append(c.checked.ArrayImpls, gi) // first, since the signature may mention types that ask for it
	g := c.synthesizedSig(tr, tr.Methods[0], target, diag.Span{})
	g.PkgPath, g.TypeParams = c.pkgPath, gi.Params
	gi.Methods = []*FnSig{g}
	c.addArrayImpl(gi, t)
}

// addArrayImpl adds gi, which all arrays of one length share, for t.
func (c *Checker) addArrayImpl(gi *GenericImpl, t *Type) {
	c.addInstanceImpl(gi, t, []*Type{t.Elem})
	if len(gi.Methods) > 0 { // otherwise the call that makes gi goes on, and only the types that it mentions ask
		c.checked.Methods(c.checked.LookupTraitImpl(gi.Trait.Key(), t))
	}
}

func (c *Checker) instanceHas(t *Type, tr *TraitInfo) (ok bool, why string) {
	tm := c.templateOf(t)
	c.registerGeneric(tm)
	if gi := tm.implOf(tr); gi != nil {
		bindings := make([]*Type, len(gi.Params))
		if !c.unify(gi.Target, t, bindings) {
			return false, fmt.Sprintf("its impl is for %s", gi.Target)
		}
		return c.boundsHold(gi, bindings)
	}
	if !slices.Contains(c.structural, tr) {
		return false, ""
	}
	v := c.structuralVerdict(nil, tm, tr)
	if !v.ok {
		return false, v.why
	}
	return c.boundsHold(v.impl, t.InstArgs)
}

// boundsHold reports whether the types bound to gi's type parameters have the traits it asks for, and if not, why.
func (c *Checker) boundsHold(gi *GenericImpl, bindings []*Type) (ok bool, why string) {
	for i, p := range gi.Params {
		if bindings[i].Linear && !p.Linear {
			return false, fmt.Sprintf("%s, and it may drop its %s", WhyLinear(bindings[i]), p.Name)
		}
		if p.Sendable {
			if why := whyNotSendable(bindings[i]); why != "" {
				return false, fmt.Sprintf("%s is not Sendable: %s", bindings[i], why)
			}
		}
		for _, tr := range p.Bounds {
			if ok, why := c.has(bindings[i], tr); !ok {
				return false, fmt.Sprintf("%s does not implement %s%s", bindings[i], tr.Name, because(why))
			}
		}
	}
	return true, ""
}

// addInferredImpls gives inst, an instance of tm, the structural traits that its arguments allow.
func (c *Checker) addInferredImpls(tm *Template, inst *Type) {
	for _, tr := range c.structural {
		if tm.implOf(tr) == nil {
			if v := c.structuralVerdict(nil, tm, tr); v.ok {
				c.addBoundedImpl(v.impl, inst, inst.InstArgs)
			}
		}
	}
}

// implOf is tm's explicit impl of tr, or nil. It stands for the whole generic type, also for instances that do not
// meet its bounds: they get no other.
func (tm *Template) implOf(tr *TraitInfo) *GenericImpl {
	for _, gi := range tm.Impls {
		if gi.Trait == tr {
			return gi
		}
	}
	return nil
}

// asked is an impl without methods, `impl core.Encode for T {}`, whose methods the compiler writes. Unlike an inferred impl
// it counts as there from the start, like one with methods, so a type may lead back to itself and may have a Drop.
type asked struct {
	trait  *TraitInfo
	target *Type
	span   diag.Span
}

// askForImpl registers such an impl of tr for target, or, for a generic type, completes gi.
func (c *Checker) askForImpl(span diag.Span, tr *TraitInfo, target *Type, gi *GenericImpl) {
	if c.home == nil {
		c.asked = append(c.asked, &asked{tr, target, span})
	}
	if gi == nil {
		if c.checked.LookupTraitImpl(tr.Key(), target) != nil {
			c.diags.Add(span, "duplicate impl of trait %q for %q", tr.Name, target.Name).WithCode(diag.DuplicateName)
			return
		}
		c.registerSynthesizedImpl(tr, target, span)
		return
	}
	gi.Trait, gi.Asked = tr, true
	for _, m := range tr.Methods {
		sig := c.synthesizedSig(tr, m, target, span)
		sig.PkgPath, sig.TypeParams = c.sourcePkg(), gi.Params
		gi.Methods = append(gi.Methods, sig)
	}
}

// checkAsked reports what keeps the compiler from writing the impls that were asked for.
func (c *Checker) checkAsked() {
	for _, a := range c.asked {
		if a.trait == c.preludeTrait("Decode") && a.target.Linear {
			c.diags.Add(a.span, "cannot write %s for %s: %s, and an error would drop what was read of it", a.trait.Name, a.target, WhyLinear(a.target)).WithCode(diag.NotImplemented)
			continue
		}
		part := func(what, name string, t *Type) {
			if t == nil {
				return
			}
			if ok, why := c.has(t, a.trait); !ok {
				c.diags.Add(a.span, "cannot write %s for %s: its %s %q of type %s does not implement %s%s", a.trait.Name, a.target, what, name, t, a.trait.Name, because(why)).WithCode(diag.NotImplemented)
			}
		}
		a.target.forEachMember(func(what, name string, _ diag.Span, typ **Type) bool {
			part(what, name, *typ)
			return true
		})
	}
}
