package types

import (
	"math"
	"math/big"
	"strconv"
	"strings"

	"aster-lang/internal/ast"
	"aster-lang/internal/diag"
	"aster-lang/internal/lexer"
	"aster-lang/internal/pkg"
)

// Constant is a named value computed by the compiler. Every use is replaced by the value.
type Constant struct {
	Type  *Type
	Value *pkg.ConstValue
}

type constDecl struct {
	decl  ast.Decl
	state int // 0 = not evaluated, 1 = being evaluated, 2 = done
	val   *Constant
}

func (c *Checker) registerConst(d ast.Decl) {
	_, isFn := c.checked.Fns[d.Name]
	_, isType := c.checked.NamedTypes[d.Name]
	switch {
	case c.consts[d.Name] != nil:
		c.diags.Add(d.Span, "duplicate constant %q", d.Name).WithCode(diag.DuplicateName)
		return
	case isFn || isType || c.templates[d.Name] != nil || c.imported[d.Name] != nil || preludeNames[d.Name]:
		c.diags.Add(d.Span, "constant %q has the same name as a function, type or import", d.Name).WithCode(diag.DuplicateName)
		return
	}
	c.consts[d.Name] = &constDecl{decl: d}
}

// constant returns the named constant of this package, evaluating it on first use. The result is nil if it has
// an error, which has then been reported.
func (c *Checker) constant(name string, use diag.Span) *Constant {
	cd := c.consts[name]
	switch cd.state {
	case 1:
		c.diags.Add(use, "constant %q is defined in terms of itself", name)
	case 0:
		cd.state = 1
		cd.val = c.evalConst(cd.decl)
		cd.state = 2
		if cd.val != nil {
			c.checked.Consts[name] = cd.val
		}
	}
	return cd.val
}

func (c *Checker) evalConst(d ast.Decl) *Constant {
	var want *Type
	if d.Type != ast.NoType {
		if want = c.resolveType(d.Type); want == Invalid {
			return nil
		}
	}
	return c.evalConstExpr("a constant", d.Name, d.Value, want, d.Span)
}

// checkConstAssert reports the compile-time assertion d if its condition is false. The message is checked in any case, so
// that a wrong one does not wait for the day the condition fails.
func (c *Checker) checkConstAssert(d ast.Decl) {
	condition := c.evalConstExpr("a compile-time assertion condition", "", d.Value, Bool, c.file.Exprs[d.Value].Span)
	text := "compile-time assertion failed"
	if d.Message != ast.NoExpr {
		message := c.evalConstExpr("a compile-time assertion message", "", d.Message, Str, c.file.Exprs[d.Message].Span)
		if message != nil && message.Value.Str != "" {
			text += ": " + message.Value.Str
		}
	}
	if condition != nil && !condition.Value.Bool {
		c.diags.Add(d.Span, "%s", text).WithCode(diag.ConstAssertFailed)
	}
}

// evalDefaults evaluates the default values of the fields of struct declaration d. They follow the rules of constants, so
// a struct literal that leaves a field out runs nothing, and other packages need only the value.
func (c *Checker) evalDefaults(did ast.DeclID, d ast.Decl) {
	t := c.checked.NamedTypes[d.Name]
	tm := c.templates[d.Name]
	if tm != nil {
		if tm.decl != did {
			return
		}
		t = tm.Self
	}
	c.evalDefaultsFor(t, tm, d)
}

func (c *Checker) evalDefaultsFor(t *Type, tm *Template, d ast.Decl) {
	if t == nil || t.Kind != KindStruct {
		return
	}
	if c.defaultsState[t] != 0 {
		return
	}
	c.defaultsState[t] = 1
	for _, f := range d.Fields {
		fi, _ := t.FieldByName(f.Name)
		if f.Default == ast.NoExpr || fi == nil || fi.Type == Invalid {
			continue
		}
		value := &pkg.ConstValue{} // if there is an error, literals may still leave the field out
		if !fi.Type.isConst() {
			c.diags.Add(c.file.Exprs[f.Default].Span, "field %q of type %s cannot have a default: a default is a constant, so the field must be a number, bool, str or struct of constants", f.Name, fi.Type)
		} else if k := c.evalConstExpr("a default", f.Name, f.Default, fi.Type, f.Span); k != nil {
			value = k.Value
		}
		if tm == nil {
			fi.Default = value
			continue
		}
		if tm.defaults == nil {
			tm.defaults = make(map[string]*pkg.ConstValue)
		}
		tm.defaults[f.Name] = value
	}
	c.defaultsState[t] = 2
}

