package borrow

import (
	"aster-lang/internal/ast"
	"aster-lang/internal/diag"
	"aster-lang/internal/lexer"
	"aster-lang/internal/types"
)

// checkValueUse checks an expression in a value/owning position (let/var init, return, sink arg, struct field init).
func (c *checker) checkValueUse(eid ast.ExprID) {
	if eid == ast.NoExpr || c.checked.ConstExprs[eid] != nil || c.checked.NamedCallables[eid] != nil || c.checked.CFnPointers[eid] != nil || c.checked.UnitValues[eid] {
		return
	}
	t := c.checked.ExprTypes[eid]
	e := c.file.Exprs[eid]
	if c.isTextPlace(eid) {
		c.visit(eid)
		c.plan.Copies[eid] = true
		return
	}
	if t != nil && !t.IsCopy {
		switch e.Kind {
		case ast.ExprIdent:
			c.moveIdent(e)
			return
		case ast.ExprField:
			_, isVariant := c.checked.VariantExprs[eid]
			if !isVariant && c.checked.NamedCallables[eid] == nil {
				c.diags.Add(e.Span, "partial move out of struct field %q is not allowed", e.Text).WithCode(diag.MoveOutOfBorrow)
				return
			}
		case ast.ExprIndex:
			if c.file.Exprs[e.RHS].Kind != ast.ExprRange {
				what := "slice"
				if rt := c.checked.ExprTypes[e.LHS]; rt != nil && rt.Kind == types.KindArray {
					what = "array"
				}
				c.diags.Add(e.Span, "cannot move non-@copy value out of %s index", what).WithCode(diag.MoveOutOfBorrow)
				return
			}
		case ast.ExprCall:
			if sig := c.checked.PlaceCall(eid); sig != nil {
				c.diags.Add(e.Span, "cannot move out of %s(): it gives a place in the value it is called on; take a copy with clone()", sig.Name).WithCode(diag.MoveOutOfBorrow)
				return
			}
		case ast.ExprTry:
			c.checkTry(eid, e, true)
			return
		}
	}
	c.visit(eid)
}

func (c *checker) moveIdent(e ast.Expr) {
	sl, sIdx := c.lookup(e.Text)
	if sl == nil {
		return
	}
	if sIdx < c.fnBase {
		c.diags.Add(e.Span, "cannot move %q out of a closure that only borrows it; `[sink %s]` gives it to the closure", e.Text, e.Text).WithCode(diag.MoveOutOfBorrow)
		return
	}
	if sl.element {
		c.diags.Add(e.Span, "cannot move %q out of the container it belongs to; take a copy with clone(), or remove it from the container", e.Text).WithCode(diag.MoveOutOfBorrow)
		return
	}
	if sl.kept {
		c.diags.Add(e.Span, "cannot move %q out of this closure: it can be called again and needs it then; only a sink fn may use up what it captured", e.Text).WithCode(diag.MoveOutOfBorrow)
		return
	}
	if sl.payload && sl.letElse {
		c.diags.Add(e.Span, "cannot move %q: it borrows from the value it was taken from; write `= sink` and that variable in the let to give the value to it", e.Text).WithCode(diag.MoveOutOfBorrow)
		return
	}
	if sl.payload {
		c.diags.Add(e.Span, "cannot move %q: it borrows from the value being matched; write `match sink` to give that value to the match", e.Text).WithCode(diag.MoveOutOfBorrow)
		return
	}
	if !sl.owned {
		c.diags.Add(e.Span, "cannot move out of borrowed parameter %q", e.Text).WithCode(diag.MoveOutOfBorrow)
		return
	}
	if sl.moved {
		c.diags.Add(e.Span, "use of moved value %q", e.Text).WithCode(diag.UseAfterMove).
			Label(sl.movedAt, "value moved here")
		return
	}
	c.noteWrite(sl, accessPath{root: e.Text, span: e.Span}, c.moveOwner, "move", e.Span)
	sl.varState = varState{moved: true, movedAt: e.Span}
}

