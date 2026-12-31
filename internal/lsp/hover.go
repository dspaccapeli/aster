package lsp

import (
	"fmt"
	"strings"

	"aster-lang/internal/ast"
	"aster-lang/internal/diag"
	"aster-lang/internal/driver"
	"aster-lang/internal/lexer"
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
	if eid := innermostExpr(file, off); eid != ast.NoExpr {
		if h := hoverExpr(res, eid, off); h != nil {
			return h
		}
	}

	// 2. Check innermost type expression covering off.
	if tid := innermostType(file, off); tid != ast.NoType {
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

func spanContains(sp diag.Span, off int) bool {
	if sp.End <= sp.Start {
		return false
	}
	return off >= sp.Start && off < sp.End
}

func innermostExpr(file *ast.File, off int) ast.ExprID {
	return ast.ExprID(innermost(len(file.Exprs), func(i int) diag.Span { return file.Exprs[i].Span }, off))
}

func innermostType(file *ast.File, off int) ast.TypeID {
	return ast.TypeID(innermost(len(file.Types), func(i int) diag.Span { return file.Types[i].Span }, off))
}

// innermost returns the index of the shortest of n spans that covers off, the last one if several are, or -1.
func innermost(n int, span func(int) diag.Span, off int) int {
	best := -1
	var bestSpan diag.Span
	for i := range n {
		sp := span(i)
		if spanContains(sp, off) && (best < 0 || sp.End-sp.Start <= bestSpan.End-bestSpan.Start) {
			best, bestSpan = i, sp
		}
	}
	return best
}

func hoverExpr(res *driver.AnalysisResult, eid ast.ExprID, off int) *Hover {
	cf := res.Checked
	file := cf.File
	e := file.Exprs[eid]

	// Check if this expr is the callee of a call expression.
	if callID := findParentCall(file, eid); callID != ast.NoExpr {
		if sig := cf.MethodCalls[callID]; sig != nil {
			return makeHover(res.FileSet, e.Span, formatFnSig(sig))
		}
		if sig := cf.PkgFnCalls[callID]; sig != nil {
			return makeHover(res.FileSet, e.Span, formatFnSig(sig))
		}
		if tm, ok := cf.TraitMethodCalls[callID]; ok && tm.Method != nil {
			return makeHover(res.FileSet, e.Span, formatFnSig(tm.Method))
		}
		if e.Kind == ast.ExprIdent {
			if sig := cf.Fns[e.Text]; sig != nil {
				return makeHover(res.FileSet, e.Span, formatFnSig(sig))
			}
		}
	}

	switch e.Kind {
	case ast.ExprIdent:
		if sig := cf.NamedCallables[eid]; sig != nil {
			return makeHover(res.FileSet, e.Span, formatFnSig(sig))
		}
		if sig := cf.CFnPointers[eid]; sig != nil {
			return makeHover(res.FileSet, e.Span, formatFnSig(sig))
		}
		if t := exprType(cf, eid); t != nil {
			if cf.ConstExprs[eid] != nil {
				return makeHover(res.FileSet, e.Span, fmt.Sprintf("const %s: %s", e.Text, t))
			}
			return makeHover(res.FileSet, e.Span, fmt.Sprintf("%s: %s", e.Text, t))
		}
		if sig := cf.Fns[e.Text]; sig != nil {
			return makeHover(res.FileSet, e.Span, formatFnSig(sig))
		}
		if nt := findLocalTypeInScope(cf, e.Text, off); nt != nil {
			return makeHover(res.FileSet, e.Span, formatTypeDecl(nt))
		}
		if nt := cf.NamedTypes[e.Text]; nt != nil {
			return makeHover(res.FileSet, e.Span, formatTypeDecl(nt))
		}

	case ast.ExprField:
		if vr, ok := cf.VariantExprs[eid]; ok && vr.Enum != nil && vr.VariantIdx >= 0 && vr.VariantIdx < len(vr.Enum.Variants) {
			v := vr.Enum.Variants[vr.VariantIdx]
			if v.Payload != nil {
				return makeHover(res.FileSet, e.Span, fmt.Sprintf("%s.%s(%s)", vr.Enum, v.Name, v.Payload))
			}
			return makeHover(res.FileSet, e.Span, fmt.Sprintf("%s.%s", vr.Enum, v.Name))
		}
		if t := exprType(cf, eid); t != nil {
			return makeHover(res.FileSet, e.Span, fmt.Sprintf("(field) %s: %s", e.Text, t))
		}

	case ast.ExprStructLit:
		// If hovering a field initializer name inside a struct literal, show the field's type.
		st := exprType(cf, eid)
		if st != nil {
			for _, fi := range e.Fields {
				if nameSp := findIdentSpanIn(res.FileSet, fi.Span, fi.Name); spanContains(nameSp, off) {
					if f, _ := st.FieldByName(fi.Name); f != nil && f.Type != nil {
						return makeHover(res.FileSet, nameSp, formatField(f))
					}
				}
			}
			return makeHover(res.FileSet, e.Span, st.String())
		}

	case ast.ExprLambda:
		if info := cf.Lambdas[eid]; info != nil {
			for _, cp := range info.Captures {
				if spanContains(cp.Span, off) {
					return makeHover(res.FileSet, cp.Span, fmt.Sprintf("%s: %s", cp.Name, cp.Type))
				}
			}
		}
	}

	if t := exprType(cf, eid); t != nil {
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
			if nt := findLocalTypeInScope(cf, te.Name, te.Span.Start); nt != nil {
				return makeHover(res.FileSet, te.Span, formatTypeDecl(nt))
			}
		}
		if nt := cf.NamedTypes[te.Name]; nt != nil {
			return makeHover(res.FileSet, te.Span, formatTypeDecl(nt))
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
		if !spanContains(s.Span, off) {
			continue
		}
		sid := ast.StmtID(i)
		switch s.Kind {
		case ast.StmtLet, ast.StmtVar, ast.StmtConst:
			if nameSp := findIdentSpanIn(res.FileSet, s.Span, s.Name); spanContains(nameSp, off) {
				if t := stmtType(cf, sid); t != nil {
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
		case ast.StmtFor:
			if nameSp := findIdentSpanIn(res.FileSet, s.Span, s.Name); spanContains(nameSp, off) {
				if t := stmtType(cf, sid); t != nil {
					return makeHover(res.FileSet, nameSp, fmt.Sprintf("let %s: %s", s.Name, t))
				}
			}
		case ast.StmtMatch:
			for ai, arm := range s.Arms {
				binding := arm.Binding()
				if binding == "" || !spanContains(arm.Patterns[0].Span, off) {
					continue
				}
				if nameSp := findIdentSpanIn(res.FileSet, arm.Patterns[0].Span, binding); spanContains(nameSp, off) {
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
	t := exprType(cf, cf.File.Stmts[sid].Expr)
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
		if !spanContains(d.Span, off) {
			continue
		}
		did := ast.DeclID(i)
		switch d.Kind {
		case ast.DeclFn, ast.DeclExternFn:
			sig := cf.DeclSigs[did]
			if sig != nil {
				for pi, p := range d.Params {
					if spanContains(p.Span, off) && pi < len(sig.Params) {
						sp := sig.Params[pi]
						mode := ""
						if sp.Mode != ast.ModeLet {
							mode = sp.Mode.String() + " "
						}
						return makeHover(res.FileSet, p.Span, fmt.Sprintf("%s%s: %s", mode, sp.Name, sp.Type))
					}
				}
				if nameSp := findIdentSpanIn(res.FileSet, d.Span, d.Name); spanContains(nameSp, off) {
					return makeHover(res.FileSet, nameSp, formatFnSig(sig))
				}
			}
		case ast.DeclStruct:
			st := cf.LocalTypes[did]
			if st == nil {
				st = cf.NamedTypes[d.Name]
			}
			for _, f := range d.Fields {
				if spanContains(f.Span, off) {
					if st != nil {
						if fi, _ := st.FieldByName(f.Name); fi != nil && fi.Type != nil {
							return makeHover(res.FileSet, f.Span, formatField(fi))
						}
					}
				}
			}
			if nameSp := findIdentSpanIn(res.FileSet, d.Span, d.Name); spanContains(nameSp, off) {
				if st != nil {
					return makeHover(res.FileSet, nameSp, formatTypeDecl(st))
				}
				return makeHover(res.FileSet, nameSp, "struct "+d.Name)
			}
		case ast.DeclEnum:
			en := cf.LocalTypes[did]
			if en == nil {
				en = cf.NamedTypes[d.Name]
			}
			for _, v := range d.Variants {
				if spanContains(v.Span, off) && en != nil {
					if vi, _ := en.VariantByName(v.Name); vi != nil {
						if vi.Payload != nil {
							return makeHover(res.FileSet, v.Span, fmt.Sprintf("%s.%s(%s)", en, vi.Name, vi.Payload))
						}
						return makeHover(res.FileSet, v.Span, fmt.Sprintf("%s.%s", en, vi.Name))
					}
				}
			}
			if nameSp := findIdentSpanIn(res.FileSet, d.Span, d.Name); spanContains(nameSp, off) {
				if en != nil {
					return makeHover(res.FileSet, nameSp, formatTypeDecl(en))
				}
				return makeHover(res.FileSet, nameSp, "enum "+d.Name)
			}
		case ast.DeclTrait:
			if nameSp := findIdentSpanIn(res.FileSet, d.Span, d.Name); spanContains(nameSp, off) {
				return makeHover(res.FileSet, nameSp, "trait "+d.Name)
			}
		case ast.DeclConst:
			if nameSp := findIdentSpanIn(res.FileSet, d.Span, d.Name); spanContains(nameSp, off) {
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

func exprType(cf *types.CheckedFile, eid ast.ExprID) *types.Type {
	return validType(cf.ExprTypes, int(eid))
}

func stmtType(cf *types.CheckedFile, sid ast.StmtID) *types.Type {
	return validType(cf.StmtTypes, int(sid))
}

// validType returns ts[i], or nil if there is none or it is not a valid type.
func validType(ts []*types.Type, i int) *types.Type {
	if i < 0 || i >= len(ts) || ts[i] == nil || ts[i].Kind == types.KindInvalid {
		return nil
	}
	return ts[i]
}

func findParentCall(file *ast.File, callee ast.ExprID) ast.ExprID {
	for i := range file.Exprs {
		if file.Exprs[i].Kind == ast.ExprCall && file.Exprs[i].LHS == callee {
			return ast.ExprID(i)
		}
	}
	return ast.NoExpr
}

func formatFnSig(sig *types.FnSig) string {
	var sb strings.Builder
	if sig.Pub {
		sb.WriteString("pub ")
	}
	if sig.Unsafe {
		sb.WriteString("unsafe ")
	}
	if sig.IsExtern {
		sb.WriteString("extern ")
		if sig.ABI != "" {
			fmt.Fprintf(&sb, "%q ", sig.ABI)
		}
	}
	ret := sig.Return
	if sig.Borrow || sig.View {
		sb.WriteString("borrow ")
	} else {
		sb.WriteString("fn ")
	}
	if sig.Borrow {
		ret = sig.PlaceType
	}
	sb.WriteString(sig.Name)
	if len(sig.TypeParams) > 0 {
		sb.WriteByte('<')
		for i, tp := range sig.TypeParams {
			if i > 0 {
				sb.WriteString(", ")
			}
			sb.WriteString(tp.Name)
			var bounds []string
			for _, b := range tp.Bounds {
				bounds = append(bounds, b.Name)
			}
			if tp.Sendable {
				bounds = append(bounds, "Sendable")
			}
			if len(bounds) > 0 {
				sb.WriteString(": " + strings.Join(bounds, " + "))
			}
		}
		sb.WriteByte('>')
	}
	sb.WriteByte('(')
	for i, p := range sig.Params {
		if i > 0 {
			sb.WriteString(", ")
		}
		if p.Mode != ast.ModeLet {
			sb.WriteString(p.Mode.String())
			sb.WriteByte(' ')
		}
		if p.IsSelf {
			sb.WriteString("self")
		} else {
			sb.WriteString(p.Name)
			sb.WriteString(": ")
			sb.WriteString(p.Type.String())
		}
	}
	sb.WriteByte(')')
	if ret != nil && ret.Kind != types.KindUnit {
		sb.WriteString(" -> ")
		sb.WriteString(ret.String())
	}
	return sb.String()
}

func formatTypeDecl(t *types.Type) string {
	switch t.Kind {
	case types.KindStruct:
		return "struct " + t.String()
	case types.KindEnum:
		return "enum " + t.String()
	default:
		return t.String()
	}
}

// findIdentSpanIn scans the source text inside container and returns the span of the first
// identifier (or `self`) token matching name.
func findIdentSpanIn(fs *diag.FileSet, container diag.Span, name string) diag.Span {
	if fs == nil || name == "" || container.End <= container.Start {
		return container
	}
	f := fs.File(container.File)
	if f == nil || container.Start < 0 || container.End > len(f.Src) {
		return container
	}
	sub := f.Src[container.Start:container.End]
	subFS := diag.NewFileSet()
	subF := subFS.AddFile(f.Name, sub)
	toks := lexer.Scan(subF, &diag.Bag{})
	for _, tok := range toks {
		if (tok.Kind == lexer.Ident || tok.Kind == lexer.KwSelf || tok.Kind == lexer.KwSelfType) && tok.Text == name {
			return diag.Span{
				File:  container.File,
				Start: container.Start + tok.Span.Start,
				End:   container.Start + tok.Span.End,
			}
		}
	}
	return container
}

// formatField shows a field as its declaration does, with the default that a struct literal can rely on.
func formatField(f *types.FieldInfo) string {
	s := fmt.Sprintf("(field) %s: %s", f.Name, f.Type)
	if f.Default != nil {
		s += " = " + types.FormatConst(f.Type, f.Default)
	}
	return s
}
