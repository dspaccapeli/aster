package types

import (
	"fmt"
	"strings"

	"aster-lang/internal/ast"
	"aster-lang/internal/diag"
)

func (c *Checker) registerTrait(d ast.Decl) {
	if _, exists := c.checked.Traits[d.Name]; exists {
		c.diags.Add(d.Span, "duplicate trait %q", d.Name).WithCode(diag.DuplicateName)
		return
	}
	var methods []*FnSig
	seen := make(map[string]bool)
	for _, mid := range d.Methods {
		md := c.file.Decls[mid]
		if seen[md.Name] {
			c.diags.Add(md.Span, "duplicate method %q in trait %q", md.Name, d.Name).WithCode(diag.DuplicateName)
			continue
		}
		seen[md.Name] = true
		if len(md.TypeParams) > 0 {
			c.diags.Add(md.Span, "trait method %s.%s cannot have type parameters of its own", d.Name, md.Name)
		}
		params := make([]ParamInfo, 0, len(md.Params))
		for i, p := range md.Params {
			var pt *Type
			if p.IsSelf {
				if i > 0 {
					c.diags.Add(p.Span, "'self' must be the first parameter")
				}
				pt = SelfType
			} else {
				pt = c.resolveParamType(p.Type, p.Mode)
			}
			params = append(params, ParamInfo{Mode: p.Mode, IsSelf: p.IsSelf, Name: p.Name, Type: pt, Span: p.Span})
		}
		ret := Unit
		if md.ReturnType != ast.NoType {
			ret = c.noSlice(c.resolveType(md.ReturnType), c.file.Types[md.ReturnType].Span, "be returned")
		}
		methods = append(methods, &FnSig{
			Name:      md.Name,
			TraitName: d.Name,
			DeclID:    mid,
			Params:    params,
			Return:    ret,
			Span:      md.Span,
		})
	}
	tr := &TraitInfo{PkgPath: c.pkgPath, Pub: d.Pub, Name: d.Name, Methods: methods, Span: d.Span}
	c.checked.Traits[d.Name] = tr
	c.checked.TraitOrder = append(c.checked.TraitOrder, tr)
}

func (c *Checker) registerTypeName(d ast.Decl) {
	if _, exists := c.checked.NamedTypes[d.Name]; exists {
		c.diags.Add(d.Span, "duplicate type %q", d.Name).WithCode(diag.DuplicateName)
		return
	}
	kind := KindStruct
	if d.Kind == ast.DeclEnum {
		kind = KindEnum
	}
	t := &Type{
		Kind:     kind,
		PkgPath:  c.pkgPath,
		Pub:      d.Pub,
		Name:     d.Name,
		BaseName: d.Name,
		IsCopy:   hasAttr(d.Attrs, "copy"),
		Methods:  make(map[string]*FnSig),
	}
	t.Linear = hasAttr(d.Attrs, "linear")
	t.LinearDecl = t.Linear
	c.checked.NamedTypes[d.Name] = t
	c.checked.TypeOrder = append(c.checked.TypeOrder, t)
}

func hasAttr(attrs []ast.Attr, name string) bool {
	for _, a := range attrs {
		if a.Name == name {
			return true
		}
	}
	return false
}

// validateDeclAttrs checks @copy and @linear on a struct or enum, whose parts and impls are known by now.
func (c *Checker) validateDeclAttrs(did ast.DeclID, d ast.Decl) {
	if tm := c.templates[d.Name]; tm != nil {
		if tm.decl == did {
			c.validateLinear(tm.Self, d)
		}
		return
	}
	if t := c.checked.NamedTypes[d.Name]; t != nil {
		c.validateCopyAttrFor(t, d)
		c.validateLinear(t, d)
	}
}

func (c *Checker) validateCopyAttrFor(t *Type, d ast.Decl) {
	if t == nil || !t.IsCopy {
		return
	}
	if t.HasDrop {
		c.diags.Add(d.Span, "type %q cannot be @copy because it implements Drop", d.Name)
	}
	t.forEachMember(func(what, name string, span diag.Span, typ **Type) bool {
		if *typ != Invalid && !(*typ).IsCopy {
			if what == "field" {
				c.diags.Add(span, "type %q cannot be @copy because field %q of type %s is not @copy", d.Name, name, *typ)
			} else {
				c.diags.Add(span, "type %q cannot be @copy because variant %q payload of type %s is not @copy", d.Name, name, *typ)
			}
		}
		return true
	})
}

