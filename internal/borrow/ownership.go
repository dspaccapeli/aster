package borrow

import (
	"slices"

	"aster-lang/internal/ast"
	"aster-lang/internal/diag"
	"aster-lang/internal/lexer"
	"aster-lang/internal/types"
)

type varState int

const (
	stateAlive varState = iota
	stateMoved
)

type varSlot struct {
	name    string
	typ     *types.Type
	owned   bool // true for locals & sink params; false for plain (read-only) and inout params
	isInout bool // true for inout params (must drop old value on reassignment)
	state   varState
	movedAt diag.Span
	dropAs  string // a pending move of the variable with this name (see temps.go); name is empty
	element bool   // a for loop's variable, borrowed from the container
	payload bool   // a payload bound by a match that borrows the matched value
	inSelf  bool   // a payload that is part of self, and is where self is rather than a copy
	kept    bool   // what an fn or inout fn took, and keeps for its next call
}

func (sl *varSlot) dropName() string {
	if sl.dropAs != "" {
		return sl.dropAs
	}
	return sl.name
}

type scope struct {
	slots []*varSlot
}

type checker struct {
	checked *types.CheckedFile
	file    *ast.File
	diags   *diag.Bag
	plan    *DropPlan
	scopes  []*scope
	body
	holds     []hold     // variables in use through a match binding or a `?` (see holds.go)
	writes    []write    // writes so far in the current statement
	moveOwner ast.ExprID // the `?` whose operand is being moved, or NoExpr
}

// body is the state of the function or closure body being checked.
type body struct {
	loopScopes []int // len(scopes) when entering each active loop
	// loopExits holds, for each active loop, the variable states where its condition is false and at every `break` and
	// `continue` that targets it. They are compared with the state on loop entry once the body is checked.
	loopExits [][]map[*varSlot]varState
	// fnBase is the index of the first scope of the function or closure body being checked. Returns
	// and `?` drop only the variables at or above it, so a closure never drops what it captured.
	fnBase   int
	inView   bool // the body of a `borrow name(self)` accessor
	fnWrites int  // index of the first write made by the body
}

// Check runs ownership, exclusivity, and deterministic Drop analysis across all functions and methods.
func Check(checked *types.CheckedFile, diags *diag.Bag) *DropPlan {
	c := &checker{
		checked: checked,
		file:    checked.File,
		diags:   diags,
		plan:    NewDropPlan(),

		moveOwner: ast.NoExpr,
	}

	for _, did := range checked.File.Top {
		d := checked.File.Decls[did]
		switch d.Kind {
		case ast.DeclFn:
			c.checkFn(did, d)
		case ast.DeclImpl:
			for _, mid := range d.Methods {
				c.checkFn(mid, checked.File.Decls[mid])
			}
		}
	}
	return c.plan
}

func (c *checker) pushScope() {
	c.scopes = append(c.scopes, &scope{})
}

func (c *checker) popScope() *scope {
	top := c.scopes[len(c.scopes)-1]
	c.scopes = c.scopes[:len(c.scopes)-1]
	return top
}

func (c *checker) define(name string, typ *types.Type, owned bool, isInout bool) {
	top := c.scopes[len(c.scopes)-1]
	top.slots = append(top.slots, &varSlot{
		name:    name,
		typ:     typ,
		owned:   owned,
		isInout: isInout,
		state:   stateAlive,
	})
}

func (c *checker) lookup(name string) (*varSlot, int) {
	for sIdx := len(c.scopes) - 1; sIdx >= 0; sIdx-- {
		sc := c.scopes[sIdx]
		for i := len(sc.slots) - 1; i >= 0; i-- {
			if sc.slots[i].name == name {
				return sc.slots[i], sIdx
			}
		}
	}
	return nil, -1
}

func (c *checker) snapshot() map[*varSlot]varState {
	m := make(map[*varSlot]varState)
	for _, sc := range c.scopes {
		for _, sl := range sc.slots {
			m[sl] = sl.state
		}
	}
	return m
}

func (c *checker) restore(snap map[*varSlot]varState) {
	for sl, st := range snap {
		sl.state = st
	}
}

// disagreeing returns the variables of snapshot first whose state is not the same in all the others, in declaration
// order, so that errors about them always come out in that order.
func (c *checker) disagreeing(first map[*varSlot]varState, others ...map[*varSlot]varState) []*varSlot {
	var slots []*varSlot
	for _, sc := range c.scopes {
		for _, sl := range sc.slots {
			st, ok := first[sl]
			if ok && slices.ContainsFunc(others, func(snap map[*varSlot]varState) bool { return snap[sl] != st }) {
				slots = append(slots, sl)
			}
		}
	}
	return slots
}

