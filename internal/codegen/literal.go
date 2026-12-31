package codegen

import (
	"fmt"
	"math/big"
	"strconv"
	"strings"

	"aster-lang/internal/ast"
	"aster-lang/internal/lexer"
	"aster-lang/internal/pkg"
	"aster-lang/internal/types"
)

// renderConst renders a literal or constant so that its C type is the C type of t. A bare `4000000000` would
// be a long in C, and a shift or bitwise operator on it would keep bits that a u32 does not have.
func (e *Emitter) renderConst(t *types.Type, v *pkg.ConstValue) string {
	switch {
	case t == types.Bool:
		return strconv.FormatBool(v.Bool)
	case t == types.Str:
		return fmt.Sprintf("aster_str_lit(%s, %d)", quoteCString(v.Str), len(v.Str))
	case t.IsFloat():
		bits := 64
		if t.Kind == types.KindF32 {
			bits = 32
		}
		s := strconv.FormatFloat(v.Float, 'g', -1, bits)
		if !strings.ContainsAny(s, ".e") {
			s += ".0"
		}
		if bits == 32 {
			s += "f"
		}
		if v.Float < 0 {
			return "(" + s + ")"
		}
		return s
	case t == types.Unit:
		return "((AsterUnit)0)"
	case t.Kind == types.KindStruct || t.Kind == types.KindEnum:
		return fmt.Sprintf("((%s)%s)", e.cType(t, false), e.renderConstParts(t, v))
	}
	return e.renderInt(t, v.Int)
}

// renderConstParts uses nested initializer lists so C can infer even private types from the struct or enum around them.
func (e *Emitter) renderConstParts(t *types.Type, v *pkg.ConstValue) string {
	if v.Variant != "" {
		if v.Payload == nil {
			return fmt.Sprintf("{ .tag = %s }", v.Int)
		}
		return fmt.Sprintf("{ .tag = %s, .%s = %s }", v.Int, mangleField(v.Variant), e.renderConstPart(types.ConstPayloadType(t, v.Variant), v.Payload))
	}
	if len(v.Fields) == 0 {
		return "{ 0 }"
	}
	parts := make([]string, len(v.Fields))
	for i, f := range v.Fields {
		ft := types.Invalid
		if field, _ := t.FieldByName(f.Name); field != nil {
			ft = field.Type
		}
		parts[i] = fmt.Sprintf(".%s = %s", mangleField(f.Name), e.renderConstPart(ft, f.Value))
	}
	return "{ " + strings.Join(parts, ", ") + " }"
}

// renderConstPart renders a field or payload of type t, which is Invalid if that is private to another package.
func (e *Emitter) renderConstPart(t *types.Type, v *pkg.ConstValue) string {
	if v.Fields != nil || v.Variant != "" {
		return e.renderConstParts(t, v)
	}
	if t == types.Invalid {
		t = types.LookupPrimitive(v.Type)
	}
	return e.renderConst(t, v)
}

func (e *Emitter) renderInt(t *types.Type, v *big.Int) string {
	if v.Sign() < 0 && (t.Kind == types.KindI32 || t.Kind == types.KindI64 || t.Kind == types.KindIsize) {
		// C has no negative literals: -2147483648 negates a long. Write it as -2147483647 - 1.
		return fmt.Sprintf("(-%s - 1)", e.renderInt(t, new(big.Int).Not(v)))
	}
	switch t.Kind {
	case types.KindU32:
		return v.String() + "U"
	case types.KindI64:
		return "INT64_C(" + v.String() + ")"
	case types.KindU64:
		return "UINT64_C(" + v.String() + ")"
	case types.KindIsize, types.KindUsize:
		return fmt.Sprintf("((%s)%sULL)", e.cType(t, false), v)
	}
	if v.Sign() < 0 {
		return "(" + v.String() + ")"
	}
	return v.String()
}

