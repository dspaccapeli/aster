package types

import (
	"maps"

	"aster-lang/internal/ast"
	"aster-lang/internal/diag"
)

func (c *Checker) checkLocalDecl(did ast.DeclID) {
	d := c.file.Decls[did]
	c.checkAttrs(d)
	switch d.Kind {
	case ast.DeclStruct:
		if len(d.TypeParams) > 0 {
			c.checkLocalTemplate(did, d)
		} else {
			c.checkLocalStruct(did, d)
		}
	case ast.DeclEnum:
		if len(d.TypeParams) > 0 {
			c.checkLocalTemplate(did, d)
		} else {
			c.checkLocalEnum(did, d)
		}
	case ast.DeclFn:
		c.checkLocalFn(did, d)
	case ast.DeclConstAssert:
		c.checkConstAssert(d)
	}
}

func (c *Checker) checkNoPubFields(d ast.Decl) {
	for _, f := range d.Fields {
		if f.Pub {
			c.diags.Add(f.Span, "'pub' is not allowed on fields of local struct %q", d.Name)
		}
	}
}

func (c *Checker) checkDuplicateLocalType(d ast.Decl) bool {
	top := &c.typeScopes[len(c.typeScopes)-1]
	if top.types[d.Name] != nil || top.templates[d.Name] != nil {
		c.diags.Add(d.Span, "duplicate type %q in the same scope", d.Name).WithCode(diag.DuplicateName)
		return true
	}
	return false
}

func (c *Checker) checkLocalStruct(did ast.DeclID, d ast.Decl) {
	if c.checkDuplicateLocalType(d) {
		return
	}
	c.checkNoPubFields(d)
	c.nextLocalID++
	t := &Type{
		Kind:     KindStruct,
		PkgPath:  c.pkgPath,
		Name:     d.Name,
		BaseName: d.Name,
		IsCopy:   hasAttr(d.Attrs, "copy"),
		Methods:  make(map[string]*FnSig),
		LocalID:  c.nextLocalID,
	}
	t.Linear = hasAttr(d.Attrs, "linear")
	t.LinearDecl = t.Linear
	top := &c.typeScopes[len(c.typeScopes)-1]
	if top.types == nil {
		top.types = make(map[string]*Type)
	}
	top.types[d.Name] = t
	c.checked.LocalTypes[did] = t
	c.checked.TypeOrder = append(c.checked.TypeOrder, t)
	c.localDepth[t] = len(c.scopes) - 1

	savedTP, savedSelf := c.typeParams, c.curSelf
	c.typeParams, c.curSelf = nil, nil
	c.resolveStructFieldsFor(t, d)
	c.typeParams, c.curSelf = savedTP, savedSelf

	c.checkLayout(t)
	c.structDecls[t] = did
	c.validateCopyAttrFor(t, d)
	c.validateLinear(t, d)
	c.inferLocalStructTraits(t, d.Span)
	c.evalDefaultsFor(t, d)
}

func (c *Checker) checkLocalEnum(did ast.DeclID, d ast.Decl) {
	if c.checkDuplicateLocalType(d) {
		return
	}
	c.nextLocalID++
	t := &Type{
		Kind:     KindEnum,
		PkgPath:  c.pkgPath,
		Name:     d.Name,
		BaseName: d.Name,
		IsCopy:   hasAttr(d.Attrs, "copy"),
		Methods:  make(map[string]*FnSig),
		LocalID:  c.nextLocalID,
	}
	t.Linear = hasAttr(d.Attrs, "linear")
	t.LinearDecl = t.Linear
	top := &c.typeScopes[len(c.typeScopes)-1]
	if top.types == nil {
		top.types = make(map[string]*Type)
	}
	top.types[d.Name] = t
	c.checked.LocalTypes[did] = t
	c.checked.TypeOrder = append(c.checked.TypeOrder, t)
	c.localDepth[t] = len(c.scopes) - 1

	savedTP, savedSelf := c.typeParams, c.curSelf
	c.typeParams, c.curSelf = nil, nil
	c.resolveEnumVariantsFor(t, d)
	c.typeParams, c.curSelf = savedTP, savedSelf

	c.checkLayout(t)
	c.validateCopyAttrFor(t, d)
	c.validateLinear(t, d)
	c.inferLocalStructTraits(t, d.Span)
}

func (c *Checker) inferLocalStructTraits(t *Type, span diag.Span) {
	for _, tr := range c.structural {
		if c.checked.LookupTraitImpl(tr.Key(), t) != nil {
			continue
		}
		if v := c.structuralVerdict(t, nil, tr); v.ok {
			c.registerSynthesizedImpl(tr, t, span)
		} else {
			t.Lacks = withReason(t.Lacks, tr, v.why)
		}
	}
}

