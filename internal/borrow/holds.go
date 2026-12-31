package borrow

import (
	"strconv"

	"aster-lang/internal/ast"
	"aster-lang/internal/diag"
)

type holdKind uint8

const (
	holdTry holdKind = iota
	holdMatch
	holdLetElse
	holdView
	holdLoop
	holdCallElement // an element of a container passed by pointer earlier in the same call
	holdCallPlace   // a direct variable/field passed by pointer earlier in the same call
)

// A hold records that some code is using a value through a copy of its bits rather than through its
// variable. Moving, assigning or passing the variable as inout meanwhile could free what the copy still points at.
type hold struct {
	kind  holdKind
	slot  *varSlot
	path  accessPath
	owner ast.ExprID // the `?`, view, or call operand expression, or NoExpr
	label string     // match binding, view accessor name, or loop variable name
}

func (h hold) isCallHold() bool {
	return h.kind == holdCallElement || h.kind == holdCallPlace
}

// write is a move, inout access or reborrow of a variable earlier in the statement being checked.
// `?` copies its operand before the statement's calls run, so it conflicts with earlier writes too.
type write struct {
	slot *varSlot
	path accessPath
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
	if sid == ast.NoStmt { // the exit has dropped them
		top := c.scopes[len(c.scopes)-1]
		top.slots = top.slots[:mark]
		return
	}
	if ops := c.takeTemps(mark); len(ops) > 0 {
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
		switch h.kind {
		case holdCallPlace:
			c.diags.Add(span, "cannot %s %q here: it is already in use in the same call", verb, path.root).WithCode(diag.Aliasing).
				Label(h.path.span, "first used here")
		case holdCallElement:
			c.diags.Add(span, "cannot %s %q here: an element of it is already in use in the same call", verb, path.root).WithCode(diag.Aliasing).
				Label(h.path.span, "element borrowed here")
		case holdView:
			c.diags.Add(span, "cannot %s %q in the same statement as %s() on it, which refers to its contents; split the statement in two", verb, path.root, h.label).WithCode(diag.Aliasing).
				Label(h.path.span, "%s() borrows it here", h.label)
		case holdLoop:
			c.diags.Add(span, "cannot %s %q inside a loop over it: %q refers to its elements. Loop over the indexes (for i in 0..n) to change it", verb, path.root, h.label).WithCode(diag.Aliasing).
				Label(h.path.span, "loop borrows %q here", path.root)
		case holdMatch:
			c.diags.Add(span, "cannot %s %q inside this match arm: %q still refers to its contents", verb, path.root, h.label).WithCode(diag.Aliasing).
				Label(h.path.span, "match borrows %q here", path.root)
		case holdLetElse:
			c.diags.Add(span, "cannot %s %q here: %q refers to its contents until the end of this block", verb, path.root, h.label).WithCode(diag.Aliasing).
				Label(h.path.span, "this let borrows %q", path.root)
		default:
			c.diags.Add(span, "cannot %s %q in the same statement as a `?` on it; split the statement in two", verb, path.root).WithCode(diag.Aliasing).
				Label(h.path.span, "`?` borrows %q here", path.root)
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
	slot.settled = false
	c.writes = append(c.writes, write{slot: slot, path: path})
}

// checkTry checks `operand?`. Like naming a variable, it moves the operand when its payload is used as
// a value (`let b = o?`) and only borrows it otherwise (`o?.len()`).
func (c *checker) checkTry(eid ast.ExprID, e ast.Expr, asValue bool) {
	opT := c.checked.ExprTypes[e.LHS]
	slot, path := c.holdPath(e.LHS)
	leave := exit{exitTry, e.Span}
	if opT == nil || opT.IsCopy {
		c.checkRead(e.LHS)
		c.plan.TryDrops[eid] = c.collectDropsFrom(c.fnBase, leave)
		return
	}

	if slot != nil {
		for _, w := range c.writes[c.fnWrites:] {
			if w.slot == slot && pathsOverlap(w.path, path) {
				c.diags.Add(e.Span, "cannot use `?` on %q in the same statement that moves or changes it; split the statement in two", path.root).WithCode(diag.Aliasing).
					Label(w.path.span, "%q modified or moved here", path.root)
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
		c.plan.TryDrops[eid] = c.collectDropsFrom(c.fnBase, leave)
	} else {
		c.checkRead(e.LHS)
		c.plan.TryDrops[eid] = c.tryExitDrops(e, slot, leave)
		if payload != nil && !payload.Linear {
			if sl := c.trySlot(e.LHS); sl != nil {
				sl.settled = true // from here on it is a Some or an Ok
			}
		}
	}
	if slot != nil && payload != nil && !payload.IsCopy {
		c.holds = append(c.holds, hold{kind: holdTry, slot: slot, path: path, owner: eid})
	}
}

// tryExitDrops returns the drops for the early return of a `?` that borrows its operand. On that path a
// Result's error leaves with the return, so a variable operand counts as moved there and only there.
func (c *checker) tryExitDrops(e ast.Expr, slot *varSlot, leave exit) []DropOp {
	opT := c.checked.ExprTypes[e.LHS]
	if !opT.IsResult || opT.ErrType.IsCopy || slot == nil && !opT.ErrType.NeedsDrop() && !opT.ErrType.Linear {
		// What it holds on that path, None or an error to copy or without a drop, need not be used up.
		if sl := c.trySlot(e.LHS); sl != nil {
			defer func(settled bool) { sl.settled = settled }(sl.settled)
			sl.settled = true
		}
		return c.collectDropsFrom(c.fnBase, leave)
	}
	base, sIdx := c.tryBaseSlot(e.LHS)
	if base == nil || !base.owned || sIdx < c.fnBase {
		what := "a value"
		if slot != nil {
			what = strconv.Quote(slot.name)
		}
		c.diags.Add(e.Span, "`?` would move the error out of %s, which is only borrowed here", what).WithCode(diag.MoveOutOfBorrow)
		return nil
	}
	saved := base.moved
	base.moved = true
	ops := c.collectDropsFrom(c.fnBase, leave)
	base.moved = saved
	return ops
}
