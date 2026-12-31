package types

import (
	"math/big"
	"strconv"

	"aster-lang/internal/ast"
	"aster-lang/internal/diag"
	"aster-lang/internal/lexer"
)

// intBits returns the width of an integer type and whether it is signed. isize and usize are 64 bits wide on
// every supported target.
func (t *Type) intBits() (bits uint, signed bool) {
	switch t.Kind {
	case KindI8:
		return 8, true
	case KindI16:
		return 16, true
	case KindI32:
		return 32, true
	case KindI64, KindIsize:
		return 64, true
	case KindU8:
		return 8, false
	case KindU16:
		return 16, false
	case KindU32:
		return 32, false
	}
	return 64, false
}

func (t *Type) IsFloat() bool {
	return t != nil && (t.Kind == KindF32 || t.Kind == KindF64)
}

// IsSigned reports whether t is a signed integer type.
func (t *Type) IsSigned() bool {
	_, signed := t.intBits()
	return t.IsInt() && signed
}

// FitsInt reports whether integer type t can hold v.
func (t *Type) FitsInt(v *big.Int) bool {
	bits, signed := t.intBits()
	if !signed {
		return v.Sign() >= 0 && v.BitLen() <= int(bits)
	}
	if v.Sign() < 0 { // -2^(n-1) fits: compare -(v+1), which needs n-1 bits
		v = new(big.Int).Not(v)
	}
	return v.BitLen() <= int(bits)-1
}

// isLiteral reports whether an expression is made of number literals only. It has no type of its own: it takes
// the one its context asks for.
func (c *Checker) isLiteral(eid ast.ExprID) bool {
	e := c.file.Exprs[eid]
	switch e.Kind {
	case ast.ExprIntLit, ast.ExprFloatLit:
		return true
	case ast.ExprUnary:
		return e.Op != lexer.Bang && c.isLiteral(e.LHS)
	case ast.ExprBinary:
		switch e.Op {
		case lexer.Shl, lexer.Shr:
			return c.isLiteral(e.LHS) // the count does not decide the type
		case lexer.Plus, lexer.Minus, lexer.Star, lexer.Slash, lexer.Percent, lexer.Amp, lexer.Pipe, lexer.Caret:
			return c.isLiteral(e.LHS) && c.isLiteral(e.RHS)
		}
	}
	return false
}

func (c *Checker) hasFloatLit(eid ast.ExprID) bool {
	return c.file.AnyExpr(eid, func(_ ast.ExprID, e ast.Expr) bool { return e.Kind == ast.ExprFloatLit })
}

// checkIntLit types an integer literal, negated if neg is set, as the expected numeric type or else i32.
func (c *Checker) checkIntLit(eid ast.ExprID, expected *Type, neg bool) *Type {
	t := I32
	if expected.IsNumeric() {
		t = expected
	}
	c.checked.ExprTypes[eid] = t
	e := c.file.Exprs[eid]
	v := c.literalInt(e, neg)
	if t.IsInt() && !t.FitsInt(v) {
		hint := ""
		if !expected.IsNumeric() {
			hint = "; say which type it should have, as in `let x: i64 = ...` or `... as u32`"
		}
		c.diags.Add(e.Span, "%s does not fit in %s%s", v, t, hint).WithCode(diag.OutOfRange)
		return Invalid
	}
	return t
}

func (c *Checker) literalInt(e ast.Expr, neg bool) *big.Int {
	v, ok := new(big.Int).SetString(e.Text, 10)
	if !ok {
		return new(big.Int)
	}
	if neg {
		v.Neg(v)
	}
	return v
}

func (c *Checker) checkFloatLit(e ast.Expr, expected *Type) *Type {
	t, bits := F64, 64
	if expected.IsFloat() {
		t = expected
	}
	if t == F32 {
		bits = 32
	}
	if _, err := strconv.ParseFloat(e.Text, bits); err != nil {
		c.diags.Add(e.Span, "%s does not fit in %s", e.Text, t).WithCode(diag.OutOfRange)
		return Invalid
	}
	return t
}