// checkRead checks an expression in a borrowing/non-moving position. A value it creates is a temporary.
func (c *checker) checkRead(eid ast.ExprID) {
	if eid == ast.NoExpr {
		return
	}
	c.visit(eid)
	if c.isOwnedRvalue(eid) {
		c.addTemp(eid)
	}
}

// visit checks an expression, leaving what happens to its value to the caller.
func (c *checker) visit(eid ast.ExprID) {
	if c.checked.ConstExprs[eid] != nil || c.checked.NamedCallables[eid] != nil || c.checked.CFnPointers[eid] != nil || c.checked.UnitValues[eid] {
		return
	}
	e := c.file.Exprs[eid]
	switch e.Kind {
	case ast.ExprIdent:
		if sl, _ := c.lookup(e.Text); sl != nil && sl.moved {
			c.diags.Add(e.Span, "use of moved value %q", e.Text).WithCode(diag.UseAfterMove).
				Label(sl.movedAt, "value moved here")
		}

	case ast.ExprStructLit:
		ops := make([]operand, len(e.Fields))
		for i, fi := range e.Fields {
			ops[i] = operand{expr: fi.Expr, move: true}
		}
		c.checkOperands(ops)

	case ast.ExprSliceLit:
		ops := make([]operand, len(e.Args))
		for i, a := range e.Args {
			ops[i] = operand{expr: a, move: true}
		}
		c.checkOperands(ops)

	case ast.ExprArrayRepeat:
		if t := c.checked.ExprTypes[eid]; t != nil && t.Kind == types.KindArray && t.ArrayLen == 0 {
			c.checkRead(e.LHS)
		} else {
			c.checkValueUse(e.LHS)
		}

	case ast.ExprField:
		if _, isVariant := c.checked.VariantExprs[eid]; !isVariant {
			c.checkRead(e.LHS)
		}

	case ast.ExprIndex:
		c.checkOperands([]operand{{expr: e.LHS, ref: true}, {expr: e.RHS}})
		if sig := c.checked.BorrowIndex[eid]; sig != nil && sig.Params[0].Mode == ast.ModeInout {
			sl, path := c.holdPath(e.LHS)
			c.checkHolds(sl, path, ast.NoExpr, "index", e.Span)
		}

	case ast.ExprTry:
		c.checkTry(eid, e, false)

	case ast.ExprCast, ast.ExprUnary:
		c.checkRead(e.LHS)

	case ast.ExprBinary, ast.ExprRange:
		if e.Kind == ast.ExprBinary {
			if _, isTrait := c.checked.TraitMethodCalls[eid]; isTrait || c.checked.MethodCalls[eid] != nil {
				c.checkOperands([]operand{{expr: e.LHS, ref: true}, {expr: e.RHS}})
				break
			}
		}
		c.checkRead(e.LHS)
		if e.Op == lexer.AndAnd || e.Op == lexer.OrOr {
			c.checkLazy(eid, e.RHS)
			break
		}
		c.checkRead(e.RHS)

	case ast.ExprCall:
		c.checkCall(eid, e)
		if sig := c.checked.MethodCalls[eid]; sig != nil && sig.View && !sig.Borrow {
			if sl, path := c.holdPath(eid); sl != nil {
				c.holds = append(c.holds, hold{kind: holdView, slot: sl, path: path, owner: eid, label: sig.Name})
			}
		} else if c.checked.BuiltinMethods[eid] == "array.as_slice" {
			if sl, path := c.holdPath(eid); sl != nil {
				c.holds = append(c.holds, hold{kind: holdView, slot: sl, path: path, owner: eid, label: "as_slice"})
			}
		}

	case ast.ExprLambda:
		c.checkLambda(eid, e)
	}
}