// ensureMembers resolves a top-level struct or enum before an array length can use one of its constants.
func (c *Checker) ensureMembers(t *Type) bool {
	did, ok := c.structDecls[t]
	if !ok || t.LocalID > 0 {
		return true
	}
	if resolving, started := c.membersOf[t]; started {
		return !resolving
	}
	c.membersOf[t] = true
	c.inPackageDecl(func() {
		if d := c.file.Decls[did]; t.Kind == KindEnum {
			c.resolveEnumVariantsFor(t, d)
		} else {
			c.resolveStructFieldsFor(t, d)
		}
	})
	c.membersOf[t] = false
	return true
}

func (c *Checker) resolveStructFieldsFor(t *Type, d ast.Decl) {
	if t == nil {
		return
	}
	seen := make(map[string]bool)
	for _, f := range d.Fields {
		if seen[f.Name] {
			c.diags.Add(f.Span, "duplicate field %q in struct %q", f.Name, d.Name).WithCode(diag.DuplicateName)
			continue
		}
		seen[f.Name] = true
		ft := c.resolveType(f.Type)
		if ft.Kind == KindSlice {
			c.diags.Add(f.Span, "cannot store %s inside struct %q (slices are borrowed views)", ft, d.Name).WithCode(diag.BorrowEscapes)
		}
		t.Fields = append(t.Fields, FieldInfo{
			Pub:  f.Pub,
			Name: f.Name,
			Type: ft,
			Span: f.Span,
		})
	}
}

func (c *Checker) resolveEnumVariantsFor(t *Type, d ast.Decl) {
	if t == nil {
		return
	}
	seen := make(map[string]bool)
	for _, v := range d.Variants {
		if seen[v.Name] {
			c.diags.Add(v.Span, "duplicate variant %q in enum %q", v.Name, d.Name).WithCode(diag.DuplicateName)
			continue
		}
		seen[v.Name] = true
		var payload *Type
		if v.Payload != ast.NoType {
			payload = c.noSlice(c.resolveType(v.Payload), v.Span, "be stored in an enum")
		}
		t.Variants = append(t.Variants, VariantInfo{
			Name:    v.Name,
			Payload: payload,
			Span:    v.Span,
		})
	}
}

func (c *Checker) registerFn(did ast.DeclID, d ast.Decl) {
	if _, exists := c.checked.Fns[d.Name]; exists {
		c.diags.Add(d.Span, "duplicate function %q", d.Name).WithCode(diag.DuplicateName)
		return
	}
	if c.consts[d.Name] != nil {
		c.diags.Add(c.consts[d.Name].decl.Span, "constant %q has the same name as a function, type or import", d.Name).WithCode(diag.DuplicateName)
		delete(c.consts, d.Name)
	}
	tparams := c.declareTypeParams(d.TypeParams)
	foreign := d.Kind == ast.DeclExternFn && !IsRuntimeSymbol(d.Name)
	if foreign && len(tparams) > 0 {
		c.diags.Add(d.Span, "extern \"C\" function %q cannot be generic", d.Name)
	}
	sameThread := c.sameThread(d)
	params := make([]ParamInfo, 0, len(d.Params))
	for _, p := range d.Params {
		if p.IsSelf {
			c.diags.Add(p.Span, "'self' parameter is only allowed in impl methods")
			continue
		}
		// An extern "C" function may be lent a callable too: calling it is unsafe, and the C side must not keep it.
		pt := c.resolveParamType(p.Type, p.Mode)
		if d.Kind == ast.DeclExternFn && !sameThread {
			c.requireSendableForC(pt, p.Span, fmt.Sprintf("extern %q parameter %q", d.ABI, p.Name))
		}
		if foreign && p.Mode == ast.ModeInout {
			c.diags.Add(p.Span, "extern \"C\" parameter %q cannot use inout; pass a Ptr<T> instead", p.Name)
		}
		if foreign && !hasCType(pt) {
			c.diags.Add(p.Span, "extern \"C\" parameter %q: C has no type like %s; use a companion C adapter", p.Name, pt)
		}
		params = append(params, ParamInfo{Mode: p.Mode, Name: p.Name, Type: pt, Span: p.Span})
	}
	ret := Unit
	if d.ReturnType != ast.NoType {
		ret = c.noSlice(c.resolveType(d.ReturnType), c.file.Types[d.ReturnType].Span, "be returned")
		if foreign && ret == Str {
			c.diags.Add(c.file.Types[d.ReturnType].Span, "extern \"C\" function %q cannot return str directly; return Ptr<u8> or Ptr<unit> and convert", d.Name)
		}
		if foreign && !hasCType(ret) {
			c.diags.Add(c.file.Types[d.ReturnType].Span, "extern \"C\" function %q: C has no type like %s; use a companion C adapter", d.Name, ret)
		}
	}
	isTest := false
	for _, attr := range d.Attrs {
		if attr.Name == "test" {
			if len(attr.Args) > 0 {
				c.diags.Add(attr.Span, "@test does not take arguments")
			}
			isTest = true
		} else if attr.Name != "same_thread" {
			c.diags.Add(attr.Span, "unsupported attribute @%s on function %q", attr.Name, d.Name)
		}
	}
	if isTest {
		if c.fs != nil {
			pos := c.fs.Position(d.Span)
			if pos.File != "" && !strings.HasSuffix(pos.File, "_test.aster") {
				c.diags.Add(d.Span, "@test is only allowed in *_test.aster files")
			}
		}
		if d.Kind == ast.DeclExternFn {
			c.diags.Add(d.Span, "@test cannot be used on extern function %q", d.Name)
		}
		if len(tparams) > 0 {
			c.diags.Add(d.Span, "@test function %q cannot be generic", d.Name)
		}
		if len(params) > 0 {
			c.diags.Add(d.Span, "@test function %q cannot take parameters", d.Name)
		}
		if ret != Unit {
			c.diags.Add(d.Span, "@test function %q cannot return a value", d.Name)
		}
		if d.Unsafe {
			c.diags.Add(d.Span, "@test function %q cannot be unsafe; use an unsafe block inside it instead", d.Name)
		}
	}
	c.typeParams = nil
	sig := &FnSig{
		PkgPath:    c.pkgPath,
		Pub:        d.Pub,
		Name:       d.Name,
		DeclID:     did,
		IsExtern:   d.Kind == ast.DeclExternFn,
		IsTest:     isTest,
		Panics:     d.Panics && !isTest && d.Name != "main", // nothing in Aster calls those
		Unsafe:     d.Unsafe,
		ABI:        d.ABI,
		TypeParams: tparams,
		Params:     params,
		Return:     ret,
		Span:       d.Span,
	}
	c.checked.Fns[d.Name] = sig
	c.checked.DeclSigs[did] = sig
}

