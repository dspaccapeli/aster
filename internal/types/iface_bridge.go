package types

import (
	"sort"
	"strings"

	"aster-lang/internal/ast"
	"aster-lang/internal/pkg"
)

type importedPkg struct {
	path   string
	types  map[string]*Type
	traits map[string]*TraitInfo
	fns    map[string]*FnSig
}

func (c *Checker) loadImports(imports map[string]*pkg.Interface) {
	c.imported = make(map[string]*importedPkg)
	if len(imports) == 0 {
		return
	}

	// Sort aliases for deterministic loading.
	aliases := make([]string, 0, len(imports))
	for a := range imports {
		aliases = append(aliases, a)
	}
	sort.Strings(aliases)

	// Pass 1: register exported types and traits.
	for _, alias := range aliases {
		iface := imports[alias]
		ip := &importedPkg{
			path:   iface.PkgPath,
			types:  make(map[string]*Type),
			traits: make(map[string]*TraitInfo),
			fns:    make(map[string]*FnSig),
		}
		c.imported[alias] = ip

		for _, s := range iface.Structs {
			ip.types[s.Name] = &Type{
				Kind:     KindStruct,
				PkgPath:  iface.PkgPath,
				Pub:      true,
				Name:     s.Name,
				BaseName: s.Name,
				IsCopy:   s.IsCopy,
				HasDrop:  s.HasDrop,
				Methods:  make(map[string]*FnSig),
			}
		}
		for _, en := range iface.Enums {
			ip.types[en.Name] = &Type{
				Kind:     KindEnum,
				PkgPath:  iface.PkgPath,
				Pub:      true,
				Name:     en.Name,
				BaseName: en.Name,
				IsCopy:   en.IsCopy,
				HasDrop:  en.HasDrop,
				Methods:  make(map[string]*FnSig),
			}
		}
		for _, tr := range iface.Traits {
			ti := &TraitInfo{
				PkgPath: iface.PkgPath,
				Pub:     true,
				Name:    tr.Name,
			}
			ip.traits[tr.Name] = ti
			if _, exists := c.checked.Traits[tr.Name]; !exists {
				c.checked.Traits[tr.Name] = ti
			}
		}
	}

	// Pass 2: resolve fields, variants, trait methods, fns, and trait impls.
	for _, alias := range aliases {
		iface := imports[alias]
		ip := c.imported[alias]

		var resolveIfaceType func(name string, tparams map[string]*Type) *Type
		resolveIfaceType = func(name string, tparams map[string]*Type) *Type {
			if strings.HasPrefix(name, "Fn(") {
				arrowIdx := strings.LastIndex(name, ") -> ")
				if arrowIdx > 0 {
					inner := name[3:arrowIdx]
					var params []ParamInfo
					if strings.TrimSpace(inner) != "" {
						for _, part := range strings.Split(inner, ",") {
							part = strings.TrimSpace(part)
							mode := ast.ModeLet
							if strings.HasPrefix(part, "sink ") {
								mode = ast.ModeSink
								part = strings.TrimPrefix(part, "sink ")
							} else if strings.HasPrefix(part, "inout ") {
								mode = ast.ModeInout
								part = strings.TrimPrefix(part, "inout ")
							}
							params = append(params, ParamInfo{Mode: mode, Type: resolveIfaceType(part, tparams)})
						}
					}
					return c.checked.InternClosure(params, resolveIfaceType(name[arrowIdx+5:], tparams))
				}
			}
			if strings.HasPrefix(name, "fn(") {
				// Parse canonical "fn(mode Type, ...) -> Ret"
				arrowIdx := strings.LastIndex(name, ") -> ")
				if arrowIdx > 0 {
					inner := name[3:arrowIdx]
					retName := name[arrowIdx+5:]
					var params []ParamInfo
					if strings.TrimSpace(inner) != "" {
						for _, part := range strings.Split(inner, ",") {
							part = strings.TrimSpace(part)
							mode := ast.ModeLet
							if strings.HasPrefix(part, "sink ") {
								mode = ast.ModeSink
								part = strings.TrimPrefix(part, "sink ")
							} else if strings.HasPrefix(part, "inout ") {
								mode = ast.ModeInout
								part = strings.TrimPrefix(part, "inout ")
							}
							params = append(params, ParamInfo{Mode: mode, Type: resolveIfaceType(part, tparams)})
						}
					}
					return &Type{
						Kind:     KindFn,
						Name:     name,
						IsCopy:   true,
						FnParams: params,
						FnReturn: resolveIfaceType(retName, tparams),
					}
				}
			}
			if name == "Self" {
				return SelfType
			}
			if strings.HasSuffix(name, ">") {
				if lt := strings.Index(name, "<"); lt > 0 {
					base := name[:lt]
					args := splitTypeArgs(name[lt+1 : len(name)-1])
					switch {
					case base == "Ptr" && len(args) == 1:
						return c.checked.InternPtr(resolveIfaceType(args[0], tparams))
					case base == "Slice" && len(args) == 1:
						return c.checked.InternSlice(resolveIfaceType(args[0], tparams))
					case base == "Option" && len(args) == 1:
						return c.checked.InternOption(resolveIfaceType(args[0], tparams))
					case base == "Result" && len(args) == 2:
						return c.checked.InternResult(resolveIfaceType(args[0], tparams), resolveIfaceType(args[1], tparams))
					}
				}
			}
			if tparams != nil {
				if tp, ok := tparams[name]; ok {
					return tp
				}
			}
			if pt := LookupPrimitive(name); pt != nil {
				return pt
			}
			if t, ok := ip.types[name]; ok {
				return t
			}
			return Invalid
		}

		decodeFn := func(fi pkg.FnIface, owner *Type, traitName string) *FnSig {
			var tps []*Type
			tpMap := make(map[string]*Type)
			for i, tp := range fi.TypeParams {
				var bound *TraitInfo
				if tp.Bound != "" {
					if tr, ok := ip.traits[tp.Bound]; ok {
						bound = tr
					} else if tr, ok := c.checked.Traits[tp.Bound]; ok {
						bound = tr
					}
				}
				tpt := &Type{Kind: KindTypeParam, Name: tp.Name, TypeParamIndex: i, Bound: bound}
				tps = append(tps, tpt)
				tpMap[tp.Name] = tpt
			}
			params := make([]ParamInfo, 0, len(fi.Params))
			for _, p := range fi.Params {
				pt := resolveIfaceType(p.Type, tpMap)
				if p.IsSelf && owner != nil {
					pt = owner
				}
				params = append(params, ParamInfo{Mode: p.Mode, IsSelf: p.IsSelf, Name: p.Name, Type: pt})
			}
			ret := resolveIfaceType(fi.Return, tpMap)
			return &FnSig{
				PkgPath:    iface.PkgPath,
				Pub:        true,
				Unsafe:     fi.Unsafe,
				Name:       fi.Name,
				OwnerType:  owner,
				TraitName:  traitName,
				DeclID:     ast.NoDecl,
				TypeParams: tps,
				Params:     params,
				Return:     ret,
			}
		}

		for _, s := range iface.Structs {
			st := ip.types[s.Name]
			for _, f := range s.Fields {
				st.Fields = append(st.Fields, FieldInfo{Pub: f.Pub, Name: f.Name, Type: resolveIfaceType(f.Type, nil)})
			}
			for _, m := range s.Methods {
				st.Methods[m.Name] = decodeFn(m, st, "")
			}
		}
		for _, en := range iface.Enums {
			et := ip.types[en.Name]
			for _, v := range en.Variants {
				var payload *Type
				if v.Payload != "" {
					payload = resolveIfaceType(v.Payload, nil)
				}
				et.Variants = append(et.Variants, VariantInfo{Name: v.Name, Payload: payload})
			}
			for _, m := range en.Methods {
				et.Methods[m.Name] = decodeFn(m, et, "")
			}
		}
		for _, tr := range iface.Traits {
			ti := ip.traits[tr.Name]
			for _, m := range tr.Methods {
				ti.Methods = append(ti.Methods, decodeFn(m, nil, tr.Name))
			}
		}
		for _, f := range iface.Fns {
			ip.fns[f.Name] = decodeFn(f, nil, "")
		}
		for _, imp := range iface.Impls {
			tr := ip.traits[imp.Trait]
			if tr == nil {
				tr = c.checked.Traits[imp.Trait]
			}
			tgt := resolveIfaceType(imp.Target, nil)
			if tr == nil || tgt == Invalid {
				continue
			}
			methods := make(map[string]*FnSig)
			for _, m := range imp.Methods {
				methods[m.Name] = decodeFn(m, tgt, tr.Name)
			}
			key := TraitImplKey{Trait: tr.Name, Target: tgt.Name}
			if _, exists := c.checked.TraitImpls[key]; !exists {
				ti := &TraitImpl{
					PkgPath:     iface.PkgPath,
					Trait:       tr,
					Target:      tgt,
					Methods:     methods,
					Synthesized: imp.Synthesized,
					Imported:    true,
				}
				c.checked.TraitImpls[key] = ti
				c.checked.TraitImplOrder = append(c.checked.TraitImplOrder, ti)
			}
		}
	}
}