// checkLambda analyses a closure expression. What it borrows must be alive where it is created, and is a variable of an
// outer body to its own, which may read and assign it but never move it out. What it takes with `sink` moves into it,
// as into a sink parameter, and is a variable of its body: a sink fn owns it, may move it and drops it otherwise, while
// the others keep it for their next call.
func (c *checker) checkLambda(eid ast.ExprID, e ast.Expr) {
	info := c.checked.Lambdas[eid]
	if info == nil {
		return
	}
	for _, cp := range info.Captures {
		if sl, _ := c.lookup(cp.Name); sl != nil && sl.moved && (!cp.Sink || copied(cp.Type)) {
			c.diags.Add(cp.Span, "closure captures %q, which has been moved", cp.Name).WithCode(diag.UseAfterMove).
				Label(sl.movedAt, "value moved here")
		}
	}

	saved := c.body
	c.body = body{fnBase: len(c.scopes), fnWrites: len(c.writes)}
	c.pushScope()
	invoke := info.Type.Invoke
	for _, cp := range info.Captures {
		if cp.Sink {
			c.define(cp.Name, cp.Type, invoke == ast.ModeSink, invoke == ast.ModeInout)
			top := c.scopes[len(c.scopes)-1]
			top.slots[len(top.slots)-1].kept = invoke != ast.ModeSink
		}
	}
	for _, p := range info.Params {
		c.defineParam(p)
	}
	c.checkLambdaBody(eid, e, info)
	c.popScope()
	c.body = saved

	for _, cp := range info.Captures {
		if cp.Sink {
			if !copied(cp.Type) {
				c.moveIdent(ast.Expr{Kind: ast.ExprIdent, Text: cp.Name, Span: cp.Span})
			}
			continue
		}
		// The body was checked against the holds above; the rest of the statement sees its writes.
		for _, u := range cp.Uses {
			if sl, _ := c.lookup(cp.Name); sl != nil && u.Written {
				c.writes = append(c.writes, write{slot: sl, path: accessPath{root: cp.Name, fields: u.Fields}})
			}
		}
	}
}

// copied reports whether taking a t from a variable leaves the variable as it was: a @copy value is copied, and a str is
// shared.
func copied(t *types.Type) bool { return t.CopyOnUse() }

// checkLambdaBody checks a closure's body, whose own variables are already defined, and plans the drops at its end.
func (c *checker) checkLambdaBody(eid ast.ExprID, e ast.Expr, info *types.LambdaInfo) {
	if e.IsBlock {
		if !c.checkStmt(e.Body) {
			c.plan.LambdaDrops[eid] = c.collectDropsFrom(c.fnBase)
		}
	} else {
		c.fullExpr(ast.NoStmt, func() {
			if info.Type.FnReturn == types.Unit {
				c.checkRead(e.RHS)
			} else {
				c.checkValueUse(e.RHS)
			}
			c.plan.LambdaDrops[eid] = c.collectDropsFrom(c.fnBase)
		})
	}
}