func (c *Checker) registerImpl(d ast.Decl) {
	// Coherence rule (D11): an impl lives in the type's package or the trait's package.
	// Inherent impls and Drop always live in the type's own package.
	var target *Type
	var ok bool
	if path, name := splitQualified(d.Name); path != "" {
		if d.TraitName == "" {
			c.diags.Add(d.Span, "coherence violation: cannot add inherent methods to foreign type %q (must be in the type's defining package)", d.Name).WithCode(diag.Coherence)
			return
		}
		if d.TraitName == "Drop" {
			c.diags.Add(d.Span, "coherence violation: cannot implement Drop for foreign type %q (must be in the type's defining package)", d.Name).WithCode(diag.Coherence)
			return
		}
		tr := c.lookupTrait(d.TraitName)
		if tr == nil {
			c.recordUndefined(d.TraitName)
			c.diags.Add(d.Span, "unknown trait %q", d.TraitName).WithCode(diag.UndefinedName)
			return
		}
		if tr.PkgPath != c.pkgPath {
			c.diags.Add(d.Span, "coherence violation: cannot implement foreign trait %q for foreign type %q (either the trait or the type must be defined in this package)", d.TraitName, d.Name).WithCode(diag.Coherence)
			return
		}
		ip, found := c.lookupImport(path)
		if !found {
			c.diags.Add(d.Span, "unknown imported package %q", path).WithCode(diag.UndefinedName)
			return
		}
		target, ok = ip.types[name]
		if !ok {
			c.diags.Add(d.Span, "type %q is not exported by package %q", name, path).WithCode(diag.NotExported)
			return
		}
		c.registerMethods(d, target)
		return
	}
	target, ok = c.checked.NamedTypes[d.Name]
	if !ok {
		if pt := LookupPrimitive(d.Name); pt != nil && d.TraitName != "" && d.TraitName != "Drop" {
			// A built-in type belongs to no package, so only the trait's own package may implement the trait for it.
			if tr := c.lookupTrait(d.TraitName); tr != nil && tr.PkgPath != "" && tr.PkgPath != c.pkgPath {
				c.diags.Add(d.Span, "coherence violation: trait %q can be implemented for %s only in its own package, %s", tr.Name, pt, tr.PkgPath).WithCode(diag.Coherence)
				return
			}
			target = pt
			ok = true
		}
	}
	if !ok {
		c.recordUndefined(d.Name)
		c.diags.Add(d.Span, "impl target type %q not found%s", d.Name, c.typeHint(d.Name)).WithCode(diag.UndefinedName)
		return
	}
	if target.PkgPath != "" && target.PkgPath != c.pkgPath {
		c.diags.Add(d.Span, "coherence violation: cannot implement trait %q for foreign type %q", d.TraitName, d.Name).WithCode(diag.Coherence)
		return
	}
	c.registerMethods(d, target)
}

