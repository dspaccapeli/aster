package borrow

import (
	"strconv"

	"aster-lang/internal/ast"
	"aster-lang/internal/diag"
)

// A hold records that some code is using a value through a copy of its bits rather than through its
// variable. Four constructs do that: a `match` payload binding, for the whole arm; `expr?`, for the rest of
// the statement; a view such as `name.as_str()`, likewise; and an element of a container passed to a call, for the rest of its arguments. Moving, assigning or passing the variable as inout meanwhile could free what
// the copy still points at.
type hold struct {
	slot    *varSlot
	path    accessPath
	owner   ast.ExprID // the `?` expression, or NoExpr for a match binding
	binding string     // the match binding; empty for the others
	view    string     // the accessor that made a view; empty for the others
	element bool       // an operand or element passed by pointer earlier in the same call
	place   bool       // true when element holds a direct variable/field rather than a borrow[i] element
	loop    string     // the variable of a for loop over the container; empty for the others
}

// write is a move, inout access or reborrow of a variable earlier in the statement being checked.
// `?` copies its operand before the statement's calls run, so it conflicts with earlier writes too.
type write struct {
	slot  *varSlot
	path  accessPath
	owner ast.ExprID
}

// holdPath resolves an expression to the variable it reads from; slot is nil if there is none.
func (c *checker) holdPath(eid ast.ExprID) (*varSlot, accessPath) {
	p := extractPath(c.checked, eid, ast.ModeLet)
	if p.root == "" {
		return nil, p
	}
	sl, _ := c.lookup(p.root)
	return sl, p
}

// endFullExpr forgets the `?` holds and writes recorded since mark, once a statement's expression is done.
func (c *checker) endFullExpr(holds, writes int) {
	c.holds = c.holds[:holds]
	c.writes = c.writes[:writes]
}

// holdsScope runs check and forgets the `?` holds and writes it recorded.
func (c *checker) holdsScope(check func()) {
	holds, writes := len(c.holds), len(c.writes)
	check()
	c.endFullExpr(holds, writes)
}

// fullExpr checks one complete expression of a statement, whose temporaries are dropped at its end (for a
// return or a closure's result, by the drops of that exit).
func (c *checker) fullExpr(sid ast.StmtID, check func()) {
	mark := c.tempMark()
	c.holdsScope(check)
	if ops := c.takeTemps(mark); len(ops) > 0 && sid != ast.NoStmt {
		c.plan.TempDrops[sid] = ops
	}
}

// checkHolds reports a write (a move, assignment or inout access) to a variable that is in use.
func (c *checker) checkHolds(slot *varSlot, path accessPath, owner ast.ExprID, verb string, span diag.Span) {
	if slot == nil {
		return
	}
	for _, h := range c.holds {
		if h.slot != slot || (owner != ast.NoExpr && h.owner == owner) || !pathsOverlap(h.path, path) {
			continue
		}
		if h.element && h.place {
			c.diags.Add(span, "cannot %s %q here: it is already in use in the same call", verb, path.root)
		} else if h.element {
			c.diags.Add(span, "cannot %s %q here: an element of it is already in use in the same call", verb, path.root)
		} else if h.view != "" {
			c.diags.Add(span, "cannot %s %q in the same statement as %s() on it, which refers to its contents; split the statement in two", verb, path.root, h.view)
		} else if h.loop != "" {
			c.diags.Add(span, "cannot %s %q inside a loop over it: %q refers to its elements. Loop over the indexes (for i in 0..n) to change it", verb, path.root, h.loop)
		} else if h.binding != "" {
			c.diags.Add(span, "cannot %s %q inside this match arm: %q still refers to its contents", verb, path.root, h.binding)
		} else {
			c.diags.Add(span, "cannot %s %q in the same statement as a `?` on it; split the statement in two", verb, path.root)
		}
		return
	}
}

// noteWrite checks a write against the active holds and remembers it for later `?`s in the statement.
func (c *checker) noteWrite(slot *varSlot, path accessPath, owner ast.ExprID, verb string, span diag.Span) {
	if slot == nil {
		return
	}
	c.checkHolds(slot, path, owner, verb, span)
	c.writes = append(c.writes, write{slot: slot, path: path, owner: owner})
}

// checkTry checks `operand?`. Like naming a variable, it moves the operand when its payload is used as
// a value (`let b = o?`) and only borrows it otherwise (`o?.len()`).
func (c *checker) checkTry(eid ast.ExprID, e ast.Expr, asValue bool) {
	opT := c.checked.ExprTypes[e.LHS]
	slot, path := c.holdPath(e.LHS)
	if opT == nil || opT.IsCopy {
		c.checkRead(e.LHS)
		c.plan.TryDrops[eid] = c.collectDropsFrom(c.fnBase)
		return
	}

	if slot != nil {
		for _, w := range c.writes[c.fnWrites:] {
			if w.slot == slot && pathsOverlap(w.path, path) {
				c.diags.Add(e.Span, "cannot use `?` on %q in the same statement that moves or changes it; split the statement in two", path.root)
				break
			}
		}
	}

	payload := c.checked.ExprTypes[eid]
	if asValue && payload != nil && !payload.IsCopy {
		saved := c.moveOwner
		c.moveOwner = eid
		c.checkValueUse(e.LHS)
		c.moveOwner = saved
		c.plan.TryDrops[eid] = c.collectDropsFrom(c.fnBase)
	} else {
		c.checkRead(e.LHS)
		c.plan.TryDrops[eid] = c.tryExitDrops(e, slot)
	}
	if slot != nil && payload != nil && !payload.IsCopy {
		c.holds = append(c.holds, hold{slot: slot, path: path, owner: eid})
	}
}

// tryExitDrops returns the drops for the early return of a `?` that borrows its operand. On that path a
// Result's error leaves with the return, so a variable operand counts as moved there and only there.
func (c *checker) tryExitDrops(e ast.Expr, slot *varSlot) []DropOp {
	opT := c.checked.ExprTypes[e.LHS]
	if !opT.IsResult || opT.ErrType.IsCopy {
		return c.collectDropsFrom(c.fnBase)
	}
	if slot == nil && !opT.ErrType.NeedsDrop() {
		return c.collectDropsFrom(c.fnBase) // out of a temporary that has nothing to drop
	}
	base, sIdx := c.tryBaseSlot(e.LHS)
	if base == nil || !base.owned || sIdx < c.fnBase {
		what := "a value"
		if slot != nil {
			what = strconv.Quote(slot.name)
		}
		c.diags.Add(e.Span, "`?` would move the error out of %s, which is only borrowed here", what)
		return nil
	}
	saved := base.state
	base.state = stateMoved
	ops := c.collectDropsFrom(c.fnBase)
	base.state = saved
	return ops
}
