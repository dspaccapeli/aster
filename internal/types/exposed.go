package types

import (
	"fmt"

	"aster-lang/internal/ast"
	"aster-lang/internal/diag"
)

// checkExposed reports a private type that t is or mentions. t is the type of what, which other packages see: they could
// neither name the type nor know what a value of it can do, since the interface leaves it out.
func (c *Checker) checkExposed(span diag.Span, what string, t *Type) bool {
	return anyType(t, func(x *Type) bool {
		if x.Pub || x.PkgPath == "" && x.OriginPkg == "" {
			return false
		}
		c.diags.Add(span, "%s cannot use the private type %q: other packages see it", what, x.BaseName).WithCode(diag.NotExported)
		return true
	})
}

// checkExposedDecls checks what this package exports, apart from its constants, which are not evaluated yet, and its
// generic types, whose source other packages see (checkExportable).
func (c *Checker) checkExposedDecls() {
	signature := func(what string, sig *FnSig) {
		if sig == nil {
			return // a duplicate, already reported
		}
		d := c.file.Decls[sig.DeclID]
		for _, tp := range d.TypeParams {
			for _, b := range tp.Bounds() {
				if tr := c.checked.Traits[b]; tr != nil && tr.PkgPath == c.pkgPath && !tr.Pub {
					c.diags.Add(tp.Span, "%s cannot use the private trait %q: other packages see it", what, b).WithCode(diag.NotExported)
				}
			}
		}
		for _, p := range sig.Params {
			if !p.IsSelf {
				c.checkExposed(p.Span, what, p.Type)
			}
		}
		if d.ReturnType != ast.NoType {
			c.checkExposed(c.file.Types[d.ReturnType].Span, what, sig.Return)
		}
	}
	for _, did := range c.file.Top {
		d := c.file.Decls[did]
		switch d.Kind {
		case ast.DeclStruct, ast.DeclEnum:
			t := c.checked.NamedTypes[d.Name]
			if !d.Pub || len(d.TypeParams) > 0 || t == nil {
				continue
			}
			for _, f := range d.Fields {
				if fi, _ := t.FieldByName(f.Name); f.Pub && fi != nil {
					c.checkExposed(c.file.Types[f.Type].Span, fmt.Sprintf("pub field %q of struct %s", f.Name, d.Name), fi.Type)
				}
			}
			for _, v := range d.Variants {
				if vi, _ := t.VariantByName(v.Name); vi != nil && vi.Payload != nil {
					c.checkExposed(c.file.Types[v.Payload].Span, fmt.Sprintf("variant %q of pub enum %s", v.Name, d.Name), vi.Payload)
				}
			}
		case ast.DeclFn, ast.DeclExternFn:
			if d.Pub {
				signature(fmt.Sprintf("pub function %q", d.Name), c.checked.DeclSigs[did])
			}
		case ast.DeclImpl:
			if t := c.checked.NamedTypes[d.Name]; d.TraitName != "" || t == nil || !t.Pub {
				continue // a trait's own declaration answers for its signatures
			}
			for _, mid := range d.Methods {
				if m := c.file.Decls[mid]; m.Pub {
					signature(fmt.Sprintf("pub method %q of %s", m.Name, d.Name), c.checked.DeclSigs[mid])
				}
			}
		case ast.DeclTrait:
			if tr := c.checked.Traits[d.Name]; d.Pub && tr != nil && tr.PkgPath == c.pkgPath {
				for _, m := range tr.Methods {
					signature(fmt.Sprintf("method %q of pub trait %s", m.Name, d.Name), m)
				}
			}
		}
	}
}