func (c *checker) checkCall(eid ast.ExprID, e ast.Expr) {
	// Enum payload constructor: moves the payload.
	if _, isVariant := c.checked.VariantExprs[eid]; isVariant {
		for _, a := range e.Args {
			c.checkValueUse(a)
		}
		return
	}

	callee := c.file.Exprs[e.LHS]
	if callee.Kind == ast.ExprIdent && callee.Text == "panic" {
		for _, a := range e.Args {
			c.checkRead(a)
		}
		return
	}
	if method, isBuiltin := c.checked.BuiltinMethods[eid]; isBuiltin {
		if callee.Kind == ast.ExprField {
			c.checkRead(callee.LHS)
		}
		for _, a := range e.Args {
			// Ptr<T>.write(v) moves v into the pointed-to slot; ptr_mut(inout x) writes x; others read.
			switch method {
			case "ptr.write":
				c.checkValueUse(a)
				c.checkSinkMark(e, 0, "write")
			case "ptr_mut":
				p := extractPath(c.checked, a, ast.ModeInout)
				if p.root != "" {
					sl, _ := c.lookup(p.root)
					c.noteWrite(sl, p, ast.NoExpr, "change", p.span)
				}
				c.checkRead(a)
			default:
				c.checkRead(a)
			}
		}
		return
	}

	var sig *types.FnSig
	var paths []accessPath
	var calleeOp *operand
	paramOffset := 0

	if pSig, ok := c.checked.PkgFnCalls[eid]; ok {
		sig = pSig
	} else if tmRef, ok := c.checked.TraitMethodCalls[eid]; ok {
		sig = tmRef.Method
		if sig.HasSelf() {
			paramOffset = 1
			recvMode := sig.Params[0].Mode
			paths = append(paths, extractPath(c.checked, callee.LHS, recvMode))
		}
	} else if mSig, ok := c.checked.MethodCalls[eid]; ok {
		sig = mSig
		paramOffset = 1
		recvMode := sig.Params[0].Mode
		if mSig.View {
			recvMode = ast.ModeLet
		}
		if mSig.Borrow || mSig.View || !c.passesCopy(callee.LHS, recvMode) {
			paths = append(paths, extractPath(c.checked, callee.LHS, recvMode))
		}
	} else if ct, ok := c.checked.CallableCalls[eid]; ok {
		consumes := ct.Invoke == ast.ModeSink
		if consumes && !c.checkSinkCallee(e.LHS) {
			return
		}
		paths = append(paths, extractPath(c.checked, e.LHS, ct.Invoke))
		calleeOp = &operand{expr: e.LHS, move: consumes, ref: !consumes}
		sig = &types.FnSig{Name: callee.Text, Params: ct.FnParams, Return: ct.FnReturn}
	} else if ft, ok := c.checked.CFnCalls[eid]; ok {
		c.checkRead(e.LHS) // the pointer itself must still be alive
		sig = &types.FnSig{Name: callee.Text, Params: ft.FnParams, Return: ft.FnReturn}
	} else if callee.Kind == ast.ExprIdent {
		sig = c.checked.Fns[callee.Text]
	}

	if sig == nil {
		for _, a := range e.Args {
			c.checkRead(a)
		}
		return
	}

	for i, a := range e.Args {
		if info := c.checked.Lambdas[a]; info != nil {
			paths = append(paths, capturePaths(info)...)
			continue
		}
		mode := ast.ModeLet
		t := c.checked.ExprTypes[a]
		if i+paramOffset < len(sig.Params) {
			p := sig.Params[i+paramOffset]
			mode = p.Mode
			if p.Type.Kind == types.KindFnLent && t != nil {
				mode = t.Invoke // to lend an inout fn is to change it, since the callee may call it; an fn is only read
			}
		}
		if c.passesCopy(a, mode) {
			continue // like any other value that is computed for the call, it shares nothing with the other arguments
		}
		paths = append(paths, extractPath(c.checked, a, mode))
	}

	// 1. Check call-site exclusivity before applying moves.
	exclusive := checkCallExclusivity(c.diags, paths)

	for _, p := range paths {
		if p.mode == ast.ModeInout && !p.captured && p.root != "" {
			sl, _ := c.lookup(p.root)
			c.noteWrite(sl, p, ast.NoExpr, "change", p.span)
		}
	}

	// 2. Check receiver & arguments for liveness / moves.
	var ops []operand
	if calleeOp != nil {
		ops = append(ops, *calleeOp)
	}
	if paramOffset == 1 {
		rt := c.checked.ExprTypes[callee.LHS]
		recvRef := (sig.Params[0].Mode == ast.ModeInout && !sig.View) || sig.Borrow || (rt != nil && !rt.IsCopy)
		ops = append(ops, operand{expr: callee.LHS, move: sig.Params[0].Mode == ast.ModeSink, ref: recvRef})
	}
	for i, a := range e.Args {
		move := i+paramOffset < len(sig.Params) && sig.Params[i+paramOffset].Mode == ast.ModeSink
		t := c.checked.ExprTypes[a]
		inout := i+paramOffset < len(sig.Params) && sig.Params[i+paramOffset].Mode == ast.ModeInout
		ops = append(ops, operand{expr: a, move: move, ref: inout || t != nil && !t.IsCopy})
	}
	for i := range ops {
		ops[i].aliased = !exclusive
	}
	if envs := c.checkOperands(ops); len(envs) > 0 {
		c.plan.CallDrops[eid] = envs
	}
	for i := range e.Args {
		if i+paramOffset < len(sig.Params) && sig.Params[i+paramOffset].Mode == ast.ModeSink {
			c.checkSinkMark(e, i, sig.Name)
		}
	}
}

