package types

import (
	"fmt"
	"strings"

	"aster-lang/internal/ast"
	"aster-lang/internal/diag"
)

// A type is Sendable if its values may be used from another thread (D16, SPEC §6.3). The compiler works it out from the
// type's parts: raw pointers are not, callables only if their type says @sendable, and a struct or enum is if everything
// in it is, or if its package vouches for it with `unsafe impl Sendable`. As a bound it has no witness table: it is a
// flag on the type parameter, so generic code is compiled as if it were not there (D3).

var sendableTrait = &TraitInfo{Name: "Sendable"}

// splitSendable takes Sendable out of a type parameter's bounds.
func splitSendable(bounds []*TraitInfo) (rest []*TraitInfo, sendable bool) {
	for _, b := range bounds {
		if b == sendableTrait {
			sendable = true
		} else {
			rest = append(rest, b)
		}
	}
	return rest, sendable
}

// whyNotSendable is "" if t is Sendable. Otherwise it completes "T is not Sendable: ...".
func whyNotSendable(t *Type) string {
	return notSendable{seen: make(map[*Type]bool)}.why(t, nil)
}

// whyPartsNotSendable is whyNotSendable for what t holds, whether or not its package vouches for t itself. Type
// parameters count as Sendable.
func whyPartsNotSendable(t *Type) string {
	return notSendable{seen: map[*Type]bool{t: true}, params: true}.whyParts(t, nil)
}

type notSendable struct {
	seen   map[*Type]bool
	params bool // take type parameters to be Sendable
}

// why looks at t, reached through the fields and variants in path.
func (n notSendable) why(t *Type, path []string) string {
	if t == nil || t.Kind == KindInvalid || n.seen[t] {
		return ""
	}
	part := fmt.Sprintf("its part %q is ", strings.Join(path, "."))
	if len(path) == 0 {
		part = "it is "
	}
	switch t.Kind {
	case KindPtr:
		if len(path) == 0 {
			return part + "a raw pointer"
		}
		return part + "a " + t.String()
	case KindTypeParam:
		if !t.Sendable && !n.params {
			return fmt.Sprintf("%sthe type parameter %s, which has no Sendable bound", part, t.Name)
		}
	case KindFnLent, KindFnOwned:
		if !t.Sendable {
			return fmt.Sprintf("%sa callable whose type does not say @sendable, %s", part, t)
		}
	case KindSlice, KindArray:
		return n.why(t.Elem, path)
	case KindStruct, KindEnum:
		if t.Imported && t.InstArgs == nil {
			if t.NotSendable != "" && len(path) > 0 {
				return fmt.Sprintf("its part %q is %s, and %s is not: %s", strings.Join(path, "."), t, t, t.NotSendable)
			}
			return t.NotSendable
		}
		n.seen[t] = true // looked at once: either it is fine, or the first reason found is the answer
		if t.Vouched {
			for _, arg := range t.VouchedIf {
				if why := n.why(arg, nil); why != "" {
					return fmt.Sprintf("%s holds %s, and %s is not: %s", t, arg, arg, why)
				}
			}
			return ""
		}
		return n.whyParts(t, path)
	}
	return ""
}

func (n notSendable) whyParts(t *Type, path []string) string {
	path = path[:len(path):len(path)]
	var res string
	t.forEachMember(func(_, name string, _ diag.Span, typ **Type) bool {
		if why := n.why(*typ, append(path, name)); why != "" {
			res = why
			return false
		}
		return true
	})
	return res
}

// requireSendable returns whether t is Sendable, and reports it at span if not. need says what needs it.
func (c *Checker) requireSendable(t *Type, span diag.Span, need string) bool {
	why := whyNotSendable(t)
	if why != "" {
		c.diags.Add(span, "%s: %s is not Sendable: %s", need, t, why).WithCode(diag.NotSendable)
	}
	return why == ""
}