func (c *Checker) checkLocalTemplate(did ast.DeclID, d ast.Decl) {
	if c.checkDuplicateLocalType(d) {
		return
	}
	if d.Kind == ast.DeclStruct {
		c.checkNoPubFields(d)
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
	c.nextLocalID++
	tm := &Template{
		Name:    d.Name,
		Copy:    hasAttr(d.Attrs, "copy"),
		Linear:  hasAttr(d.Attrs, "linear"),
		Enum:    d.Kind == ast.DeclEnum,
		src:     c.file,
		decl:    did,
		params:  d.TypeParams,
		pkgPath: c.pkgPath,
		LocalID: c.nextLocalID,
	}
	top := &c.typeScopes[len(c.typeScopes)-1]
	if top.templates == nil {
		top.templates = make(map[string]*Template)
	}
	top.templates[d.Name] = tm
	// Keep the bindings visible here, including the template itself for recursion.
	// Later declarations can extend the live scopes before the template is instantiated.
	tm.scopes = make([]map[string]*localVar, len(c.scopes))
	tm.typeScopes = make([]typeScope, len(c.typeScopes))
	for i, scope := range c.scopes {
		tm.scopes[i] = maps.Clone(scope)
		tm.typeScopes[i] = typeScope{
			types:     maps.Clone(c.typeScopes[i].types),
			templates: maps.Clone(c.typeScopes[i].templates),
		}
	}
	c.localTmpls[tm.LocalID] = tm
	c.checked.Templates = append(c.checked.Templates, tm)

	c.registerGeneric(tm)

	if tm.Self != nil {
		c.validateLinear(tm.Self, d)
		c.checked.LocalTypes[did] = tm.Self
		c.localDepth[tm.Self] = len(c.scopes) - 1
		if d.Kind == ast.DeclStruct {
			c.evalDefaultsFor(tm.Self, d)
		}
	}
	for _, tr := range c.structural {
		if v := c.structuralVerdict(nil, tm, tr); v.ok {
			tm.Inferred = append(tm.Inferred, v.impl)
		} else {
			tm.Lacks = withReason(tm.Lacks, tr, v.why)
		}
	}
}

func (c *Checker) checkLocalFn(did ast.DeclID, d ast.Decl) {
	for _, attr := range d.Attrs {
		if attr.Name == "test" {
			c.diags.Add(attr.Span, "@test is only allowed on top-level functions")
		} else if attr.Name != "same_thread" {
			c.diags.Add(attr.Span, "unsupported attribute @%s on function %q", attr.Name, d.Name)
		}
	}
	savedTP, savedSelf := c.typeParams, c.curSelf
	c.typeParams, c.curSelf = nil, nil
	tparams := c.declareTypeParams(d.TypeParams)

	params := make([]ParamInfo, 0, len(d.Params))
	for _, p := range d.Params {
		if p.IsSelf {
			c.diags.Add(p.Span, "'self' parameter is only allowed in impl methods")
			continue
		}
		pt := c.resolveParamType(p.Type, p.Mode)
		params = append(params, ParamInfo{Mode: p.Mode, Name: p.Name, Type: pt, Span: p.Span})
	}
	ret := Unit
	if d.ReturnType != ast.NoType {
		ret = c.noSlice(c.resolveType(d.ReturnType), c.file.Types[d.ReturnType].Span, "be returned")
	}

	c.nextLocalID++
	sig := &FnSig{
		PkgPath:    c.pkgPath,
		Name:       d.Name,
		DeclID:     did,
		Panics:     d.Panics,
		Unsafe:     d.Unsafe,
		TypeParams: tparams,
		Params:     params,
		Return:     ret,
		LocalID:    c.nextLocalID,
		Span:       d.Span,
	}
	c.defineVar(d.Name, localVar{
		typ:   Invalid,
		fnSig: sig,
		span:  d.Span,
	})
	c.checked.DeclSigs[did] = sig
	c.checked.LocalFns = append(c.checked.LocalFns, did)

	savedFn := c.curFn
	savedSameThread := c.curSameThread
	savedUnsafe := c.unsafeDepth
	savedLoop := c.loopDepth
	savedLambdas := c.lambdas
	savedIdentFields := c.identFields
	savedFnBase := c.fnScopeBase

	c.curFn = sig
	c.curSameThread = hasAttr(d.Attrs, "same_thread")
	c.unsafeDepth = 0
	if d.Unsafe {
		c.unsafeDepth = 1
	}
	c.loopDepth = 0
	c.lambdas = nil
	c.identFields = nil
	c.fnScopeBase = len(c.scopes)

	c.pushScope()
	for _, p := range sig.Params {
		c.defineVar(p.Name, localVar{
			typ:     p.Type,
			mutable: p.Mode == ast.ModeInout,
			span:    p.Span,
		})
	}
	c.checkStmt(d.Body)
	if sig.Return != Unit && sig.Return != Invalid && !c.checked.Diverges(d.Body) {
		c.diags.Add(d.Span, "function %q returns %s, but it can reach its end without returning: add a `return` or `panic`", d.Name, sig.Return).WithCode(diag.MissingReturn)
	}
	c.popScope()

	c.curFn = savedFn
	c.curSelf = savedSelf
	c.curSameThread = savedSameThread
	c.unsafeDepth = savedUnsafe
	c.loopDepth = savedLoop
	c.lambdas = savedLambdas
	c.identFields = savedIdentFields
	c.fnScopeBase = savedFnBase
	c.typeParams = savedTP
}

func (c *Checker) reportOuterCapture(name string, span diag.Span) {
	fnName := ""
	if c.curFn != nil {
		fnName = c.curFn.Name
	}
	c.diags.Add(span, "local function %q cannot capture outer variable %q; pass it as a parameter or use a closure", fnName, name)
}

func (c *Checker) checkNoEscape(t *Type, minScope int, span diag.Span) bool {
	var escaped *Type
	anyType(t, func(x *Type) bool {
		if depth, ok := c.localDepth[x]; ok && depth >= minScope {
			escaped = x
			return true
		}
		if x.OriginLocalID > 0 {
			if tm := c.localTmpls[x.OriginLocalID]; tm != nil && tm.Self != nil {
				if depth, ok := c.localDepth[tm.Self]; ok && depth >= minScope {
					escaped = x
					return true
				}
			}
		}
		return false
	})
	if escaped != nil {
		c.diags.Add(span, "local type %s cannot escape its enclosing scope", escaped)
		return false
	}
	return true
}