// declareTypeParams puts the type parameters of a function in scope, as c.typeParams, and returns them.
func (c *Checker) declareTypeParams(tps []ast.TypeParam) []*Type {
	if len(tps) == 0 {
		return nil
	}
	c.typeParams = make(map[string]*Type, len(tps))
	return c.addTypeParams(tps, 0)
}

// addTypeParams adds type parameters to those in scope, numbered from first on: a method's own come after those of
// its generic type.
func (c *Checker) addTypeParams(tps []ast.TypeParam, first int) []*Type {
	var tparams []*Type
	for j, tp := range tps {
		i := first + j
		var bounds []*TraitInfo
		for _, b := range tp.Bounds() {
			if tr := c.lookupTrait(b); tr != nil {
				bounds = append(bounds, tr)
			} else {
				c.recordUndefined(b)
				c.diags.Add(tp.Span, "unknown trait bound %q", b).WithCode(diag.UndefinedName)
			}
		}
		if c.typeParams[tp.Name] != nil {
			c.diags.Add(tp.Span, "duplicate type parameter %q", tp.Name).WithCode(diag.DuplicateName)
		}
		bounds, send := splitSendable(bounds)
		tpt := &Type{Kind: KindTypeParam, Name: tp.Name, TypeParamIndex: i, Bounds: bounds, Sendable: send, Linear: tp.Linear}
		c.typeParams[tp.Name] = tpt
		tparams = append(tparams, tpt)
	}
	return tparams
}

// registerMethods adds the methods of an impl block to its target type.
func (c *Checker) registerMethods(d ast.Decl, target *Type) {
	c.addMethods(d, target, nil)
}