// ownsDrops reports whether a variable of type t that owns its value has something to drop. A slice is a view, and the only
// one that owns its elements is the temporary of a slice literal (see temps.go).
func ownsDrops(t *types.Type) bool {
	return t.NeedsDrop() || t.Kind == types.KindSlice && t.Elem.NeedsDrop()
}

func (c *checker) collectDropsFrom(minScope int) []DropOp {
	var ops []DropOp
	for sIdx := len(c.scopes) - 1; sIdx >= minScope; sIdx-- {
		sc := c.scopes[sIdx]
		for i := len(sc.slots) - 1; i >= 0; i-- {
			sl := sc.slots[i]
			if sl.owned && sl.state == stateAlive && ownsDrops(sl.typ) {
				ops = append(ops, DropOp{Name: sl.dropName(), Type: sl.typ})
			}
		}
	}
	return ops
}

func (c *checker) checkFn(did ast.DeclID, d ast.Decl) {
	sig := c.checked.DeclSigs[did]
	if sig == nil || d.Body == ast.NoStmt {
		return
	}
	c.scopes = nil
	c.body = body{inView: sig.View && !sig.Borrow}
	c.holds, c.writes = nil, nil
	c.pushScope() // scope 0: parameters
	for _, p := range sig.Params {
		c.defineParam(p)
	}
	terminated := c.checkStmt(d.Body)
	if !terminated {
		c.plan.FnParamDrops[did] = c.collectDropsFrom(0)
	}
	c.popScope()
}