// castHint is the type to give the operand of a cast to dst: a lone literal that fits dst has that type from
// the start, so `3000000000 as u32` works although it is too large for i32.
func (c *Checker) castHint(eid ast.ExprID, dst *Type) *Type {
	e := c.file.Exprs[eid]
	neg := e.Kind == ast.ExprUnary && e.Op == lexer.Minus
	if neg {
		e = c.file.Exprs[e.LHS]
	}
	if e.Kind == ast.ExprIntLit && (dst.IsFloat() || dst.IsInt() && dst.FitsInt(c.literalInt(e, neg))) {
		return dst
	}
	return nil
}

// checkOperandPair checks both sides of a binary operator. A side made of literals takes the type of the other
// one, or the expected type if both are.
func (c *Checker) checkOperandPair(e ast.Expr, expected *Type) (lt, rt *Type) {
	lhsLit, rhsLit := c.isLiteral(e.LHS), c.isLiteral(e.RHS)
	switch {
	case lhsLit && rhsLit:
		if !expected.IsNumeric() {
			expected = nil
			if c.hasFloatLit(e.LHS) || c.hasFloatLit(e.RHS) {
				expected = F64
			}
		}
		return c.checkExpr(e.LHS, expected), c.checkExpr(e.RHS, expected)
	case lhsLit:
		rt = c.checkExpr(e.RHS, nil)
		return c.checkExpr(e.LHS, rt), rt
	}
	lt = c.checkExpr(e.LHS, nil)
	return lt, c.checkExpr(e.RHS, lt)
}

func (c *Checker) checkBinary(eid ast.ExprID, e ast.Expr, expected *Type) *Type {
	if e.Op == lexer.Shl || e.Op == lexer.Shr {
		var want *Type
		if c.isLiteral(e.LHS) {
			want = expected
		}
		lt := c.checkExpr(e.LHS, want)
		return c.checkShift(e, lt, e.RHS)
	}

	var want *Type
	switch e.Op {
	case lexer.Plus, lexer.Minus, lexer.Star, lexer.Slash, lexer.Percent, lexer.Amp, lexer.Pipe, lexer.Caret:
		want = expected
	}
	lt, rt := c.checkOperandPair(e, want)
	if lt == Invalid || rt == Invalid {
		return Invalid
	}
	switch e.Op {
	case lexer.Plus, lexer.Minus, lexer.Star, lexer.Slash:
		if !lt.IsNumeric() || lt != rt {
			c.diags.Add(e.Span, "operator %s requires matching number operands, got %s and %s", e.Op, lt, rt).WithCode(diag.TypeMismatch)
			return Invalid
		}
		if e.Op == lexer.Slash {
			c.checkDivisor(e.RHS)
		}
		return lt
	case lexer.Percent, lexer.Amp, lexer.Pipe, lexer.Caret:
		if !lt.IsInt() || lt != rt {
			c.diags.Add(e.Span, "operator %s requires matching integer operands, got %s and %s", e.Op, lt, rt).WithCode(diag.TypeMismatch)
			return Invalid
		}
		if e.Op == lexer.Percent {
			c.checkDivisor(e.RHS)
		}
		return lt
	case lexer.Eq, lexer.NotEq, lexer.Lt, lexer.LtEq, lexer.Gt, lexer.GtEq:
		if lt != rt {
			c.diags.Add(e.Span, "operator %s requires matching operand types, got %s and %s", e.Op, lt, rt).WithCode(diag.TypeMismatch)
			return Invalid
		}
		if lt.IsNumeric() {
			return Bool // compared by the C operator, so that floats keep the order of IEEE 754
		}
		if e.Op != lexer.Eq && e.Op != lexer.NotEq {
			return c.checkComparison(eid, e, lt, c.preludeTrait("Ord"))
		}
		if lt == Bool || lt == Str || lt.Kind == KindPtr || lt.Kind == KindCFn {
			return Bool
		}
		if !c.implsInferred && (lt.Kind == KindStruct || lt.Kind == KindEnum) && !lt.Imported && c.constType(lt, e.Span) {
			// Array lengths are checked before structural impls are registered, and again for a generic struct while they are.
			return Bool
		}
		return c.checkComparison(eid, e, lt, c.builtinTraits["Eq"])
	case lexer.AndAnd, lexer.OrOr:
		if lt != Bool || rt != Bool {
			c.diags.Add(e.Span, "operator %s requires bool operands, got %s and %s", e.Op, lt, rt).WithCode(diag.TypeMismatch)
			return Invalid
		}
		return Bool
	}
	return Invalid
}