// fieldDefault is the default of field f of struct t, or nil.
func (c *Checker) fieldDefault(t *Type, f *FieldInfo) *pkg.ConstValue {
	key := t
	if t.InstArgs != nil {
		key = c.templateOf(t).Self
	}
	if did, ok := c.structDecls[key]; ok && c.defaultsState[key] == 0 {
		c.evalDefaults(did, c.file.Decls[did])
	}
	if t.InstArgs != nil {
		return c.templateOf(t).defaults[f.Name]
	}
	return f.Default
}

// isConst reports whether a constant can have type t.
func (t *Type) isConst() bool {
	return t.isConstVisited(nil)
}

func (t *Type) isConstVisited(seen map[*Type]bool) bool {
	if t == nil {
		return false
	}
	if t.IsNumeric() || t == Bool || t == Str {
		return true
	}
	if t.Kind != KindStruct || t.HasDrop {
		return false
	}
	if seen[t] {
		return false
	}
	if seen == nil {
		seen = make(map[*Type]bool)
	}
	seen[t] = true
	for i := range t.Fields {
		if !t.Fields[i].Type.isConstVisited(seen) {
			return false
		}
	}
	return true
}

// evalArrayLen evaluates a compile-time constant array length expression as usize (N >= 0).
func (c *Checker) evalArrayLen(expr ast.ExprID, span diag.Span) (int64, bool) {
	if expr == ast.NoExpr {
		return 0, false
	}
	if c.file != c.checked.File {
		savedExprs, savedConsts := c.checked.ExprTypes, c.checked.ConstExprs
		c.checked.ExprTypes = make([]*Type, len(c.file.Exprs))
		c.checked.ConstExprs = make(map[ast.ExprID]*pkg.ConstValue)
		defer func() {
			c.checked.ExprTypes, c.checked.ConstExprs = savedExprs, savedConsts
		}()
	}
	k := c.evalConstExpr("an array length", "", expr, Usize, span)
	if k == nil || k.Value == nil || k.Value.Int == nil {
		return 0, false
	}
	if !k.Value.Int.IsInt64() || k.Value.Int.Sign() < 0 {
		c.diags.Add(span, "array length %s is out of range", k.Value.Int).WithCode(diag.OutOfRange)
		return 0, false
	}
	return k.Value.Int.Int64(), true
}

// evalConstExpr evaluates the value of name, which what describes, as the constant that it has to be. want is the type
// that it is declared with, or nil. The result is nil if there is an error, which has then been reported.
func (c *Checker) evalConstExpr(what, name string, value ast.ExprID, want *Type, span diag.Span) *Constant {
	var bad *ast.Expr
	c.file.AnyExpr(value, func(_ ast.ExprID, e ast.Expr) bool {
		switch e.Kind {
		case ast.ExprIdent:
			if v, _, ok := c.resolveLocal(e.Text); ok && !v.isConst {
				bad = &e
				return true
			}
			return false
		case ast.ExprIntLit, ast.ExprFloatLit, ast.ExprBoolLit, ast.ExprStrLit, ast.ExprStructLit,
			ast.ExprUnary, ast.ExprBinary, ast.ExprCast,
			ast.ExprField: // pkg.NAME, Enum.Variant, or constant struct field read
			return false
		}
		bad = &e
		return true
	})
	if bad != nil {
		c.diags.Add(bad.Span, "the value of %s can only use literals, operators, casts and other constants", what)
		return nil
	}

	before := c.diags.ErrorCount()
	t := c.checkExpr(value, want)
	if t == Invalid || c.diags.ErrorCount() > before {
		return nil
	}
	if want != nil && t != want {
		if name == "" {
			c.diags.Add(span, "%s must be %s, got %s", what, want, t).WithCode(diag.TypeMismatch)
		} else {
			c.diags.Add(span, "cannot initialize %q of type %s with value of type %s", name, want, t).WithCode(diag.TypeMismatch)
		}
		return nil
	}
	if !t.isConst() {
		c.diags.Add(span, "%s must be a number, bool, str or struct of constants, got %s", what, t).WithCode(diag.TypeMismatch)
		return nil
	}
	v := c.eval(value)
	if v == nil {
		return nil
	}
	return &Constant{Type: t, Value: v}
}