// checkStmt returns true if the statement unconditionally exits (return/break/continue).
func (c *checker) checkStmt(sid ast.StmtID) bool {
	if sid == ast.NoStmt {
		return false
	}
	s := c.file.Stmts[sid]
	switch s.Kind {
	case ast.StmtBlock:
		c.pushScope()
		terminated := false
		for _, child := range s.Stmts {
			if c.checkStmt(child) {
				terminated = true
				break
			}
		}
		if !terminated {
			c.plan.BlockExits[sid] = c.collectDropsFrom(len(c.scopes) - 1)
		}
		c.popScope()
		return terminated

	case ast.StmtLet, ast.StmtVar:
		c.fullExpr(sid, func() { c.checkValueUse(s.Expr) })
		if s.Name == "_" {
			return false // dropped on the spot, see codegen
		}
		t := c.checked.StmtTypes[sid]
		c.define(s.Name, t, true, false)
		return false

	case ast.StmtAssign:
		c.fullExpr(sid, func() { c.checkAssign(sid, s) })
		return false

	case ast.StmtReturn:
		if s.Expr != ast.NoExpr {
			c.fullExpr(ast.NoStmt, func() {
				defer func() { c.plan.EarlyExits[sid] = c.collectDropsFrom(c.fnBase) }()
				if c.inView {
					c.checkViewResult(s.Expr)
					return
				}
				if c.checked.PlaceReturns[sid] {
					if !c.isSelfPlace(s.Expr) {
						c.diags.Add(c.file.Exprs[s.Expr].Span, "a borrow accessor must return a field or element of self, or a Ptr to one")
					}
					c.checkRead(s.Expr)
					return
				}
				// `return o` ends every match arm it is in, so no binding is used after the move.
				if c.file.Exprs[s.Expr].Kind == ast.ExprIdent {
					saved := c.holds
					c.holds = nil
					c.checkValueUse(s.Expr)
					c.holds = saved
					return
				}
				c.checkValueUse(s.Expr)
			})
		} else {
			c.plan.EarlyExits[sid] = c.collectDropsFrom(c.fnBase)
		}
		return true

	case ast.StmtBreak, ast.StmtContinue:
		if len(c.loopScopes) > 0 {
			minScope := c.loopScopes[len(c.loopScopes)-1]
			c.plan.EarlyExits[sid] = c.collectDropsFrom(minScope)
			c.noteLoopExit()
		}
		return true

	case ast.StmtIf:
		c.fullExpr(sid, func() { c.checkRead(s.Expr) })
		before := c.snapshot()
		thenTerm := c.checkStmt(s.Body)
		thenSnap := c.snapshot()

		c.restore(before)
		elseTerm := false
		if s.ElseBody != ast.NoStmt {
			elseTerm = c.checkStmt(s.ElseBody)
		}
		elseSnap := c.snapshot()

		switch {
		case thenTerm && elseTerm:
			return true
		case thenTerm && !elseTerm:
			c.restore(elseSnap)
			return false
		case !thenTerm && elseTerm:
			c.restore(thenSnap)
			return false
		default:
			for _, sl := range c.disagreeing(thenSnap, elseSnap) {
				c.diags.Add(s.Span, "conditional move: variable %q is moved in only one branch of if/else", sl.name)
			}
			c.restore(thenSnap)
			return false
		}

	case ast.StmtWhile:
		before := c.enterLoop()
		c.fullExpr(sid, func() { c.checkRead(s.Expr) })
		c.noteLoopExit() // the condition is false: what it moved is gone, also if the body always returns
		c.checkLoopBody(s, before)
		return false

	case ast.StmtFor:
		if _, each := c.checked.ForEach[sid]; each {
			return c.checkForEach(sid, s)
		}
		rng := c.file.Exprs[s.Expr]
		c.fullExpr(sid, func() {
			c.checkRead(rng.LHS)
			c.checkRead(rng.RHS)
		})
		c.pushScope()
		c.define(s.Name, c.checked.StmtTypes[sid], true, false)
		before := c.enterLoop()
		c.checkLoopBody(s, before)
		c.popScope()
		return false

	case ast.StmtMatch:
		// Temporaries of the matched expression live until the match is done: bindings refer to them.
		c.pushScope()
		defer c.popScope()
		scrutT := c.checked.ExprTypes[s.Expr]
		// A match owns what it matches when it is given a variable (`match sink x`) or a value nothing else owns
		// (`match make()`). Then each arm owns its payload, or the whole value if it binds none, and drops it, so
		// whichever arm runs, the value is gone afterwards and no drop flag is needed.
		// A move-only value without a drop, such as Option<JoinHandle>, is owned the same way, with nothing to drop.
		k := c.file.Exprs[s.Expr].Kind
		_, isVariant := c.checked.VariantExprs[s.Expr]
		owning := scrutT != nil && !scrutT.IsCopy && (s.Sink || k == ast.ExprCall && c.checked.PlaceCall(s.Expr) == nil || k == ast.ExprStructLit || (k == ast.ExprField && isVariant))
		c.holdsScope(func() {
			switch {
			case s.Sink:
				c.checkValueUse(s.Expr)
			case owning:
				c.visit(s.Expr)
			default:
				c.checkRead(s.Expr)
			}
		})
		var scrutSlot *varSlot
		var scrutPath accessPath
		if !owning {
			scrutSlot, scrutPath = c.holdPath(s.Expr)
		} else {
			c.plan.OwningMatch[sid] = true
			c.plan.ArmDrops[sid] = make([][]DropOp, len(s.Arms))
		}
		patterns := c.checked.ArmPatterns[sid]
		before := c.snapshot()
		var firstLiveSnap map[*varSlot]varState
		allTerm := len(s.Arms) > 0

		for i, arm := range s.Arms {
			c.restore(before)
			c.pushScope()
			holds := len(c.holds)
			binding := arm.Binding()
			if binding != "" {
				v := scrutT.Variants[patterns[i][0].Variant]
				// The binding owns the payload in an owning match, and otherwise borrows it from the scrutinee.
				c.define(binding, v.Payload, owning, false)
				top := c.scopes[len(c.scopes)-1]
				sl := top.slots[len(top.slots)-1]
				sl.payload = !owning
				sl.inSelf = !owning && !v.Payload.IsCopy && c.checked.FrozenScrutinee[sid] && c.isInSelf(s.Expr)
				if scrutSlot != nil && !v.Payload.IsCopy {
					c.holds = append(c.holds, hold{kind: holdMatch, slot: scrutSlot, path: scrutPath, owner: ast.NoExpr, label: binding})
				}
			}
			if owning && binding == "" && !UnitArm(scrutT, patterns[i]) {
				c.define(MatchValueName(sid), scrutT, true, false)
			}
			armTerm := c.checkStmt(arm.Body)
			if owning && !armTerm {
				c.plan.ArmDrops[sid][i] = c.collectDropsFrom(len(c.scopes) - 1)
			}
			c.holds = c.holds[:holds]
			c.popScope()
			if !armTerm {
				allTerm = false
				cur := c.snapshot()
				if firstLiveSnap == nil {
					firstLiveSnap = cur
				} else {
					for _, sl := range c.disagreeing(firstLiveSnap, cur) {
						c.diags.Add(arm.Span, "conditional move: variable %q is moved inconsistently across match arms", sl.name)
					}
				}
			}
		}
		if firstLiveSnap != nil {
			c.restore(firstLiveSnap)
		}
		if !allTerm {
			c.plan.TempDrops[sid] = c.takeTemps(0)
		}
		return allTerm

	case ast.StmtExpr:
		c.fullExpr(sid, func() { c.checkRead(s.Expr) })
		return false
	}
	return false
}

