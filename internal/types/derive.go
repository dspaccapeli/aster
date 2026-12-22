package types

import (
	"aster-lang/internal/ast"
)

func (c *Checker) registerBuiltinTraits() {
	eqTrait := &TraitInfo{
		Name: "Eq",
		Methods: []*FnSig{
			{
				Name:      "eq",
				TraitName: "Eq",
				Params: []ParamInfo{
					{Mode: ast.ModeLet, IsSelf: true, Name: "self", Type: SelfType},
					{Mode: ast.ModeLet, Name: "other", Type: SelfType},
				},
				Return: Bool,
			},
		},
	}
	cloneTrait := &TraitInfo{
		Name: "Clone",
		Methods: []*FnSig{
			{
				Name:      "clone",
				TraitName: "Clone",
				Params: []ParamInfo{
					{Mode: ast.ModeLet, IsSelf: true, Name: "self", Type: SelfType},
				},
				Return: SelfType,
			},
		},
	}
	debugTrait := &TraitInfo{
		Name: "Debug",
		Methods: []*FnSig{
			{
				Name:      "debug_print",
				TraitName: "Debug",
				Params: []ParamInfo{
					{Mode: ast.ModeLet, IsSelf: true, Name: "self", Type: SelfType},
				},
				Return: Unit,
			},
		},
	}

	hashTrait := &TraitInfo{
		Name: "Hash",
		Methods: []*FnSig{
			{
				Name:      "hash",
				TraitName: "Hash",
				Params: []ParamInfo{
					{Mode: ast.ModeLet, IsSelf: true, Name: "self", Type: SelfType},
				},
				Return: U64,
			},
		},
	}

	for _, tr := range []*TraitInfo{eqTrait, cloneTrait, debugTrait, hashTrait} {
		c.checked.Traits[tr.Name] = tr
		c.checked.TraitOrder = append(c.checked.TraitOrder, tr)
		c.builtinTraits[tr.Name] = tr
	}

	c.checked.Traits["Sendable"] = sendableTrait
	c.builtinTraits["Sendable"] = sendableTrait

	// Register built-in Eq, Clone, Debug for all primitive types.
	prims := []*Type{Bool, I8, I16, I32, I64, Isize, U8, U16, U32, U64, Usize, F32, F64, Str}
	for _, pt := range prims {
		for _, tr := range []*TraitInfo{eqTrait, cloneTrait, debugTrait} {
			c.registerSynthesizedImpl(tr, pt, true, ast.Decl{})
		}
		// Floats have no Hash: NaN is not equal to itself, so it could never be found again.
		if pt != F32 && pt != F64 {
			c.registerSynthesizedImpl(hashTrait, pt, true, ast.Decl{})
		}
	}
}

func (c *Checker) registerSynthesizedImpl(tr *TraitInfo, target *Type, isBuiltin bool, d ast.Decl) {
	key := TraitImplKey{Trait: tr.Key(), Target: target.String()}
	if _, exists := c.checked.TraitImpls[key]; exists {
		if !isBuiltin {
			c.diags.Add(d.Span, "duplicate impl of trait %q for %q", tr.Name, target.Name)
		}
		return
	}
	methods := make(map[string]*FnSig)
	for _, tm := range tr.Methods {
		params := make([]ParamInfo, len(tm.Params))
		for i, p := range tm.Params {
			pt := p.Type
			if pt == SelfType {
				pt = target
			}
			params[i] = ParamInfo{Mode: p.Mode, IsSelf: p.IsSelf, Name: p.Name, Type: pt, Span: d.Span}
		}
		ret := tm.Return
		if ret == SelfType {
			ret = target
		}
		methods[tm.Name] = &FnSig{
			Name:      tm.Name,
			OwnerType: target,
			TraitName: tr.Name,
			DeclID:    ast.NoDecl,
			Params:    params,
			Return:    ret,
			Span:      d.Span,
		}
	}
	impl := &TraitImpl{
		PkgPath:     c.pkgPath,
		Trait:       tr,
		Target:      target,
		Methods:     methods,
		Synthesized: true,
		IsBuiltin:   isBuiltin,
		Span:        d.Span,
	}
	c.checked.TraitImpls[key] = impl
	c.checked.TraitImplOrder = append(c.checked.TraitImplOrder, impl)
}

func (c *Checker) processDerives(d ast.Decl) {
	target := c.checked.NamedTypes[d.Name]
	if target == nil {
		return
	}
	for _, attr := range d.Attrs {
		if attr.Name != "derive" {
			continue
		}
		for _, traitName := range attr.Args {
			switch traitName {
			case "Eq", "Clone", "Debug", "Hash":
				tr := c.builtinTraits[traitName]
				if !c.validateDeriveFields(d, target, traitName) {
					continue
				}
				c.registerSynthesizedImpl(tr, target, false, d)
			default:
				c.diags.Add(attr.Span, "unsupported @derive(%s); supported: Debug, Eq, Clone, Hash", traitName)
			}
		}
	}
}

func (c *Checker) validateDeriveFields(d ast.Decl, target *Type, traitName string) bool {
	ok := true
	checkField := func(name string, ft *Type) {
		if ft == nil || ft == Invalid {
			return
		}
		if !c.implements(ft, c.builtinTraits[traitName]) {
			c.diags.Add(d.Span, "cannot @derive(%s) for %q: field %q of type %s does not implement %s", traitName, target.Name, name, ft, traitName)
			ok = false
		}
	}
	for _, f := range target.Fields {
		checkField(f.Name, f.Type)
	}
	for _, v := range target.Variants {
		if v.Payload != nil {
			checkField(v.Name, v.Payload)
		}
	}
	return ok
}
