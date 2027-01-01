package lsp

import (
	"fmt"

	"aster-lang/internal/ast"
	"aster-lang/internal/diag"
	"aster-lang/internal/driver"
	"aster-lang/internal/semantic"
	"aster-lang/internal/types"
)

func computeHover(res *driver.AnalysisResult, targetPath string, pos Position) *Hover {
	if res == nil || res.Checked == nil || res.Checked.File == nil || res.FileSet == nil {
		return nil
	}
	file := res.Checked.File
	off, ok := positionToOffset(res.FileSet, file.FileID, targetPath, pos)
	if !ok {
		return nil
	}

	// 1. Check innermost expression covering off.
	if eid := semantic.InnermostExpr(file, off); eid != ast.NoExpr {
		if h := hoverExpr(res, eid, off); h != nil {
			return h
		}
	}

	// 2. Check innermost type expression covering off.
	if tid := semantic.InnermostType(file, off); tid != ast.NoType {
		if h := hoverTypeExpr(res, tid); h != nil {
			return h
		}
	}

	// 3. Check statement bindings (let/var/for/match pattern).
	if h := hoverStmt(res, off); h != nil {
		return h
	}

	// 4. Check declarations (fn, param, struct, field, enum, variant, trait, const).
	if h := hoverDecl(res, off); h != nil {
		return h
	}

	return nil
}

func hoverExpr(res *driver.AnalysisResult, eid ast.ExprID, off int) *Hover {
	cf := res.Checked
	file := cf.File
	e := file.Exprs[eid]

	// Check if this expr is the callee of a call expression.
	if callID := semantic.ParentCall(file, eid); callID != ast.NoExpr {
		if sig := cf.MethodCalls[callID]; sig != nil {
			return makeHover(res.FileSet, e.Span, semantic.FormatFn(sig))
		}
		if sig := cf.PkgFnCalls[callID]; sig != nil {
			return makeHover(res.FileSet, e.Span, semantic.FormatFn(sig))
		}
		if tm, ok := cf.TraitMethodCalls[callID]; ok && tm.Method != nil {
			return makeHover(res.FileSet, e.Span, semantic.FormatFn(tm.Method))
		}
		if e.Kind == ast.ExprIdent {
			if sig := cf.Fns[e.Text]; sig != nil {
				return makeHover(res.FileSet, e.Span, semantic.FormatFn(sig))
			}
		}
	}

	switch e.Kind {
	case ast.ExprIdent:
		if sig := cf.NamedCallables[eid]; sig != nil {
			return makeHover(res.FileSet, e.Span, semantic.FormatFn(sig))
		}
		if sig := cf.CFnPointers[eid]; sig != nil {
			return makeHover(res.FileSet, e.Span, semantic.FormatFn(sig))
		}
		if t := semantic.ExprType(cf, eid); t != nil {
			if cf.ConstExprs[eid] != nil {
				return makeHover(res.FileSet, e.Span, fmt.Sprintf("const %s: %s", e.Text, t))
			}
			return makeHover(res.FileSet, e.Span, fmt.Sprintf("%s: %s", e.Text, t))
		}
		if sig := cf.Fns[e.Text]; sig != nil {
			return makeHover(res.FileSet, e.Span, semantic.FormatFn(sig))
		}
		if nt := semantic.LocalType(cf, e.Text, off); nt != nil {
			return makeHover(res.FileSet, e.Span, semantic.FormatType(nt))
		}
		if nt := cf.NamedTypes[e.Text]; nt != nil {
			return makeHover(res.FileSet, e.Span, semantic.FormatType(nt))
		}

	case ast.ExprField:
		if vr, ok := cf.VariantExprs[eid]; ok && vr.Enum != nil && vr.VariantIdx >= 0 && vr.VariantIdx < len(vr.Enum.Variants) {
			v := vr.Enum.Variants[vr.VariantIdx]
			if v.Payload != nil {
				return makeHover(res.FileSet, e.Span, fmt.Sprintf("%s.%s(%s)", vr.Enum, v.Name, v.Payload))
			}
			return makeHover(res.FileSet, e.Span, fmt.Sprintf("%s.%s", vr.Enum, v.Name))
		}
		if t := semantic.ExprType(cf, eid); t != nil {
			return makeHover(res.FileSet, e.Span, fmt.Sprintf("(field) %s: %s", e.Text, t))
		}

	case ast.ExprCall:
		if p, sp := semantic.NamedParam(cf, eid, off); p != nil {
			return makeHover(res.FileSet, sp, semantic.FormatParam(*p))
		}

	case ast.ExprStructLit:
		// If hovering a field initializer name inside a struct literal, show the field's type.
		st := semantic.ExprType(cf, eid)
		if st != nil {
			for _, fi := range e.Fields {
				if nameSp := semantic.IdentSpan(res.FileSet, fi.Span, fi.Name); semantic.Contains(nameSp, off) {
					if f, _ := st.FieldByName(fi.Name); f != nil && f.Type != nil {
						return makeHover(res.FileSet, nameSp, semantic.FormatField(f))
					}
				}
			}
			return makeHover(res.FileSet, e.Span, st.String())
		}

	case ast.ExprLambda:
		if info := cf.Lambdas[eid]; info != nil {
			for _, cp := range info.Captures {
				if semantic.Contains(cp.Span, off) {
					return makeHover(res.FileSet, cp.Span, fmt.Sprintf("%s: %s", cp.Name, cp.Type))
				}
			}
		}
	}

	if t := semantic.ExprType(cf, eid); t != nil {
		return makeHover(res.FileSet, e.Span, t.String())
	}
	return nil
}

