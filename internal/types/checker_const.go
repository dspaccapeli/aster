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
		c.inPackageDecl(func() { cd.val = c.evalConst(cd.decl) })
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
	k := c.evalConstExpr("a constant", d.Name, d.Value, want, d.Span)
	if k != nil && d.Pub && anyType(k.Type, func(t *Type) bool {
		return !t.Pub && (t.PkgPath != "" || t.OriginPkg != "")
	}) {
		c.diags.Add(d.Span, "pub constant %q uses a private type in %s", d.Name, k.Type).WithCode(diag.NotExported)
		return nil
	}
	return k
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

// inPackageDecl makes a top-level declaration independent of the scope that first needs it.
func (c *Checker) inPackageDecl(check func()) {
	savedFile, savedHome := c.file, c.home
	savedScopes, savedTypes := c.scopes, c.typeScopes
	savedParams, savedSelf := c.typeParams, c.curSelf
	c.file, c.home = c.checked.File, nil
	c.scopes, c.typeScopes = nil, nil
	c.typeParams, c.curSelf = nil, nil
	check()
	c.file, c.home = savedFile, savedHome
	c.scopes, c.typeScopes = savedScopes, savedTypes
	c.typeParams, c.curSelf = savedParams, savedSelf
}

// evalDefaults checks even defaults no literal ended up using.
func (c *Checker) evalDefaults(did ast.DeclID, d ast.Decl) {
	if tm := c.templates[d.Name]; tm != nil && tm.decl == did {
		c.evalDefaultsFor(tm.Self, d)
	} else if t := c.checked.NamedTypes[d.Name]; t != nil {
		if resolved, ok := c.structDecls[t]; ok && resolved == did {
			c.evalDefaultsFor(t, d)
		}
	}
}

func (c *Checker) evalDefaultsFor(t *Type, d ast.Decl) {
	if t == nil || t.Kind != KindStruct {
		return
	}
	for _, f := range d.Fields {
		if f.Default != ast.NoExpr {
			if fi, _ := t.FieldByName(f.Name); fi != nil {
				c.fieldDefault(t, fi, f.Span)
			}
		}
	}
}

// fieldDefault returns the value and whether the field declares a default, even if evaluation failed.
// Each field is evaluated independently so an omitted field does not depend on defaults for supplied fields.
func (c *Checker) fieldDefault(t *Type, f *FieldInfo, use diag.Span) (*pkg.ConstValue, bool) {
	var decl ast.Decl
	var tm *Template
	key := f
	if t.InstArgs != nil {
		tm = c.templateOf(t)
		if tm.home != nil {
			v := tm.defaults[f.Name]
			return v, v != nil
		}
		key, _ = c.templateSelf(tm).FieldByName(f.Name)
		if key == nil {
			return nil, false
		}
		decl = tm.src.Decls[tm.decl]
	} else if did, ok := c.structDecls[t]; ok {
		decl = c.checked.File.Decls[did]
	} else {
		return f.Default, f.Default != nil
	}
	if evaluating, started := c.defaultsState[key]; started {
		if evaluating {
			c.diags.Add(use, "default for field %q of %s is defined in terms of itself", f.Name, t)
		}
		return key.Default, true
	}
	for _, field := range decl.Fields {
		if field.Name != f.Name || field.Default == ast.NoExpr {
			continue
		}
		c.defaultsState[key] = true
		evaluate := func() {
			if key.Type == Invalid {
				return
			}
			if !c.constType(key.Type, field.Span) {
				c.diags.Add(c.file.Exprs[field.Default].Span, "field %q of type %s cannot have a default: a default is a constant, so the field must be a number, bool, str or struct of constants", f.Name, key.Type)
			} else if k := c.evalConstExpr("a default", f.Name, field.Default, key.Type, field.Span); k != nil {
				key.Default = k.Value
			}
		}
		switch {
		case tm != nil:
			bindings := make(map[string]*Type, len(tm.params))
			for i, param := range tm.params {
				bindings[param.Name] = tm.Self.InstArgs[i]
			}
			c.inTemplate(tm, bindings, evaluate)
			if key.Default != nil {
				if tm.defaults == nil {
					tm.defaults = make(map[string]*pkg.ConstValue)
				}
				tm.defaults[f.Name] = key.Default
			}
		case t.LocalID == 0:
			c.inPackageDecl(evaluate)
		default:
			evaluate()
		}
		c.defaultsState[key] = false
		return key.Default, true
	}
	return nil, false
}