// addMethods checks the method signatures of impl block d for target. Without gi it adds them to target; with gi, the
// impl block of a generic struct, it collects them there, generic over gi's type parameters.
func (c *Checker) addMethods(d ast.Decl, target *Type, gi *GenericImpl) {
	savedSelf := c.curSelf
	c.curSelf = target
	defer func() { c.curSelf = savedSelf }()

	var tparams []*Type
	if gi != nil {
		tparams = gi.Params
	}
	inherent := target.Methods
	if gi != nil {
		inherent = make(map[string]*FnSig)
	}
	var traitInfo *TraitInfo
	traitName, traitPkg := d.TraitName, ""
	if d.TraitName != "" && d.TraitName != "Drop" {
		tr := c.lookupTrait(d.TraitName)
		if tr == nil {
			c.recordUndefined(d.TraitName)
			c.diags.Add(d.Span, "unknown trait %q", d.TraitName).WithCode(diag.UndefinedName)
			return
		}
		traitInfo, traitName, traitPkg = tr, tr.Name, tr.PkgPath
	}

	implMethods := make(map[string]*FnSig)
	for _, mid := range d.Methods {
		md := c.file.Decls[mid]
		// A method may have type parameters of its own (`fn push<T: Display>(inout self, v: T)`), except in a trait impl,
		// whose methods take the trait's signatures. On a generic type they come after the type's own: Mutex<T>.lock<R>
		// has T at 0 and R at 1.
		mtparams := tparams
		var outer map[string]*Type // the scope to restore after the signature: the generic type's, or nil
		if len(md.TypeParams) > 0 {
			if d.TraitName != "" {
				c.diags.Add(md.Span, "a method of a trait impl cannot have type parameters of its own")
				continue
			}
			if gi == nil {
				mtparams = c.declareTypeParams(md.TypeParams)
			} else {
				outer = c.typeParams
				c.typeParams = make(map[string]*Type, len(outer)+len(md.TypeParams))
				for k, v := range outer {
					c.typeParams[k] = v
				}
				mtparams = append(append([]*Type(nil), tparams...), c.addTypeParams(md.TypeParams, len(tparams))...)
			}
		}
		params := make([]ParamInfo, 0, len(md.Params))
		for _, p := range md.Params {
			var pt *Type
			if p.IsSelf {
				pt = target
			} else {
				pt = c.resolveParamType(p.Type, p.Mode)
			}
			params = append(params, ParamInfo{
				Mode:   p.Mode,
				IsSelf: p.IsSelf,
				Name:   p.Name,
				Type:   pt,
				Span:   p.Span,
			})
		}
		ret := Unit
		if md.ReturnType != ast.NoType {
			ret = c.resolveType(md.ReturnType)
			if !md.Borrow {
				ret = c.noSlice(ret, c.file.Types[md.ReturnType].Span, "be returned")
			}
		}
		sig := &FnSig{
			PkgPath:    c.sourcePkg(),
			Pub:        md.Pub,
			Unsafe:     md.Unsafe,
			Panics:     md.Panics && d.TraitName == "", // a trait's method is also called through its witness table
			Name:       md.Name,
			OwnerType:  target,
			TraitName:  traitName,
			TraitPkg:   traitPkg,
			DeclID:     mid,
			TypeParams: mtparams,
			Params:     params,
			Return:     ret,
			Span:       md.Span,
		}
		if len(md.TypeParams) > 0 {
			c.typeParams = outer
		}
		if c.home == nil {
			c.checked.DeclSigs[mid] = sig // the body is checked and compiled here
		}

		if md.Borrow && md.Name != "borrow[]" {
			if d.TraitName != "" {
				c.diags.Add(md.Span, "a borrow accessor belongs in an inherent impl, not a trait impl")
				continue
			}
			if len(params) == 0 || !params[0].IsSelf || (params[0].Mode != ast.ModeLet && params[0].Mode != ast.ModeInout) {
				c.diags.Add(md.Span, "borrow accessor %q must take `self` or `inout self` first", md.Name)
				continue
			}
			// A Slice<T> is a view of what self holds. Anything else is a place in self: the body yields a Ptr<T> to it.
			sig.View = true
			if ret.Kind != KindSlice && ret != Invalid {
				sig.Borrow = true
				sig.PlaceType = ret
				sig.Return = c.checked.InternPtr(ret)
			}
		} else if md.Borrow {
			// borrow [i: I](self) -> T: the body yields a Ptr<T> to the element; `value[i]` is the place it points at.
			if d.TraitName != "" {
				c.diags.Add(md.Span, "a borrow accessor belongs in an inherent impl, not a trait impl")
				continue
			}
			sig.Borrow = true
			sig.PlaceType = ret
			sig.Return = c.checked.InternPtr(ret)
			if _, exists := inherent[md.Name]; exists {
				c.diags.Add(md.Span, "duplicate borrow accessor on type %q", target.Name).WithCode(diag.DuplicateName)
				continue
			}
			inherent[md.Name] = sig
			if gi != nil {
				gi.Methods = append(gi.Methods, sig)
			}
			continue
		}

		if d.TraitName != "" && md.Unsafe {
			c.diags.Add(md.Span, "trait method %q cannot be unsafe", md.Name)
			continue
		}

		if d.TraitName == "Drop" {
			if md.Name != "drop" {
				c.diags.Add(md.Span, "Drop trait only defines method 'drop', got %q", md.Name)
				continue
			}
			if len(params) != 1 || !params[0].IsSelf || params[0].Mode != ast.ModeInout || ret != Unit {
				c.diags.Add(md.Span, "Drop.drop must have signature fn drop(inout self)")
				continue
			}
			if gi != nil {
				gi.Drop = true
				gi.Methods = append(gi.Methods, sig)
				continue
			}
			if target.HasDrop {
				c.diags.Add(md.Span, "duplicate Drop implementation for %q", target.Name).WithCode(diag.DuplicateName)
				continue
			}
			target.HasDrop = true
			target.DropFn = sig
		} else if traitInfo != nil {
			expected := traitInfo.MethodByName(md.Name)
			if expected == nil {
				c.diags.Add(md.Span, "method %q is not a member of trait %q", md.Name, traitInfo.Name).WithCode(diag.ImplMismatch)
				continue
			}
			if len(params) != len(expected.Params) {
				c.diags.Add(md.Span, "method %q in impl %s for %s has %d param(s), trait expects %d", md.Name, traitInfo.Name, target.Name, len(params), len(expected.Params)).WithCode(diag.ImplMismatch)
			} else {
				for i, ep := range expected.Params {
					wantT := c.checked.SubstituteSelf(ep.Type, target)
					if params[i].IsSelf != ep.IsSelf {
						if ep.IsSelf {
							c.diags.Add(params[i].Span, "method %q in impl %s for %s must take self as its first parameter", md.Name, traitInfo.Name, target.Name).WithCode(diag.ImplMismatch)
						} else {
							c.diags.Add(params[i].Span, "method %q in impl %s for %s must not take self (trait %s declares it as a static method)", md.Name, traitInfo.Name, target.Name, traitInfo.Name).WithCode(diag.ImplMismatch)
						}
					} else if params[i].Mode != ep.Mode || params[i].Type != wantT {
						c.diags.Add(params[i].Span, "parameter %d of %q has (%s), trait %s expects (%s)", i+1, md.Name, modedType(params[i].Mode, params[i].Type), traitInfo.Name, modedType(ep.Mode, wantT)).WithCode(diag.ImplMismatch)
					} else if got, want := params[i].SourceName(), ep.SourceName(); got != want && got != "_" && want != "_" {
						// A call through a bound names the trait's parameters, so the same name must not mean another one here.
						c.diags.Add(params[i].Span, "parameter %d of %q is called %q, but %q in trait %s: use the same name, or `_` to ignore it", i+1, md.Name, got, want, traitInfo.Name).WithCode(diag.ImplMismatch)
					}
				}
			}
			wantRet := c.checked.SubstituteSelf(expected.Return, target)
			if ret != wantRet {
				c.diags.Add(md.Span, "method %q returns %s, trait %s expects %s", md.Name, ret, traitInfo.Name, wantRet).WithCode(diag.ImplMismatch)
			}
			implMethods[md.Name] = sig
			if gi != nil {
				gi.Methods = append(gi.Methods, sig)
			}
		} else {
			if _, exists := inherent[md.Name]; exists {
				c.diags.Add(md.Span, "duplicate method %q on type %q", md.Name, target.Name).WithCode(diag.DuplicateName)
				continue
			}
			inherent[md.Name] = sig
			if gi != nil {
				gi.Methods = append(gi.Methods, sig)
			}
		}
	}

	if len(d.Methods) == 1 && c.file.Decls[d.Methods[0]].Written {
		c.asked = append(c.asked, &asked{traitInfo, target, d.Span})
	}
	// An imported generic type may ask for Decode, which its package wrote.
	asks := traitInfo == c.preludeTrait("Encode") || traitInfo == c.preludeTrait("Decode") && c.home != nil
	if traitInfo != nil && len(d.Methods) == 0 && asks && (target.Kind == KindStruct || target.Kind == KindEnum) {
		c.askForImpl(d.Span, traitInfo, target, gi)
		return
	}
	if traitInfo != nil {
		for _, req := range traitInfo.Methods {
			if _, ok := implMethods[req.Name]; !ok {
				c.diags.Add(d.Span, "missing method %q in impl %s for %s", req.Name, traitInfo.Name, target.Name).WithCode(diag.ImplMismatch)
			}
		}
		if traitInfo == sendableTrait {
			c.registerVouch(d, target, gi)
			return
		}
		if gi != nil {
			gi.Trait = traitInfo
			return
		}
		key := implKey(traitInfo, target)
		if _, exists := c.checked.TraitImpls[key]; exists {
			c.diags.Add(d.Span, "duplicate impl of trait %q for %q", traitInfo.Name, target.Name).WithCode(diag.DuplicateName)
			return
		}
		c.checked.addImpl(key, &TraitImpl{
			PkgPath: c.pkgPath,
			Trait:   traitInfo,
			Target:  target,
			methods: implMethods,
			Span:    d.Span,
		})
	}
}

