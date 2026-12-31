package borrow

import (
	"slices"

	"aster-lang/internal/ast"
	"aster-lang/internal/diag"
	"aster-lang/internal/types"
)

// A linear value (SPEC §4.8) must be used up, so wherever the drop plan would drop one, that is an error. The plan knows
// each such place already: the end of a scope, a statement that leaves it, a `?`, an assignment. A path that ends in a
// panic drops nothing, and so owes nothing.

// exitKind is what makes a variable end.
type exitKind uint8

const (
	exitScope    exitKind = iota // the end of its block, function, closure or match arm
	exitReturn                   // a return
	exitBreak                    // a break
	exitContinue                 // a continue
	exitTry                      // a `?` that returns
	exitStmt                     // for a temporary: the end of its statement
)

type exit struct {
	kind exitKind
	span diag.Span // of what leaves; unused for exitScope and exitStmt
}

// owes reports whether the value of a slot has to be used up. A slice is a view, except for the temporary of a slice
// literal, which stands for its elements.
func (sl *varSlot) owes() bool {
	return sl.owned && !sl.moved && !sl.settled && mustUse(sl.typ)
}

func mustUse(t *types.Type) bool {
	return t != nil && (t.Linear || t.Kind == types.KindSlice && t.Elem.Linear)
}

// checkUsedUp reports sl if it still owes its use where x ends it.
func (c *checker) checkUsedUp(sl *varSlot, x exit) {
	if !sl.owes() || sl.reported {
		return
	}
	t := sl.typ
	if t.Kind == types.KindSlice {
		t = t.Elem
	}
	why, how := types.WhyLinear(t), types.HowToConsume(t, c.checked.PkgPath)
	name := sl.name
	if sl.dropAs != "" {
		name = sl.dropAs
	}
	if sl.unnamed {
		sl.reported = true // whatever leaves, it is this expression or arm that has to change
		what := "this " + sl.typ.String()
		if sl.arm {
			what = "what this arm matches"
		}
		if x.kind == exitTry {
			c.diags.Add(sl.span, "%s is not used up if the `?` after it returns: %s; do that first, or %s", what, why, how).WithCode(diag.NotConsumed).
				Label(x.span, "this can return")
			return
		}
		if sl.arm {
			c.diags.Add(sl.span, "%s would be dropped: %s; bind it and %s", what, why, how).WithCode(diag.NotConsumed)
			return
		}
		c.diags.Add(sl.span, "%s would be dropped at the end of the statement: %s; %s", what, why, how).WithCode(diag.NotConsumed)
		return
	}
	when := ""
	switch x.kind {
	case exitReturn:
		when = "when this returns"
	case exitBreak:
		when = "when this leaves the loop"
	case exitContinue:
		when = "when this goes on with the next round"
	case exitTry:
		when = "if this `?` returns"
	default:
		sl.reported = true
		where := "at the end of its scope"
		if sl.param {
			where = "at the end of the function"
		}
		c.diags.Add(sl.span, "%q is not used up %s: %s; %s", name, where, why, how).WithCode(diag.NotConsumed)
		return
	}
	c.diags.Add(x.span, "%q is not used up %s: %s; before that, %s", name, when, why, how).WithCode(diag.NotConsumed).
		Label(sl.span, "%q is owned from here on", name)
}

// checkReplaced reports an assignment to target, a place of type t that holds a linear value, which it would drop.
func (c *checker) checkReplaced(target ast.ExprID, t *types.Type) {
	c.diags.Add(c.file.Exprs[target].Span, "this assignment would drop the %s that is here: %s; use it up first, or exchange the two with core.swap", t, types.WhyLinear(t)).WithCode(diag.NotConsumed)
}

// trySlot returns the slot of this body that a `?` reads its operand from, if that is all of a variable or a temporary.
// What a `?` finds out about it settles the slot.
func (c *checker) trySlot(operand ast.ExprID) *varSlot {
	if sl, sIdx := c.tryBaseSlot(operand); sl != nil && sl.owned && sIdx >= c.fnBase {
		return sl
	}
	return nil
}

// armSettled reports whether an arm of a match that owns a value of type t, and binds nothing, leaves nothing linear
// behind: none of the variants it can match has a linear payload. earlier are the variants of the arms before it.
func armSettled(t *types.Type, patterns []types.MatchedPattern, earlier map[int]bool) bool {
	if t.Kind != types.KindEnum {
		return !t.Linear
	}
	linear := func(i int) bool { return t.Variants[i].Payload != nil && t.Variants[i].Payload.Linear }
	return !slices.ContainsFunc(patterns, func(m types.MatchedPattern) bool {
		if m.Variant >= 0 {
			return linear(m.Variant)
		}
		for i := range t.Variants {
			if !earlier[i] && linear(i) {
				return true
			}
		}
		return false
	})
}

// checkTakenApart reports a match that owns a value of type t although only the package of t may take it apart, and `_`
// for one, which names nothing of it.
func (c *checker) checkTakenApart(s ast.Stmt, t *types.Type, patterns [][]types.MatchedPattern) {
	if !t.LinearDecl {
		return
	}
	span := c.file.Exprs[s.Expr].Span
	if t.DeclaringPkg() != c.checked.PkgPath {
		c.diags.Add(span, "only package %q can take %s apart, since it is @linear: %s", t.DeclaringPkg(), t, types.HowToConsume(t, c.checked.PkgPath)).WithCode(diag.NotExported)
		return
	}
	for i, arm := range s.Arms {
		if t.Kind == types.KindEnum && !s.LetElse && slices.ContainsFunc(patterns[i], func(m types.MatchedPattern) bool { return m.Variant < 0 }) {
			c.diags.Add(arm.Patterns[0].Span, "`_` would drop the %s without saying what it is: %s; name the variants", t, types.WhyLinear(t)).WithCode(diag.NotConsumed)
		}
	}
}
