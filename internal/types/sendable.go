package types

import (
	"fmt"
	"strings"

	"aster-lang/internal/ast"
	"aster-lang/internal/diag"
)

// A type is Sendable if its values may be used from another thread (D16, SPEC §6.3). The compiler works it out from the
// type's parts: raw pointers are not, closures only if their type says @sendable, and a struct or enum is if everything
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
	case KindPtr, KindRawPtr:
		if len(path) == 0 {
			return part + "a raw pointer"
		}
		return part + "a " + t.String()
	case KindTypeParam:
		if !t.Sendable && !n.params {
			return fmt.Sprintf("%sthe type parameter %s, which has no Sendable bound", part, t.Name)
		}
	case KindClosure, KindOwnedFn:
		if !t.Sendable {
			return fmt.Sprintf("%sa closure whose type does not say @sendable, %s", part, t)
		}
	case KindSlice:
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
	for _, f := range t.Fields {
		if why := n.why(f.Type, append(path, f.Name)); why != "" {
			return why
		}
	}
	for _, v := range t.Variants {
		if why := n.why(v.Payload, append(path, v.Name)); why != "" {
			return why
		}
	}
	return ""
}

// requireSendable reports t at span unless it is Sendable. need says what needs it.
func (c *Checker) requireSendable(t *Type, span diag.Span, need string) {
	if why := whyNotSendable(t); why != "" {
		c.diags.Add(span, "%s: %s is not Sendable: %s", need, t, why)
	}
}

// checkCapturesSendable reports what an @sendable closure captures that may not be used from another thread.
func (c *Checker) checkCapturesSendable(info *LambdaInfo, span diag.Span) {
	report := func(name string, t *Type) bool {
		c.requireSendable(t, span, fmt.Sprintf("this closure may run on another thread, so it cannot use %q", name))
		return whyNotSendable(t) != ""
	}
	if info.Owned {
		for _, oc := range info.List { // used in the body or not: the closure drops it, wherever it ends up
			report(oc.Name, oc.Type)
		}
		return
	}
	// A borrow fn is judged by the fields it uses, as exclusivity is.
	for _, cp := range info.Captures {
		for _, u := range cp.Uses {
			t := cp.Type
			for _, name := range u.Fields {
				f, _ := t.FieldByName(name)
				if f == nil {
					break // a method
				}
				t = f.Type
			}
			if report(cp.Name, t) {
				break
			}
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
		c.diags.Add(d.Span, "duplicate impl of Sendable for %s", target)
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

// C code may run a closure on a thread of its own, and the compiler cannot see whether it does. So a closure that C
// gets must be @sendable, which makes the function that hands it over say so in its own signature, unless that function
// is marked @same_thread("reason").

// requireSendableForC reports t, which C is given, if it is or holds a closure that is not @sendable. what is how C
// gets it.
func (c *Checker) requireSendableForC(t *Type, span diag.Span, what string) {
	if bad := closureForC(t, make(map[*Type]bool)); bad != nil {
		kind := "must be @sendable"
		if bad.Kind == KindTypeParam {
			kind = "needs a Sendable bound"
		}
		c.diags.Add(span, "%s: C may use it on another thread, so %s %s; if C only uses it on the calling thread, say so with @same_thread(\"reason\") on this function", what, bad, kind)
	}
}

// closureForC finds in t, through pointers too, a closure type that is not @sendable, or a type parameter that could be
// one.
func closureForC(t *Type, seen map[*Type]bool) *Type {
	if t == nil || seen[t] {
		return nil
	}
	seen[t] = true
	switch t.Kind {
	case KindClosure, KindOwnedFn, KindTypeParam:
		if !t.Sendable {
			return t
		}
		return nil
	case KindPtr, KindSlice:
		return closureForC(t.Elem, seen)
	}
	for _, f := range t.Fields {
		if bad := closureForC(f.Type, seen); bad != nil {
			return bad
		}
	}
	for _, v := range t.Variants {
		if bad := closureForC(v.Payload, seen); bad != nil {
			return bad
		}
	}
	return nil
}

// checkThreadAttrs reports @because, @same_thread and `unsafe impl` where they mean nothing.
func (c *Checker) checkThreadAttrs(d ast.Decl) {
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

func (t *Type) isClosure() bool { return t.Kind == KindClosure || t.Kind == KindOwnedFn }

// asPlainClosure is want if got is the @sendable kind of the closure type want, which can be used wherever want is
// expected, and got otherwise. Both are the same in C.
func (c *Checker) asPlainClosure(got, want *Type) *Type {
	if got == nil || want == nil || !got.isClosure() || !got.Sendable || want.Sendable || got.Kind != want.Kind {
		return got
	}
	if c.checked.internClosureKind(got.FnParams, got.FnReturn, got.Kind, got.Once, false) == want {
		return want
	}
	return got
}