// UnitArm reports whether an arm of a match on a value of type t matches only variants without a payload, which have
// nothing to drop.
func UnitArm(t *types.Type, patterns []types.MatchedPattern) bool {
	return !slices.ContainsFunc(patterns, func(m types.MatchedPattern) bool {
		if m.Variant < 0 {
			return true
		}
		p := t.Variants[m.Variant].Payload
		return p != nil && p != types.Unit
	})
}

func (c *checker) checkAssign(sid ast.StmtID, s ast.Stmt) {
	holds := len(c.holds)
	tgt := c.file.Exprs[s.Target]
	whole := tgt.Kind == ast.ExprIdent && s.Op == lexer.Assign
	ops := []operand{{expr: s.Expr, move: true}}
	if !whole {
		// A field, element or compound assignment needs its target to be alive. The value comes first.
		ops = append(ops, operand{expr: s.Target})
	}
	c.checkOperands(ops)

	// The old value is replaced after the whole right-hand side has been evaluated, so only match bindings
	// can still refer to it, not a `?` in this statement.
	stmtHolds := c.holds
	c.holds = c.holds[:holds]
	if sl, path := c.holdPath(s.Target); sl != nil {
		c.checkHolds(sl, path, ast.NoExpr, "assign to", tgt.Span)
	}
	c.holds = stmtHolds
	if !whole {
		return
	}
	if sl, _ := c.lookup(tgt.Text); sl != nil {
		if (sl.owned || sl.isInout) && sl.state == stateAlive && sl.typ.NeedsDrop() {
			c.plan.AssignDrops[sid] = true
		}
		sl.state = stateAlive
	}
}

// enterLoop starts tracking a loop and returns the variable states on entry.
func (c *checker) enterLoop() map[*varSlot]varState {
	c.loopScopes = append(c.loopScopes, len(c.scopes))
	c.loopExits = append(c.loopExits, nil)
	return c.snapshot()
}

// noteLoopExit records the variable states on a path that goes to the head or the end of the innermost loop.
func (c *checker) noteLoopExit() {
	top := len(c.loopExits) - 1
	c.loopExits[top] = append(c.loopExits[top], c.snapshot())
}

// checkLoopBody checks a loop body and enforces the spec's merge rule (SPEC.md section 4.5) at the
// loop head and exit: every variable declared outside the loop must have the same ownership state
// on loop entry, at the end of the body, where the condition is false, and at every `break`/`continue`.
// A path that returns goes to neither, so it may move such a variable: `while true { ... return v }`.
//
// The body is only analysed once, so a variable that is moved before the loop and re-initialized
// inside it would be treated as Moved throughout. The assignment would then record no drop of the
// previous iteration's value, and the variable would not be dropped after the loop. Requiring all
// paths to agree rules that case out without runtime drop flags.
func (c *checker) checkLoopBody(s ast.Stmt, before map[*varSlot]varState) {
	terminated := c.checkStmt(s.Body)
	paths := c.loopExits[len(c.loopExits)-1]
	if !terminated {
		paths = append(paths, c.snapshot())
	}
	for _, sl := range c.disagreeing(before, paths...) {
		if before[sl] == stateAlive {
			c.diags.Add(sl.movedAt, "cannot move variable %q defined outside loop, unless this path returns: the loop, or the code after it, may still use it", sl.name)
			continue
		}
		c.diags.Add(s.Span, "conditional move: variable %q does not have the same ownership state on every path through this loop; re-initialize it before the loop or declare it inside the loop", sl.name)
	}
	c.restore(before)
	c.loopExits = c.loopExits[:len(c.loopExits)-1]
	c.loopScopes = c.loopScopes[:len(c.loopScopes)-1]
}

