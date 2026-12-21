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
	elems   bool // true for a slice variable initialized with a literal, which owns the elements
	state   varState
	movedAt diag.Span
	dropAs  string // a pending move of the variable with this name (see temps.go); name is empty
	element bool   // a for loop's variable, borrowed from the container
	payload bool   // a payload bound by a match that borrows the matched value
	kept    bool   // a capture of an owned fn, which keeps it for its next call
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
	// loopExits holds, for each active loop, the variable states at every `break` and `continue`
	// that targets it. They are compared with the state on loop entry once the body is checked.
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

func (c *checker) collectDropsFrom(minScope int) []DropOp {
	var ops []DropOp
	for sIdx := len(c.scopes) - 1; sIdx >= minScope; sIdx-- {
		sc := c.scopes[sIdx]
		for i := len(sc.slots) - 1; i >= 0; i-- {
			sl := sc.slots[i]
			if sl.owned && sl.state == stateAlive && (sl.typ.NeedsDrop() || sl.elems) {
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
	c.body = body{inView: sig.View}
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
		if t.Kind == types.KindSlice && t.Elem.NeedsDrop() {
			slots := c.scopes[len(c.scopes)-1].slots
			slots[len(slots)-1].elems = true
		}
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
						c.diags.Add(c.file.Exprs[s.Expr].Span, "a borrow accessor must return a field or element of self, or a Ptr to the element")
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
			top := len(c.loopExits) - 1
			c.loopExits[top] = append(c.loopExits[top], c.snapshot())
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
		// The condition runs once per iteration, so it may not move outer variables either.
		before := c.enterLoop()
		c.fullExpr(sid, func() { c.checkRead(s.Expr) })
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
		owning := scrutT != nil && !scrutT.IsCopy && (s.Sink || k == ast.ExprCall || k == ast.ExprStructLit)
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
		armIndices := c.checked.ArmVariantIdx[sid]
		before := c.snapshot()
		var firstLiveSnap map[*varSlot]varState
		allTerm := len(s.Arms) > 0

		for i, arm := range s.Arms {
			c.restore(before)
			c.pushScope()
			holds := len(c.holds)
			bound := false
			if arm.Pattern.Kind == ast.PatVariant && arm.Pattern.Binding != "" && arm.Pattern.Binding != "_" {
				if i < len(armIndices) && armIndices[i] >= 0 && scrutT.Kind == types.KindEnum {
					v := scrutT.Variants[armIndices[i]]
					bound = true
					// The binding owns the payload in an owning match, and otherwise borrows it from the scrutinee.
					c.define(arm.Pattern.Binding, v.Payload, owning, false)
					top := c.scopes[len(c.scopes)-1]
					top.slots[len(top.slots)-1].payload = !owning
					if scrutSlot != nil && !v.Payload.IsCopy {
						c.holds = append(c.holds, hold{slot: scrutSlot, path: scrutPath, owner: ast.NoExpr, binding: arm.Pattern.Binding})
					}
				}
			}
			if owning && !bound && !unitArm(scrutT, armIndices, i) {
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

// unitArm reports whether arm i of a match on an enum of type t matches a variant without a payload, which has
// nothing to drop.
func unitArm(t *types.Type, armIndices []int, i int) bool {
	if t.Kind != types.KindEnum || i >= len(armIndices) || armIndices[i] < 0 {
		return false
	}
	p := t.Variants[armIndices[i]].Payload
	return p == nil || p == types.Void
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
			c.plan.AssignDrops[sid] = &DropOp{Name: sl.name, Type: sl.typ}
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

// checkLoopBody checks a loop body and enforces the spec's merge rule (SPEC.md section 4.5) at the
// loop head and exit: every variable declared outside the loop must have the same ownership state
// on loop entry, at the end of the body, and at every `break`/`continue`.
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
			if !isVariant && c.checked.FnClosureExprs[eid] == nil {
				c.diags.Add(e.Span, "partial move out of struct field %q is not allowed", e.Text)
				return
			}
		case ast.ExprIndex:
			if c.file.Exprs[e.RHS].Kind != ast.ExprRange {
				c.diags.Add(e.Span, "cannot move non-@copy value out of slice index")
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
		c.diags.Add(e.Span, "cannot move captured variable %q out of a closure; closures only borrow what they capture", e.Text)
		return
	}
	if sl.element {
		c.diags.Add(e.Span, "cannot move %q out of the container it belongs to; take a copy with clone(), or remove it from the container", e.Text)
		return
	}
	if sl.kept {
		c.diags.Add(e.Span, "cannot move %q out of an owned fn: its next call needs it; make the closure a once fn", e.Text)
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
	if len(c.loopScopes) > 0 && sIdx < c.loopScopes[len(c.loopScopes)-1] {
		c.diags.Add(e.Span, "cannot move variable %q defined outside loop", e.Text)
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
		if sig := c.checked.MethodCalls[eid]; sig != nil && sig.View {
			if sl, path := c.holdPath(eid); sl != nil {
				c.holds = append(c.holds, hold{slot: sl, path: path, owner: eid, view: sig.Name})
			}
		}

	case ast.ExprLambda:
		c.checkLambda(eid, e)
	}
}

// checkLambda analyses a closure expression: every capture must still be alive where the closure is
// created, and the body is checked like a function body whose captured variables are borrowed (it may
// read and assign them but never move them out). The closure's own sink parameters and locals are
// dropped by the closure itself.
func (c *checker) checkLambda(eid ast.ExprID, e ast.Expr) {
	info := c.checked.Lambdas[eid]
	if info == nil {
		return
	}
	if info.Owned {
		c.checkOwnedLambda(eid, e, info)
		return
	}
	for _, cp := range info.Captures {
		if sl, _ := c.lookup(cp.Name); sl != nil && sl.state == stateMoved {
			c.diags.Add(e.Span, "closure captures %q, which has been moved", cp.Name)
		}
	}

	saved := c.body
	c.body = body{fnBase: len(c.scopes), fnWrites: len(c.writes)}
	c.pushScope()
	for _, p := range info.Params {
		c.defineParam(p)
	}
	c.checkLambdaBody(eid, e, info)
	c.popScope()
	c.body = saved

	// The body was checked against the holds above; the rest of the statement sees its writes.
	for _, cp := range info.Captures {
		for _, u := range cp.Uses {
			if sl, _ := c.lookup(cp.Name); sl != nil && u.Written {
				c.writes = append(c.writes, write{slot: sl, path: accessPath{root: cp.Name, fields: u.Fields}, owner: ast.NoExpr})
			}
		}
	}
}

// checkOwnedLambda analyses a closure that owns its captures. Creating it moves the variables listed with `sink`
// and copies the others. Its body sees the captures as variables of its own: a once fn owns them, may move them and
// drops the rest, while an owned fn keeps them for its next call, so it may only read them.
func (c *checker) checkOwnedLambda(eid ast.ExprID, e ast.Expr, info *types.LambdaInfo) {
	saved := c.body
	c.body = body{fnBase: len(c.scopes), fnWrites: len(c.writes)}
	c.pushScope()
	once := info.Type.Once
	for _, oc := range info.List {
		c.define(oc.Name, oc.Type, once, false)
		top := c.scopes[len(c.scopes)-1]
		top.slots[len(top.slots)-1].kept = !once
	}
	for _, p := range info.Params {
		c.defineParam(p)
	}
	c.checkLambdaBody(eid, e, info)
	c.popScope()
	c.body = saved

	for i, oc := range info.List {
		span := e.Span
		if i < len(e.Captures) {
			span = e.Captures[i].Span
		}
		if oc.Sink && !oc.Type.IsCopy && oc.Type.Kind != types.KindStr {
			c.moveIdent(ast.Expr{Kind: ast.ExprIdent, Text: oc.Name, Span: span})
		} else if sl, _ := c.lookup(oc.Name); sl != nil && sl.state == stateMoved {
			c.diags.Add(span, "closure captures %q, which has been moved", oc.Name)
		}
	}
}

// checkLambdaBody checks a closure's body, whose own variables are already defined, and plans the drops at its end.
func (c *checker) checkLambdaBody(eid ast.ExprID, e ast.Expr, info *types.LambdaInfo) {
	if e.IsBlock {
		if !c.checkStmt(e.Body) {
			c.plan.LambdaDrops[eid] = c.collectDropsFrom(c.fnBase)
		}
	} else {
		c.fullExpr(ast.NoStmt, func() {
			if info.Type.FnReturn == types.Void {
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
			// Ptr<T>.write(sink v) moves v into the pointed-to slot; ptr_mut(inout x) writes x; others read.
			if method == "ptr.write" {
				c.checkValueUse(a)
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
		paths = append(paths, extractPath(c.checked, callee.LHS, recvMode))
	} else if ct, ok := c.checked.ClosureCalls[eid]; ok {
		if ct.Kind == types.KindOwnedFn {
			mode := ast.ModeLet
			if ct.Once {
				mode = ast.ModeSink
			}
			paths = append(paths, extractPath(c.checked, e.LHS, mode))
			calleeOp = &operand{expr: e.LHS, move: ct.Once, ref: !ct.Once}
		}
		sig = &types.FnSig{Name: callee.Text, Params: ct.FnParams, Return: ct.FnReturn}
	} else if ft, ok := c.checked.FnPtrCalls[eid]; ok {
		c.checkRead(e.LHS) // the fn value itself must still be alive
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
		mode := ast.ModeLet
		if i+paramOffset < len(sig.Params) {
			mode = sig.Params[i+paramOffset].Mode
		}
		if t := c.checked.ExprTypes[a]; mode == ast.ModeSink && (t != nil && t.IsCopy || c.isTextPlace(a)) {
			mode = ast.ModeLet // a copy is passed, so the argument is only read
		}
		path := extractPath(c.checked, a, mode)
		if i+paramOffset < len(sig.Params) && c.lendsToThread(sig.Params[i+paramOffset].Type, a) {
			path.mode, path.captured, path.thread = ast.ModeInout, true, true
		}
		paths = append(paths, path)
		// A closure argument borrows each variable it captures for the whole call: writing one counts
		// as an inout access, reading one as a let access.
		if lam := c.file.Exprs[a]; lam.Kind == ast.ExprLambda {
			if info := c.checked.Lambdas[a]; info != nil && info.Owned {
				// An owned closure takes what it moves in, so no other argument may refer to it.
				for _, oc := range info.List {
					if oc.Sink && !oc.Type.IsCopy && oc.Type.Kind != types.KindStr {
						paths = append(paths, accessPath{root: oc.Name, mode: ast.ModeSink, span: lam.Span})
					}
				}
			} else if info != nil {
				for _, cp := range info.Captures {
					// One path per way the body touches the variable, so closures that use only a
					// different field than the rest of the call are accepted.
					for _, u := range cp.Uses {
						cm := ast.ModeLet
						lent := info.Type.Sendable && cp.Type.Kind == types.KindClosure // see lendsToThread
						if u.Written || lent {
							cm = ast.ModeInout
						}
						paths = append(paths, accessPath{root: cp.Name, fields: u.Fields, mode: cm, span: lam.Span, captured: true, thread: lent})
					}
				}
			}
		}
	}

	// 1. Check call-site exclusivity before applying moves.
	checkCallExclusivity(c.diags, paths)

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
		recvRef := (sig.Params[0].Mode == ast.ModeInout && !sig.View) || (rt != nil && !rt.IsCopy)
		ops = append(ops, operand{callee.LHS, sig.Params[0].Mode == ast.ModeSink, recvRef})
	}
	for i, a := range e.Args {
		move := i+paramOffset < len(sig.Params) && sig.Params[i+paramOffset].Mode == ast.ModeSink
		t := c.checked.ExprTypes[a]
		inout := i+paramOffset < len(sig.Params) && sig.Params[i+paramOffset].Mode == ast.ModeInout
		ops = append(ops, operand{a, move, inout || t != nil && !t.IsCopy})
	}
	c.checkOperands(ops)
}

// lendsToThread reports whether argument a is a borrow fn that this function was given, passed on to a parameter of type
// param that may run it on another thread. The closure may change what it captured, so only one thread at a time may run
// it: lending it like this counts as an inout access to it, and so does using it inside another @sendable closure. An
// owned fn only reads what it captured, so any number of threads may run that.
func (c *checker) lendsToThread(param *types.Type, a ast.ExprID) bool {
	t := c.checked.ExprTypes[a]
	return param != nil && param.Kind == types.KindClosure && param.Sendable &&
		t != nil && t.Kind == types.KindClosure && c.file.Exprs[a].Kind == ast.ExprIdent && c.checked.FnClosureExprs[a] == nil
}

// checkForEach checks `for x in v`. v is evaluated once, and a temporary lives until the loop is done. v cannot
// be changed or moved inside the loop, and x is borrowed from it.
func (c *checker) checkForEach(sid ast.StmtID, s ast.Stmt) bool {
	c.pushScope()
	defer c.popScope()
	c.holdsScope(func() { c.checkRead(s.Expr) })
	holds := len(c.holds)
	if sl, path := c.holdPath(s.Expr); sl != nil {
		c.holds = append(c.holds, hold{slot: sl, path: path, owner: ast.NoExpr, loop: s.Name})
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