// resolveParamType resolves the type of a parameter taken by the given mode, of a function, a method or a function type.
func (c *Checker) resolveParamType(tid ast.TypeID, mode ast.ParamMode) *Type {
	t := c.resolveType(tid)
	if mode == ast.ModeSink {
		t = c.noSlice(t, c.file.Types[tid].Span, "be taken with `sink`")
	}
	return c.checked.asParam(mode, t)
}

func (c *Checker) resolveType(tid ast.TypeID) *Type {
	if tid == ast.NoType {
		return Unit
	}
	te := c.file.Types[tid]
	if te.Kind == ast.TypeFn || te.Kind == ast.TypeCFn {
		return c.resolveFnType(te)
	}
	if te.Kind == ast.TypeArray {
		elem := c.noSlice(c.resolveType(te.Args[0]), te.Span, "be an array element")
		length, ok := c.evalArrayLen(te.LenExpr, te.Span)
		if elem == Invalid || !ok {
			return Invalid
		}
		if c.file == c.checked.File {
			c.checked.arrayLens[tid] = length
		}
		return c.checked.InternArray(elem, length)
	}
	switch te.Name {
	case "Slice":
		if len(te.Args) != 1 {
			c.diags.Add(te.Span, "Slice expects 1 type argument, got %d", len(te.Args)).WithCode(diag.ArgumentCount)
			return Invalid
		}
		elem := c.noSlice(c.resolveType(te.Args[0]), te.Span, "be a slice element")
		if elem == Invalid {
			return Invalid
		}
		return c.checked.InternSlice(elem)
	case "Ptr":
		return c.resolvePtr(te.Args, te.Span)
	}

	if te.Pkg != "" {
		ip, ok := c.lookupImport(te.Pkg)
		if !ok {
			c.diags.Add(te.Span, "unknown imported package %q", te.Pkg).WithCode(diag.UndefinedName)
			return Invalid
		}
		if t, ok := ip.types[te.Name]; ok {
			if len(te.Args) > 0 {
				c.diags.Add(te.Span, "type %q does not take type arguments", te.Name)
				return Invalid
			}
			return t
		}
		if ip.templates[te.Name] == nil {
			c.diags.Add(te.Span, "type %q is not exported by package %q", te.Name, te.Pkg).WithCode(diag.NotExported)
			return Invalid
		}
		return c.resolveInstance(ip.templates[te.Name], te)
	}
	if tm := c.lookupTemplate(te.Name); tm != nil {
		return c.resolveInstance(tm, te)
	}
	if t := c.plainType(te.Name); t != nil {
		if len(te.Args) > 0 {
			c.diags.Add(te.Span, "type %q does not take type arguments", te.Name)
			return Invalid
		}
		return t
	}
	c.recordUndefined(te.Name)
	c.diags.Add(te.Span, "unknown type %q%s", te.Name, c.typeHint(te.Name)).WithCode(diag.UndefinedName)
	return Invalid
}

