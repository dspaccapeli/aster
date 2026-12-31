package borrow

import (
	"slices"
	"strconv"

	"aster-lang/internal/ast"
	"aster-lang/internal/diag"
	"aster-lang/internal/types"
)

// A value that needs dropping but is never stored in a variable still has an owner: the statement it
// appears in. Three kinds exist.
//
//   - A temporary is only read, as in `make().len()` or `match make() { ... }`. It is dropped at the end of
//     its statement, like an unnamed variable declared there. The temporary of a slice literal stands for its elements.
//   - A pending value has been evaluated and is about to move into a call or literal, as `a` is in
//     `S { a: make(), b: other()? }`. It is dropped only if a later `?` returns before that happens.
//   - The environment of a closure lent to a call, if it took something: `each(v, [sink r] |x| ...)`. It is
//     dropped once the call has returned, or by a later `?` among the call's arguments.
//
// All are slots in the innermost scope, so every early exit drops them along with the variables.

// tempName names the hidden variable holding the value of an expression. No identifier starts with a digit.
func tempName(eid ast.ExprID) string { return strconv.Itoa(int(eid)) + "t" }

// MatchValueName names the hidden variable through which an arm of owning match sid that binds no payload owns the
// matched value, to drop it.
func MatchValueName(sid ast.StmtID) string { return strconv.Itoa(int(sid)) + "m" }

// isOwnedRvalue reports whether an expression creates a value that nothing else owns.
func (c *checker) isOwnedRvalue(eid ast.ExprID) bool {
	t, e := c.checked.ExprTypes[eid], c.file.Exprs[eid]
	if t != nil && e.Kind == ast.ExprSliceLit && t.Kind == types.KindSlice { // it owns its elements, unlike any other slice; constants need no drop
		return (t.Elem.NeedsDrop() || t.Elem.Linear) && slices.ContainsFunc(e.Args, func(a ast.ExprID) bool {
			return c.checked.ConstExprs[a] == nil && c.file.Exprs[a].Kind != ast.ExprStrLit
		})
	}
	if t == nil || !t.NeedsDrop() && !t.Linear {
		return false
	}
	switch e.Kind {
	case ast.ExprCall:
		return c.checked.PlaceCall(eid) == nil
	case ast.ExprStructLit, ast.ExprLambda, ast.ExprSliceLit, ast.ExprArrayRepeat:
		return true
	case ast.ExprIndex:
		return c.file.Exprs[e.RHS].Kind == ast.ExprRange
	case ast.ExprField:
		_, isVariant := c.checked.VariantExprs[eid]
		return isVariant
	}
	return false
}

func (c *checker) addTemp(eid ast.ExprID) *varSlot {
	return c.addTempOf(eid, c.checked.ExprTypes[eid])
}

func (c *checker) addTempOf(eid ast.ExprID, t *types.Type) *varSlot {
	name := tempName(eid)
	c.plan.Temps[eid] = name
	sl := c.define(name, t, true, false, c.file.Exprs[eid].Span)
	sl.unnamed = true
	return sl
}

// takeTemps removes the temporaries added to the innermost scope since mark and returns their drops.
// Those of a return are left to its own drops.
func (c *checker) takeTemps(mark int) []DropOp {
	top := c.scopes[len(c.scopes)-1]
	var ops []DropOp
	for i := len(top.slots) - 1; i >= mark; i-- {
		if sl := top.slots[i]; !sl.moved {
			c.checkUsedUp(sl, exit{kind: exitStmt})
			if ownsDrops(sl.typ) { // a linear one may not have
				ops = append(ops, DropOp{Name: sl.dropName(), Type: sl.typ})
			}
		}
	}
	top.slots = top.slots[:mark]
	return ops
}

func (c *checker) tempMark() int { return len(c.scopes[len(c.scopes)-1].slots) }

// operand is one of the expressions a call, literal or assignment evaluates, left to right.
type operand struct {
	expr ast.ExprID
	move bool // the value moves into the result, rather than being read
	ref  bool // it is passed as a pointer, so the place it names must stay put until the call
	// aliased is set for the operands of a call that has been reported for using one place in two ways.
	aliased bool
}

