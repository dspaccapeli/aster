package types

import (
	"strings"

	"aster-lang/internal/ast"
	"aster-lang/internal/diag"
	"aster-lang/internal/lexer"
	"aster-lang/internal/pkg"
)

type localVar struct {
	typ     *Type
	mutable bool
	span    diag.Span
}

type Checker struct {
	pkgPath    string
	file       *ast.File
	diags      *diag.Bag
	checked    *CheckedFile
	imported   map[string]*importedPkg
	scopes     []map[string]localVar
	typeParams map[string]*Type // active generic type params inside current fn
	curFn      *FnSig
	loopDepth  int
}

func Check(file *ast.File, diags *diag.Bag) *CheckedFile {
	return CheckWithImports("main", file, nil, diags)
}

func CheckWithImports(pkgPath string, file *ast.File, imports map[string]*pkg.Interface, diags *diag.Bag) *CheckedFile {
	cf := &CheckedFile{
		PkgPath:          pkgPath,
		File:             file,
		Fns:              make(map[string]*FnSig),
		NamedTypes:       make(map[string]*Type),
		Traits:           make(map[string]*TraitInfo),
		TraitImpls:       make(map[TraitImplKey]*TraitImpl),
		ExprTypes:        make([]*Type, len(file.Exprs)),
		StmtTypes:        make([]*Type, len(file.Stmts)),
		VariantExprs:     make(map[ast.ExprID]VariantRef),
		BuiltinMethods:   make(map[ast.ExprID]string),
		MethodCalls:      make(map[ast.ExprID]*FnSig),
		PkgFnCalls:       make(map[ast.ExprID]*FnSig),
		FnValExprs:       make(map[ast.ExprID]*FnSig),
		TraitMethodCalls: make(map[ast.ExprID]TraitMethodRef),
		GenericCalls:     make(map[ast.ExprID][]*Type),
		DeclSigs:         make(map[ast.DeclID]*FnSig),
		ArmVariantIdx:    make(map[ast.StmtID][]int),
	}
	c := &Checker{
		pkgPath: pkgPath,
		file:    file,
		diags:   diags,
		checked: cf,
	}

	c.registerBuiltinTraits()
	c.loadImports(imports)

	// Pass 1a: register user struct/enum names (forward declarations).
	for _, did := range file.Top {
		d := file.Decls[did]
		if d.Kind == ast.DeclStruct || d.Kind == ast.DeclEnum {
			c.registerTypeName(d)
		}
	}

	// Pass 1b: resolve struct fields, enum variant payloads, and trait definitions.
	for _, did := range file.Top {
		d := file.Decls[did]
		switch d.Kind {
		case ast.DeclStruct:
			c.resolveStructFields(d)
		case ast.DeclEnum:
			c.resolveEnumVariants(d)
		case ast.DeclTrait:
			c.registerTrait(d)
		}
	}

	// Pass 1c: register all top-level function signatures and impl blocks.
	for _, did := range file.Top {
		d := file.Decls[did]
		switch d.Kind {
		case ast.DeclFn, ast.DeclExternFn:
			c.registerFn(did, d)
		case ast.DeclImpl:
			c.registerImpl(d)
		}
	}

	// Pass 1d: process @derive(...) attributes and validate @copy constraints.
	for _, did := range file.Top {
		d := file.Decls[did]
		if d.Kind == ast.DeclStruct || d.Kind == ast.DeclEnum {
			c.processDerives(d)
			c.validateCopyAttr(d)
		}
	}

	// Pass 2: type-check function and method bodies.
	for _, did := range file.Top {
		d := file.Decls[did]
		switch d.Kind {
		case ast.DeclFn:
			c.checkFnBody(did, d)
		case ast.DeclImpl:
			for _, mid := range d.Methods {
				c.checkFnBody(mid, file.Decls[mid])
			}
		}
	}

	return cf
}