// resolvePtr resolves Ptr<args>, written as a type or before `.alloc(n)` and `.null()`.
func (c *Checker) resolvePtr(args []ast.TypeID, span diag.Span) *Type {
	if len(args) != 1 {
		c.diags.Add(span, "Ptr expects 1 type argument, got %d", len(args)).WithCode(diag.ArgumentCount)
		return Invalid
	}
	elem := c.noSlice(c.resolveType(args[0]), span, "be stored behind a Ptr")
	if elem == Invalid {
		return Invalid
	}
	return c.checked.InternPtr(elem)
}

func (c *Checker) resolveInstance(tm *Template, te ast.TypeExpr) *Type {
	args := make([]*Type, len(te.Args))
	for i, a := range te.Args {
		if args[i] = c.resolveType(a); args[i] == Invalid {
			return Invalid
		}
	}
	return c.instantiate(tm, args, te.Span)
}

// resolveFnType resolves a function type to an owned callable, or to a C function pointer.
func (c *Checker) resolveFnType(te ast.TypeExpr) *Type {
	params := make([]ParamInfo, 0, len(te.Args))
	valid := true
	for i, a := range te.Args {
		p := ParamInfo{Mode: te.ParamModes[i], Type: c.resolveParamType(a, te.ParamModes[i])}
		valid = valid && p.Type != Invalid
		params = append(params, p)
	}
	ret := Unit
	if te.ReturnType != ast.NoType {
		ret = c.noSlice(c.resolveType(te.ReturnType), te.Span, "be returned")
	}
	if !valid || ret == Invalid {
		return Invalid
	}
	if te.Kind == ast.TypeFn {
		return c.checked.InternFn(KindFnOwned, Calling{te.Invoke, te.Sendable, te.Linear}, params, ret)
	}
	for i, p := range params {
		if p.Mode != ast.ModeLet {
			c.diags.Add(c.file.Types[te.Args[i]].Span, "an extern \"C\" fn parameter cannot be %s: C knows no modes; pass a Ptr<T> to let C change a value", p.Mode)
			valid = false
		} else if !passesThroughC(p.Type) {
			c.diags.Add(c.file.Types[te.Args[i]].Span, "an extern \"C\" fn cannot take %s: use numbers, bool, Ptr<T> or another extern \"C\" fn", p.Type)
			valid = false
		}
	}
	if ret != Unit && !passesThroughC(ret) {
		c.diags.Add(c.file.Types[te.ReturnType].Span, "an extern \"C\" fn cannot return %s: use numbers, bool, Ptr<T> or another extern \"C\" fn", ret)
		valid = false
	}
	if !valid {
		return Invalid
	}
	return c.checked.InternFn(KindCFn, Calling{}, params, ret)
}