// BuildInterface extracts the `.iface` summary of all `pub` items from a checked package.
func BuildInterface(pkgPath string, cf *CheckedFile) *pkg.Interface {
	iface := &pkg.Interface{PkgPath: pkgPath}

	encodeFn := func(sig *FnSig) pkg.FnIface {
		var tps []pkg.TypeParamIface
		for _, tp := range sig.TypeParams {
			b := ""
			if tp.Bound != nil {
				b = tp.Bound.Name
			}
			tps = append(tps, pkg.TypeParamIface{Name: tp.Name, Bound: b})
		}
		var params []pkg.ParamIface
		for _, p := range sig.Params {
			params = append(params, pkg.ParamIface{
				Mode:   p.Mode,
				IsSelf: p.IsSelf,
				Name:   p.Name,
				Type:   p.Type.Name,
			})
		}
		return pkg.FnIface{
			Name:       sig.Name,
			TypeParams: tps,
			Params:     params,
			Return:     sig.Return.Name,
			Unsafe:     sig.Unsafe,
		}
	}

	for _, t := range cf.TypeOrder {
		if !t.Pub || t.PkgPath != pkgPath {
			continue
		}
		switch t.Kind {
		case KindStruct:
			si := pkg.StructIface{
				Name:    t.Name,
				IsCopy:  t.IsCopy,
				HasDrop: t.HasDrop,
			}
			for _, f := range t.Fields {
				si.Fields = append(si.Fields, pkg.FieldIface{Pub: f.Pub, Name: f.Name, Type: f.Type.Name})
			}
			mNames := make([]string, 0, len(t.Methods))
			for name := range t.Methods {
				mNames = append(mNames, name)
			}
			sort.Strings(mNames)
			for _, name := range mNames {
				if m := t.Methods[name]; m.Pub {
					si.Methods = append(si.Methods, encodeFn(m))
				}
			}
			iface.Structs = append(iface.Structs, si)
		case KindEnum:
			ei := pkg.EnumIface{
				Name:    t.Name,
				IsCopy:  t.IsCopy,
				HasDrop: t.HasDrop,
			}
			for _, v := range t.Variants {
				pName := ""
				if v.Payload != nil {
					pName = v.Payload.Name
				}
				ei.Variants = append(ei.Variants, pkg.VariantIface{Name: v.Name, Payload: pName})
			}
			mNames := make([]string, 0, len(t.Methods))
			for name := range t.Methods {
				mNames = append(mNames, name)
			}
			sort.Strings(mNames)
			for _, name := range mNames {
				if m := t.Methods[name]; m.Pub {
					ei.Methods = append(ei.Methods, encodeFn(m))
				}
			}
			iface.Enums = append(iface.Enums, ei)
		}
	}

	for _, tr := range cf.TraitOrder {
		if !tr.Pub || tr.PkgPath != pkgPath {
			continue
		}
		ti := pkg.TraitIface{Name: tr.Name}
		for _, m := range tr.Methods {
			ti.Methods = append(ti.Methods, encodeFn(m))
		}
		iface.Traits = append(iface.Traits, ti)
	}

	for _, did := range cf.File.Top {
		d := cf.File.Decls[did]
		if d.Kind != ast.DeclFn || !d.Pub {
			continue
		}
		if sig := cf.DeclSigs[did]; sig != nil {
			iface.Fns = append(iface.Fns, encodeFn(sig))
		}
	}

	for _, imp := range cf.TraitImplOrder {
		if imp.Imported || imp.IsBuiltin || imp.PkgPath != pkgPath {
			continue
		}
		if !imp.Target.Pub && imp.Target.PkgPath != "" {
			continue
		}
		ii := pkg.ImplIface{
			Trait:       imp.Trait.Name,
			Target:      imp.Target.Name,
			Synthesized: imp.Synthesized,
		}
		for _, tm := range imp.Trait.Methods {
			if m := imp.Methods[tm.Name]; m != nil {
				ii.Methods = append(ii.Methods, encodeFn(m))
			}
		}
		iface.Impls = append(iface.Impls, ii)
	}

	return iface
}

// splitTypeArgs splits "A, Result<B, C>" at the top-level commas.
func splitTypeArgs(s string) []string {
	var out []string
	depth, start := 0, 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '<', '(':
			depth++
		case '>', ')':
			depth--
		case ',':
			if depth == 0 {
				out = append(out, strings.TrimSpace(s[start:i]))
				start = i + 1
			}
		}
	}
	return append(out, strings.TrimSpace(s[start:]))
}
