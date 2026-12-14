package types

import (
	"strings"

	"aster-lang/internal/diag"
)

// maxInstanceName bounds the spelled-out name of a generic instance. A generic struct that mentions a larger
// instance of itself, such as `struct G<T> { p: Ptr<G<Option<T>>> }`, would otherwise be instantiated forever.
const maxInstanceName = 1000

// checkLayouts reports every type that contains itself by value, which would make it infinitely large. The
// offending member's type becomes Invalid, so that later passes can walk types without looping.
func (c *Checker) checkLayouts() {
	c.fieldsReady = true
	for _, t := range c.checked.TypeOrder {
		c.checkLayout(t)
	}
}

// layoutStep is one member on the path from a type to a type stored inside it.
type layoutStep struct {
	owner  *Type
	member string
	span   diag.Span
	typ    **Type // the member's type, to be cleared if it closes a cycle
}

func (c *Checker) checkLayout(t *Type) {
	c.walkLayout(t, nil)
}

func (c *Checker) walkLayout(t *Type, path []layoutStep) {
	if t == nil || (t.Kind != KindStruct && t.Kind != KindEnum) || c.layoutDone[t] {
		return
	}
	for i := range path {
		if path[i].owner == t {
			c.reportCycle(path[i:])
			return
		}
	}
	step := func(member string, span diag.Span, typ **Type) {
		c.walkLayout(*typ, append(path[:len(path):len(path)], layoutStep{t, member, span, typ}))
	}
	for i := range t.Fields {
		f := &t.Fields[i]
		step(f.Name, f.Span, &f.Type)
	}
	for i := range t.Variants {
		v := &t.Variants[i]
		step(v.Name, v.Span, &v.Payload)
	}
	c.layoutDone[t] = true
}

func (c *Checker) reportCycle(cycle []layoutStep) {
	// Option and Result have no declaration to point at. A cycle always goes through a declared type,
	// because a built-in one is named after its contents.
	first := 0
	for cycle[first].owner.IsOption || cycle[first].owner.IsResult {
		first++
	}
	var steps []string
	for i := range cycle {
		s := cycle[(first+i)%len(cycle)]
		if !s.owner.IsOption && !s.owner.IsResult {
			steps = append(steps, s.owner.String()+"."+s.member)
		}
	}
	s := cycle[first]
	c.diags.Add(s.span, "type %s contains itself (through %s), so it would be infinitely large; keep it behind a Ptr", s.owner, strings.Join(steps, " and "))
	*s.typ = Invalid
}