// checkComparison resolves a comparison of two values of type t to the only method of tr: Eq.eq, or std/core's Ord.cmp,
// whose result says how they are ordered. tr is nil if the source is checked without std/core.
func (c *Checker) checkComparison(eid ast.ExprID, e ast.Expr, t *Type, tr *TraitInfo) *Type {
	if tr == nil {
		c.diags.Add(e.Span, "operator %s does not work on %s", e.Op, t).WithCode(diag.NotImplemented)
		return Invalid
	}
	if t.Kind == KindTypeParam {
		if t.HasBound(tr) {
			c.checked.TraitMethodCalls[eid] = TraitMethodRef{TypeParam: t, Trait: tr, Method: tr.Methods[0]}
			return Bool
		}
		c.diags.Add(e.Span, "operator %s does not work on %s: type parameter does not implement %s", e.Op, t, c.traitLabel(tr)).WithCode(diag.NotImplemented)
		return Invalid
	}
	if t.Kind == KindArray {
		c.has(t, tr)
	}
	if impl := c.checked.LookupTraitImpl(tr.Key(), t); impl != nil {
		c.checked.MethodCalls[eid] = c.checked.Methods(impl)[tr.Methods[0].Name]
		return Bool
	}
	if t.Kind != KindStruct && t.Kind != KindEnum && t.Kind != KindArray {
		c.diags.Add(e.Span, "operator %s does not work on %s", e.Op, t).WithCode(diag.NotImplemented)
		return Invalid
	}
	_, why := c.has(t, tr)
	c.diags.Add(e.Span, "operator %s does not work on %s: type does not implement %s%s", e.Op, t, c.traitLabel(tr), because(why)).WithCode(diag.NotImplemented)
	return Invalid
}

// checkShift checks `value << count` or `value >> count`, whose count may have any integer type.
func (c *Checker) checkShift(e ast.Expr, valueT *Type, count ast.ExprID) *Type {
	countT := c.checkExpr(count, nil)
	if valueT == Invalid || countT == Invalid {
		return Invalid
	}
	if !valueT.IsInt() || !countT.IsInt() {
		c.diags.Add(e.Span, "operator %s requires integer operands, got %s and %s", e.Op, valueT, countT).WithCode(diag.TypeMismatch)
		return Invalid
	}
	if n := c.file.Exprs[count]; n.Kind == ast.ExprUnary && n.Op == lexer.Minus && c.file.Exprs[n.LHS].Kind == ast.ExprIntLit {
		c.diags.Add(n.Span, "shift by a negative number")
	}
	return valueT
}

// checkDivisor rejects a literal or constant zero integer divisor; any other zero panics at run time. Dividing
// floats by zero gives an infinity or NaN.
func (c *Checker) checkDivisor(eid ast.ExprID) {
	if !c.checked.ExprTypes[eid].IsInt() {
		return
	}
	e := c.file.Exprs[eid]
	zero := e.Kind == ast.ExprIntLit && c.literalInt(e, false).Sign() == 0
	if v := c.checked.ConstExprs[eid]; v != nil {
		zero = v.Int.Sign() == 0
	}
	if zero {
		c.diags.Add(e.Span, "division by zero")
	}
}