// requireSendableCapture reports cp unless another thread may use what the closure gets of it: all of what it takes, and
// the fields that it uses of what it borrows, as for exclusivity.
func (c *Checker) requireSendableCapture(cp *Capture) {
	uses := cp.Uses
	if cp.Sink {
		uses = []CaptureUse{{}}
	}
	for _, u := range uses {
		part, t := cp.Name, cp.Type
		for _, name := range u.Fields {
			f, _ := t.FieldByName(name)
			if f == nil {
				return // reported where the closure uses it
			}
			if whyNotSendable(t) == "" {
				break // if its package vouches for it, that covers its fields
			}
			part, t = part+"."+name, f.Type
		}
		if !c.requireSendable(t, cp.Span, fmt.Sprintf("this closure may run on another thread, so it cannot capture %q", part)) {
			return
		}
	}
}

// registerVouch records `unsafe impl Sendable for target`: the package's word for what the compiler cannot check.
// With gi it is the impl block of a generic type.
func (c *Checker) registerVouch(d ast.Decl, target *Type, gi *GenericImpl) {
	if target.Kind != KindStruct && target.Kind != KindEnum {
		c.diags.Add(d.Span, "a package can vouch only for its own structs and enums, not for %s", target)
		return
	}
	if c.home == nil {
		reason := ""
		for _, attr := range d.Attrs {
			if attr.Name == "because" {
				reason = strings.TrimSpace(attr.Text)
			}
		}
		switch {
		case !d.Unsafe:
			c.diags.Add(d.Span, "the compiler works out what is Sendable; to vouch for %s where it cannot, write `unsafe impl`", target)
			return
		case reason == "":
			c.diags.Add(d.Span, "`unsafe impl Sendable` needs a reason: write @because(\"why %s is safe to use from several threads\") before it", target)
		}
		c.vouches = append(c.vouches, vouch{target, d.Span})
	}
	if gi != nil {
		gi.Trait = sendableTrait
		for _, p := range gi.Params {
			if len(p.Bounds) > 0 {
				c.diags.Add(d.Span, "an `unsafe impl Sendable` can only ask for Sendable type arguments, not for %s", p.Bounds[0].Name)
				break
			}
		}
		return
	}
	if target.Vouched {
		c.diags.Add(d.Span, "duplicate impl of Sendable for %s", target).WithCode(diag.DuplicateName)
	}
	target.Vouched = true
}

// vouchForInstance applies the vouch gi to inst. Whether the arguments are Sendable is looked at when it matters: a type
// may hold a Vec of itself, and is not known yet here.
func (c *Checker) vouchForInstance(gi *GenericImpl, inst *Type, bindings []*Type) {
	inst.Vouched = true
	for i, p := range gi.Params {
		if p.Sendable {
			inst.VouchedIf = append(inst.VouchedIf, bindings[i])
		}
	}
}

type vouch struct {
	target *Type
	span   diag.Span
}

// checkVouches reports the vouches that say what the compiler can see for itself, so that the others stand out. It runs
// once every type and every vouch is known.
func (c *Checker) checkVouches() {
	for _, v := range c.vouches {
		if whyPartsNotSendable(v.target) == "" {
			c.diags.Add(v.span, "%s is Sendable without this: everything it holds is, so remove the unsafe impl", v.target)
		}
	}
}

// C code may run a callable on a thread of its own, and the compiler cannot see whether it does. So a callable that C
// gets must be @sendable, which makes the function that hands it over say so in its own signature, unless that function
// is marked @same_thread("reason").

// requireSendableForC reports t, which C is given, if it is or holds a callable that is not @sendable. what is how C
// gets it.
func (c *Checker) requireSendableForC(t *Type, span diag.Span, what string) {
	if bad := callableForC(t, make(map[*Type]bool)); bad != nil {
		kind := "must be @sendable"
		if bad.Kind == KindTypeParam {
			kind = "needs a Sendable bound"
		}
		c.diags.Add(span, "%s: C may use it on another thread, so %s %s; if C only uses it on the calling thread, say so with @same_thread(\"reason\") on this function", what, bad, kind).WithCode(diag.NotSendable)
	}
}

