package borrow

import (
	"slices"

	"aster-lang/internal/ast"
	"aster-lang/internal/diag"
	"aster-lang/internal/lexer"
	"aster-lang/internal/types"
)

type varState struct {
	moved   bool
	movedAt diag.Span
	settled bool // it holds nothing linear anymore, though its type can: a `?` has seen which variant it is
}

type varSlot struct {
	varState
	name    string
	typ     *types.Type
	owned   bool   // true for locals & sink params; false for plain (read-only) and inout params
	isInout bool   // true for inout params (must drop old value on reassignment)
	dropAs  string // a pending move of the variable with this name (see temps.go); name is empty
	element bool   // a for loop's variable, borrowed from the container
	payload bool   // a payload bound by a match that borrows the matched value
	letElse bool   // a payload bound by a let ... else, not by a match that is written as one
	inSelf  bool   // a payload that is part of self, and is where self is rather than a copy
	kept    bool   // what an fn or inout fn took, and keeps for its next call

	// For messages about linear values (see linear.go).
	span     diag.Span // where the value comes from
	unnamed  bool      // a temporary, or what an arm matches without binding it
	arm      bool      // the latter
	param    bool
	mutable  bool // declared with var
	reported bool // not to be reported again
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
	loops []loopFlow
	// fnBase is the index of the first scope of the function or closure body being checked. Returns
	// and `?` drop only the variables at or above it, so a closure never drops what it captured.
	fnBase   int
	inView   bool // the body of a `borrow name(self)` accessor
	fnWrites int  // index of the first write made by the body
}

type loopFlow struct {
	minScope int                     // len(scopes) on entry
	exits    []map[*varSlot]varState // condition false or break
	back     []map[*varSlot]varState // continue or end of body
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
	for _, did := range checked.LocalFns {
		c.checkFn(did, checked.File.Decls[did])
	}
	return c.plan
}

func (c *checker) pushScope() {
	c.scopes = append(c.scopes, &scope{})
}

func (c *checker) popScope() {
	c.scopes = c.scopes[:len(c.scopes)-1]
}

func (c *checker) define(name string, typ *types.Type, owned bool, isInout bool, span diag.Span) *varSlot {
	top := c.scopes[len(c.scopes)-1]
	sl := &varSlot{
		name:    name,
		typ:     typ,
		owned:   owned,
		isInout: isInout,
		span:    span,
	}
	top.slots = append(top.slots, sl)
	return sl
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
			m[sl] = sl.varState
		}
	}
	return m
}

func (c *checker) restore(snap map[*varSlot]varState) {
	for sl, st := range snap {
		sl.varState = st
	}
}

// merge goes on with the state of first after paths that agree on what is moved. A variable is settled if it is on all.
func (c *checker) merge(first map[*varSlot]varState, others ...map[*varSlot]varState) {
	c.restore(first)
	for _, other := range others {
		for sl, st := range other {
			sl.settled = sl.settled && st.settled
		}
	}
}

type moveConflict struct {
	slot           *varSlot
	name           string
	movedAt        diag.Span
	initiallyMoved bool
}

// Compare liveness in declaration order. Different paths may move the same value at different sites.
func (c *checker) disagreeing(first map[*varSlot]varState, others ...map[*varSlot]varState) []moveConflict {
	var conflicts []moveConflict
	for _, sc := range c.scopes {
		for _, sl := range sc.slots {
			st, ok := first[sl]
			if !ok {
				continue
			}
			for _, snap := range others {
				other := snap[sl]
				if st.moved == other.moved {
					continue
				}
				movedAt := st.movedAt
				if other.moved {
					movedAt = other.movedAt
				}
				sl.reported = true // it is used up on one path at least, so this is what is wrong with it
				conflicts = append(conflicts, moveConflict{sl, sl.name, movedAt, st.moved})
				break
			}
		}
	}
	return conflicts
}

// ownsDrops reports whether a variable of type t that owns its value has something to drop. A slice is a view, and the only
// one that owns its elements is the temporary of a slice literal (see temps.go).
func ownsDrops(t *types.Type) bool {
	return t.NeedsDrop() || t.Kind == types.KindSlice && t.Elem.NeedsDrop()
}

