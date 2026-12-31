package types

import "aster-lang/internal/diag"

// walkType calls visit on t and every type nested inside it.
func walkType(t *Type, visit func(*Type)) {
	if t == nil {
		return
	}
	visit(t)
	switch t.Kind {
	case KindSlice, KindPtr, KindArray:
		walkType(t.Elem, visit)
	case KindEnum, KindStruct:
		for _, a := range t.InstArgs {
			walkType(a, visit)
		}
	case KindFnLent, KindFnOwned, KindCFn:
		for _, p := range t.FnParams {
			walkType(p.Type, visit)
		}
		walkType(t.FnReturn, visit)
	}
}

// anyType reports whether pred holds for t or any type nested inside it.
func anyType(t *Type, pred func(*Type) bool) bool {
	if t == nil {
		return false
	}
	if pred(t) {
		return true
	}
	switch t.Kind {
	case KindSlice, KindPtr, KindArray:
		return anyType(t.Elem, pred)
	case KindEnum, KindStruct:
		for _, a := range t.InstArgs {
			if anyType(a, pred) {
				return true
			}
		}
	case KindFnLent, KindFnOwned, KindCFn:
		for _, p := range t.FnParams {
			if anyType(p.Type, pred) {
				return true
			}
		}
		return anyType(t.FnReturn, pred)
	}
	return false
}

// EachPart calls visit with the type of each thing that a value of type t holds in place: fields, payloads and elements.
func (t *Type) EachPart(visit func(*Type)) {
	if t.Kind == KindArray || t.Kind == KindSlice {
		visit(t.Elem)
	}
	t.forEachMember(func(_, _ string, _ diag.Span, typ **Type) bool {
		visit(*typ)
		return true
	})
}

// Reaches reports whether pred holds for t or for the type of anything that a value of type t leads to: its parts, what
// pointers point to, and type arguments, since a Vec<T> has its elements behind a pointer.
func (t *Type) Reaches(pred func(*Type) bool) bool {
	seen := make(map[*Type]bool)
	found := false
	var visit func(*Type)
	visit = func(root *Type) {
		walkType(root, func(x *Type) {
			if found || seen[x] {
				return
			}
			seen[x] = true
			if found = pred(x); !found {
				x.EachPart(visit)
			}
		})
	}
	visit(t)
	return found
}

// forEachMember calls fn for every struct field and every non-nil enum variant payload of t,
// stopping early if fn returns false.
func (t *Type) forEachMember(fn func(what, name string, span diag.Span, typ **Type) bool) {
	for i := range t.Fields {
		f := &t.Fields[i]
		if !fn("field", f.Name, f.Span, &f.Type) {
			return
		}
	}
	for i := range t.Variants {
		v := &t.Variants[i]
		if v.Payload == nil {
			continue
		}
		if !fn("variant", v.Name, v.Span, &v.Payload) {
			return
		}
	}
}