// passesCopy reports whether a parameter with the given mode gets a copy of eid's value, made before the call starts:
// a @copy value that is not changed, or a text that is shared with a sink parameter. What the call does to the place it
// came from cannot change that copy. A slice and a lent callable are only views, although their bits are copied.
func (c *checker) passesCopy(eid ast.ExprID, mode ast.ParamMode) bool {
	t := c.checked.ExprTypes[eid]
	copies := t != nil && t.IsCopy && !t.NonEscaping()
	return mode != ast.ModeInout && copies || mode == ast.ModeSink && c.isTextPlace(eid)
}

// checkSinkMark checks that call e of fnName writes `sink` before argument i, which its parameter takes, if that ends a
// variable here, and only then: a copy, a shared text and a new value leave every variable as it was. The argument has
// been checked, so that one that cannot be moved at all is reported for that, not for the missing word.
func (c *checker) checkSinkMark(e ast.Expr, i int, fnName string) {
	a := e.Args[i]
	arg, t := c.file.Exprs[a], c.checked.ExprTypes[a]
	if t == nil || t == types.Invalid {
		return
	}
	if fnName == "" {
		fnName = "the value"
	}
	marked := i < len(e.ArgModes) && e.ArgModes[i] == ast.ModeSink
	sl, path := c.holdPath(a) // `o?` is part of o, and takes all of it
	switch {
	case t.IsCopy:
		if marked {
			c.diags.Add(arg.Span, "argument %d to %q is copied, not moved: write it without 'sink'", i+1, fnName).WithCode(diag.ArgumentMode)
		}
	case c.isTextPlace(a):
		if marked {
			c.diags.Add(arg.Span, "argument %d to %q shares its text and is not moved: write it without 'sink'", i+1, fnName).WithCode(diag.ArgumentMode)
		}
	case sl == nil:
		if marked {
			c.diags.Add(arg.Span, "argument %d to %q is a new value, not a variable: write it without 'sink'", i+1, fnName).WithCode(diag.ArgumentMode)
		}
	case !marked && sl.moved && arg.Span.Start <= sl.movedAt.Start && sl.movedAt.End <= arg.Span.End:
		write := "sink " + path.root
		for ; arg.Kind == ast.ExprTry; arg = c.file.Exprs[arg.LHS] {
			write += "?"
		}
		if len(e.Args) == 1 {
			write = fnName + "(" + write + ")"
		}
		c.diags.Add(c.file.Exprs[a].Span, "argument %d to %q takes %q, which cannot be used after this call: write `%s`", i+1, fnName, path.root, write).WithCode(diag.ArgumentMode)
	}
}

// capturePaths returns what a closure passed to a call has to do with the variables around it, for the whole of that call:
// it moves or copies what it takes, and reads or changes what it borrows, with one path per way its body touches a
// variable, so that a closure that uses only another field than the rest of the call is accepted.
func capturePaths(info *types.LambdaInfo) []accessPath {
	var paths []accessPath
	for _, cp := range info.Captures {
		p := accessPath{root: cp.Name, span: cp.Span, captured: true}
		if cp.Sink {
			if !copied(cp.Type) {
				p.mode = ast.ModeSink
			}
			paths = append(paths, p)
			continue
		}
		for _, u := range cp.Uses {
			p.fields, p.mode = u.Fields, ast.ModeLet
			if u.Written {
				p.mode = ast.ModeInout
			}
			paths = append(paths, p)
		}
	}
	return paths
}