// collectDropsFrom gives what is dropped where x leaves the scopes from minScope on, innermost first. It reports what must
// be used up and is not.
func (c *checker) collectDropsFrom(minScope int, x exit) []DropOp {
	var ops []DropOp
	for sIdx := len(c.scopes) - 1; sIdx >= minScope; sIdx-- {
		sc := c.scopes[sIdx]
		for i := len(sc.slots) - 1; i >= 0; i-- {
			sl := sc.slots[i]
			c.checkUsedUp(sl, x)
			if sl.owned && !sl.moved && ownsDrops(sl.typ) {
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
		c.plan.FnParamDrops[did] = c.collectDropsFrom(0, exit{})
	}
	c.popScope()
}

// checkStmt returns true if the statement cannot fall through.
func (c *checker) checkStmt(sid ast.StmtID) bool {
	if sid == ast.NoStmt {
		return false
	}
	s := c.file.Stmts[sid]
	switch s.Kind {
	case ast.StmtBlock:
		c.pushScope()
		defer c.popScope()
		for i, child := range s.Stmts {
			if c.checkStmt(child) {
				if i+1 < len(s.Stmts) {
					c.plan.BlockLength[sid] = i + 1
				}
				return true
			}
		}
		c.plan.BlockExits[sid] = c.collectDropsFrom(len(c.scopes)-1, exit{})
		return false

	case ast.StmtLet, ast.StmtVar:
		c.fullExpr(sid, func() { c.checkValueUse(s.Expr) })
		t := c.checked.StmtTypes[sid]
		if s.Name == "_" { // dropped on the spot, see codegen
			if mustUse(t) {
				c.diags.Add(s.Span, "`_ =` would drop the %s: %s; %s", t, types.WhyLinear(t), types.HowToConsume(t, c.checked.PkgPath)).WithCode(diag.NotConsumed)
			}
			return false
		}
		c.define(s.Name, t, true, false, s.Span).mutable = s.Kind == ast.StmtVar
		return false

	case ast.StmtUnpack:
		c.fullExpr(sid, func() { c.checkValueUse(s.Expr) })
		for i, part := range s.Unpack.Parts {
			if part.Name != "_" { // else dropped on the spot
				c.define(part.Name, c.checked.UnpackTypes[sid][i], true, false, part.Span)
			}
		}
		return false

	case ast.StmtConst, ast.StmtDecl:
		return false

	case ast.StmtAssign:
		c.fullExpr(sid, func() { c.checkAssign(sid, s) })
		return false

	case ast.StmtReturn:
		if s.Expr != ast.NoExpr {
			c.fullExpr(ast.NoStmt, func() {
				defer func() { c.plan.EarlyExits[sid] = c.collectDropsFrom(c.fnBase, exit{exitReturn, s.Span}) }()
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
			c.plan.EarlyExits[sid] = c.collectDropsFrom(c.fnBase, exit{exitReturn, s.Span})
		}
		return true

	case ast.StmtBreak, ast.StmtContinue:
		if len(c.loops) > 0 {
			loop := &c.loops[len(c.loops)-1]
			kind := exitBreak
			if s.Kind == ast.StmtContinue {
				kind = exitContinue
				loop.back = append(loop.back, c.snapshot())
			} else {
				loop.exits = append(loop.exits, c.snapshot())
			}
			c.plan.EarlyExits[sid] = c.collectDropsFrom(loop.minScope, exit{kind, s.Span})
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
				c.diags.Add(s.Span, "conditional move: variable %q is moved in only one branch of if/else", sl.name).WithCode(diag.ConditionalMove).
					Label(sl.movedAt, "value moved here")
			}
			c.merge(thenSnap, elseSnap)
			return false
		}

	case ast.StmtWhile:
		before := c.enterLoop()
		c.fullExpr(sid, func() { c.checkRead(s.Expr) })
		cond := c.file.Exprs[s.Expr]
		if cond.Kind != ast.ExprBoolLit || !cond.BoolVal {
			loop := &c.loops[len(c.loops)-1]
			loop.exits = append(loop.exits, c.snapshot())
		}
		c.checkLoopBody(s, before)
		return c.checked.Diverges(sid)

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
		c.define(s.Name, c.checked.StmtTypes[sid], true, false, s.Span)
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
			c.checkTakenApart(s, scrutT, c.checked.ArmPatterns[sid])
		}
		patterns := c.checked.ArmPatterns[sid]
		earlier := make(map[int]bool) // the variants of the arms so far
		before := c.snapshot()
		var firstLiveSnap map[*varSlot]varState
		var liveSnaps []map[*varSlot]varState
		allTerm := len(s.Arms) > 0

		for i, arm := range s.Arms {
			c.restore(before)
			c.pushScope()
			holds := len(c.holds)
			binding := arm.Binding()
			if binding != "" {
				v := scrutT.Variants[patterns[i][0].Variant]
				// The binding owns the payload in an owning match, and otherwise borrows it from the scrutinee.
				sl := c.define(binding, v.Payload, owning, false, arm.Patterns[0].Span)
				sl.payload = !owning
				sl.letElse = s.LetElse
				sl.inSelf = !owning && !v.Payload.IsCopy && c.checked.FrozenScrutinee[sid] && c.isInSelf(s.Expr)
				if scrutSlot != nil && !v.Payload.IsCopy {
					kind := holdMatch
					if s.LetElse {
						kind = holdLetElse
					}
					c.holds = append(c.holds, hold{kind: kind, slot: scrutSlot, path: scrutPath, owner: ast.NoExpr, label: binding})
				}
			}
			if owning && binding == "" && !UnitArm(scrutT, patterns[i]) {
				sl := c.define(MatchValueName(sid), scrutT, true, false, arm.Patterns[0].Span)
				sl.unnamed, sl.arm = true, true
				// Of a type that is linear itself, checkTakenApart has seen to it.
				sl.settled = armSettled(scrutT, patterns[i], earlier)
			}
			for _, m := range patterns[i] {
				earlier[m.Variant] = true
			}
			armTerm := c.checkStmt(arm.Body)
			if s.LetElse && i == 1 {
				armTerm = true // the type checker has made sure, also where the block ends in a panic or an endless loop
			}
			if owning && !armTerm {
				c.plan.ArmDrops[sid][i] = c.collectDropsFrom(len(c.scopes)-1, exit{})
			}
			c.holds = c.holds[:holds]
			c.popScope()
			if !armTerm {
				allTerm = false
				cur := c.snapshot()
				liveSnaps = append(liveSnaps, cur)
				if firstLiveSnap == nil {
					firstLiveSnap = cur
				} else {
					for _, sl := range c.disagreeing(firstLiveSnap, cur) {
						c.diags.Add(arm.Span, "conditional move: variable %q is moved inconsistently across match arms", sl.name).WithCode(diag.ConditionalMove).
							Label(sl.movedAt, "value moved here")
					}
				}
			}
		}
		if firstLiveSnap != nil {
			c.merge(firstLiveSnap, liveSnaps...)
		}
		if !allTerm {
			c.plan.TempDrops[sid] = c.takeTemps(0)
		}
		return allTerm

	case ast.StmtExpr:
		c.fullExpr(sid, func() { c.checkRead(s.Expr) })
		return c.checked.Diverges(sid)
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
		if t := c.checked.ExprTypes[s.Target]; s.Op == lexer.Assign && mustUse(t) {
			c.checkReplaced(s.Target, t)
		}
		return
	}
	if sl, _ := c.lookup(tgt.Text); sl != nil {
		if (sl.owned || sl.isInout) && !sl.moved && !sl.settled && mustUse(sl.typ) {
			c.checkReplaced(s.Target, sl.typ)
		}
		if (sl.owned || sl.isInout) && !sl.moved && sl.typ.NeedsDrop() {
			c.plan.AssignDrops[sid] = true
		}
		sl.varState = varState{}
	}
}

// enterLoop starts tracking a loop and returns the variable states on entry.
func (c *checker) enterLoop() map[*varSlot]varState {
	c.loops = append(c.loops, loopFlow{minScope: len(c.scopes)})
	for _, sc := range c.scopes {
		for _, sl := range sc.slots {
			sl.settled = sl.settled && !sl.mutable // the next round can find something else in it
		}
	}
	return c.snapshot()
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
	loop := c.loops[len(c.loops)-1]
	if !terminated {
		loop.back = append(loop.back, c.snapshot())
	}
	paths := append(loop.exits, loop.back...)
	for _, sl := range c.disagreeing(before, paths...) {
		if !sl.initiallyMoved {
			c.diags.Add(sl.movedAt, "cannot move variable %q defined outside loop, unless this path returns: the loop, or the code after it, may still use it", sl.name).WithCode(diag.ConditionalMove)
			continue
		}
		c.diags.Add(s.Span, "conditional move: variable %q does not have the same ownership state on every path through this loop; re-initialize it before the loop or declare it inside the loop", sl.name).WithCode(diag.ConditionalMove).
			Label(sl.movedAt, "value moved here")
	}
	c.restore(before)
	if s.Kind == ast.StmtWhile && len(loop.exits) > 0 {
		// A path back to the condition must pass through it again before leaving.
		for sl := range before {
			sl.settled = !slices.ContainsFunc(loop.exits, func(state map[*varSlot]varState) bool {
				return !state[sl].settled
			})
		}
	}
	c.loops = c.loops[:len(c.loops)-1]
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
	c.define(s.Name, c.checked.StmtTypes[sid], false, false, s.Span).element = true
	c.checkLoopBody(s, before)
	c.popScope()
	c.holds = c.holds[:holds]
	c.plan.TempDrops[sid] = c.takeTemps(0)
	return false
}

func (c *checker) defineParam(p types.ParamInfo) {
	// A slice is a view, which the caller owns the elements of even if the parameter is a sink one.
	c.define(p.Name, p.Type, p.Mode == ast.ModeSink && p.Type.Kind != types.KindSlice, p.Mode == ast.ModeInout, p.Span).param = true
}