// callableForC finds in t, through pointers too, a callable type that is not @sendable, or a type parameter that could be
// one.
func callableForC(t *Type, seen map[*Type]bool) *Type {
	if t == nil || seen[t] {
		return nil
	}
	seen[t] = true
	switch t.Kind {
	case KindFnLent, KindFnOwned, KindTypeParam:
		if !t.Sendable {
			return t
		}
		return nil
	case KindPtr, KindSlice, KindArray:
		return callableForC(t.Elem, seen)
	}
	var bad *Type
	t.forEachMember(func(_, _ string, _ diag.Span, typ **Type) bool {
		if b := callableForC(*typ, seen); b != nil {
			bad = b
			return false
		}
		return true
	})
	return bad
}

// checkAttrs reports attributes and `unsafe impl` where they mean nothing. The other attributes of functions are checked
// with their signatures.
func (c *Checker) checkAttrs(d ast.Decl) {
	vouches := d.Kind == ast.DeclImpl && d.TraitName == sendableTrait.Name
	if d.Kind == ast.DeclImpl && d.Unsafe && !vouches {
		c.diags.Add(d.Span, "only `unsafe impl Sendable` makes a promise that the compiler cannot check; write this impl without `unsafe`")
	}
	for _, attr := range d.Attrs {
		switch {
		case attr.Name == "because" && !vouches:
			c.diags.Add(attr.Span, "@because gives the reason for an `unsafe impl Sendable`, and goes before it")
		case attr.Name == "same_thread" && d.Kind != ast.DeclFn && d.Kind != ast.DeclExternFn:
			c.diags.Add(attr.Span, "@same_thread goes on a function that gives something to C")
		case attr.Name != "because" && attr.Name != "same_thread" && d.Kind == ast.DeclImpl:
			c.diags.Add(attr.Span, "unsupported attribute @%s on an impl", attr.Name)
		case d.Kind == ast.DeclTrait, attr.Name != "copy" && attr.Name != "linear" && (d.Kind == ast.DeclStruct || d.Kind == ast.DeclEnum):
			c.diags.Add(attr.Span, "unsupported attribute @%s on %q", attr.Name, d.Name)
		}
	}
	for _, mid := range d.Methods {
		if d.Kind == ast.DeclImpl {
			c.sameThread(c.file.Decls[mid])
		}
	}
}

// sameThread reports whether a function is marked @same_thread, checking the attribute.
func (c *Checker) sameThread(d ast.Decl) bool {
	for _, attr := range d.Attrs {
		if attr.Name == "same_thread" {
			if strings.TrimSpace(attr.Text) == "" {
				c.diags.Add(attr.Span, "@same_thread needs a reason: write @same_thread(\"why C keeps to the calling thread\")")
			}
			return true
		}
	}
	return false
}

// weakened is want if got is a callable that can be used wherever want is expected (see weakensTo) and has its parameters
// and result, and got otherwise. Both are the same in C.
func (c *Checker) weakened(got, want *Type) *Type {
	if got == nil || want == nil || !got.weakensTo(want) {
		return got
	}
	if c.checked.InternFn(got.Kind, want.Calling(), got.FnParams, got.FnReturn) == want {
		return want
	}
	return got
}

// weakensTo reports whether a callable like t can be kept as one like want, whatever their parameters: an @sendable one
// as one that is not, one that need not be called as an @linear one, and an owned one as one whose holder may call it less freely, from fn to inout fn to sink fn. One
// that is lent as an inout fn goes through lend.
func (t *Type) weakensTo(want *Type) bool {
	if !t.isCallable() || t.Kind != want.Kind || want.Sendable && !t.Sendable || t.Linear && !want.Linear {
		return false
	}
	return t.Invoke == want.Invoke ||
		t.Kind == KindFnOwned && (want.Invoke == ast.ModeSink || t.Invoke == ast.ModeLet && want.Invoke == ast.ModeInout)
}
