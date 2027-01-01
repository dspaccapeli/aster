package types

import (
	"slices"
	"strconv"
	"strings"

	"aster-lang/internal/ast"
	"aster-lang/internal/diag"
	"aster-lang/internal/lexer"
	"aster-lang/internal/pkg"
)

func (c *Checker) pushScope() {
	c.scopes = append(c.scopes, make(map[string]*localVar))
	c.typeScopes = append(c.typeScopes, typeScope{})
}

func (c *Checker) popScope() {
	top := c.scopes[len(c.scopes)-1]
	c.scopes = c.scopes[:len(c.scopes)-1]
	c.typeScopes = c.typeScopes[:len(c.typeScopes)-1]
	if c.diags.HasErrors() {
		return
	}
	var unused []*localVar
	for _, v := range top {
		if v.checkUnused && !v.used && v.typ != Invalid && !strings.HasPrefix(v.name, "_") {
			unused = append(unused, v)
		}
	}
	slices.SortFunc(unused, func(a, b *localVar) int {
		return a.span.Start - b.span.Start
	})
	for _, v := range unused {
		c.diags.Warn(v.span, "unused variable %q", v.name).WithCode(diag.UnusedVariable)
	}
}

func (c *Checker) defineVar(name string, v localVar) {
	if name == "_" {
		return
	}
	top := c.scopes[len(c.scopes)-1]
	if prev, exists := top[name]; exists {
		c.diags.Add(v.span, "redefinition of variable %q in the same scope", name).WithCode(diag.DuplicateName).
			Label(prev.span, "previous definition of %q here", name)
		return
	}
	v.name = name
	lv := v
	top[name] = &lv
}

func (c *Checker) checkFnBody(did ast.DeclID, d ast.Decl) {
	sig := c.checked.DeclSigs[did]
	if sig == nil || d.Body == ast.NoStmt {
		return
	}
	c.curFn = sig
	c.curSelf = sig.OwnerType
	c.curSameThread = hasAttr(d.Attrs, "same_thread")
	c.unsafeDepth = 0
	if d.Unsafe {
		c.unsafeDepth = 1
	}
	if len(sig.TypeParams) > 0 {
		c.typeParams = make(map[string]*Type, len(sig.TypeParams))
		for _, tp := range sig.TypeParams {
			name := tp.Name
			if d.Written {
				name = writtenParam + name
			}
			c.typeParams[name] = tp
		}
	}
	c.pushScope()
	for _, p := range sig.Params {
		c.defineVar(p.Name, localVar{
			typ:     p.Type,
			mutable: p.Mode == ast.ModeInout && (!sig.View || !p.IsSelf),
			span:    p.Span,
		})
	}
	c.checkStmt(d.Body)
	if sig.Return != Unit && sig.Return != Invalid && !c.checked.Diverges(d.Body) {
		c.missingReturn(d.Span, d.Body, "function %q returns %s", d.Name, sig.Return)
	}
	c.popScope()
	c.typeParams, c.home = nil, nil
	c.curFn, c.curSelf = nil, nil
}

