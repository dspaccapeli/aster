package types

import (
	"fmt"

	"aster-lang/internal/ast"
	"aster-lang/internal/diag"
	"aster-lang/internal/lexer"
)

func (c *Checker) resolveEnumQualifier(e ast.Expr, expected *Type) (*Type, bool) {
	tm, t := c.enumNamed(e)
	if tm != nil {
		return c.enumInstanceFor(tm, e, expected)
	}
	return t, false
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

// enumInstanceFor picks the instance of generic enum tm that a variant expression builds: the one its arguments name
// (`Tree<i32>.Leaf`), the one expected, or (nil, true) when the payload must decide.
func (c *Checker) enumInstanceFor(tm *Template, e ast.Expr, expected *Type) (*Type, bool) {
	if len(e.TypeArgs) > 0 {
		args := make([]*Type, len(e.TypeArgs))
		for i, a := range e.TypeArgs {
			if args[i] = c.resolveType(a); args[i] == Invalid {
				return Invalid, false
			}
		}
		return c.instantiate(tm, args, e.Span), false
	}
	if expected != nil && expected.Kind == KindEnum && expected.InstArgs != nil && c.templateOf(expected) == tm {
		return expected, false
	}
	return nil, true
}

// enumHint is what is known of the instance of a generic enum that a closure returns before its type is known: some of
// the arguments, with nil for the others.
type enumHint struct {
	tm   *Template
	args []*Type
}

// hintOf is the hint that t gives, an instance of a generic enum of whose arguments only those are known that known says.
// It is nil if t is no such type.
func (c *Checker) hintOf(t *Type, known func(i int, arg *Type) bool) *enumHint {
	if t == nil || t.Kind != KindEnum || t.InstArgs == nil {
		return nil
	}
	h := &enumHint{tm: c.templateOf(t), args: make([]*Type, len(t.InstArgs))}
	for i, a := range t.InstArgs {
		if known(i, a) {
			h.args[i] = a
		}
	}
	return h
}

// checkTryReturn checks that `?` on a value of type opT can return its None or Err from a function that returns ret.
func (c *Checker) checkTryReturn(opT, ret *Type, span diag.Span) bool {
	switch {
	case ret == Invalid:
		return false
	case opT.IsOption && !ret.IsOption:
		c.diags.Add(span, "operator '?' on %s requires enclosing function to return Option<...>, got %s", opT, ret).WithCode(diag.TypeMismatch)
		return false
	case opT.IsResult && (!ret.IsResult || ret.ErrType != opT.ErrType):
		c.diags.Add(span, "operator '?' on %s requires enclosing function to return Result<..., %s>, got %s", opT, opT.ErrType, ret).WithCode(diag.TypeMismatch)
		return false
	}
	return true
}

// inferVariant checks payload arg of variant name of generic enum tm, which expression eid builds and whose arguments are
// not known otherwise, and returns the instance whose payload has the argument's type.
func (c *Checker) inferVariant(tm *Template, name string, eid, arg ast.ExprID, span diag.Span) *Type {
	c.registerGeneric(tm)
	v, _ := tm.Self.VariantByName(name)
	if v == nil {
		c.diags.Add(span, "enum %s has no variant %q", tm.Name, name).WithCode(diag.NoSuchMember)
		return Invalid
	}
	if v.Payload == nil || arg == ast.NoExpr {
		c.diags.Add(span, "cannot tell which %s<...> this builds: write %s<Type>.%s or use it where the type is known (a typed let, a return, an argument)", tm.Name, tm.Name, name).WithCode(diag.CannotInfer)
		return Invalid
	}
	bindings := make([]*Type, len(tm.params))
	useHint := func() {
		if hint := c.returnHint(eid); hint != nil && hint.tm == tm {
			for i, a := range hint.args {
				if bindings[i] == nil {
					bindings[i] = a
				}
			}
		}
	}
	useHint()
	var want *Type
	if !hasUnbound(v.Payload, bindings) {
		want = c.checked.Substitute(v.Payload, bindings)
	}
	got := c.checkExpr(arg, want)
	if got == Invalid {
		return Invalid
	}
	if !c.unify(v.Payload, got, bindings) {
		c.diags.Add(c.file.Exprs[arg].Span, "variant %s.%s payload expects %s, got %s", tm.Name, name, c.checked.Substitute(v.Payload, bindings), got).WithCode(diag.TypeMismatch)
		return Invalid
	}
	useHint() // a `?` in the payload can have said more
	for _, b := range bindings {
		if b == nil {
			c.diags.Add(span, "cannot tell which %s<...> this builds: write %s<Type>.%s(...)", tm.Name, tm.Name, name).WithCode(diag.CannotInfer)
			return Invalid
		}
	}
	return c.instantiate(tm, bindings, span)
}

type exprOpts struct {
	lentOK bool // call arguments and callees: the places a lent callable may appear
	exact  bool // an inout argument: what the callee stores in it must fit its own type
}

func (c *Checker) checkExpr(eid ast.ExprID, expected *Type) *Type {
	return c.checkExprWith(eid, expected, exprOpts{})
}

func (c *Checker) checkExprWith(eid ast.ExprID, expected *Type, opts exprOpts) *Type {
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
			if v.isConst {
				t = c.useConst(eid, v.constant)
			} else if v.fnSig != nil {
				if len(v.fnSig.TypeParams) == 0 {
					t = c.namedFn(eid, e, v.fnSig, expected)
				} else {
					c.diags.Add(e.Span, "generic function %q cannot be used as a value", e.Text)
					t = Invalid
				}
			} else if idx < c.fnScopeBase {
				c.reportOuterCapture(e.Text, e.Span)
				t = Invalid
			} else {
				t = v.typ
				if cp := c.noteCapture(e.Text, v, idx, &CaptureUse{Fields: c.identFields[eid]}, e.Span); cp != nil {
					c.checked.CaptureIdents[eid] = cp
				}
				if t.Kind == KindFnLent && !opts.lentOK {
					c.diags.Add(e.Span, "%q is only lent to this function for the call: it can be called or passed on as an argument, but not stored, returned, copied or replaced; to keep a callable, take it with `sink %s: %s`", e.Text, e.Text, t).WithCode(diag.BorrowEscapes)
					t = Invalid
				}
			}
		} else if k, ok := c.lookupConst(e.Text, e.Span); ok {
			t = c.useConst(eid, k)
		} else if sig, ok := c.lookupFn(e.Text); ok && len(sig.TypeParams) == 0 {
			t = c.namedFn(eid, e, sig, expected)
		} else if !ok && e.Text == "unit" {
			t = c.useConst(eid, unitConst)
		} else {
			c.recordUndefined(e.Text)
			c.diags.Add(e.Span, "undefined identifier %q%s", e.Text, c.valueHint(e.Text)).WithCode(diag.UndefinedName)
			t = Invalid
		}

	case ast.ExprStructLit:
		var st *Type
		var ok bool
		if e.Pkg != "" {
			ip, hasPkg := c.lookupImport(e.Pkg)
			if !hasPkg {
				c.diags.Add(e.Span, "unknown imported package %q", e.Pkg).WithCode(diag.UndefinedName)
				t = Invalid
				break
			}
			if tm := ip.templates[e.Text]; tm != nil {
				if st = c.genericInstanceFor(tm, e, expected); st == Invalid {
					t = Invalid
					break
				}
			} else if st, ok = ip.types[e.Text]; !ok || st.Kind != KindStruct {
				c.diags.Add(e.Span, "struct %q is not exported by package %q", e.Text, e.Pkg).WithCode(diag.NotExported)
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
				c.recordUndefined(e.Text)
				hint := c.typeHint(e.Text)
				if !ok && e.Text == "loop" && len(e.Fields) == 0 {
					hint = "; to write a loop without end, use `while true { ... }`"
				}
				c.diags.Add(e.Span, "unknown struct %q%s", e.Text, hint).WithCode(diag.UndefinedName)
				t = Invalid
				break
			}
		}
		if !c.ensureMembers(st) {
			c.diags.Add(e.Span, "cannot use struct %s while resolving its fields", st)
			t = Invalid
			break
		}
		seen := make(map[string]bool)
		for _, fi := range e.Fields {
			if seen[fi.Name] {
				c.diags.Add(fi.Span, "duplicate field %q in struct literal %s", fi.Name, st.Name).WithCode(diag.DuplicateName)
				continue
			}
			seen[fi.Name] = true
			fInfo, _ := st.FieldByName(fi.Name)
			if fInfo == nil {
				c.diags.Add(fi.Span, "struct %s has no field %q", st.Name, fi.Name).WithCode(diag.NoSuchMember)
				c.checkExpr(fi.Expr, nil)
				continue
			}
			if !c.fieldVisible(st, fInfo) {
				c.diags.Add(fi.Span, "field %q of struct %s.%s is private", fi.Name, st.DeclaringPkg(), st.BaseName).WithCode(diag.NotExported)
			}
			vt := c.checkExpr(fi.Expr, fInfo.Type)
			if vt != Invalid && fInfo.Type != Invalid && vt != fInfo.Type {
				c.diags.Add(fi.Span, "field %q expects %s, got %s", fi.Name, fInfo.Type, vt).WithCode(diag.TypeMismatch)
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
				c.diags.Add(e.Span, "missing field %q in struct literal %s: it is private, so only package %s can write this literal", fInfo.Name, st.Name, st.DeclaringPkg()).WithCode(diag.MissingField)
			} else if v, hasDefault := c.fieldDefault(st, fInfo, e.Span); hasDefault {
				defaulted = append(defaulted, FieldDefault{Name: fInfo.Name, Type: fInfo.Type, Value: v})
			} else {
				c.diags.Add(e.Span, "missing field %q in struct literal %s", fInfo.Name, st.Name).WithCode(diag.MissingField)
			}
		}
		if defaulted != nil {
			c.checked.Defaulted[eid] = defaulted
		}
		t = st

	case ast.ExprSliceLit:
		if expected != nil && expected.Kind == KindArray {
			if int64(len(e.Args)) != expected.ArrayLen {
				c.diags.Add(e.Span, "array literal has %d element(s), expected %d for %s", len(e.Args), expected.ArrayLen, expected).WithCode(diag.TypeMismatch)
			}
			for _, a := range e.Args {
				at := c.checkExpr(a, expected.Elem)
				if at != Invalid && expected.Elem != Invalid && at != expected.Elem {
					c.diags.Add(c.file.Exprs[a].Span, "array element has type %s, expected %s", at, expected.Elem).WithCode(diag.TypeMismatch)
				}
			}
			t = expected
			break
		}
		var elemT *Type
		if expected != nil && expected.Kind == KindSlice {
			elemT = expected.Elem
		}
		if len(e.Args) == 0 {
			if elemT == nil {
				c.diags.Add(e.Span, "cannot infer element type of empty slice literal").WithCode(diag.CannotInfer)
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
				c.diags.Add(c.file.Exprs[a].Span, "slice element has type %s, expected %s", at, elemT).WithCode(diag.TypeMismatch)
			}
		}
		if elemT == nil {
			t = Invalid
		} else {
			t = c.sliceLitType(e, elemT)
		}

	case ast.ExprArrayRepeat:
		length, ok := c.evalArrayLen(e.RHS, e.Span)
		var elemWant *Type
		if expected != nil && expected.Kind == KindArray {
			elemWant = expected.Elem
		}
		elemT := c.noSlice(c.checkExpr(e.LHS, elemWant), e.Span, "be an array element")
		if !ok || elemT == Invalid {
			t = Invalid
			break
		}
		if length > 1 && !elemT.CopyOnUse() {
			c.diags.Add(e.Span, "repeat literal [%s; %d] requires a @copy or str element type when length > 1", elemT, length)
			t = Invalid
			break
		}
		t = c.checked.InternArray(elemT, length)

	case ast.ExprField:
		c.noteFieldChain(eid)
		// Check if LHS is an enum type qualifier (unit variant: Enum.Variant).
		if enumT, infer := c.resolveEnumQualifier(c.file.Exprs[e.LHS], expected); enumT != nil || infer {
			if infer {
				tm, _ := c.enumNamed(c.file.Exprs[e.LHS])
				enumT = c.inferVariant(tm, e.Text, eid, ast.NoExpr, e.Span)
			}
			if enumT == Invalid {
				t = Invalid
				break
			}
			if !c.ensureMembers(enumT) {
				c.diags.Add(e.Span, "cannot use enum %s while resolving its variants", enumT)
				t = Invalid
				break
			}
			v, vIdx := enumT.VariantByName(e.Text)
			if v == nil {
				c.diags.Add(e.Span, "enum %s has no variant %q", enumT, e.Text).WithCode(diag.NoSuchMember)
				t = Invalid
				break
			}
			if v.Payload != nil {
				c.diags.Add(e.Span, "variant %s.%s requires a payload of type %s", enumT, v.Name, v.Payload).WithCode(diag.TypeMismatch)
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
					if sig, ok := c.importedFn(ip, e.Text); ok && len(sig.TypeParams) == 0 {
						t = c.namedFn(eid, e, sig, expected)
						break
					}
					c.diags.Add(e.Span, "package %q exports no constant or plain function %q", lhs.Text, e.Text).WithCode(diag.NotExported)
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
			c.diags.Add(e.Span, "struct %s has no field %q", recvT, e.Text).WithCode(diag.NoSuchMember)
			t = Invalid
			break
		}
		if !c.fieldVisible(recvT, fInfo) {
			c.diags.Add(e.Span, "field %q of struct %s.%s is private", e.Text, recvT.DeclaringPkg(), recvT.BaseName).WithCode(diag.NotExported)
		}
		t = fInfo.Type

	case ast.ExprIndex:
		recvT := c.checkExpr(e.LHS, nil)
		if c.file.Exprs[e.RHS].Kind == ast.ExprRange {
			rng := c.file.Exprs[e.RHS]
			loT := c.checkExpr(rng.LHS, Usize)
			if loT != Invalid && !loT.IsInt() {
				c.diags.Add(c.file.Exprs[rng.LHS].Span, "range start must be integer type, got %s", loT).WithCode(diag.TypeMismatch)
			}
			hiT := c.checkExpr(rng.RHS, Usize)
			if hiT != Invalid && !hiT.IsInt() {
				c.diags.Add(c.file.Exprs[rng.RHS].Span, "range end must be integer type, got %s", hiT).WithCode(diag.TypeMismatch)
			}
			if recvT == Invalid {
				t = Invalid
			} else if recvT == Str || recvT.Kind == KindSlice {
				t = recvT
			} else if recvT.Kind == KindArray {
				t = c.checked.InternSlice(recvT.Elem)
			} else {
				c.diags.Add(e.Span, "cannot sub-slice type %s (only [T; N], Slice<T> and str support s[a..b])", recvT)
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
				c.diags.Add(c.file.Exprs[e.RHS].Span, "index of %s must be %s, got %s", recvT, sig.Params[1].Type, idxT).WithCode(diag.TypeMismatch)
			}
			c.checked.BorrowIndex[eid] = sig
			t = sig.PlaceType
			break
		}
		idxT := c.checkExpr(e.RHS, Usize)
		if idxT != Invalid && !idxT.IsInt() {
			c.diags.Add(c.file.Exprs[e.RHS].Span, "index must be integer type, got %s", idxT).WithCode(diag.TypeMismatch)
		}
		if recvT == Invalid {
			t = Invalid
		} else if recvT.Kind == KindSlice || recvT.Kind == KindArray {
			t = recvT.Elem
		} else if recvT == Str {
			t = U8
		} else {
			c.diags.Add(e.Span, "cannot index into type %s", recvT)
			t = Invalid
		}

	case ast.ExprTry:
		opT := c.checkExpr(e.LHS, nil)
		if opT == Invalid {
			t = Invalid
			break
		}
		if !opT.IsOption && !opT.IsResult {
			c.diags.Add(e.Span, "operator '?' requires Option or Result, got %s", opT).WithCode(diag.TypeMismatch)
			t = Invalid
			break
		}
		t = opT.Elem
		if c.curFn.InferReturn {
			// What the closure returns is known at its end, so whether it can return this None or Err is checked there.
			ctx := c.lambdas[len(c.lambdas)-1]
			ctx.tries = append(ctx.tries, tryUse{opT, e.Span})
			if ctx.hint == nil {
				ctx.hint = c.hintOf(opT, func(i int, _ *Type) bool { return i > 0 })
			}
		} else if !c.checkTryReturn(opT, c.curFn.Return, e.Span) {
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
			c.diags.Add(e.Span, "cannot cast from %s to %s: only an enum without payloads is a number, and its variant %s has one", srcT, dstT, v).WithCode(diag.TypeMismatch)
			t = Invalid
			break
		}
		if (!srcT.IsNumeric() && srcT != Bool) || !dstT.IsNumeric() {
			c.diags.Add(e.Span, "cannot cast from %s to %s", srcT, dstT).WithCode(diag.TypeMismatch)
			t = Invalid
			break
		}
		t = dstT

	case ast.ExprRange:
		lt := c.checkExpr(e.LHS, nil)
		rt := c.checkExpr(e.RHS, lt)
		if lt != Invalid && rt != Invalid && (!lt.IsInt() || lt != rt) {
			c.diags.Add(e.Span, "range requires matching integer bounds, got %s and %s", lt, rt).WithCode(diag.TypeMismatch)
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
				c.diags.Add(e.Span, "unary '-' requires a number, got %s", opType).WithCode(diag.TypeMismatch)
				t = Invalid
			} else {
				t = opType
			}
		case lexer.Caret:
			if !opType.IsInt() {
				c.diags.Add(e.Span, "unary '^' requires integer type, got %s", opType).WithCode(diag.TypeMismatch)
				t = Invalid
			} else {
				t = opType
			}
		case lexer.Bang:
			if opType != Bool {
				c.diags.Add(e.Span, "unary '!' requires bool, got %s", opType).WithCode(diag.TypeMismatch)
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
	if !opts.exact {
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

// A slice is a borrowed view of elements that something else owns, so it follows the same rule as a lent closure: it can
// be used or passed to a call, but not kept, that is, not put in a variable, stored, returned or taken with `sink`. A
// literal is no exception: its elements belong to the statement it is in, which lends them and drops them at its end. So
// a name for a slice is always a parameter, two names never refer to the same elements unless both are read-only
// parameters, and no slice can outlive its elements.

// noSlice reports a slice type in a position that would let a view escape, returning Invalid for it.
func (c *Checker) noSlice(t *Type, span diag.Span, where string) *Type {
	if t == nil || t.Kind != KindSlice {
		return t
	}
	c.diags.Add(span, "%s cannot %s: a slice is a borrowed view, which can only be used or passed to a call", t, where).WithCode(diag.BorrowEscapes)
	return Invalid
}

// sliceLitType is the type of the slice literal e with elements of type elem.
func (c *Checker) sliceLitType(e ast.Expr, elem *Type) *Type {
	if elem = c.noSlice(elem, e.Span, "be a slice element"); elem == Invalid {
		return Invalid
	}
	return c.checked.InternSlice(elem)
}

// checkNotKept reports a variable that is initialized with value, a slice of type t.
func (c *Checker) checkNotKept(value ast.ExprID, t *Type) {
	if t == nil || t.Kind != KindSlice {
		return
	}
	e := c.file.Exprs[value]
	if e.Kind != ast.ExprSliceLit {
		c.diags.Add(e.Span, "a slice cannot be kept in a variable: it is a borrowed view, which can only be used or passed to a call; use the original, or copy the elements with `vec.from(...)`").WithCode(diag.BorrowEscapes)
		return
	}
	keep := "write `vec.from([...])`"
	if len(e.Args) == 0 {
		keep = fmt.Sprintf("write `vec.Vec<%s>.new()`", t.Elem)
	} else if ok, _ := c.has(t.Elem, c.builtinTraits["Clone"]); !ok {
		keep = fmt.Sprintf("start with `vec.Vec<%s>.new()` and add each with `.with(x)`", t.Elem)
	}
	c.diags.Add(e.Span, "a slice literal cannot be kept in a variable: it only lends its elements, to the call it is written in; to keep them, %s (std/vec)", keep).WithCode(diag.BorrowEscapes)
}