func (c *Checker) registerTrait(d ast.Decl) {
	if _, exists := c.checked.Traits[d.Name]; exists {
		c.diags.Add(d.Span, "duplicate trait %q", d.Name)
		return
	}
	var methods []*FnSig
	seen := make(map[string]bool)
	for _, mid := range d.Methods {
		md := c.file.Decls[mid]
		if seen[md.Name] {
			c.diags.Add(md.Span, "duplicate method %q in trait %q", md.Name, d.Name)
			continue
		}
		seen[md.Name] = true
		params := make([]ParamInfo, 0, len(md.Params))
		for _, p := range md.Params {
			var pt *Type
			if p.IsSelf {
				pt = SelfType
			} else {
				pt = c.resolveType(p.Type)
			}
			params = append(params, ParamInfo{Mode: p.Mode, IsSelf: p.IsSelf, Name: p.Name, Type: pt, Span: p.Span})
		}
		if len(params) == 0 || !params[0].IsSelf {
			c.diags.Add(md.Span, "trait method %s.%s must take self as its first parameter", d.Name, md.Name)
		}
		ret := Void
		if md.ReturnType != ast.NoType {
			ret = c.resolveType(md.ReturnType)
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
		c.diags.Add(d.Span, "duplicate type %q", d.Name)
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

func (c *Checker) validateCopyAttr(d ast.Decl) {
	t := c.checked.NamedTypes[d.Name]
	if t == nil || !t.IsCopy {
		return
	}
	if t.HasDrop {
		c.diags.Add(d.Span, "type %q cannot be @copy because it implements Drop", d.Name)
	}
	for _, f := range t.Fields {
		if f.Type != Invalid && !f.Type.IsCopy {
			c.diags.Add(f.Span, "type %q cannot be @copy because field %q of type %s is not @copy", d.Name, f.Name, f.Type)
		}
	}
	for _, v := range t.Variants {
		if v.Payload != nil && v.Payload != Invalid && !v.Payload.IsCopy {
			c.diags.Add(v.Span, "type %q cannot be @copy because variant %q payload of type %s is not @copy", d.Name, v.Name, v.Payload)
		}
	}
}

func (c *Checker) resolveStructFields(d ast.Decl) {
	t := c.checked.NamedTypes[d.Name]
	if t == nil {
		return
	}
	seen := make(map[string]bool)
	for _, f := range d.Fields {
		if seen[f.Name] {
			c.diags.Add(f.Span, "duplicate field %q in struct %q", f.Name, d.Name)
			continue
		}
		seen[f.Name] = true
		ft := c.resolveType(f.Type)
		if ft.Kind == KindSlice {
			c.diags.Add(f.Span, "cannot store %s inside struct %q in v0.1 (slices are borrowed views)", ft, d.Name)
		}
		t.Fields = append(t.Fields, FieldInfo{
			Pub:  f.Pub,
			Name: f.Name,
			Type: ft,
			Span: f.Span,
		})
	}
}

func (c *Checker) resolveEnumVariants(d ast.Decl) {
	t := c.checked.NamedTypes[d.Name]
	if t == nil {
		return
	}
	seen := make(map[string]bool)
	for _, v := range d.Variants {
		if seen[v.Name] {
			c.diags.Add(v.Span, "duplicate variant %q in enum %q", v.Name, d.Name)
			continue
		}
		seen[v.Name] = true
		var payload *Type
		if v.Payload != ast.NoType {
			payload = c.resolveType(v.Payload)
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
		c.diags.Add(d.Span, "duplicate function %q", d.Name)
		return
	}
	var tparams []*Type
	if len(d.TypeParams) > 0 {
		c.typeParams = make(map[string]*Type, len(d.TypeParams))
		for i, tp := range d.TypeParams {
			var bound *TraitInfo
			if tp.Bound != "" {
				var ok bool
				bound, ok = c.checked.Traits[tp.Bound]
				if !ok {
					c.diags.Add(tp.Span, "unknown trait bound %q", tp.Bound)
				}
			}
			tpt := &Type{
				Kind:           KindTypeParam,
				Name:           tp.Name,
				TypeParamIndex: i,
				Bound:          bound,
			}
			c.typeParams[tp.Name] = tpt
			tparams = append(tparams, tpt)
		}
	}
	params := make([]ParamInfo, 0, len(d.Params))
	for _, p := range d.Params {
		if p.IsSelf {
			c.diags.Add(p.Span, "'self' parameter is only allowed in impl methods")
			continue
		}
		pt := c.resolveType(p.Type)
		params = append(params, ParamInfo{Mode: p.Mode, Name: p.Name, Type: pt, Span: p.Span})
	}
	ret := Void
	if d.ReturnType != ast.NoType {
		ret = c.resolveType(d.ReturnType)
	}
	c.typeParams = nil
	sig := &FnSig{
		PkgPath:    c.pkgPath,
		Pub:        d.Pub,
		Name:       d.Name,
		DeclID:     did,
		IsExtern:   d.Kind == ast.DeclExternFn,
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
	// Coherence rule: cannot implement a trait for a foreign type (e.g. `impl Trait for other.Type`).
	if strings.Contains(d.Name, ".") {
		c.diags.Add(d.Span, "coherence violation: cannot implement trait %q for foreign type %q (must be in the type's defining package)", d.TraitName, d.Name)
		return
	}
	target, ok := c.checked.NamedTypes[d.Name]
	if !ok {
		if pt := LookupPrimitive(d.Name); pt != nil && d.TraitName != "" && d.TraitName != "Drop" {
			target = pt
			ok = true
		}
	}
	if !ok {
		c.diags.Add(d.Span, "impl target type %q not found", d.Name)
		return
	}
	if target.PkgPath != "" && target.PkgPath != c.pkgPath {
		c.diags.Add(d.Span, "coherence violation: cannot implement trait %q for foreign type %q", d.TraitName, d.Name)
		return
	}

	var traitInfo *TraitInfo
	if d.TraitName != "" && d.TraitName != "Drop" {
		tr, exists := c.checked.Traits[d.TraitName]
		if !exists {
			c.diags.Add(d.Span, "unknown trait %q", d.TraitName)
			return
		}
		traitInfo = tr
	}

	implMethods := make(map[string]*FnSig)
	for _, mid := range d.Methods {
		md := c.file.Decls[mid]
		params := make([]ParamInfo, 0, len(md.Params))
		for _, p := range md.Params {
			var pt *Type
			if p.IsSelf {
				pt = target
			} else {
				pt = c.resolveType(p.Type)
				if pt == SelfType {
					pt = target
				}
			}
			params = append(params, ParamInfo{
				Mode:   p.Mode,
				IsSelf: p.IsSelf,
				Name:   p.Name,
				Type:   pt,
				Span:   p.Span,
			})
		}
		ret := Void
		if md.ReturnType != ast.NoType {
			ret = c.resolveType(md.ReturnType)
			if ret == SelfType {
				ret = target
			}
		}
		sig := &FnSig{
			PkgPath:   c.pkgPath,
			Pub:       md.Pub,
			Name:      md.Name,
			OwnerType: target,
			TraitName: d.TraitName,
			DeclID:    mid,
			Params:    params,
			Return:    ret,
			Span:      md.Span,
		}
		c.checked.DeclSigs[mid] = sig

		if d.TraitName == "Drop" {
			if md.Name != "drop" {
				c.diags.Add(md.Span, "Drop trait only defines method 'drop', got %q", md.Name)
				continue
			}
			if len(params) != 1 || !params[0].IsSelf || params[0].Mode != ast.ModeInout || ret != Void {
				c.diags.Add(md.Span, "Drop.drop must have signature fn drop(inout self)")
				continue
			}
			if target.HasDrop {
				c.diags.Add(md.Span, "duplicate Drop implementation for %q", target.Name)
				continue
			}
			target.HasDrop = true
			target.DropFn = sig
		} else if traitInfo != nil {
			expected := traitInfo.MethodByName(md.Name)
			if expected == nil {
				c.diags.Add(md.Span, "method %q is not a member of trait %q", md.Name, traitInfo.Name)
				continue
			}
			if len(params) != len(expected.Params) {
				c.diags.Add(md.Span, "method %q in impl %s for %s has %d param(s), trait expects %d", md.Name, traitInfo.Name, target.Name, len(params), len(expected.Params))
			} else {
				for i, ep := range expected.Params {
					wantT := ep.Type
					if wantT == SelfType {
						wantT = target
					}
					if params[i].Mode != ep.Mode || params[i].Type != wantT {
						c.diags.Add(params[i].Span, "parameter %d of %q has (%s %s), trait %s expects (%s %s)", i+1, md.Name, params[i].Mode, params[i].Type, traitInfo.Name, ep.Mode, wantT)
					}
				}
			}
			wantRet := expected.Return
			if wantRet == SelfType {
				wantRet = target
			}
			if ret != wantRet {
				c.diags.Add(md.Span, "method %q returns %s, trait %s expects %s", md.Name, ret, traitInfo.Name, wantRet)
			}
			implMethods[md.Name] = sig
		} else {
			if _, exists := target.Methods[md.Name]; exists {
				c.diags.Add(md.Span, "duplicate method %q on type %q", md.Name, target.Name)
				continue
			}
			target.Methods[md.Name] = sig
		}
	}

	if traitInfo != nil {
		for _, req := range traitInfo.Methods {
			if _, ok := implMethods[req.Name]; !ok {
				c.diags.Add(d.Span, "missing method %q in impl %s for %s", req.Name, traitInfo.Name, target.Name)
			}
		}
		key := TraitImplKey{Trait: traitInfo.Name, Target: target.Name}
		if _, exists := c.checked.TraitImpls[key]; exists {
			c.diags.Add(d.Span, "duplicate impl of trait %q for %q", traitInfo.Name, target.Name)
			return
		}
		impl := &TraitImpl{
			PkgPath: c.pkgPath,
			Trait:   traitInfo,
			Target:  target,
			Methods: implMethods,
			Span:    d.Span,
		}
		c.checked.TraitImpls[key] = impl
		c.checked.TraitImplOrder = append(c.checked.TraitImplOrder, impl)
	}
}

func (c *Checker) resolveType(tid ast.TypeID) *Type {
	if tid == ast.NoType {
		return Void
	}
	te := c.file.Types[tid]
	if te.Kind == ast.TypeFn {
		params := make([]ParamInfo, 0, len(te.Args))
		var pNames []string
		for i, a := range te.Args {
			pt := c.resolveType(a)
			mode := ast.ModeLet
			if i < len(te.ParamModes) {
				mode = te.ParamModes[i]
			}
			params = append(params, ParamInfo{Mode: mode, Type: pt})
			if mode != ast.ModeLet {
				pNames = append(pNames, mode.String()+" "+pt.Name)
			} else {
				pNames = append(pNames, pt.Name)
			}
		}
		ret := Void
		if te.ReturnType != ast.NoType {
			ret = c.resolveType(te.ReturnType)
		}
		return &Type{
			Kind:     KindFn,
			Name:     "fn(" + strings.Join(pNames, ", ") + ") -> " + ret.Name,
			IsCopy:   true,
			FnParams: params,
			FnReturn: ret,
		}
	}
	switch te.Name {
	case "Slice":
		if len(te.Args) != 1 {
			c.diags.Add(te.Span, "Slice expects 1 type argument, got %d", len(te.Args))
			return Invalid
		}
		elem := c.resolveType(te.Args[0])
		if elem == Invalid {
			return Invalid
		}
		return c.checked.InternSlice(elem)
	case "Option":
		if len(te.Args) != 1 {
			c.diags.Add(te.Span, "Option expects 1 type argument, got %d", len(te.Args))
			return Invalid
		}
		elem := c.resolveType(te.Args[0])
		if elem == Invalid {
			return Invalid
		}
		return c.checked.InternOption(elem)
	case "Result":
		if len(te.Args) != 2 {
			c.diags.Add(te.Span, "Result expects 2 type arguments, got %d", len(te.Args))
			return Invalid
		}
		okT := c.resolveType(te.Args[0])
		errT := c.resolveType(te.Args[1])
		if okT == Invalid || errT == Invalid {
			return Invalid
		}
		return c.checked.InternResult(okT, errT)
	}

	if te.Pkg != "" {
		ip, ok := c.imported[te.Pkg]
		if !ok {
			c.diags.Add(te.Span, "unknown imported package %q", te.Pkg)
			return Invalid
		}
		if t, ok := ip.types[te.Name]; ok {
			return t
		}
		c.diags.Add(te.Span, "type %q is not exported by package %q", te.Name, te.Pkg)
		return Invalid
	}
	if len(te.Args) > 0 {
		c.diags.Add(te.Span, "type %q does not take type arguments", te.Name)
		return Invalid
	}
	if te.Name == "Self" {
		return SelfType
	}
	if c.typeParams != nil {
		if tp, ok := c.typeParams[te.Name]; ok {
			return tp
		}
	}
	if t := LookupPrimitive(te.Name); t != nil {
		return t
	}
	if t, ok := c.checked.NamedTypes[te.Name]; ok {
		return t
	}
	c.diags.Add(te.Span, "unknown type %q", te.Name)
	return Invalid
}

func (c *Checker) pushScope() {
	c.scopes = append(c.scopes, make(map[string]localVar))
}

func (c *Checker) popScope() {
	c.scopes = c.scopes[:len(c.scopes)-1]
}

func (c *Checker) defineVar(name string, v localVar) {
	if name == "_" {
		return
	}
	top := c.scopes[len(c.scopes)-1]
	if _, exists := top[name]; exists {
		c.diags.Add(v.span, "redefinition of variable %q in the same scope", name)
		return
	}
	top[name] = v
}

func (c *Checker) lookupVar(name string) (localVar, bool) {
	for i := len(c.scopes) - 1; i >= 0; i-- {
		if v, ok := c.scopes[i][name]; ok {
			return v, true
		}
	}
	return localVar{}, false
}

func (c *Checker) checkFnBody(did ast.DeclID, d ast.Decl) {
	sig := c.checked.DeclSigs[did]
	if sig == nil || d.Body == ast.NoStmt {
		return
	}
	c.curFn = sig
	if len(sig.TypeParams) > 0 {
		c.typeParams = make(map[string]*Type, len(sig.TypeParams))
		for _, tp := range sig.TypeParams {
			c.typeParams[tp.Name] = tp
		}
	}
	c.pushScope()
	for _, p := range sig.Params {
		c.defineVar(p.Name, localVar{
			typ:     p.Type,
			mutable: p.Mode == ast.ModeInout,
			span:    p.Span,
		})
	}
	c.checkStmt(d.Body)
	c.popScope()
	c.typeParams = nil
	c.curFn = nil
}

func (c *Checker) checkStmt(sid ast.StmtID) {
	if sid == ast.NoStmt {
		return
	}
	s := c.file.Stmts[sid]
	switch s.Kind {
	case ast.StmtBlock:
		c.pushScope()
		for _, child := range s.Stmts {
			c.checkStmt(child)
		}
		c.popScope()

	case ast.StmtLet, ast.StmtVar:
		var expected *Type
		if s.Type != ast.NoType {
			expected = c.resolveType(s.Type)
		}
		rhsType := c.checkExpr(s.Expr, expected)
		if expected != nil && expected != Invalid && rhsType != Invalid && expected != rhsType {
			c.diags.Add(s.Span, "cannot initialize %q of type %s with value of type %s", s.Name, expected, rhsType)
		}
		finalType := rhsType
		if expected != nil && expected != Invalid {
			finalType = expected
		}
		c.checked.StmtTypes[sid] = finalType
		c.defineVar(s.Name, localVar{
			typ:     finalType,
			mutable: s.Kind == ast.StmtVar,
			span:    s.Span,
		})

	case ast.StmtAssign:
		lhsType := c.checkExpr(s.Target, nil)
		c.checkAssignable(s.Target)
		rhsType := c.checkExpr(s.Expr, lhsType)
		if lhsType != Invalid && rhsType != Invalid {
			if s.Op != lexer.Assign && !lhsType.IsInt() {
				c.diags.Add(s.Span, "compound assignment %s requires integer type, got %s", s.Op, lhsType)
			}
			if lhsType != rhsType {
				c.diags.Add(s.Span, "cannot assign value of type %s to target of type %s", rhsType, lhsType)
			}
		}

	case ast.StmtReturn:
		if s.Expr == ast.NoExpr {
			if c.curFn.Return != Void && c.curFn.Return != Invalid {
				c.diags.Add(s.Span, "missing return value of type %s", c.curFn.Return)
			}
			return
		}
		valType := c.checkExpr(s.Expr, c.curFn.Return)
		if c.curFn.Return != Invalid && valType != Invalid && valType != c.curFn.Return {
			c.diags.Add(s.Span, "cannot return value of type %s from function returning %s", valType, c.curFn.Return)
		}

	case ast.StmtIf:
		condType := c.checkExpr(s.Expr, Bool)
		if condType != Invalid && condType != Bool {
			c.diags.Add(c.file.Exprs[s.Expr].Span, "if condition must be bool, got %s", condType)
		}
		c.checkStmt(s.Body)
		if s.ElseBody != ast.NoStmt {
			c.checkStmt(s.ElseBody)
		}

	case ast.StmtWhile:
		condType := c.checkExpr(s.Expr, Bool)
		if condType != Invalid && condType != Bool {
			c.diags.Add(c.file.Exprs[s.Expr].Span, "while condition must be bool, got %s", condType)
		}
		c.loopDepth++
		c.checkStmt(s.Body)
		c.loopDepth--

	case ast.StmtFor:
		iterExpr := c.file.Exprs[s.Expr]
		if iterExpr.Kind != ast.ExprRange {
			c.diags.Add(iterExpr.Span, "for loop requires a range expression (start..end)")
			return
		}
		var startT, endT *Type
		if c.file.Exprs[iterExpr.LHS].Kind == ast.ExprIntLit && c.file.Exprs[iterExpr.RHS].Kind != ast.ExprIntLit {
			endT = c.checkExpr(iterExpr.RHS, nil)
			startT = c.checkExpr(iterExpr.LHS, endT)
		} else {
			startT = c.checkExpr(iterExpr.LHS, nil)
			endT = c.checkExpr(iterExpr.RHS, startT)
		}
		if startT != Invalid && endT != Invalid {
			if !startT.IsInt() || startT != endT {
				c.diags.Add(iterExpr.Span, "range bounds must be matching integer types, got %s and %s", startT, endT)
			}
		}
		c.checked.StmtTypes[sid] = startT
		c.pushScope()
		c.defineVar(s.Name, localVar{typ: startT, mutable: false, span: s.Span})
		c.loopDepth++
		c.checkStmt(s.Body)
		c.loopDepth--
		c.popScope()

	case ast.StmtBreak:
		if c.loopDepth == 0 {
			c.diags.Add(s.Span, "break outside of loop")
		}

	case ast.StmtContinue:
		if c.loopDepth == 0 {
			c.diags.Add(s.Span, "continue outside of loop")
		}

	case ast.StmtMatch:
		c.checkMatch(sid, s)

	case ast.StmtExpr:
		c.checkExpr(s.Expr, nil)
	}
}

func (c *Checker) checkAssignable(target ast.ExprID) {
	e := c.file.Exprs[target]
	switch e.Kind {
	case ast.ExprIdent:
		v, ok := c.lookupVar(e.Text)
		if ok && !v.mutable {
			c.diags.Add(e.Span, "cannot assign to immutable variable %q (declared with let)", e.Text)
		}
	case ast.ExprField:
		c.checkAssignable(e.LHS)
	case ast.ExprIndex:
		recvT := c.checked.ExprTypes[e.LHS]
		if recvT == Str {
			c.diags.Add(e.Span, "cannot mutate bytes of immutable str")
			return
		}
		c.checkAssignable(e.LHS)
	default:
		c.diags.Add(e.Span, "invalid assignment target")
	}
}

func (c *Checker) checkMatch(sid ast.StmtID, s ast.Stmt) {
	scrutT := c.checkExpr(s.Expr, nil)
	if scrutT == Invalid {
		return
	}
	armIndices := make([]int, len(s.Arms))
	for i := range armIndices {
		armIndices[i] = -1
	}

	hasWildcard := false
	covered := make(map[int]bool)
	seenTrue, seenFalse := false, false

	for i, arm := range s.Arms {
		pat := arm.Pattern
		c.pushScope()
		switch pat.Kind {
		case ast.PatWildcard:
			hasWildcard = true

		case ast.PatInt:
			if !scrutT.IsInt() {
				c.diags.Add(pat.Span, "integer pattern cannot match type %s", scrutT)
			}

		case ast.PatBool:
			if scrutT != Bool {
				c.diags.Add(pat.Span, "bool pattern cannot match type %s", scrutT)
			} else if pat.BoolVal {
				seenTrue = true
			} else {
				seenFalse = true
			}

		case ast.PatVariant:
			if scrutT.Kind != KindEnum {
				c.diags.Add(pat.Span, "variant pattern %q cannot match non-enum type %s", pat.Name, scrutT)
			} else {
				if pat.EnumName != "" && pat.EnumName != scrutT.BaseName && pat.EnumName != scrutT.Name {
					c.diags.Add(pat.Span, "pattern enum %q does not match scrutinee type %s", pat.EnumName, scrutT)
				}
				v, vIdx := scrutT.VariantByName(pat.Name)
				if v == nil {
					c.diags.Add(pat.Span, "enum %s has no variant %q", scrutT, pat.Name)
				} else {
					armIndices[i] = vIdx
					covered[vIdx] = true
					if pat.Binding != "" {
						if v.Payload == nil {
							c.diags.Add(pat.Span, "unit variant %s.%s has no payload to bind", scrutT, v.Name)
						} else if pat.Binding != "_" {
							c.defineVar(pat.Binding, localVar{typ: v.Payload, mutable: false, span: pat.Span})
						}
					}
				}
			}
		}
		c.checkStmt(arm.Body)
		c.popScope()
	}

	c.checked.ArmVariantIdx[sid] = armIndices

	// Exhaustiveness check.
	if !hasWildcard {
		switch {
		case scrutT.Kind == KindEnum:
			for i, v := range scrutT.Variants {
				if !covered[i] {
					c.diags.Add(s.Span, "non-exhaustive match on %s: missing variant %q", scrutT, v.Name)
				}
			}
		case scrutT == Bool:
			if !seenTrue || !seenFalse {
				c.diags.Add(s.Span, "non-exhaustive match on bool")
			}
		case scrutT.IsInt():
			c.diags.Add(s.Span, "non-exhaustive match on %s: wildcard '_' arm required", scrutT)
		}
	}
}

func (c *Checker) resolveEnumQualifier(e ast.Expr, expected *Type) *Type {
	if e.Kind != ast.ExprIdent {
		return nil
	}
	if e.Text == "Option" {
		if len(e.TypeArgs) == 1 {
			elem := c.resolveType(e.TypeArgs[0])
			if elem == Invalid {
				return Invalid
			}
			return c.checked.InternOption(elem)
		}
		if expected != nil && expected.IsOption {
			return expected
		}
		return nil
	}
	if e.Text == "Result" {
		if len(e.TypeArgs) == 2 {
			okT := c.resolveType(e.TypeArgs[0])
			errT := c.resolveType(e.TypeArgs[1])
			if okT == Invalid || errT == Invalid {
				return Invalid
			}
			return c.checked.InternResult(okT, errT)
		}
		if expected != nil && expected.IsResult {
			return expected
		}
		return nil
	}
	if t, ok := c.checked.NamedTypes[e.Text]; ok && t.Kind == KindEnum {
		return t
	}
	return nil
}

func (c *Checker) checkExpr(eid ast.ExprID, expected *Type) *Type {
	if eid == ast.NoExpr {
		return Invalid
	}
	e := c.file.Exprs[eid]
	var t *Type

	switch e.Kind {
	case ast.ExprIntLit:
		if expected != nil && expected.IsInt() {
			t = expected
		} else {
			t = I32
		}

	case ast.ExprBoolLit:
		t = Bool

	case ast.ExprStrLit:
		t = Str

	case ast.ExprIdent:
		if v, ok := c.lookupVar(e.Text); ok {
			t = v.typ
		} else if sig, ok := c.checked.Fns[e.Text]; ok && len(sig.TypeParams) == 0 {
			c.checked.FnValExprs[eid] = sig
			var pNames []string
			for _, p := range sig.Params {
				if p.Mode != ast.ModeLet {
					pNames = append(pNames, p.Mode.String()+" "+p.Type.Name)
				} else {
					pNames = append(pNames, p.Type.Name)
				}
			}
			t = &Type{
				Kind:     KindFn,
				Name:     "fn(" + strings.Join(pNames, ", ") + ") -> " + sig.Return.Name,
				IsCopy:   true,
				FnParams: sig.Params,
				FnReturn: sig.Return,
			}
		} else {
			c.diags.Add(e.Span, "undefined identifier %q", e.Text)
			t = Invalid
		}

	case ast.ExprStructLit:
		var st *Type
		var ok bool
		if e.Pkg != "" {
			ip, hasPkg := c.imported[e.Pkg]
			if !hasPkg {
				c.diags.Add(e.Span, "unknown imported package %q", e.Pkg)
				t = Invalid
				break
			}
			st, ok = ip.types[e.Text]
			if !ok || st.Kind != KindStruct {
				c.diags.Add(e.Span, "struct %q is not exported by package %q", e.Text, e.Pkg)
				t = Invalid
				break
			}
		} else {
			st, ok = c.checked.NamedTypes[e.Text]
			if !ok || st.Kind != KindStruct {
				c.diags.Add(e.Span, "unknown struct %q", e.Text)
				t = Invalid
				break
			}
		}
		seen := make(map[string]bool)
		for _, fi := range e.Fields {
			if seen[fi.Name] {
				c.diags.Add(fi.Span, "duplicate field %q in struct literal %s", fi.Name, st.Name)
				continue
			}
			seen[fi.Name] = true
			fInfo, _ := st.FieldByName(fi.Name)
			if fInfo == nil {
				c.diags.Add(fi.Span, "struct %s has no field %q", st.Name, fi.Name)
				c.checkExpr(fi.Expr, nil)
				continue
			}
			if st.PkgPath != "" && st.PkgPath != c.pkgPath && !fInfo.Pub {
				c.diags.Add(fi.Span, "field %q of struct %s.%s is private", fi.Name, st.PkgPath, st.Name)
			}
			vt := c.checkExpr(fi.Expr, fInfo.Type)
			if vt != Invalid && fInfo.Type != Invalid && vt != fInfo.Type {
				c.diags.Add(fi.Span, "field %q expects %s, got %s", fi.Name, fInfo.Type, vt)
			}
		}
		for _, fInfo := range st.Fields {
			if !seen[fInfo.Name] {
				c.diags.Add(e.Span, "missing field %q in struct literal %s", fInfo.Name, st.Name)
			}
		}
		t = st

	case ast.ExprSliceLit:
		var elemT *Type
		if expected != nil && expected.Kind == KindSlice {
			elemT = expected.Elem
		}
		if len(e.Args) == 0 {
			if elemT == nil {
				c.diags.Add(e.Span, "cannot infer element type of empty slice literal")
				t = Invalid
				break
			}
			t = c.checked.InternSlice(elemT)
			break
		}
		for _, a := range e.Args {
			at := c.checkExpr(a, elemT)
			if elemT == nil && at != Invalid {
				elemT = at
			} else if elemT != nil && at != Invalid && at != elemT {
				c.diags.Add(c.file.Exprs[a].Span, "slice element has type %s, expected %s", at, elemT)
			}
		}
		if elemT == nil {
			t = Invalid
		} else {
			t = c.checked.InternSlice(elemT)
		}

	case ast.ExprField:
		// Check if LHS is an enum type qualifier (unit variant: Enum.Variant).
		if enumT := c.resolveEnumQualifier(c.file.Exprs[e.LHS], expected); enumT != nil {
			if enumT == Invalid {
				t = Invalid
				break
			}
			v, vIdx := enumT.VariantByName(e.Text)
			if v == nil {
				c.diags.Add(e.Span, "enum %s has no variant %q", enumT, e.Text)
				t = Invalid
				break
			}
			if v.Payload != nil {
				c.diags.Add(e.Span, "variant %s.%s requires a payload of type %s", enumT, v.Name, v.Payload)
				t = Invalid
				break
			}
			c.checked.VariantExprs[eid] = VariantRef{Enum: enumT, VariantIdx: vIdx}
			t = enumT
			break
		}

		recvT := c.checkExpr(e.LHS, nil)
		if recvT == Invalid {
			t = Invalid
			break
		}
		if recvT.Kind != KindStruct {
			c.diags.Add(e.Span, "cannot access field %q on non-struct type %s", e.Text, recvT)
			t = Invalid
			break
		}
		fInfo, _ := recvT.FieldByName(e.Text)
		if fInfo == nil {
			c.diags.Add(e.Span, "struct %s has no field %q", recvT, e.Text)
			t = Invalid
			break
		}
		if recvT.PkgPath != "" && recvT.PkgPath != c.pkgPath && !fInfo.Pub {
			c.diags.Add(e.Span, "field %q of struct %s.%s is private", e.Text, recvT.PkgPath, recvT.Name)
		}
		t = fInfo.Type

	case ast.ExprIndex:
		recvT := c.checkExpr(e.LHS, nil)
		idxT := c.checkExpr(e.RHS, Usize)
		if idxT != Invalid && !idxT.IsInt() {
			c.diags.Add(c.file.Exprs[e.RHS].Span, "index must be integer type, got %s", idxT)
		}
		if recvT == Invalid {
			t = Invalid
		} else if recvT.Kind == KindSlice {
			t = recvT.Elem
		} else if recvT == Str {
			t = U8
		} else {
			c.diags.Add(e.Span, "cannot index into type %s (only Slice<T> and str support indexing in v0.1)", recvT)
			t = Invalid
		}

	case ast.ExprTry:
		opT := c.checkExpr(e.LHS, nil)
		if opT == Invalid {
			t = Invalid
			break
		}
		switch {
		case opT.IsOption:
			if !c.curFn.Return.IsOption {
				c.diags.Add(e.Span, "operator '?' on %s requires enclosing function to return Option<...>, got %s", opT, c.curFn.Return)
				t = Invalid
			} else {
				t = opT.Elem
			}
		case opT.IsResult:
			if !c.curFn.Return.IsResult || c.curFn.Return.ErrType != opT.ErrType {
				c.diags.Add(e.Span, "operator '?' on %s requires enclosing function to return Result<..., %s>, got %s", opT, opT.ErrType, c.curFn.Return)
				t = Invalid
			} else {
				t = opT.Elem
			}
		default:
			c.diags.Add(e.Span, "operator '?' requires Option or Result, got %s", opT)
			t = Invalid
		}

	case ast.ExprCast:
		srcT := c.checkExpr(e.LHS, nil)
		dstT := c.resolveType(e.CastType)
		if srcT == Invalid || dstT == Invalid {
			t = Invalid
			break
		}
		if !((srcT.IsNumeric() || srcT == Bool) && dstT.IsNumeric()) {
			c.diags.Add(e.Span, "cannot cast from %s to %s", srcT, dstT)
			t = Invalid
			break
		}
		t = dstT

	case ast.ExprRange:
		lt := c.checkExpr(e.LHS, nil)
		rt := c.checkExpr(e.RHS, lt)
		if lt != Invalid && rt != Invalid && (!lt.IsInt() || lt != rt) {
			c.diags.Add(e.Span, "range requires matching integer bounds, got %s and %s", lt, rt)
		}
		t = lt

	case ast.ExprUnary:
		opType := c.checkExpr(e.LHS, expected)
		if opType == Invalid {
			t = Invalid
			break
		}
		switch e.Op {
		case lexer.Minus:
			if !opType.IsInt() {
				c.diags.Add(e.Span, "unary '-' requires integer type, got %s", opType)
				t = Invalid
			} else {
				t = opType
			}
		case lexer.Bang:
			if opType != Bool {
				c.diags.Add(e.Span, "unary '!' requires bool, got %s", opType)
				t = Invalid
			} else {
				t = Bool
			}
		default:
			t = Invalid
		}

	case ast.ExprBinary:
		lt := c.checkExpr(e.LHS, nil)
		rt := c.checkExpr(e.RHS, lt)
		if lt == Invalid || rt == Invalid {
			t = Invalid
			break
		}
		switch e.Op {
		case lexer.Plus, lexer.Minus, lexer.Star, lexer.Slash, lexer.Percent:
			if !lt.IsInt() || lt != rt {
				c.diags.Add(e.Span, "operator %s requires matching integer operands, got %s and %s", e.Op, lt, rt)
				t = Invalid
			} else {
				t = lt
			}
		case lexer.Lt, lexer.LtEq, lexer.Gt, lexer.GtEq:
			if !lt.IsInt() || lt != rt {
				c.diags.Add(e.Span, "operator %s requires matching integer operands, got %s and %s", e.Op, lt, rt)
				t = Invalid
			} else {
				t = Bool
			}
		case lexer.Eq, lexer.NotEq:
			if lt != rt {
				c.diags.Add(e.Span, "operator %s requires matching operand types, got %s and %s", e.Op, lt, rt)
				t = Invalid
			} else {
				t = Bool
			}
		case lexer.AndAnd, lexer.OrOr:
			if lt != Bool || rt != Bool {
				c.diags.Add(e.Span, "operator %s requires bool operands, got %s and %s", e.Op, lt, rt)
				t = Invalid
			} else {
				t = Bool
			}
		default:
			t = Invalid
		}

	case ast.ExprCall:
		t = c.checkCall(eid, e, expected)
	}

	c.checked.ExprTypes[eid] = t
	return t
}

func (c *Checker) checkCall(eid ast.ExprID, e ast.Expr, expected *Type) *Type {
	callee := c.file.Exprs[e.LHS]

	// Built-in `panic(msg: str) -> void`.
	if callee.Kind == ast.ExprIdent && callee.Text == "panic" {
		if len(e.Args) != 1 {
			c.diags.Add(e.Span, "panic expects 1 argument (str), got %d", len(e.Args))
			return Void
		}
		at := c.checkExpr(e.Args[0], Str)
		if at != Invalid && at != Str {
			c.diags.Add(c.file.Exprs[e.Args[0]].Span, "panic expects str, got %s", at)
		}
		return Void
	}

	// Enum payload constructor OR cross-package function call (e.g. math.dot(a, b)).
	if callee.Kind == ast.ExprField {
		if recvIdent := c.file.Exprs[callee.LHS]; recvIdent.Kind == ast.ExprIdent {
			if ip, isPkg := c.imported[recvIdent.Text]; isPkg {
				sig, ok := ip.fns[callee.Text]
				if !ok {
					c.diags.Add(callee.Span, "function %q is not exported by package %q", callee.Text, recvIdent.Text)
					return Invalid
				}
				c.checked.PkgFnCalls[eid] = sig
				if len(sig.TypeParams) > 0 {
					return c.checkGenericCall(eid, e, sig)
				}
				c.checkCallArgs(e, sig, 0)
				return sig.Return
			}
		}
		if enumT := c.resolveEnumQualifier(c.file.Exprs[callee.LHS], expected); enumT != nil {
			if enumT == Invalid {
				return Invalid
			}
			v, vIdx := enumT.VariantByName(callee.Text)
			if v == nil {
				c.diags.Add(callee.Span, "enum %s has no variant %q", enumT, callee.Text)
				return Invalid
			}
			if v.Payload == nil {
				c.diags.Add(e.Span, "unit variant %s.%s takes no payload", enumT, v.Name)
				return Invalid
			}
			if len(e.Args) != 1 {
				c.diags.Add(e.Span, "variant %s.%s expects 1 payload argument, got %d", enumT, v.Name, len(e.Args))
				return Invalid
			}
			pt := c.checkExpr(e.Args[0], v.Payload)
			if pt != Invalid && pt != v.Payload {
				c.diags.Add(c.file.Exprs[e.Args[0]].Span, "variant %s.%s payload expects %s, got %s", enumT, v.Name, v.Payload, pt)
			}
			c.checked.VariantExprs[eid] = VariantRef{Enum: enumT, VariantIdx: vIdx}
			return enumT
		}

		// Built-in `.len()` method on Slice<T> and str.
		recvT := c.checkExpr(callee.LHS, nil)
		if (recvT.Kind == KindSlice || recvT == Str) && callee.Text == "len" {
			if len(e.Args) != 0 {
				c.diags.Add(e.Span, "len() takes no arguments, got %d", len(e.Args))
			}
			c.checked.BuiltinMethods[eid] = "len"
			return Usize
		}
		// Method call on a generic type parameter `T: Trait`.
		if recvT != nil && recvT.Kind == KindTypeParam {
			if recvT.Bound == nil {
				c.diags.Add(callee.Span, "type parameter %s has no trait bound for method %q", recvT.Name, callee.Text)
				return Invalid
			}
			mSig := recvT.Bound.MethodByName(callee.Text)
			if mSig == nil {
				c.diags.Add(callee.Span, "trait %s has no method %q", recvT.Bound.Name, callee.Text)
				return Invalid
			}
			c.checked.TraitMethodCalls[eid] = TraitMethodRef{
				TypeParam: recvT,
				Trait:     recvT.Bound,
				Method:    mSig,
			}
			if mSig.Params[0].Mode == ast.ModeInout {
				c.checkAssignable(callee.LHS)
			}
			// Build a substituted signature with Self -> recvT for argument checking.
			subSig := substituteSelf(mSig, recvT)
			c.checkCallArgs(e, subSig, 1)
			return subSig.Return
		}
		// Inherent method call on user struct/enum.
		if recvT != nil && recvT.Methods != nil {
			if mSig, ok := recvT.Methods[callee.Text]; ok {
				c.checked.MethodCalls[eid] = mSig
				if len(mSig.Params) == 0 || !mSig.Params[0].IsSelf {
					c.diags.Add(callee.Span, "method %q does not take self", callee.Text)
					return Invalid
				}
				if mSig.Params[0].Mode == ast.ModeInout {
					c.checkAssignable(callee.LHS)
				}
				c.checkCallArgs(e, mSig, 1)
				return mSig.Return
			}
		}
		// Concrete trait method call (e.g. score.cmp(other), score.eq(other), score.clone()).
		if recvT != nil && recvT != Invalid {
			for _, impl := range c.checked.TraitImplOrder {
				if impl.Target == recvT {
					if mSig, ok := impl.Methods[callee.Text]; ok {
						c.checked.MethodCalls[eid] = mSig
						if mSig.Params[0].Mode == ast.ModeInout {
							c.checkAssignable(callee.LHS)
						}
						c.checkCallArgs(e, mSig, 1)
						return mSig.Return
					}
				}
			}
		}
		c.diags.Add(callee.Span, "type %s has no method %q", recvT, callee.Text)
		return Invalid
	}

	if callee.Kind != ast.ExprIdent {
		c.diags.Add(callee.Span, "callee must be a function name")
		return Invalid
	}
	sig, ok := c.checked.Fns[callee.Text]
	if !ok {
		c.diags.Add(callee.Span, "undefined function %q", callee.Text)
		for _, a := range e.Args {
			c.checkExpr(a, nil)
		}
		return Invalid
	}
	if len(sig.TypeParams) > 0 {
		return c.checkGenericCall(eid, e, sig)
	}
	c.checkCallArgs(e, sig, 0)
	return sig.Return
}

func substituteSelf(sig *FnSig, target *Type) *FnSig {
	params := make([]ParamInfo, len(sig.Params))
	for i, p := range sig.Params {
		pt := p.Type
		if pt == SelfType {
			pt = target
		}
		params[i] = ParamInfo{Mode: p.Mode, IsSelf: p.IsSelf, Name: p.Name, Type: pt, Span: p.Span}
	}
	ret := sig.Return
	if ret == SelfType {
		ret = target
	}
	return &FnSig{
		Name:      sig.Name,
		TraitName: sig.TraitName,
		Params:    params,
		Return:    ret,
		Span:      sig.Span,
	}
}

func (c *Checker) checkGenericCall(eid ast.ExprID, e ast.Expr, sig *FnSig) *Type {
	if len(e.Args) != len(sig.Params) {
		c.diags.Add(e.Span, "function %q expects %d argument(s), got %d", sig.Name, len(sig.Params), len(e.Args))
		return Invalid
	}
	bindings := make([]*Type, len(sig.TypeParams))
	for i, a := range e.Args {
		p := sig.Params[i]
		var want *Type
		if p.Type.Kind == KindTypeParam {
			want = bindings[p.Type.TypeParamIndex]
		} else {
			want = p.Type
		}
		got := c.checkExpr(a, want)
		argSpan := c.file.Exprs[a].Span
		if p.Type.Kind == KindTypeParam {
			idx := p.Type.TypeParamIndex
			if bindings[idx] == nil {
				bindings[idx] = got
			} else if got != Invalid && bindings[idx] != Invalid && bindings[idx] != got {
				c.diags.Add(argSpan, "argument %d to %q has type %s, expected %s (inferred for %s)", i+1, sig.Name, got, bindings[idx], p.Type.Name)
			}
		} else if p.Type.Kind == KindFn && got != nil && got.Kind == KindFn {
			if len(p.Type.FnParams) != len(got.FnParams) {
				c.diags.Add(argSpan, "function argument %d to %q has %d param(s), expected %d", i+1, sig.Name, len(got.FnParams), len(p.Type.FnParams))
			} else {
				for j, fp := range p.Type.FnParams {
					gp := got.FnParams[j]
					if fp.Type.Kind == KindTypeParam {
						idx := fp.Type.TypeParamIndex
						if bindings[idx] == nil {
							bindings[idx] = gp.Type
						} else if gp.Type != Invalid && bindings[idx] != Invalid && bindings[idx] != gp.Type {
							c.diags.Add(argSpan, "function argument %d param %d has type %s, expected %s", i+1, j+1, gp.Type, bindings[idx])
						}
					} else if fp.Type != gp.Type {
						c.diags.Add(argSpan, "function argument %d param %d has type %s, expected %s", i+1, j+1, gp.Type, fp.Type)
					}
				}
				if p.Type.FnReturn != got.FnReturn {
					c.diags.Add(argSpan, "function argument %d returns %s, expected %s", i+1, got.FnReturn, p.Type.FnReturn)
				}
			}
		} else if want != Invalid && got != Invalid && got != want {
			c.diags.Add(argSpan, "argument %d to %q has type %s, expected %s", i+1, sig.Name, got, want)
		}

		// Mode check.
		var callMode ast.ParamMode
		if i < len(e.ArgModes) {
			callMode = e.ArgModes[i]
		}
		switch p.Mode {
		case ast.ModeInout:
			if callMode != ast.ModeInout {
				c.diags.Add(argSpan, "argument %d to %q requires 'inout' at call site", i+1, sig.Name)
			}
			c.checkAssignable(a)
		case ast.ModeSink:
			if callMode == ast.ModeInout {
				c.diags.Add(argSpan, "argument %d to %q expects 'sink', got 'inout'", i+1, sig.Name)
			} else if got != nil && got != Invalid && !got.IsCopy && callMode != ast.ModeSink {
				if c.file.Exprs[a].Kind == ast.ExprIdent || c.file.Exprs[a].Kind == ast.ExprField {
					c.diags.Add(argSpan, "argument %d to %q moves non-@copy value; write 'sink' explicitly", i+1, sig.Name)
				}
			}
		case ast.ModeLet:
			if callMode != ast.ModeLet {
				c.diags.Add(argSpan, "argument %d to %q is a read-only 'let' parameter, cannot pass %s", i+1, sig.Name, callMode)
			}
		}
	}

	// Verify all type params were inferred and satisfy their trait bounds.
	for i, tp := range sig.TypeParams {
		concrete := bindings[i]
		if concrete == nil || concrete == Invalid {
			c.diags.Add(e.Span, "cannot infer type parameter %s in call to %q", tp.Name, sig.Name)
			return Invalid
		}
		if tp.Bound != nil {
			if c.checked.LookupTraitImpl(tp.Bound.Name, concrete) == nil {
				c.diags.Add(e.Span, "type %s does not implement trait %q required by %q", concrete, tp.Bound.Name, sig.Name)
			}
		}
	}

	c.checked.GenericCalls[eid] = bindings
	if sig.Return.Kind == KindTypeParam {
		return bindings[sig.Return.TypeParamIndex]
	}
	return sig.Return
}

func (c *Checker) checkCallArgs(e ast.Expr, sig *FnSig, paramOffset int) {
	expectedCount := len(sig.Params) - paramOffset
	if len(e.Args) != expectedCount {
		c.diags.Add(e.Span, "function %q expects %d argument(s), got %d", sig.Name, expectedCount, len(e.Args))
	}
	for i, a := range e.Args {
		var want *Type
		var wantMode ast.ParamMode
		if i+paramOffset < len(sig.Params) {
			want = sig.Params[i+paramOffset].Type
			wantMode = sig.Params[i+paramOffset].Mode
		}
		got := c.checkExpr(a, want)
		argSpan := c.file.Exprs[a].Span
		if want != nil && want != Invalid && got != Invalid && got != want {
			c.diags.Add(argSpan, "argument %d to %q has type %s, expected %s", i+1, sig.Name, got, want)
		}
		var callMode ast.ParamMode
		if i < len(e.ArgModes) {
			callMode = e.ArgModes[i]
		}
		if i+paramOffset < len(sig.Params) {
			switch wantMode {
			case ast.ModeInout:
				if callMode != ast.ModeInout {
					c.diags.Add(argSpan, "argument %d to %q requires 'inout' at call site", i+1, sig.Name)
				}
				c.checkAssignable(a)
			case ast.ModeSink:
				if callMode == ast.ModeInout {
					c.diags.Add(argSpan, "argument %d to %q expects 'sink', got 'inout'", i+1, sig.Name)
				} else if got != nil && got != Invalid && !got.IsCopy && callMode != ast.ModeSink {
					// For move-only variables, require explicit `sink` at call site (temporaries like StructLit are already rvalues).
					if c.file.Exprs[a].Kind == ast.ExprIdent || c.file.Exprs[a].Kind == ast.ExprField {
						c.diags.Add(argSpan, "argument %d to %q moves non-@copy value; write 'sink' explicitly", i+1, sig.Name)
					}
				}
			case ast.ModeLet:
				if callMode != ast.ModeLet {
					c.diags.Add(argSpan, "argument %d to %q is a read-only 'let' parameter, cannot pass %s", i+1, sig.Name, callMode)
				}
			}
		}
	}
}