// checkSinkCallee reports a sink fn that cannot be called where it is, because the call would use up something that this
// code does not own.
func (c *checker) checkSinkCallee(eid ast.ExprID) bool {
	switch e := c.file.Exprs[eid]; e.Kind {
	case ast.ExprIdent:
		if sl, _ := c.lookup(e.Text); sl != nil && !sl.owned && !sl.kept && !sl.element && !sl.payload {
			c.diags.Add(e.Span, "cannot call %q: a sink fn is used up by its call, and here it is only borrowed; take it with `sink %s`", e.Text, e.Text)
			return false
		}
	case ast.ExprField:
		c.diags.Add(e.Span, "cannot call the sink fn in field %q: the call would use it up and leave a hole; take it out first, for example with take() from an Option field", e.Text)
		return false
	case ast.ExprIndex:
		c.diags.Add(e.Span, "cannot call a sink fn inside a container: the call would use it up and leave a hole; take it out first, for example with pop()")
		return false
	case ast.ExprCall:
		if sig := c.checked.PlaceCall(eid); sig != nil {
			c.diags.Add(e.Span, "cannot call the sink fn that %s() gives: the call would use it up and leave a hole; take it out first, for example with take() from an Option field", sig.Name)
			return false
		}
	}
	return true
}

// isTextPlace reports whether eid reads a str from a variable, field or element. Where such a value is kept,
// it is copied, and the copy counts the text once more, so the place keeps its own.
func (c *checker) isTextPlace(eid ast.ExprID) bool {
	if c.checked.ExprTypes[eid] != types.Str || c.checked.ConstExprs[eid] != nil {
		return false
	}
	switch e := c.file.Exprs[eid]; e.Kind {
	case ast.ExprIdent:
		return true
	case ast.ExprIndex:
		return c.file.Exprs[e.RHS].Kind != ast.ExprRange
	case ast.ExprField:
		_, isVariant := c.checked.VariantExprs[eid]
		return !isVariant
	case ast.ExprCall:
		return c.checked.PlaceCall(eid) != nil
	}
	return false
}

// isSelfPlace reports whether eid is a place reached from self, such as self.items[i].value. A byte or a part of a str
// is a value, not a place, and so is a view, though its elements are places.
func (c *checker) isSelfPlace(eid ast.ExprID) bool {
	switch e := c.file.Exprs[eid]; e.Kind {
	case ast.ExprIndex:
		if c.file.Exprs[e.RHS].Kind == ast.ExprRange || c.checked.ExprTypes[e.LHS] == types.Str {
			return false
		}
	case ast.ExprCall:
		if c.checked.PlaceCall(eid) == nil {
			return false
		}
	}
	return c.isInSelf(eid)
}

// isInSelf reports whether eid is self, or reached from it through fields, elements, accessors and the payloads that a match
// binds.
func (c *checker) isInSelf(eid ast.ExprID) bool {
	e := c.file.Exprs[eid]
	base := e.LHS
	switch e.Kind {
	case ast.ExprIdent:
		sl, _ := c.lookup(e.Text)
		return e.Text == "self" || sl != nil && sl.inSelf
	case ast.ExprField:
		if _, isVariant := c.checked.VariantExprs[eid]; isVariant {
			return false
		}
	case ast.ExprIndex:
	case ast.ExprCall:
		if c.checked.BuiltinMethods[eid] == "array.as_slice" {
			base = c.file.Exprs[e.LHS].LHS
			break
		}
		if sig := c.checked.MethodCalls[eid]; sig == nil || !sig.View {
			return false
		}
		base = c.file.Exprs[e.LHS].LHS
	default:
		return false
	}
	return c.isInSelf(base)
}

// checkViewResult checks what a view accessor returns: something that lives as long as self does.
func (c *checker) checkViewResult(eid ast.ExprID) {
	switch c.checked.BuiltinMethods[eid] {
	case "ptr.as_slice", "todo":
		c.checkRead(eid)
		return
	}
	if c.checked.BuiltinMethods[eid] == "array.as_slice" && extractPath(c.checked, eid, ast.ModeLet).root == "self" {
		c.checkRead(eid)
		return
	}
	if sig := c.checked.MethodCalls[eid]; sig != nil && sig.View && !sig.Borrow && extractPath(c.checked, eid, ast.ModeLet).root == "self" {
		c.checkRead(eid)
		return
	}
	if t := c.checked.ExprTypes[eid]; t != nil && t.Kind == types.KindSlice {
		c.diags.Add(c.file.Exprs[eid].Span, "a borrow accessor must return a view of self")
		return
	}
	c.checkValueUse(eid)
}