func hoverTypeExpr(res *driver.AnalysisResult, tid ast.TypeID) *Hover {
	cf := res.Checked
	te := cf.File.Types[tid]
	if te.Kind == ast.TypeNamed {
		if prim := types.LookupPrimitive(te.Name); prim != nil {
			return makeHover(res.FileSet, te.Span, prim.String())
		}
		if te.Pkg == "" {
			if nt := semantic.LocalType(cf, te.Name, te.Span.Start); nt != nil {
				return makeHover(res.FileSet, te.Span, semantic.FormatType(nt))
			}
		}
		if nt := cf.NamedTypes[te.Name]; nt != nil {
			return makeHover(res.FileSet, te.Span, semantic.FormatType(nt))
		}
		if tr := cf.Traits[te.Name]; tr != nil {
			return makeHover(res.FileSet, te.Span, "trait "+tr.Name)
		}
		name := te.Name
		if te.Pkg != "" {
			name = te.Pkg + "." + te.Name
		}
		return makeHover(res.FileSet, te.Span, name)
	}
	return nil
}

func hoverStmt(res *driver.AnalysisResult, off int) *Hover {
	cf := res.Checked
	file := cf.File
	for i := range file.Stmts {
		s := file.Stmts[i]
		if !semantic.Contains(s.Span, off) {
			continue
		}
		sid := ast.StmtID(i)
		switch s.Kind {
		case ast.StmtLet, ast.StmtVar, ast.StmtConst:
			if nameSp := semantic.IdentSpan(res.FileSet, s.Span, s.Name); semantic.Contains(nameSp, off) {
				if t := semantic.StmtType(cf, sid); t != nil {
					kw := "let"
					switch s.Kind {
					case ast.StmtVar:
						kw = "var"
					case ast.StmtConst:
						kw = "const"
					}
					if s.Name == "_" {
						return makeHover(res.FileSet, nameSp, fmt.Sprintf("%s: %s", s.Name, t))
					}
					return makeHover(res.FileSet, nameSp, fmt.Sprintf("%s %s: %s", kw, s.Name, t))
				}
			}
		case ast.StmtUnpack:
			for pi, part := range s.Unpack.Parts {
				if nameSp := part.NameSpan(); semantic.Contains(nameSp, off) && pi < len(cf.UnpackTypes[sid]) {
					return makeHover(res.FileSet, nameSp, fmt.Sprintf("let %s: %s", part.Name, cf.UnpackTypes[sid][pi]))
				}
			}
		case ast.StmtFor:
			if nameSp := semantic.IdentSpan(res.FileSet, s.Span, s.Name); semantic.Contains(nameSp, off) {
				if t := semantic.StmtType(cf, sid); t != nil {
					return makeHover(res.FileSet, nameSp, fmt.Sprintf("let %s: %s", s.Name, t))
				}
			}
		case ast.StmtMatch:
			for ai, arm := range s.Arms {
				binding := arm.Binding()
				if binding == "" || !semantic.Contains(arm.Patterns[0].Span, off) {
					continue
				}
				if nameSp := semantic.IdentSpan(res.FileSet, arm.Patterns[0].Span, binding); semantic.Contains(nameSp, off) {
					if t := bindingType(cf, sid, ai); t != nil {
						return makeHover(res.FileSet, nameSp, fmt.Sprintf("%s: %s", binding, t))
					}
				}
			}
		}
	}
	return nil
}

