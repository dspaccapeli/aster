package types

import (
	"aster-lang/internal/ast"
	"aster-lang/internal/diag"
	"aster-lang/internal/lexer"
)

func (c *Checker) resolveEnumQualifier(e ast.Expr, expected *Type) *Type {
	tm, t := c.enumNamed(e)
	if tm != nil {
		return c.enumInstanceFor(tm, e, expected)
	}
	return t
}

// enumNamed resolves e, a qualifier such as `Tree` or `lib.Tree`, to the generic enum or the enum it names. Neither,
// if it names something else.
func (c *Checker) enumNamed(e ast.Expr) (*Template, *Type) {
	var tm *Template
	var t *Type
	switch {
	case e.Kind == ast.ExprIdent:
		if _, _, isLocal := c.resolveLocal(e.Text); isLocal {
			return nil, nil
		}
		tm = c.lookupTemplate(e.Text)
		t, _ = c.lookupNamedType(e.Text)
	case e.Kind == ast.ExprField && c.file.Exprs[e.LHS].Kind == ast.ExprIdent:
		alias := c.file.Exprs[e.LHS].Text
		if _, _, isLocal := c.resolveLocal(alias); isLocal {
			return nil, nil
		}
		ip, ok := c.lookupImport(alias)
		if !ok {
			return nil, nil
		}
		tm, t = ip.templates[e.Text], ip.types[e.Text]
	default:
		return nil, nil
	}
	if tm != nil && tm.Enum {
		return tm, nil
	}
	if t != nil && t.Kind == KindEnum {
		return nil, t
	}
	return nil, nil
}

// inferEnum is what enumInstanceFor returns when the arguments of a generic enum are to be found from a payload.
var inferEnum = &Type{Kind: KindInvalid, Name: "<infer>"}

// enumInstanceFor picks the instance of generic enum tm that a variant expression builds: the one its arguments name
// (`Tree<i32>.Leaf`), the one expected, or inferEnum, for the payload to decide.
func (c *Checker) enumInstanceFor(tm *Template, e ast.Expr, expected *Type) *Type {
	if len(e.TypeArgs) > 0 {
		args := make([]*Type, len(e.TypeArgs))
		for i, a := range e.TypeArgs {
			if args[i] = c.resolveType(a); args[i] == Invalid {
				return Invalid
			}
		}
		return c.instantiate(tm, args, e.Span)
	}
	if expected != nil && expected.Kind == KindEnum && expected.InstArgs != nil && c.templateOf(expected) == tm {
		return expected
	}
	return inferEnum
}

// inferVariant checks payload arg of variant name of generic enum tm, whose arguments are not known otherwise, and
// returns the instance whose payload has the argument's type.
func (c *Checker) inferVariant(tm *Template, name string, arg ast.ExprID, span diag.Span) *Type {
	c.registerGeneric(tm)
	v, _ := tm.Self.VariantByName(name)
	if v == nil {
		c.diags.Add(span, "enum %s has no variant %q", tm.Name, name)
		return Invalid
	}
	if v.Payload == nil || arg == ast.NoExpr {
		c.diags.Add(span, "cannot tell which %s<...> this builds: write %s<Type>.%s or use it where the type is known (a typed let, a return, an argument)", tm.Name, tm.Name, name)
		return Invalid
	}
	got := c.checkExpr(arg, nil)
	if got == Invalid {
		return Invalid
	}
	bindings := make([]*Type, len(tm.params))
	if !c.unify(v.Payload, got, bindings) {
		c.diags.Add(c.file.Exprs[arg].Span, "variant %s.%s payload expects %s, got %s", tm.Name, name, v.Payload, got)
		return Invalid
	}
	for _, b := range bindings {
		if b == nil {
			c.diags.Add(span, "cannot tell which %s<...> this builds: write %s<Type>.%s(...)", tm.Name, tm.Name, name)
			return Invalid
		}
	}
	return c.instantiate(tm, bindings, span)
}