// eval computes a checked constant expression. It reports anything that would panic or lose information and
// returns nil.
func (c *Checker) eval(eid ast.ExprID) *pkg.ConstValue {
	if v := c.checked.ConstExprs[eid]; v != nil {
		return v
	}
	e, t := c.file.Exprs[eid], c.checked.ExprTypes[eid]
	fail := func(format string, args ...any) *pkg.ConstValue {
		c.diags.Add(e.Span, format, args...)
		return nil
	}
	integer := func(v *big.Int) *pkg.ConstValue {
		if !t.FitsInt(v) {
			if v.BitLen() > 64 {
				return fail("constant does not fit in %s", t)
			}
			return fail("constant %s does not fit in %s", v, t)
		}
		return &pkg.ConstValue{Int: v}
	}
	float := func(v float64) *pkg.ConstValue {
		if t == F32 {
			v = float64(float32(v))
		}
		if math.IsInf(v, 0) || math.IsNaN(v) {
			return fail("constant does not fit in %s", t)
		}
		return &pkg.ConstValue{Float: v}
	}

	switch e.Kind {
	case ast.ExprIntLit:
		v := c.literalInt(e, false)
		if t.IsFloat() {
			f, _ := new(big.Float).SetInt(v).Float64()
			return float(f)
		}
		return &pkg.ConstValue{Int: v} // checked as a literal; a negated one may be one too large on its own
	case ast.ExprFloatLit:
		bits := 64
		if t == F32 {
			bits = 32
		}
		f, _ := strconv.ParseFloat(e.Text, bits)
		return float(f)
	case ast.ExprBoolLit:
		return &pkg.ConstValue{Bool: e.BoolVal}
	case ast.ExprStrLit:
		return &pkg.ConstValue{Str: e.Text}

	case ast.ExprStructLit:
		byName := make(map[string]*pkg.ConstValue, len(t.Fields))
		for _, fi := range e.Fields {
			fv := c.eval(fi.Expr)
			if fv == nil {
				return nil
			}
			byName[fi.Name] = fv
		}
		for _, d := range c.checked.Defaulted[eid] {
			byName[d.Name] = d.Value
		}
		fields := make([]pkg.ConstField, len(t.Fields))
		for i, f := range t.Fields {
			fv := byName[f.Name]
			if fv == nil {
				return nil
			}
			fields[i] = pkg.ConstField{Name: f.Name, Value: fv}
		}
		return &pkg.ConstValue{Fields: fields}

	case ast.ExprField:
		if vref, ok := c.checked.VariantExprs[eid]; ok {
			return &pkg.ConstValue{Int: big.NewInt(int64(vref.VariantIdx))}
		}
		lhs := c.eval(e.LHS)
		if lhs == nil {
			return nil
		}
		return lhs.Field(e.Text)

	case ast.ExprUnary:
		x := c.eval(e.LHS)
		if x == nil {
			return nil
		}
		switch {
		case e.Op == lexer.Bang:
			return &pkg.ConstValue{Bool: !x.Bool}
		case t.IsFloat():
			return float(-x.Float)
		case e.Op == lexer.Caret && !t.IsSigned():
			bits, _ := t.intBits()
			all := new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), bits), big.NewInt(1))
			return integer(all.Xor(all, x.Int))
		case e.Op == lexer.Caret:
			return integer(new(big.Int).Not(x.Int))
		}
		return integer(new(big.Int).Neg(x.Int))

	case ast.ExprCast:
		x, from := c.eval(e.LHS), c.checked.ExprTypes[e.LHS]
		switch {
		case x == nil:
			return nil
		case from == Bool:
			n := big.NewInt(0)
			if x.Bool {
				n.SetInt64(1)
			}
			if t.IsFloat() {
				return float(float64(n.Int64()))
			}
			return integer(n)
		case from.IsFloat() && t.IsFloat():
			return float(x.Float)
		case from.IsFloat():
			n, _ := new(big.Float).SetFloat64(x.Float).Int(nil)
			return integer(n)
		case t.IsFloat():
			f, _ := new(big.Float).SetInt(x.Int).Float64()
			return float(f)
		}
		return integer(x.Int)

	case ast.ExprBinary:
		a := c.eval(e.LHS)
		if a == nil {
			return nil
		}
		// As at run time, the right side does not count once the left one decides: `N > 0 && N - 1 < M` is false for a
		// usize N of 0, not an error about -1.
		if e.Op == lexer.AndAnd && !a.Bool || e.Op == lexer.OrOr && a.Bool {
			return a
		}
		b := c.eval(e.RHS)
		if b == nil {
			return nil
		}
		opT := c.checked.ExprTypes[e.LHS]
		cmp := func(n int) *pkg.ConstValue {
			ok := false
			switch e.Op {
			case lexer.Eq:
				ok = n == 0
			case lexer.NotEq:
				ok = n != 0
			case lexer.Lt:
				ok = n < 0
			case lexer.LtEq:
				ok = n <= 0
			case lexer.Gt:
				ok = n > 0
			case lexer.GtEq:
				ok = n >= 0
			}
			return &pkg.ConstValue{Bool: ok}
		}
		number := func(b bool) int {
			if b {
				return 1
			}
			return 0
		}
		switch {
		case e.Op == lexer.AndAnd || e.Op == lexer.OrOr:
			return b
		case opT == Bool:
			return cmp(number(a.Bool) - number(b.Bool))
		case opT == Str:
			return cmp(strings.Compare(a.Str, b.Str)) // by bytes, as std/core's Ord for str does
		case opT.Kind == KindStruct:
			if e.Op != lexer.Eq && e.Op != lexer.NotEq {
				return fail("cannot evaluate %s on %s in a constant", e.Op, opT)
			}
			if impl := c.checked.LookupTraitImpl(c.builtinTraits["Eq"].Key(), opT); impl == nil || !impl.Synthesized {
				return fail("cannot evaluate %s on %s in a constant: custom Eq cannot run at compile time", e.Op, opT)
			}
			eq := constEqual(opT, a, b)
			if e.Op == lexer.NotEq {
				eq = !eq
			}
			return &pkg.ConstValue{Bool: eq}
		case opT.IsFloat():
			switch e.Op {
			case lexer.Plus:
				return float(a.Float + b.Float)
			case lexer.Minus:
				return float(a.Float - b.Float)
			case lexer.Star:
				return float(a.Float * b.Float)
			case lexer.Slash:
				if b.Float == 0 {
					return fail("division by zero")
				}
				return float(a.Float / b.Float)
			}
			return cmp(big.NewFloat(a.Float).Cmp(big.NewFloat(b.Float)))
		}
		r := new(big.Int)
		switch e.Op {
		case lexer.Plus:
			return integer(r.Add(a.Int, b.Int))
		case lexer.Minus:
			return integer(r.Sub(a.Int, b.Int))
		case lexer.Star:
			return integer(r.Mul(a.Int, b.Int))
		case lexer.Slash, lexer.Percent:
			if b.Int.Sign() == 0 {
				return fail("division by zero")
			}
			if e.Op == lexer.Slash {
				return integer(r.Quo(a.Int, b.Int))
			}
			return integer(r.Rem(a.Int, b.Int))
		case lexer.Amp:
			return integer(r.And(a.Int, b.Int))
		case lexer.Pipe:
			return integer(r.Or(a.Int, b.Int))
		case lexer.Caret:
			return integer(r.Xor(a.Int, b.Int))
		case lexer.Shl, lexer.Shr:
			if b.Int.Sign() < 0 {
				return fail("shift by a negative number")
			}
			n := uint(64) // enough to shift everything out
			if b.Int.IsInt64() && b.Int.Int64() < 64 {
				n = uint(b.Int.Int64())
			}
			if e.Op == lexer.Shr {
				return integer(r.Rsh(a.Int, n))
			}
			return integer(r.Lsh(a.Int, n))
		}
		return cmp(a.Int.Cmp(b.Int))
	}
	return nil
}