// checkOperands checks ops in order and returns the drops of the closure environments among them, which end with the
// call that they are the operands of.
func (c *checker) checkOperands(ops []operand) (envs []DropOp) {
	canReturn := make([]bool, len(ops)) // whether an operand after i contains a `?`
	for i := len(ops) - 2; i >= 0; i-- {
		canReturn[i] = canReturn[i+1] || c.file.AnyExpr(ops[i+1].expr, func(_ ast.ExprID, e ast.Expr) bool { return e.Kind == ast.ExprTry })
	}
	var pending []*varSlot
	var elements []hold // containers an element of which is being passed
	for i, op := range ops {
		if info := c.checked.Lambdas[op.expr]; info != nil && info.Type.Kind == types.KindFnLent {
			c.checkRead(op.expr)
			if ownsDroppable(info) {
				t := info.Type
				env := c.addTempOf(op.expr, c.checked.InternFn(types.KindFnOwned, t.Calling(), t.FnParams, t.FnReturn))
				pending = append(pending, env)
				envs = append([]DropOp{{Name: env.name, Type: env.typ}}, envs...)
			}
			if !op.aliased && i < len(ops)-1 {
				elements = append(elements, c.holdCaptures(op.expr, info)...)
			}
			continue
		}
		t := c.checked.ExprTypes[op.expr]
		if !op.move || t != nil && t.Kind == types.KindSlice {
			c.checkRead(op.expr)
			if op.ref && !op.aliased && i < len(ops)-1 {
				if sl, path := c.holdPath(op.expr); sl != nil {
					kind := holdCallPlace
					if c.isElementPlace(op.expr) {
						kind = holdCallElement
					}
					c.holds = append(c.holds, hold{kind: kind, slot: sl, path: path, owner: op.expr})
					elements = append(elements, c.holds[len(c.holds)-1])
				}
			}
			continue
		}
		c.checkValueUse(op.expr)
		if !canReturn[i] || t == nil || !t.NeedsDrop() && !t.Linear {
			continue
		}
		if e := c.file.Exprs[op.expr]; e.Kind == ast.ExprIdent && !c.plan.Copies[op.expr] {
			// A moved variable: its own slot says so, so a nameless one stands in for it.
			if sl, _ := c.lookup(e.Text); sl != nil {
				top := c.scopes[len(c.scopes)-1]
				p := &varSlot{typ: t, owned: true, dropAs: sl.name, span: sl.span}
				top.slots = append(top.slots, p)
				pending = append(pending, p)
			}
			continue
		}
		pending = append(pending, c.addTemp(op.expr))
	}
	for _, p := range pending {
		p.moved = true
	}
	if len(elements) > 0 {
		kept := c.holds[:0:0]
		for _, h := range c.holds {
			if !h.isCallHold() || !slices.ContainsFunc(elements, func(e hold) bool { return e.owner == h.owner }) {
				kept = append(kept, h)
			}
		}
		c.holds = kept
	}
	return envs
}

// ownsDroppable reports whether a closure took something that has to be dropped.
func ownsDroppable(info *types.LambdaInfo) bool {
	return slices.ContainsFunc(info.Captures, func(cp *types.Capture) bool { return cp.Sink && cp.Type.NeedsDrop() })
}

// holdCaptures holds the places that a closure borrows while the arguments after it are evaluated: it points at them
// until the call is done.
func (c *checker) holdCaptures(eid ast.ExprID, info *types.LambdaInfo) []hold {
	start := len(c.holds)
	for _, cp := range info.Captures {
		sl, _ := c.lookup(cp.Name)
		if sl == nil || cp.Sink {
			continue
		}
		for _, u := range cp.Uses {
			c.holds = append(c.holds, hold{kind: holdCallPlace, slot: sl, path: accessPath{root: cp.Name, fields: u.Fields}, owner: eid})
		}
	}
	return c.holds[start:]
}

// isElementPlace reports whether an expression names a place that a user type's `borrow` accessor gave, or one inside it.
// Unlike a variable, such a place can go away when its container changes.
func (c *checker) isElementPlace(eid ast.ExprID) bool {
	for {
		e := c.file.Exprs[eid]
		if c.checked.BorrowIndex[eid] != nil || c.checked.PlaceCall(eid) != nil {
			return true
		}
		if e.Kind != ast.ExprField && e.Kind != ast.ExprIndex {
			return false
		}
		eid = e.LHS
	}
}

// checkLazy checks the right side of && or ||, which may not run at all: its temporaries are dropped as soon
// as it has run, and it may not move anything.
func (c *checker) checkLazy(eid ast.ExprID, rhs ast.ExprID) {
	before := c.snapshot()
	mark := c.tempMark()
	c.checkRead(rhs)
	if ops := c.takeTemps(mark); len(ops) > 0 {
		c.plan.LazyDrops[eid] = ops
	}
	after := c.snapshot()
	for _, sl := range c.disagreeing(before, after) {
		c.diags.Add(c.file.Exprs[rhs].Span, "conditional move: variable %q is moved only if the right side of %s runs", sl.name, c.file.Exprs[eid].Op).WithCode(diag.ConditionalMove).
			Label(sl.movedAt, "value moved here")
	}
	c.merge(after, before)
}

// tryBaseSlot returns the variable or temporary that the operand of a `?` is read from, or nil.
func (c *checker) tryBaseSlot(eid ast.ExprID) (*varSlot, int) {
	base := eid
	for c.file.Exprs[base].Kind == ast.ExprTry {
		base = c.file.Exprs[base].LHS
	}
	if e := c.file.Exprs[base]; e.Kind == ast.ExprIdent {
		return c.lookup(e.Text)
	}
	if name, ok := c.plan.Temps[base]; ok {
		return c.lookup(name)
	}
	return nil, -1
}