// bindingType gives the type of the payload that an arm of the match sid binds, or nil if it is not known.
func bindingType(cf *types.CheckedFile, sid ast.StmtID, arm int) *types.Type {
	t := semantic.ExprType(cf, cf.File.Stmts[sid].Expr)
	patterns := cf.ArmPatterns[sid]
	if t == nil || arm >= len(patterns) {
		return nil
	}
	if v := patterns[arm][0].Variant; v >= 0 && v < len(t.Variants) {
		return t.Variants[v].Payload
	}
	return nil
}

func hoverDecl(res *driver.AnalysisResult, off int) *Hover {
	cf := res.Checked
	file := cf.File
	for i := range file.Decls {
		d := file.Decls[i]
		if !semantic.Contains(d.Span, off) {
			continue
		}
		did := ast.DeclID(i)
		switch d.Kind {
		case ast.DeclFn, ast.DeclExternFn:
			sig := cf.DeclSigs[did]
			if sig != nil {
				for pi, p := range d.Params {
					if semantic.Contains(p.Span, off) && pi < len(sig.Params) {
						sp := sig.Params[pi]
						mode := ""
						if sp.Mode != ast.ModeLet {
							mode = sp.Mode.String() + " "
						}
						return makeHover(res.FileSet, p.Span, fmt.Sprintf("%s%s: %s", mode, sp.Name, sp.Type))
					}
				}
				if nameSp := semantic.IdentSpan(res.FileSet, d.Span, d.Name); semantic.Contains(nameSp, off) {
					return makeHover(res.FileSet, nameSp, semantic.FormatFn(sig))
				}
			}
		case ast.DeclStruct:
			st := cf.LocalTypes[did]
			if st == nil {
				st = cf.NamedTypes[d.Name]
			}
			for _, f := range d.Fields {
				if semantic.Contains(f.Span, off) {
					if st != nil {
						if fi, _ := st.FieldByName(f.Name); fi != nil && fi.Type != nil {
							return makeHover(res.FileSet, f.Span, semantic.FormatField(fi))
						}
					}
				}
			}
			if nameSp := semantic.IdentSpan(res.FileSet, d.Span, d.Name); semantic.Contains(nameSp, off) {
				if st != nil {
					return makeHover(res.FileSet, nameSp, semantic.FormatType(st))
				}
				return makeHover(res.FileSet, nameSp, "struct "+d.Name)
			}
		case ast.DeclEnum:
			en := cf.LocalTypes[did]
			if en == nil {
				en = cf.NamedTypes[d.Name]
			}
			for _, v := range d.Variants {
				if semantic.Contains(v.Span, off) && en != nil {
					if vi, _ := en.VariantByName(v.Name); vi != nil {
						if vi.Payload != nil {
							return makeHover(res.FileSet, v.Span, fmt.Sprintf("%s.%s(%s)", en, vi.Name, vi.Payload))
						}
						return makeHover(res.FileSet, v.Span, fmt.Sprintf("%s.%s", en, vi.Name))
					}
				}
			}
			if nameSp := semantic.IdentSpan(res.FileSet, d.Span, d.Name); semantic.Contains(nameSp, off) {
				if en != nil {
					return makeHover(res.FileSet, nameSp, semantic.FormatType(en))
				}
				return makeHover(res.FileSet, nameSp, "enum "+d.Name)
			}
		case ast.DeclTrait:
			if nameSp := semantic.IdentSpan(res.FileSet, d.Span, d.Name); semantic.Contains(nameSp, off) {
				return makeHover(res.FileSet, nameSp, "trait "+d.Name)
			}
		case ast.DeclConst:
			if nameSp := semantic.IdentSpan(res.FileSet, d.Span, d.Name); semantic.Contains(nameSp, off) {
				if c := cf.Consts[d.Name]; c != nil && c.Type != nil {
					return makeHover(res.FileSet, nameSp, fmt.Sprintf("const %s: %s", d.Name, c.Type))
				}
			}
		}
	}
	return nil
}

func makeHover(fs *diag.FileSet, sp diag.Span, code string) *Hover {
	_, rng := spanToLocation(fs, sp)
	return &Hover{
		Contents: MarkupContent{
			Kind:  "markdown",
			Value: "```aster\n" + code + "\n```",
		},
		Range: &rng,
	}
}