// renderNumber renders an IntLit or FloatLit, negated if neg is set.
func (e *Emitter) renderNumber(eid ast.ExprID, neg bool) string {
	t, text := e.checked.ExprTypes[eid], e.file.Exprs[eid].Text
	if neg {
		text = "-" + text
	}
	if t.IsFloat() {
		bits := 64
		if t.Kind == types.KindF32 {
			bits = 32
		}
		f, _ := strconv.ParseFloat(text, bits)
		return e.renderConst(t, &pkg.ConstValue{Float: f})
	}
	v, _ := new(big.Int).SetString(text, 10)
	return e.renderInt(t, v)
}

// isPlace reports whether an expression renders as a C lvalue. Constants and function symbols do not, though they look like variables.
func (e *Emitter) isPlace(eid ast.ExprID) bool {
	if e.checked.NamedCallables[eid] != nil || e.checked.CFnPointers[eid] != nil {
		return false
	}
	switch ex := e.file.Exprs[eid]; ex.Kind {
	case ast.ExprIdent:
		return e.checked.ConstExprs[eid] == nil
	case ast.ExprField:
		// A field of what a call returned is a place only if the result is kept in a variable.
		if e.file.Exprs[ex.LHS].Kind == ast.ExprCall && e.checked.PlaceCall(ex.LHS) == nil {
			return e.drops.Temps[ex.LHS] != ""
		}
		return e.checked.ConstExprs[eid] == nil && e.isPlace(ex.LHS)
	case ast.ExprIndex:
		// A byte of a str is a value.
		return e.file.Exprs[ex.RHS].Kind != ast.ExprRange && e.checked.ConstExprs[eid] == nil && e.checked.ExprTypes[ex.LHS] != types.Str
	case ast.ExprCall:
		return e.checked.PlaceCall(eid) != nil
	}
	return false
}

// renderArith renders an arithmetic, bitwise or comparison operator on rendered operands. t is the type of the
// result, and rhs the right operand.
func (e *Emitter) renderArith(op lexer.Kind, t *types.Type, a, b string, rhs ast.ExprID) string {
	switch op {
	case lexer.Plus, lexer.Minus, lexer.Star:
		if t.IsInt() {
			return fmt.Sprintf("aster_%s_%s(%s, %s, %s)", checkedOp[op], t.Name, a, b, e.panicLoc(rhs))
		}
	case lexer.Slash, lexer.Percent:
		if t.IsInt() {
			return e.renderDivision(op, t, a, b, rhs)
		}
	case lexer.Shl, lexer.Shr:
		count := fmt.Sprintf("(uint64_t)(%s)", b)
		if rt := e.checked.ExprTypes[rhs]; rt.IsSigned() && e.file.Exprs[rhs].Kind != ast.ExprIntLit {
			count = fmt.Sprintf("aster_shift_count((int64_t)(%s), %s)", b, e.panicLoc(rhs))
		}
		name := "shl"
		if op == lexer.Shr {
			name = "shr"
		}
		return fmt.Sprintf("aster_%s_%s(%s, %s)", name, t.Name, a, count)
	case lexer.Eq, lexer.NotEq:
		if e.checked.ExprTypes[rhs] == types.Str {
			not := ""
			if op == lexer.NotEq {
				not = "!"
			}
			return fmt.Sprintf("(%saster_str_eq(%s, %s))", not, a, b)
		}
	}
	return e.narrow(t, fmt.Sprintf("(%s %s %s)", a, op.String(), b))
}

// checkedOp names the runtime's functions for the operators that panic on overflow.
var checkedOp = map[lexer.Kind]string{lexer.Plus: "add", lexer.Minus: "sub", lexer.Star: "mul"}

// compoundOp maps `op=` to the operator to apply.
var compoundOp = map[lexer.Kind]lexer.Kind{
	lexer.PlusEq: lexer.Plus, lexer.MinusEq: lexer.Minus, lexer.StarEq: lexer.Star, lexer.SlashEq: lexer.Slash,
	lexer.PercentEq: lexer.Percent, lexer.AmpEq: lexer.Amp, lexer.PipeEq: lexer.Pipe, lexer.CaretEq: lexer.Caret,
	lexer.ShlEq: lexer.Shl, lexer.ShrEq: lexer.Shr,
}