// constEqual reports whether two constant values of type t are structurally equal.
func constEqual(t *Type, a, b *pkg.ConstValue) bool {
	switch {
	case t == Bool:
		return a.Bool == b.Bool
	case t == Str:
		return a.Str == b.Str
	case t.IsFloat():
		return a.Float == b.Float
	case t.Kind == KindStruct:
		for _, f := range t.Fields {
			if !constEqual(f.Type, a.Field(f.Name), b.Field(f.Name)) {
				return false
			}
		}
		return true
	default:
		return a.Int.Cmp(b.Int) == 0
	}
}

// FormatConst formats a constant value of type t in Aster source syntax.
func FormatConst(t *Type, v *pkg.ConstValue) string {
	if v == nil || t == nil {
		return ""
	}
	switch {
	case t == Bool:
		return strconv.FormatBool(v.Bool)
	case t == Str:
		return strconv.Quote(v.Str)
	case t.IsFloat():
		return strconv.FormatFloat(v.Float, 'g', -1, 64)
	case t.Kind == KindStruct:
		if len(t.Fields) == 0 {
			return t.Name + " {}"
		}
		parts := make([]string, len(t.Fields))
		for i, f := range t.Fields {
			parts[i] = f.Name + ": " + FormatConst(f.Type, v.Field(f.Name))
		}
		return t.Name + " { " + strings.Join(parts, ", ") + " }"
	default:
		if v.Int == nil {
			return ""
		}
		return v.Int.String()
	}
}