// CanBeCFunctionPointer reports whether a named function can be used as an extern "C" fn value.
// Such a function needs a single address across packages.
func (s *FnSig) CanBeCFunctionPointer() bool {
	if s.OwnerType != nil || s.IsExtern || s.Unsafe || len(s.TypeParams) != 0 || s.Return != Unit && !passesThroughC(s.Return) {
		return false
	}
	for _, p := range s.Params {
		if p.Mode != ast.ModeLet || !passesThroughC(p.Type) {
			return false
		}
	}
	return true
}

// passesThroughC reports whether t is the same type in a C function pointer's signature as in Aster's, so that an Aster
// function can be called through it without a conversion. A str or a struct passed by value is not: a call to a foreign
// function converts those one by one.
func passesThroughC(t *Type) bool {
	return t.IsNumeric() || t == Bool || t.Kind == KindCFn || t.Kind == KindPtr && !ContainsTypeParam(t) && hasCType(t)
}

// hasCType reports whether a C library's function can take or return a t.
func hasCType(t *Type) bool {
	if t == nil {
		return true // already reported
	}
	switch t.Kind {
	case KindEnum, KindSlice, KindArray:
		return false
	case KindStruct:
		if !t.IsCopy || t.InstArgs != nil || len(t.Fields) == 0 {
			return false
		}
		for _, f := range t.Fields {
			if !f.Type.IsNumeric() && f.Type.Kind != KindBool && !f.Type.isOpaquePtr() {
				return false
			}
		}
	case KindPtr:
		// Shared memory requires a known layout. Struct pointers are opaque handles only.
		elem := t.Elem
		for elem.Kind == KindPtr {
			elem = elem.Elem
		}
		return elem.Kind != KindStruct || (len(elem.Fields) == 0 && elem.InstArgs == nil)
	}
	return true
}

// maxInstanceName bounds the spelled-out name of a generic instance. A generic struct that mentions a larger
// instance of itself, such as `struct G<T> { p: Ptr<G<Option<T>>> }`, would otherwise be instantiated forever.
const maxInstanceName = 1000

// checkLayouts reports every type that contains itself by value, which would make it infinitely large. The
// offending member's type becomes Invalid, so that later passes can walk types without looping.
func (c *Checker) checkLayouts() {
	c.fieldsReady = true
	for _, t := range c.checked.TypeOrder {
		c.checkLayout(t)
	}
}

// layoutStep is one member on the path from a type to a type stored inside it.
type layoutStep struct {
	owner  *Type
	member string
	span   diag.Span
	typ    **Type // the member's type, to be cleared if it closes a cycle
}

func (c *Checker) checkLayout(t *Type) {
	c.walkLayout(t, nil)
}

func (c *Checker) walkLayout(t *Type, path []layoutStep) {
	if t == nil || c.layoutDone[t] {
		return
	}
	if t.Kind == KindArray {
		if t.ArrayLen > 0 {
			c.walkLayout(t.Elem, path)
		}
		return
	}
	if t.Kind != KindStruct && t.Kind != KindEnum {
		return
	}
	for i := range path {
		if path[i].owner == t {
			c.reportCycle(path[i:])
			return
		}
	}
	t.forEachMember(func(_, member string, span diag.Span, typ **Type) bool {
		c.walkLayout(*typ, append(path[:len(path):len(path)], layoutStep{t, member, span, typ}))
		return true
	})
	c.layoutDone[t] = true
}

func (c *Checker) reportCycle(cycle []layoutStep) {
	// Skip prelude Option/Result wrapper steps so the cycle diagnostic starts on a user-declared type.
	first := 0
	for cycle[first].owner.IsOption || cycle[first].owner.IsResult {
		first++
	}
	var steps []string
	for i := range cycle {
		s := cycle[(first+i)%len(cycle)]
		if !s.owner.IsOption && !s.owner.IsResult {
			steps = append(steps, s.owner.String()+"."+s.member)
		}
	}
	s := cycle[first]
	c.diags.Add(s.span, "type %s contains itself (through %s), so it would be infinitely large; keep it behind a Ptr", s.owner, strings.Join(steps, " and "))
	*s.typ = Invalid
}