// checkValueUse checks an expression in a value/owning position (let/var init, return, sink arg, struct field init).
func (c *checker) checkValueUse(eid ast.ExprID) {
	if eid == ast.NoExpr {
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
				c.diags.Add(e.Span, "partial move out of struct field %q is not allowed", e.Text)
				return
			}
		case ast.ExprIndex:
			if c.file.Exprs[e.RHS].Kind != ast.ExprRange {
				c.diags.Add(e.Span, "cannot move non-@copy value out of slice index")
				return
			}
		case ast.ExprCall:
			if sig := c.checked.PlaceCall(eid); sig != nil {
				c.diags.Add(e.Span, "cannot move out of %s(): it gives a place in the value it is called on; take a copy with clone()", sig.Name)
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
		c.diags.Add(e.Span, "cannot move %q out of a closure that only borrows it; `[sink %s]` gives it to the closure", e.Text, e.Text)
		return
	}
	if sl.element {
		c.diags.Add(e.Span, "cannot move %q out of the container it belongs to; take a copy with clone(), or remove it from the container", e.Text)
		return
	}
	if sl.kept {
		c.diags.Add(e.Span, "cannot move %q out of this closure: it can be called again and needs it then; only a sink fn may use up what it captured", e.Text)
		return
	}
	if sl.payload {
		c.diags.Add(e.Span, "cannot move %q: it borrows from the value being matched; write `match sink` to give that value to the match", e.Text)
		return
	}
	if !sl.owned {
		c.diags.Add(e.Span, "cannot move out of borrowed parameter %q", e.Text)
		return
	}
	if sl.state == stateMoved {
		c.diags.Add(e.Span, "use of moved value %q", e.Text)
		return
	}
	c.noteWrite(sl, accessPath{root: e.Text}, c.moveOwner, "move", e.Span)
	sl.state = stateMoved
	sl.movedAt = e.Span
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
	e := c.file.Exprs[eid]
	switch e.Kind {
	case ast.ExprIdent:
		if sl, _ := c.lookup(e.Text); sl != nil && sl.state == stateMoved {
			c.diags.Add(e.Span, "use of moved value %q", e.Text)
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
		if sl, _ := c.lookup(cp.Name); sl != nil && sl.state == stateMoved && (!cp.Sink || copied(cp.Type)) {
			c.diags.Add(cp.Span, "closure captures %q, which has been moved", cp.Name)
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
			if method == "ptr.write" {
				c.checkValueUse(a)
				c.checkSinkMark(e, 0, "write")
			} else if method == "ptr_mut" {
				p := extractPath(c.checked, a, ast.ModeInout)
				if p.root != "" {
					sl, _ := c.lookup(p.root)
					c.noteWrite(sl, p, ast.NoExpr, "change", p.span)
				}
				c.checkRead(a)
			} else {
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
		paramOffset = 1
		recvMode := sig.Params[0].Mode
		paths = append(paths, extractPath(c.checked, callee.LHS, recvMode))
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
			c.diags.Add(arg.Span, "argument %d to %q is copied, not moved: write it without 'sink'", i+1, fnName)
		}
	case c.isTextPlace(a):
		if marked {
			c.diags.Add(arg.Span, "argument %d to %q shares its text and is not moved: write it without 'sink'", i+1, fnName)
		}
	case sl == nil:
		if marked {
			c.diags.Add(arg.Span, "argument %d to %q is a new value, not a variable: write it without 'sink'", i+1, fnName)
		}
	case !marked && sl.state == stateMoved && arg.Span.Start <= sl.movedAt.Start && sl.movedAt.End <= arg.Span.End:
		write := "sink " + path.root
		for ; arg.Kind == ast.ExprTry; arg = c.file.Exprs[arg.LHS] {
			write += "?"
		}
		if len(e.Args) == 1 {
			write = fnName + "(" + write + ")"
		}
		c.diags.Add(c.file.Exprs[a].Span, "argument %d to %q takes %q, which cannot be used after this call: write `%s`", i+1, fnName, path.root, write)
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

// checkForEach checks `for x in v`. v is evaluated once, and a temporary lives until the loop is done. v cannot
// be changed or moved inside the loop, and x is borrowed from it.
func (c *checker) checkForEach(sid ast.StmtID, s ast.Stmt) bool {
	c.pushScope()
	defer c.popScope()
	c.holdsScope(func() { c.checkRead(s.Expr) })
	holds := len(c.holds)
	if sl, path := c.holdPath(s.Expr); sl != nil {
		c.holds = append(c.holds, hold{kind: holdLoop, slot: sl, path: path, owner: ast.NoExpr, label: s.Name})
	}
	before := c.enterLoop()
	c.pushScope()
	c.define(s.Name, c.checked.StmtTypes[sid], false, false)
	top := c.scopes[len(c.scopes)-1]
	top.slots[len(top.slots)-1].element = true
	c.checkLoopBody(s, before)
	c.popScope()
	c.holds = c.holds[:holds]
	c.plan.TempDrops[sid] = c.takeTemps(0)
	return false
}

func (c *checker) defineParam(p types.ParamInfo) {
	// A slice is a view, which the caller owns the elements of even if the parameter is a sink one.
	c.define(p.Name, p.Type, p.Mode == ast.ModeSink && p.Type.Kind != types.KindSlice, p.Mode == ast.ModeInout)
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
	if c.checked.BuiltinMethods[eid] == "ptr.as_slice" {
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