func (c *Checker) checkExpr(eid ast.ExprID, expected *Type) *Type {
	if eid == ast.NoExpr {
		return Invalid
	}
	e := c.file.Exprs[eid]
	var t *Type

	switch e.Kind {
	case ast.ExprIntLit:
		t = c.checkIntLit(eid, expected, false)

	case ast.ExprFloatLit:
		t = c.checkFloatLit(e, expected)

	case ast.ExprBoolLit:
		t = Bool

	case ast.ExprStrLit:
		t = Str

	case ast.ExprIdent:
		if v, idx, ok := c.resolveLocal(e.Text); ok {
			t = v.typ
			if cp := c.noteCapture(e.Text, v, idx, &CaptureUse{Fields: c.identFields[eid]}, e.Span); cp != nil {
				c.checked.CaptureIdents[eid] = cp
			}
			if t.Kind == KindFnLent && !c.argOK[eid] {
				c.diags.Add(e.Span, "%q is only lent to this function for the call: it can be called or passed on as an argument, but not stored, returned, copied or replaced; to keep a callable, take it with `sink %s: %s`", e.Text, e.Text, t)
				t = Invalid
			}
		} else if k, ok := c.lookupConst(e.Text, e.Span); ok {
			t = c.useConst(eid, k)
		} else if sig, ok := c.lookupFn(e.Text); ok && len(sig.TypeParams) == 0 {
			t = c.namedFn(eid, e, sig, expected)
		} else {
			c.diags.Add(e.Span, "undefined identifier %q", e.Text)
			t = Invalid
		}

	case ast.ExprStructLit:
		var st *Type
		var ok bool
		if e.Pkg != "" {
			ip, hasPkg := c.lookupImport(e.Pkg)
			if !hasPkg {
				c.diags.Add(e.Span, "unknown imported package %q", e.Pkg)
				t = Invalid
				break
			}
			if tm := ip.templates[e.Text]; tm != nil {
				if st = c.genericInstanceFor(tm, e, expected); st == Invalid {
					t = Invalid
					break
				}
			} else if st, ok = ip.types[e.Text]; !ok || st.Kind != KindStruct {
				c.diags.Add(e.Span, "struct %q is not exported by package %q", e.Text, e.Pkg)
				t = Invalid
				break
			}
		} else if tm := c.lookupTemplate(e.Text); tm != nil {
			st = c.genericInstanceFor(tm, e, expected)
			ok = st != nil && st != Invalid
			if !ok {
				t = Invalid
				break
			}
		} else {
			st, ok = c.lookupNamedType(e.Text)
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
			if !c.fieldVisible(st, fInfo) {
				c.diags.Add(fi.Span, "field %q of struct %s.%s is private", fi.Name, c.declaringPkg(st), st.BaseName)
			}
			vt := c.checkExpr(fi.Expr, fInfo.Type)
			if vt != Invalid && fInfo.Type != Invalid && vt != fInfo.Type {
				c.diags.Add(fi.Span, "field %q expects %s, got %s", fi.Name, fInfo.Type, vt)
			}
		}
		var defaulted []FieldDefault
		for i := range st.Fields {
			fInfo := &st.Fields[i]
			if seen[fInfo.Name] {
				continue
			}
			if !c.fieldVisible(st, fInfo) {
				// Also if it has a default: whoever may leave a private field out can make a value that its package did not.
				c.diags.Add(e.Span, "missing field %q in struct literal %s: it is private, so only package %s can write this literal", fInfo.Name, st.Name, c.declaringPkg(st))
			} else if v := c.fieldDefault(st, fInfo); v != nil {
				defaulted = append(defaulted, FieldDefault{Name: fInfo.Name, Type: fInfo.Type, Value: v})
			} else {
				c.diags.Add(e.Span, "missing field %q in struct literal %s", fInfo.Name, st.Name)
			}
		}
		if defaulted != nil {
			c.checked.Defaulted[eid] = defaulted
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
			t = c.sliceLitType(e, elemT)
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
			t = c.sliceLitType(e, elemT)
		}

	case ast.ExprField:
		c.noteFieldChain(eid)
		// Check if LHS is an enum type qualifier (unit variant: Enum.Variant).
		if enumT := c.resolveEnumQualifier(c.file.Exprs[e.LHS], expected); enumT != nil {
			if enumT == inferEnum {
				tm, _ := c.enumNamed(c.file.Exprs[e.LHS])
				enumT = c.inferVariant(tm, e.Text, ast.NoExpr, e.Span)
			}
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

		// A constant or function exported by another package: pkg.name.
		if lhs := c.file.Exprs[e.LHS]; lhs.Kind == ast.ExprIdent {
			if _, _, isLocal := c.resolveLocal(lhs.Text); !isLocal {
				if ip, isPkg := c.lookupImport(lhs.Text); isPkg {
					if k := ip.consts[e.Text]; k != nil {
						t = c.useConst(eid, k)
						break
					}
					if sig, ok := ip.fns[e.Text]; ok && len(sig.TypeParams) == 0 {
						t = c.namedFn(eid, e, sig, expected)
						break
					}
					c.diags.Add(e.Span, "package %q exports no constant or plain function %q", lhs.Text, e.Text)
					t = Invalid
					break
				}
			}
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
		if !c.fieldVisible(recvT, fInfo) {
			c.diags.Add(e.Span, "field %q of struct %s.%s is private", e.Text, c.declaringPkg(recvT), recvT.BaseName)
		}
		t = fInfo.Type

	case ast.ExprIndex:
		recvT := c.checkExpr(e.LHS, nil)
		if c.file.Exprs[e.RHS].Kind == ast.ExprRange {
			rng := c.file.Exprs[e.RHS]
			loT := c.checkExpr(rng.LHS, Usize)
			if loT != Invalid && !loT.IsInt() {
				c.diags.Add(c.file.Exprs[rng.LHS].Span, "range start must be integer type, got %s", loT)
			}
			hiT := c.checkExpr(rng.RHS, Usize)
			if hiT != Invalid && !hiT.IsInt() {
				c.diags.Add(c.file.Exprs[rng.RHS].Span, "range end must be integer type, got %s", hiT)
			}
			if recvT == Invalid {
				t = Invalid
			} else if recvT == Str || recvT.Kind == KindSlice {
				t = recvT
			} else {
				c.diags.Add(e.Span, "cannot sub-slice type %s (only Slice<T> and str support s[a..b])", recvT)
				t = Invalid
			}
			break
		}
		if recvT.Methods["borrow[]"] != nil {
			sig := recvT.Methods["borrow[]"]
			c.checkMethodVisible(recvT, sig, e.Span)
			c.requireUnsafe(sig, e.Span)
			idxT := c.checkExpr(e.RHS, sig.Params[1].Type)
			if idxT != Invalid && idxT != sig.Params[1].Type {
				c.diags.Add(c.file.Exprs[e.RHS].Span, "index of %s must be %s, got %s", recvT, sig.Params[1].Type, idxT)
			}
			c.checked.BorrowIndex[eid] = sig
			t = sig.PlaceType
			break
		}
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
		dstT := c.resolveType(e.CastType)
		srcT := c.checkExpr(e.LHS, c.castHint(e.LHS, dstT))
		if srcT == Invalid || dstT == Invalid {
			t = Invalid
			break
		}
		if v := srcT.payloadVariant(); srcT.Kind == KindEnum && dstT.IsInt() && v == "" {
			t = dstT // the variant's position, counted from 0
			break
		} else if srcT.Kind == KindEnum && dstT.IsInt() {
			c.diags.Add(e.Span, "cannot cast from %s to %s: only an enum without payloads is a number, and its variant %s has one", srcT, dstT, v)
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
		var opType *Type
		if e.Op == lexer.Minus && c.file.Exprs[e.LHS].Kind == ast.ExprIntLit {
			opType = c.checkIntLit(e.LHS, expected, true) // -128 fits in i8 although 128 does not
		} else {
			opType = c.checkExpr(e.LHS, expected)
		}
		if opType == Invalid {
			t = Invalid
			break
		}
		switch e.Op {
		case lexer.Minus:
			if !opType.IsNumeric() {
				c.diags.Add(e.Span, "unary '-' requires a number, got %s", opType)
				t = Invalid
			} else {
				t = opType
			}
		case lexer.Caret:
			if !opType.IsInt() {
				c.diags.Add(e.Span, "unary '^' requires integer type, got %s", opType)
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
		t = c.checkBinary(eid, e, expected)

	case ast.ExprCall:
		t = c.checkCall(eid, e, expected)

	case ast.ExprLambda:
		t = c.checkLambda(eid, e, expected)
	}
	if !c.exactType[eid] {
		t = c.weakened(t, expected)
	}

	c.checked.ExprTypes[eid] = t
	return t
}

// payloadVariant is the name of an enum's first variant that has a payload, or "".
func (t *Type) payloadVariant() string {
	for _, v := range t.Variants {
		if v.Payload != nil {
			return v.Name
		}
	}
	return ""
}

func (c *Checker) useConst(eid ast.ExprID, k *Constant) *Type {
	if k == nil {
		return Invalid
	}
	c.checked.ConstExprs[eid] = k.Value
	return k.Type
}