func (c *Checker) checkStmt(sid ast.StmtID) {
	if sid == ast.NoStmt {
		return
	}
	s := c.file.Stmts[sid]
	switch s.Kind {
	case ast.StmtBlock:
		if s.Unsafe {
			c.unsafeDepth++
		}
		c.pushScope()
		for _, child := range s.Stmts {
			c.checkStmt(child)
		}
		c.popScope()
		if s.Unsafe {
			c.unsafeDepth--
		}

	case ast.StmtLet, ast.StmtVar:
		var expected *Type
		if s.Type != ast.NoType {
			expected = c.resolveType(s.Type)
		}
		rhsType := c.checkExpr(s.Expr, expected)
		c.checkNotKept(s.Expr, rhsType)
		if expected != nil && expected != Invalid && rhsType != Invalid && expected != rhsType {
			c.diags.Add(s.Span, "cannot initialize %q of type %s with value of type %s", s.Name, expected, rhsType).WithCode(diag.TypeMismatch)
		}
		finalType := rhsType
		if expected != nil && expected != Invalid {
			finalType = expected
		}
		c.checked.StmtTypes[sid] = finalType
		c.defineVar(s.Name, localVar{
			typ:         finalType,
			mutable:     s.Kind == ast.StmtVar,
			span:        s.Span,
			checkUnused: true,
		})

	case ast.StmtUnpack:
		c.checkUnpack(sid, s)

	case ast.StmtConst:
		var want *Type
		if s.Type != ast.NoType {
			if want = c.resolveType(s.Type); want == Invalid {
				c.checked.StmtTypes[sid] = Invalid
				c.defineVar(s.Name, localVar{typ: Invalid, isConst: true, span: s.Span, checkUnused: true})
				return
			}
		}
		k := c.evalConstExpr("a constant", s.Name, s.Expr, want, s.Span)
		t := Invalid
		if k != nil {
			t = k.Type
		}
		c.checked.StmtTypes[sid] = t
		c.defineVar(s.Name, localVar{
			typ:         t,
			isConst:     true,
			constant:    k,
			span:        s.Span,
			checkUnused: true,
		})

	case ast.StmtAssign:
		lhsType := c.checkExpr(s.Target, nil)
		c.checkAssignable(s.Target)
		if lhsType.Kind == KindSlice {
			c.diags.Add(s.Span, "a slice parameter cannot be replaced: it borrows its elements; assign the elements themselves").WithCode(diag.BorrowEscapes)
			return
		}
		if s.Op == lexer.ShlEq || s.Op == lexer.ShrEq {
			c.checkShift(ast.Expr{Op: s.Op, Span: s.Span}, lhsType, s.Expr)
			return
		}
		rhsType := c.checkExpr(s.Expr, lhsType)
		if lhsType != Invalid && rhsType != Invalid {
			switch s.Op {
			case lexer.PlusEq, lexer.MinusEq, lexer.StarEq, lexer.SlashEq:
				if !lhsType.IsNumeric() {
					c.diags.Add(s.Span, "compound assignment %s requires a number, got %s", s.Op, lhsType).WithCode(diag.TypeMismatch)
				}
			case lexer.PercentEq, lexer.AmpEq, lexer.PipeEq, lexer.CaretEq:
				if !lhsType.IsInt() {
					c.diags.Add(s.Span, "compound assignment %s requires integer type, got %s", s.Op, lhsType).WithCode(diag.TypeMismatch)
				}
			}
			if s.Op == lexer.SlashEq || s.Op == lexer.PercentEq {
				c.checkDivisor(s.Expr)
			}
			if lhsType != rhsType {
				c.diags.Add(s.Span, "cannot assign value of type %s to target of type %s", rhsType, lhsType).WithCode(diag.TypeMismatch)
			}
		}

	case ast.StmtReturn:
		if c.curFn.InferReturn {
			c.inferReturn(s)
			return
		}
		if s.Expr == ast.NoExpr {
			if c.curFn.Return != Unit && c.curFn.Return != Invalid {
				c.diags.Add(s.Span, "missing return value of type %s", c.curFn.Return).WithCode(diag.MissingReturn)
			}
			return
		}
		want := c.curFn.Return
		if c.curFn.Borrow && !c.isTodoCall(s.Expr) {
			want = nil // a Ptr<T> to the element, or the element itself as a place in self
		}
		valType := c.checkExpr(s.Expr, want)
		if c.curFn.View && c.curFn.Params[0].Mode == ast.ModeInout {
			if from := c.readOnlyAccessor(s.Expr); from != nil {
				c.diags.Add(c.file.Exprs[s.Expr].Span, "borrow accessor %q takes `inout self`, so its callers can change what it gives, but %q only lets them read this; take `self`", c.curFn.Name, from.Name)
			}
		}
		if c.curFn.Borrow && valType == c.curFn.PlaceType && valType != Invalid {
			c.checked.PlaceReturns[sid] = true
		} else if c.curFn.Borrow && valType != Invalid && valType != c.curFn.Return {
			c.diags.Add(s.Span, "this accessor gives a place of type %s, but this is %s: return a field or element of self, or a Ptr to one", c.curFn.PlaceType, valType).WithCode(diag.TypeMismatch)
		} else if c.curFn.Return != Invalid && valType != Invalid && valType != c.curFn.Return {
			c.diags.Add(s.Span, "cannot return value of type %s from function returning %s", valType, c.curFn.Return).WithCode(diag.TypeMismatch)
		}

	case ast.StmtIf:
		condType := c.checkExpr(s.Expr, Bool)
		if condType != Invalid && condType != Bool {
			c.diags.Add(c.file.Exprs[s.Expr].Span, "if condition must be bool, got %s", condType).WithCode(diag.TypeMismatch)
		}
		c.checkStmt(s.Body)
		if s.ElseBody != ast.NoStmt {
			c.checkStmt(s.ElseBody)
		}

	case ast.StmtWhile:
		condType := c.checkExpr(s.Expr, Bool)
		if condType != Invalid && condType != Bool {
			c.diags.Add(c.file.Exprs[s.Expr].Span, "while condition must be bool, got %s", condType).WithCode(diag.TypeMismatch)
		}
		c.loopDepth++
		c.checkStmt(s.Body)
		c.loopDepth--

	case ast.StmtFor:
		iterExpr := c.file.Exprs[s.Expr]
		if iterExpr.Kind != ast.ExprRange {
			c.checkForEach(sid, s)
			return
		}
		var startT, endT *Type
		if c.isLiteral(iterExpr.LHS) && !c.isLiteral(iterExpr.RHS) {
			endT = c.checkExpr(iterExpr.RHS, nil)
			startT = c.checkExpr(iterExpr.LHS, endT)
		} else {
			startT = c.checkExpr(iterExpr.LHS, nil)
			endT = c.checkExpr(iterExpr.RHS, startT)
		}
		if startT != Invalid && endT != Invalid {
			if !startT.IsInt() || startT != endT {
				c.diags.Add(iterExpr.Span, "range bounds must be matching integer types, got %s and %s", startT, endT).WithCode(diag.TypeMismatch)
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
		if s.LetElse {
			c.checkLetElse(sid, s)
			return
		}
		c.checkMatch(sid, s)

	case ast.StmtExpr:
		if c.isTodoCall(s.Expr) {
			c.checkExpr(s.Expr, Unit)
			return
		}
		c.checkDiscarded(s.Expr, c.checkExpr(s.Expr, nil))

	case ast.StmtDecl:
		c.checkLocalDecl(s.Decl)
	}
}

// checkDiscarded reports a value of type t that nothing uses, if it may say that something failed. One of a
// linear type is reported anyway, by package borrow.
func (c *Checker) checkDiscarded(eid ast.ExprID, t *Type) {
	if (t.IsResult || t.IsOption) && !t.Linear {
		c.diags.Add(c.file.Exprs[eid].Span, "this %s is not used, so a failure would go unnoticed: handle it, as with `?` or `match`, or write `_ = ...` to ignore it", t).WithCode(diag.UnusedResult)
	}
}

func (c *Checker) checkAssignable(target ast.ExprID) {
	c.checkAssignableAt(target, nil, false)
}

// checkExclusive checks that the inout fn at target can be called, or lent to be, and reports whether it can: that
// changes what it captured, so it must be lent to this function, which has it to itself, or in a place that can change.
func (c *Checker) checkExclusive(target ast.ExprID) bool {
	before := c.diags.ErrorCount()
	c.checkAssignableAt(target, nil, true)
	return c.diags.ErrorCount() == before
}

// checkAssignableAt is checkAssignable, or with calling checkExclusive, for a target under the chain of field accesses in
// fields: target is the base of `target.f1.f2`.
func (c *Checker) checkAssignableAt(target ast.ExprID, fields []string, calling bool) {
	e := c.file.Exprs[target]
	switch e.Kind {
	case ast.ExprIdent:
		v, idx, ok := c.resolveLocal(e.Text)
		if ok && (v.isConst || v.fnSig != nil) {
			if c.checked.ExprTypes[target] != Invalid {
				c.notAssignable(target, e.Text)
			}
			return
		}
		if ok && idx < c.fnScopeBase {
			return // already reported as an illegal capture by a local function
		}
		lent := ok && v.typ.Kind == KindFnLent
		if lent && !calling {
			return // reading it here has reported that it is only lent
		}
		if ok && !lent && !v.mutable && v.owned == nil { // what a closure owns is judged by how the closure is called
			if calling && e.Text == "self" {
				c.diags.Add(e.Span, "calling an inout fn changes what it captured, but this method only reads self: declare it with `inout self`").WithCode(diag.Immutable)
			} else if calling {
				c.diags.Add(e.Span, "calling an inout fn changes what it captured, but %q cannot change: keep the callable in a `var`", e.Text).WithCode(diag.Immutable)
			} else {
				c.diags.Add(e.Span, "cannot assign to immutable variable %q (declared with let)", e.Text).WithCode(diag.Immutable).
					Label(v.span, "declared as immutable here")
			}
		}
		if ok {
			c.noteCapture(e.Text, v, idx, &CaptureUse{Fields: fields, Written: true}, e.Span)
		} else if c.checked.ExprTypes[target] != Invalid {
			c.notAssignable(target, e.Text)
		}
	case ast.ExprField:
		if c.checked.ConstExprs[target] != nil || c.checked.NamedCallables[target] != nil {
			c.notAssignable(target, e.Text)
			return
		}
		c.checkAssignableAt(e.LHS, append([]string{e.Text}, fields...), calling)
	case ast.ExprIndex:
		recvT := c.checked.ExprTypes[e.LHS]
		if recvT == Str {
			c.diags.Add(e.Span, "cannot mutate bytes of immutable str").WithCode(diag.Immutable)
			return
		}
		c.checkAssignableAt(e.LHS, nil, calling) // the fields are the element's
	case ast.ExprCall:
		// What a named accessor gives can be changed only if it declared `inout self` and the receiver is mutable.
		// A Ptr's view is unchecked, like every Ptr operation.
		if sig := c.checked.MethodCalls[target]; sig != nil && sig.View {
			if sig.Params[0].Mode != ast.ModeInout {
				c.diags.Add(e.Span, "cannot mutate through read-only borrow accessor %q", sig.Name).WithCode(diag.Immutable)
				return
			}
			c.checkAssignableAt(c.file.Exprs[e.LHS].LHS, nil, calling)
			return
		}
		if c.checked.BuiltinMethods[target] == "array.as_slice" {
			c.checkAssignableAt(c.file.Exprs[e.LHS].LHS, nil, calling)
			return
		}
		if c.checked.BuiltinMethods[target] == "ptr.as_slice" {
			return
		}
		c.badTarget(e.Span, calling)
	case ast.ExprLambda:
		c.diags.Add(e.Span, "the parameter is an inout callable, which the call may replace: pass a variable or field that holds one, not a closure")
	default:
		c.badTarget(e.Span, calling)
	}
}

// readOnlyAccessor returns the accessor that makes the place or view at eid read-only, or nil if there is none.
func (c *Checker) readOnlyAccessor(eid ast.ExprID) *FnSig {
	for {
		e := c.file.Exprs[eid]
		switch e.Kind {
		case ast.ExprField, ast.ExprIndex:
			eid = e.LHS
		case ast.ExprCall:
			sig := c.checked.MethodCalls[eid]
			if sig == nil || !sig.View {
				return nil
			}
			if sig.Params[0].Mode != ast.ModeInout {
				return sig
			}
			eid = c.file.Exprs[e.LHS].LHS
		default:
			return nil
		}
	}
}

func (c *Checker) badTarget(span diag.Span, calling bool) {
	if calling {
		c.diags.Add(span, "calling an inout fn changes what it captured, so it must be in a variable or field that can change: give this one a name with `var`").WithCode(diag.Immutable)
		return
	}
	c.diags.Add(span, "invalid assignment target")
}

func (c *Checker) notAssignable(target ast.ExprID, name string) {
	what := "function"
	if c.checked.ConstExprs[target] != nil {
		what = "constant"
	}
	c.diags.Add(c.file.Exprs[target].Span, "cannot change %s %q", what, name).WithCode(diag.Immutable)
}

// immutablePlace reports whether eid names a variable that cannot be assigned (let, a parameter that is not inout, a
// pattern binding) or a field of one. No code can change such a place while it is in scope.
func (c *Checker) immutablePlace(eid ast.ExprID) bool {
	switch ex := c.file.Exprs[eid]; ex.Kind {
	case ast.ExprIdent:
		v, _, ok := c.resolveLocal(ex.Text)
		return ok && !v.mutable
	case ast.ExprField:
		return c.immutablePlace(ex.LHS)
	}
	return false
}

func (c *Checker) checkMatch(sid ast.StmtID, s ast.Stmt) {
	scrutT := c.checkExpr(s.Expr, nil)
	if scrutT == Invalid {
		return
	}
	if scrutT.Kind == KindStruct {
		eqTrait := c.builtinTraits["Eq"]
		impl := c.checked.LookupTraitImpl(eqTrait.Key(), scrutT)
		if impl == nil {
			_, why := c.has(scrutT, eqTrait)
			c.diags.Add(c.file.Exprs[s.Expr].Span, "match on %s requires Eq: type does not implement Eq%s", scrutT, because(why)).WithCode(diag.NotImplemented)
			return
		}
		c.checked.MatchEq[sid] = c.checked.Methods(impl)["eq"]
	} else if scrutT.Kind != KindEnum && scrutT != Unit && scrutT != Bool && scrutT != Str && !scrutT.IsInt() {
		c.diags.Add(c.file.Exprs[s.Expr].Span, "match works on enums, structs with Eq, integers, bool, str and unit, not %s; use if and ==", scrutT)
		return
	}
	if s.Sink && c.file.Exprs[s.Expr].Kind != ast.ExprIdent {
		c.diags.Add(c.file.Exprs[s.Expr].Span, "match sink takes a variable; a value that is not one is owned by the match already")
	}

	matched := make([][]MatchedPattern, len(s.Arms))
	seen := make(map[string]bool) // the patterns so far, as patternKey writes them
	structuralEq := scrutT.Kind == KindStruct && c.checked.hasConstEq(scrutT)
	for i, arm := range s.Arms {
		c.pushScope()
		for _, pat := range arm.Patterns {
			m, ok := c.checkPattern(pat, scrutT)
			matched[i] = append(matched[i], m)
			if !ok {
				continue
			}
			key := patternKey(m, scrutT, structuralEq)
			if seen[key] {
				c.diags.Add(pat.Span, "duplicate pattern %s", key).WithCode(diag.DuplicateName)
			} else {
				seen[key] = true
			}
			if len(arm.Patterns) > 1 {
				if pat.Kind == ast.PatWildcard {
					c.diags.Add(pat.Span, "_ matches everything, so it cannot be one of several patterns")
				} else if pat.Binding != "" && pat.Binding != "_" {
					c.diags.Add(pat.Span, "an arm with several patterns cannot bind a payload: write %s(_), or an arm for each", pat.Name)
				}
			}
		}
		if name := arm.Binding(); name != "" && matched[i][0].Variant >= 0 {
			if payload := scrutT.Variants[matched[i][0].Variant].Payload; payload != nil {
				c.defineVar(name, localVar{typ: payload, mutable: false, span: arm.Patterns[0].Span})
			}
		}
		c.checkStmt(arm.Body)
		c.popScope()
	}

	c.checked.ArmPatterns[sid] = matched
	if c.immutablePlace(s.Expr) {
		c.checked.FrozenScrutinee[sid] = true
	}

	// Exhaustiveness check.
	switch {
	case seen["_"]:
	case scrutT.Kind == KindEnum:
		for i, v := range scrutT.Variants {
			if !seen[patternKey(MatchedPattern{Variant: i}, scrutT, false)] {
				c.diags.Add(s.Span, "non-exhaustive match on %s: missing variant %q", scrutT, v.Name).WithCode(diag.NonExhaustiveMatch)
			}
		}
	case scrutT == Unit:
		if !seen["unit"] {
			c.diags.Add(s.Span, "non-exhaustive match on unit").WithCode(diag.NonExhaustiveMatch)
		}
	case scrutT == Bool:
		if !seen["true"] || !seen["false"] {
			c.diags.Add(s.Span, "non-exhaustive match on bool").WithCode(diag.NonExhaustiveMatch)
		}
	default:
		c.diags.Add(s.Span, "non-exhaustive match on %s: wildcard '_' arm required", scrutT).WithCode(diag.NonExhaustiveMatch)
	}
}

// checkLetElse checks `let P = x else { ... }` and the statements after it. P binds in the scope of the block around it, as
// the name of any other let does, and the else block, which runs when x does not match, comes before that.
func (c *Checker) checkLetElse(sid ast.StmtID, s ast.Stmt) {
	pat, other := s.Arms[0].Patterns[0], s.Arms[1]
	t := c.checkExpr(s.Expr, nil)
	span := c.file.Exprs[s.Expr].Span
	if t != Invalid && t.Kind != KindEnum {
		c.diags.Add(span, "let ... else works on enums, not %s; use if and ==", t).WithCode(diag.TypeMismatch)
		t = Invalid
	}
	if s.Sink && c.file.Exprs[s.Expr].Kind != ast.ExprIdent {
		c.diags.Add(span, "sink takes a variable here; the let owns a value that is not one already")
	}
	if c.immutablePlace(s.Expr) { // asked before the pattern can hide the variable
		c.checked.FrozenScrutinee[sid] = true
	}

	c.checkStmt(other.Body)
	if !c.checked.Diverges(other.Body) {
		c.diags.Add(other.Span, "the else block of a let can reach its end, but there is no value to go on with: end it with `return`, `break`, `continue` or `panic`").WithCode(diag.MissingReturn)
	}

	m := MatchedPattern{Variant: -1}
	payload := Invalid
	if t != Invalid {
		var ok bool
		if m, ok = c.checkPattern(pat, t); ok && t.Variants[m.Variant].Payload != nil {
			payload = t.Variants[m.Variant].Payload
		}
	}
	c.checked.ArmPatterns[sid] = [][]MatchedPattern{{m}, {{Variant: -1}}}
	if name := s.Arms[0].Binding(); name != "" {
		c.defineVar(name, localVar{typ: payload, span: pat.Span, checkUnused: true})
	}
	for _, child := range c.file.LetElseRest(s) {
		c.checkStmt(child)
	}
}

// patternKey writes what a pattern matches in a value of type t, the same for any two patterns that match the same.
func patternKey(m MatchedPattern, t *Type, structuralEq bool) string {
	switch {
	case m.Variant >= 0:
		return t.Variants[m.Variant].Name
	case m.Value == nil:
		return "_"
	case t == Bool:
		return strconv.FormatBool(m.Value.Bool)
	case t == Str:
		return strconv.Quote(m.Value.Str)
	case t.Kind == KindStruct || t == Unit:
		return formatConst(t, m.Value, structuralEq)
	}
	return m.Value.Int.String()
}

// checkPattern checks a pattern for a value of type t, and gives what it matches. ok is false if that has an error, which
// has then been reported.
func (c *Checker) checkPattern(pat ast.Pattern, t *Type) (m MatchedPattern, ok bool) {
	m = MatchedPattern{Variant: -1}
	fail := func(format string, args ...any) (MatchedPattern, bool) {
		c.diags.Add(pat.Span, format, args...)
		return m, false
	}
	switch pat.Kind {
	case ast.PatInt:
		if !t.IsInt() {
			return fail("integer pattern cannot match type %s", t)
		}
		v, ok := pkg.ParseConstInt(pat.Name)
		if !ok || !t.FitsInt(v) {
			return fail("%s does not fit in %s", pat.Name, t)
		}
		m.Value = &pkg.ConstValue{Int: v}

	case ast.PatBool:
		if t != Bool {
			return fail("bool pattern cannot match type %s", t)
		}
		m.Value = &pkg.ConstValue{Bool: pat.BoolVal}

	case ast.PatStr:
		if t != Str {
			return fail("text pattern cannot match type %s", t)
		}
		m.Value = &pkg.ConstValue{Str: pat.Name}

	case ast.PatVariant:
		if t.Kind != KindEnum {
			k, ok := c.patternConst(pat, t)
			if !ok {
				return m, false
			}
			m.Value = k.Value
			break
		}
		// A constant can stand for its variant, unless a variant has that name.
		if v, _ := t.VariantByName(pat.Name); v == nil && pat.Binding == "" {
			if k, ok := c.namedConst(pat); ok && (k == nil || k.Type == t) {
				if k == nil {
					return m, false // its own error has been reported
				}
				if k.Value.Payload != nil {
					return fail("constant %s is %s, and a pattern cannot compare a payload; use if and ==", pat.Name, FormatConst(t, k.Value))
				}
				place, _ := k.Value.Int.Int64()
				m.Variant = int(place)
				break
			}
		}
		if q := pat.Qualifier; len(q) > 0 {
			ok := q[len(q)-1] == t.BaseName || q[len(q)-1] == t.Name
			if len(q) == 2 && ok {
				ip, isPkg := c.lookupImport(q[0])
				ok = isPkg && ip.path == t.DeclaringPkg()
			}
			if !ok {
				c.diags.Add(pat.Span, "pattern enum %q does not match scrutinee type %s", strings.Join(q, "."), t).WithCode(diag.TypeMismatch)
			}
		}
		v, vIdx := t.VariantByName(pat.Name)
		if v == nil {
			return fail("enum %s has no variant %q", t, pat.Name)
		}
		m.Variant = vIdx
		if pat.Binding != "" && v.Payload == nil {
			c.diags.Add(pat.Span, "unit variant %s.%s has no payload to bind", t, v.Name)
		}
	}
	return m, true
}

// namedConst looks up the constant that a pattern names. ok is false if there is none, and k is nil if it has an error, which
// has then been reported.
func (c *Checker) namedConst(pat ast.Pattern) (k *Constant, ok bool) {
	switch len(pat.Qualifier) {
	case 0:
		if v, _, isLocal := c.resolveLocal(pat.Name); isLocal {
			return v.constant, v.isConst
		}
		if k, ok = c.lookupConst(pat.Name, pat.Span); !ok && pat.Name == "unit" {
			return unitConst, true
		}
	case 1:
		if ip, isPkg := c.lookupImport(pat.Qualifier[0]); isPkg {
			k = ip.consts[pat.Name]
			ok = k != nil
		}
	}
	return k, ok
}

// patternConst gives the constant that a pattern names, `NAME` or `pkg.NAME`, for a value of type t, which is no enum.
func (c *Checker) patternConst(pat ast.Pattern, t *Type) (k *Constant, ok bool) {
	name := strings.Join(append(slices.Clone(pat.Qualifier), pat.Name), ".")
	k, ok = c.namedConst(pat)
	switch {
	case !ok || pat.Binding != "":
		c.diags.Add(pat.Span, "%q is not a constant, and nothing else can be a pattern for %s by name", name, t)
	case k == nil: // its own error has been reported
	case k.Type != t:
		c.diags.Add(pat.Span, "constant %s is of type %s and cannot match %s", name, k.Type, t).WithCode(diag.TypeMismatch)
	default:
		return k, true
	}
	return nil, false
}

// checkForEach checks `for x in v`, where v is a Slice<T> or has an accessor `borrow as_slice(self) -> Slice<T>`.
// x is each element in turn, read-only: a copy if T is @copy, otherwise borrowed from v.
func (c *Checker) checkForEach(sid ast.StmtID, s ast.Stmt) {
	t := c.checkExpr(s.Expr, nil)
	var elem *Type
	switch {
	case t == Invalid:
		elem = Invalid
	case t.Kind == KindSlice || t.Kind == KindArray:
		elem = t.Elem
		c.checked.ForEach[sid] = nil
	case t.Kind == KindStruct && t.Methods["as_slice"] != nil && t.Methods["as_slice"].Return.Kind == KindSlice && t.Methods["as_slice"].View && len(t.Methods["as_slice"].Params) == 1:
		sig := t.Methods["as_slice"]
		c.checkMethodVisible(t, sig, c.file.Exprs[s.Expr].Span)
		elem = sig.Return.Elem
		c.checked.ForEach[sid] = sig
	default:
		c.diags.Add(c.file.Exprs[s.Expr].Span, "cannot loop over %s: a for loop takes a range (a..b), a Slice<T>, or a value with an accessor `borrow as_slice(self) -> Slice<T>`", t)
		elem = Invalid
	}
	c.checked.StmtTypes[sid] = elem
	c.pushScope()
	c.defineVar(s.Name, localVar{typ: elem, mutable: false, span: s.Span})
	c.loopDepth++
	c.checkStmt(s.Body)
	c.loopDepth--
	c.popScope()
}

// Diverges reports whether control can never reach the statement after sid. A function or
// block closure that returns a value must end in such a statement, or it would hand its caller
// whatever happens to be in memory. So must the else block of a let, which has no value for the statements after it.
// The borrow checker asks the same: what a path moved does not count after it if the path never gets there.
//
// The rule is structural, like Go's "terminating statements": conditions are not evaluated, except
// that the literal `while true` loops until something inside it leaves.
func (c *CheckedFile) Diverges(sid ast.StmtID) bool {
	if sid == ast.NoStmt {
		return false
	}
	s := c.File.Stmts[sid]
	switch s.Kind {
	case ast.StmtReturn, ast.StmtBreak, ast.StmtContinue: // the loops around the last two are never looked into
		return true
	case ast.StmtExpr:
		return c.isPanicCall(s.Expr) || c.BuiltinMethods[s.Expr] == "todo"
	case ast.StmtBlock:
		for _, child := range s.Stmts {
			if c.Diverges(child) {
				return true
			}
		}
	case ast.StmtIf:
		return c.Diverges(s.Body) && c.Diverges(s.ElseBody)
	case ast.StmtMatch:
		// checkMatch has already required the arms to be exhaustive.
		for _, arm := range s.Arms {
			if !c.Diverges(arm.Body) {
				return false
			}
		}
		return len(s.Arms) > 0
	case ast.StmtWhile:
		cond := c.File.Exprs[s.Expr]
		return cond.Kind == ast.ExprBoolLit && cond.BoolVal && !c.breaksLoop(s.Body)
	}
	return false
}

// breaksLoop reports whether sid holds a `break` that leaves the loop whose body it is part of.
// A `break` in a nested loop belongs to that loop, so the search does not enter one.
func (c *CheckedFile) breaksLoop(sid ast.StmtID) bool {
	if sid == ast.NoStmt {
		return false
	}
	s := c.File.Stmts[sid]
	switch s.Kind {
	case ast.StmtBreak:
		return true
	case ast.StmtBlock:
		for _, child := range s.Stmts {
			if c.breaksLoop(child) {
				return true
			}
		}
	case ast.StmtIf:
		return c.breaksLoop(s.Body) || c.breaksLoop(s.ElseBody)
	case ast.StmtMatch:
		for _, arm := range s.Arms {
			if c.breaksLoop(arm.Body) {
				return true
			}
		}
	}
	return false
}

// isPanicCall reports whether eid calls the built-in panic, which aborts the program.
func (c *CheckedFile) isPanicCall(eid ast.ExprID) bool {
	e := c.File.Exprs[eid]
	if e.Kind != ast.ExprCall {
		return false
	}
	callee := c.File.Exprs[e.LHS]
	return callee.Kind == ast.ExprIdent && callee.Text == "panic"
}