// isConst reports whether a resolved type can be constant.
func (t *Type) isConst() bool {
	return t.constEligible(nil, nil)
}

func (c *Checker) constType(t *Type, span diag.Span) bool {
	if !t.constEligible(nil, c.ensureStructFields) {
		return false
	}
	if t.Kind == KindStruct && !c.boundsReady {
		c.earlyConstTypes[t] = span
	}
	return true
}

func (t *Type) constEligible(seen map[*Type]bool, prepare func(*Type) bool) bool {
	if t == nil {
		return false
	}
	if t.IsNumeric() || t == Bool || t == Str {
		return true
	}
	if t.Kind != KindStruct || t.HasDrop {
		return false
	}
	if t.Imported && t.ConstEligible {
		return true
	}
	if eligible, visited := seen[t]; visited {
		return eligible
	}
	if prepare != nil && !prepare(t) {
		return false
	}
	if seen == nil {
		seen = make(map[*Type]bool)
	}
	seen[t] = false
	for _, f := range t.Fields {
		if !f.Type.constEligible(seen, prepare) {
			return false
		}
	}
	seen[t] = true
	return true
}

func (c *Checker) reportConstType(what string, t *Type, span diag.Span) {
	c.diags.Add(span, "%s must be a number, bool, str or struct of constants, got %s", what, t).WithCode(diag.TypeMismatch)
}

