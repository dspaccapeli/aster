package types

import (
	"strings"

	"aster-lang/internal/ast"
	"aster-lang/internal/diag"
	"aster-lang/internal/lexer"
)

func (c *Checker) resolveEnumQualifier(e ast.Expr, expected *Type) *Type {
	if e.Kind != ast.ExprIdent {
		return nil
	}
	if e.Text == "Option" {
		if len(e.TypeArgs) == 1 {
			elem := c.noSlice(c.resolveType(e.TypeArgs[0]), e.Span, "be stored in an Option")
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
			okT := c.noSlice(c.resolveType(e.TypeArgs[0]), e.Span, "be stored in a Result")
			errT := c.noSlice(c.resolveType(e.TypeArgs[1]), e.Span, "be stored in a Result")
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
		if v, idx, ok := c.resolveLocal(e.Text); ok {
			t = v.typ
			if c.noteCapture(e.Text, v, idx, false, c.identFields[eid]) {
				c.checked.CaptureIdents[eid] = true
			}
			if t != nil && t.Kind == KindClosure && !c.argOK[eid] {
				c.diags.Add(e.Span, "closure value %q can only be called or passed directly as a function argument; closures cannot be stored, copied or returned", e.Text)
			}
		} else if sig, ok := c.checked.Fns[e.Text]; ok && len(sig.TypeParams) == 0 && expected != nil && expected.Kind == KindClosure && c.argOK[eid] {
			t = c.checkNamedFnAsClosure(eid, e, sig, expected)
		} else if sig, ok := c.checked.Fns[e.Text]; ok && len(sig.TypeParams) == 0 {
			t = c.fnValue(eid, e.Span, sig)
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
		} else if tm := c.templates[e.Text]; tm != nil {
			st = c.genericInstanceFor(tm, e, expected)
			ok = st != nil && st != Invalid
			if !ok {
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
			if !c.fieldVisible(st, fInfo) {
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
			t = c.checkSliceLit(eid, e, elemT)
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
			t = c.checkSliceLit(eid, e, elemT)
		}

	case ast.ExprField:
		c.noteFieldChain(eid)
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

		// A function exported by another package, used as a value: pkg.name.
		if lhs := c.file.Exprs[e.LHS]; lhs.Kind == ast.ExprIdent {
			if _, _, isLocal := c.resolveLocal(lhs.Text); !isLocal {
				if ip, isPkg := c.imported[lhs.Text]; isPkg {
					if sig, ok := ip.fns[e.Text]; ok && len(sig.TypeParams) == 0 {
						t = c.fnValue(eid, e.Span, sig)
						break
					}
					c.diags.Add(e.Span, "package %q exports no plain function %q", lhs.Text, e.Text)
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
			c.diags.Add(e.Span, "field %q of struct %s.%s is private", e.Text, recvT.PkgPath, recvT.Name)
		}
		t = fInfo.Type

	case ast.ExprIndex:
		recvT := c.checkExpr(e.LHS, nil)
		if c.file.Exprs[e.RHS].Kind == ast.ExprRange {
			c.diags.Add(e.Span, "taking part of a slice with a range is not supported; pass the bounds along with the slice")
			t = Invalid
			break
		}
		if recvT.Kind == KindStruct && recvT.Methods["borrow[]"] != nil {
			sig := recvT.Methods["borrow[]"]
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
				if e.Op == lexer.Slash || e.Op == lexer.Percent {
					c.checkDivisor(e.RHS)
				}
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

	case ast.ExprLambda:
		t = c.checkLambda(eid, e, expected)
	}

	c.checked.ExprTypes[eid] = t
	return t
}

// fnValue is the type of a plain function used as a value.
func (c *Checker) fnValue(eid ast.ExprID, span diag.Span, sig *FnSig) *Type {
	c.requireUnsafe(sig, span)
	if (sig.IsExtern || sig.Unsafe) && c.unsafeDepth > 0 {
		// The value could be called later from safe code, which would lose the marker.
		c.diags.Add(span, "unsafe function %q cannot be used as a function value", sig.Name)
	}
	for _, p := range sig.Params {
		if p.Type != nil && p.Type.Kind == KindClosure {
			c.diags.Add(span, "function %q takes a scoped fn parameter and cannot be used as a function value", sig.Name)
			break
		}
	}
	c.checked.FnValExprs[eid] = sig
	return c.checked.InternFn(sig.Params, sig.Return)
}

// checkDivisor rejects a literal zero divisor; any other zero panics at run time.
func (c *Checker) checkDivisor(eid ast.ExprID) {
	if d := c.file.Exprs[eid]; d.Kind == ast.ExprIntLit && strings.Trim(d.Text, "0_") == "" {
		c.diags.Add(d.Span, "division by zero")
	}
}