// evalArrayLen evaluates a compile-time constant array length expression as usize (N >= 0).
func (c *Checker) evalArrayLen(expr ast.ExprID, span diag.Span) (int64, bool) {
	if expr == ast.NoExpr {
		return 0, false
	}
	if c.file != c.checked.File {
		cf := c.checked
		exprs, consts := cf.ExprTypes, cf.ConstExprs
		defaults, variants, methods := cf.Defaulted, cf.VariantExprs, cf.MethodCalls
		cf.ExprTypes = make([]*Type, len(c.file.Exprs))
		cf.ConstExprs = make(map[ast.ExprID]*pkg.ConstValue)
		cf.Defaulted = make(map[ast.ExprID][]FieldDefault)
		cf.VariantExprs = make(map[ast.ExprID]VariantRef)
		cf.MethodCalls = make(map[ast.ExprID]*FnSig)
		defer func() {
			cf.ExprTypes, cf.ConstExprs = exprs, consts
			cf.Defaulted, cf.VariantExprs, cf.MethodCalls = defaults, variants, methods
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
	if c.diags.ErrorCount() > before {
		return nil
	}
	if c.file.AnyExpr(value, func(id ast.ExprID, _ ast.Expr) bool { return c.reportHiddenField(id) }) || t == Invalid {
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
	if !c.constType(t, span) {
		c.reportConstType(what, t, span)
		return nil
	}
	v := c.eval(value)
	if v == nil {
		return nil
	}
	return &Constant{Type: t, Value: v}
}

// reportHiddenField reports eid, which has been checked, if it reads a pub field of another package's struct whose type is
// private there. The interface does not have that type, so nothing can be checked about the value.
func (c *Checker) reportHiddenField(eid ast.ExprID) bool {
	e := c.file.Exprs[eid]
	if e.Kind != ast.ExprField {
		return false
	}
	st := c.checked.ExprTypes[e.LHS]
	if st == nil || st.Kind != KindStruct || !st.Imported {
		return false
	}
	f, _ := st.FieldByName(e.Text)
	if f == nil || f.Type != Invalid {
		return false
	}
	c.diags.Add(e.Span, "the type of field %q of struct %s.%s is private to its package, so its value cannot be used here", f.Name, c.declaringPkg(st), st.BaseName).WithCode(diag.NotExported)
	return true
}

// eval computes a checked constant expression. It reports anything that would panic or lose information and
// returns nil.
func (c *Checker) eval(eid ast.ExprID) *pkg.ConstValue {
	if v := c.checked.ConstExprs[eid]; v != nil {
		return v
	}
	e, t := c.file.Exprs[eid], c.checked.ExprTypes[eid]
	fail := func(format string, args ...any) {
		c.diags.Add(e.Span, format, args...)
	}
	integer := func(v *big.Int) *pkg.ConstValue {
		if !t.FitsInt(v) {
			if v.BitLen() > 64 {
				fail("constant does not fit in %s", t)
				return nil
			}
			fail("constant %s does not fit in %s", v, t)
			return nil
		}
		return &pkg.ConstValue{Int: v}
	}
	float := func(v float64) *pkg.ConstValue {
		if t == F32 {
			v = float64(float32(v))
		}
		if math.IsInf(v, 0) || math.IsNaN(v) {
			fail("constant does not fit in %s", t)
			return nil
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
		if !c.constType(t, e.Span) {
			fail("cannot use %s in a constant: its type must be a struct of constants", t)
			return nil
		}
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
				fail("cannot evaluate %s on %s in a constant", e.Op, opT)
				return nil
			}
			if !c.implsInferred && !opT.Imported {
				c.earlyConstEq[opT] = e.Span
			} else if !c.checked.hasConstEq(opT) {
				fail("cannot evaluate %s on %s in a constant: custom Eq cannot run at compile time", e.Op, opT)
				return nil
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
					fail("division by zero")
					return nil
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
				fail("division by zero")
				return nil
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
				fail("shift by a negative number")
				return nil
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

// hasConstEq reports whether structural constant equality agrees with runtime Eq at every level.
func (cf *CheckedFile) hasConstEq(t *Type) bool {
	return t.isConst() && cf.constStructuralEq(t, make(map[*Type]bool))
}

func (cf *CheckedFile) constStructuralEq(t *Type, seen map[*Type]bool) bool {
	if t.Kind != KindStruct {
		return true
	}
	if t.Imported && t.ConstEligible {
		return t.ConstStructuralEq
	}
	if seen[t] {
		return true
	}
	impl := cf.LookupTraitImpl("Eq", t)
	if impl == nil {
		return false
	}
	if !impl.Synthesized {
		method := impl.Methods["eq"]
		if method == nil || method.Generic == nil || method.Generic.DeclID != ast.NoDecl {
			return false
		}
	}
	seen[t] = true
	for _, f := range t.Fields {
		if !cf.constStructuralEq(f.Type, seen) {
			return false
		}
	}
	return true
}

// constFieldType returns Invalid when the interface does not expose a field's type.
func constFieldType(t *Type, field string) *Type {
	if f, _ := t.FieldByName(field); f != nil {
		return f.Type
	}
	return Invalid
}

// constEqual reports whether two constant values of type t are structurally equal.
func constEqual(t *Type, a, b *pkg.ConstValue) bool {
	if a == nil || b == nil {
		return false
	}
	if a.Fields != nil {
		for _, f := range a.Fields {
			if !constEqual(constFieldType(t, f.Name), f.Value, b.Field(f.Name)) {
				return false
			}
		}
		return true
	}
	if t == Invalid {
		t = LookupPrimitive(a.Type)
	}
	switch {
	case t == Bool:
		return a.Bool == b.Bool
	case t == Str:
		return a.Str == b.Str
	case t.IsFloat():
		return a.Float == b.Float
	default:
		return a.Int != nil && b.Int != nil && a.Int.Cmp(b.Int) == 0
	}
}

// FormatConst formats a constant value of type t in Aster source syntax.
func FormatConst(t *Type, v *pkg.ConstValue) string {
	return formatConst(t, v, false)
}

// The match checker can normalize signed zero when every field is compared with structural Eq.
func formatConst(t *Type, v *pkg.ConstValue, normalizeZero bool) string {
	if v == nil || t == nil {
		return ""
	}
	if v.Fields != nil {
		name := t.Name
		if t == Invalid {
			name = v.Type
		}
		if len(v.Fields) == 0 {
			return name + " {}"
		}
		parts := make([]string, len(v.Fields))
		for i, f := range v.Fields {
			parts[i] = f.Name + ": " + formatConst(constFieldType(t, f.Name), f.Value, normalizeZero)
		}
		return name + " { " + strings.Join(parts, ", ") + " }"
	}
	if t == Invalid {
		t = LookupPrimitive(v.Type)
	}
	switch {
	case t == Bool:
		return strconv.FormatBool(v.Bool)
	case t == Str:
		return strconv.Quote(v.Str)
	case t.IsFloat():
		if normalizeZero && v.Float == 0 {
			return "0"
		}
		return strconv.FormatFloat(v.Float, 'g', -1, 64)
	default:
		if v.Int == nil {
			return ""
		}
		return v.Int.String()
	}
}
