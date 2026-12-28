package codegen

import (
	"fmt"
	"slices"
	"strings"

	"aster-lang/internal/pkg"
	"aster-lang/internal/types"
)

// A dev build calls the one compiled body of each generic function (D3). A release build also makes a version of it for
// each type that it is used with, which knows the type's size, how to drop it and its traits' methods, so that the C
// compiler can turn it into the code of a function written for that type. For a generic function f, its package has:
//
//	ASTER_BODY void f_body(const AsterFn* _fn, AsterFn _f0, <parameters>) { ... }   what f does; it is inlined
//	void f(<parameters>) { f_body(f_fns, (AsterFn)g, <arguments>); }                the shared version, as in a dev build
//
// _f0 and so on are the generic functions that the body calls: here the shared version of g, the only one. A package that
// calls f<i64> adds
//
//	static void f__i64(<parameters>) { f_body(f__i64_fns, (AsterFn)g__i64, &<i64's descriptor>, ..., <arguments>); }
//
// with the versions for the types that f calls them with when T is i64: itself, for an f that calls itself. So there is
// one version per type in each package, as many as it needs, and a version never calls a shared function that it could
// have a version of. The parameters are those of the shared version, and the descriptors passed for them are not looked
// at, so either can be called.
//
// The functions are in the table _fn too, for the closures in the body, which keep it in their environments. The body
// itself does not use it, since gcc inlines what it is given as an argument but not what it finds in a table.
//
// To make a version, a package needs to know what f calls and with which types, and its interface lists that
// (pkg.GenericIface). The shared version is called where there is no answer: a type or a trait that is private to f's
// package, and a function that calls itself with an ever larger type (maxGrowth).

// genericFn is a generic function whose body is emitted here.
type genericFn struct {
	sym  string
	sig  *types.FnSig
	uses []genericUse
	at   map[string]int
}

// genericUse is a call of a generic function that a version of the calling one makes to a version of its own: with types that
// mention the calling one's type parameters, or any that every package can name (see passed).
type genericUse struct {
	sym  string
	pkg  string // the package that declares it
	args []*types.Type
}

// version is a version of a generic function for concrete types that is yet to be emitted.
type version struct {
	name, sym string
	targs     []*types.Type
	size      int // of the types, spelled out
	hidden    []string
	from      *version // the version that calls it, or nil if code that is not generic does
}

// maxGrowth is how often a function may be reached again from a version of itself with larger types, and still get a
// version. One that calls itself with an ever larger type would need no end of them.
const maxGrowth = 3

// genericFn is what a call of g with targs for its type parameters calls.
func (e *Emitter) genericFn(g *types.FnSig, targs []*types.Type) string {
	sym := e.fnCSymbol(g)
	if !e.perType || g.LocalID > 0 || (g.OwnerType != nil && g.OwnerType.OriginLocalID > 0) {
		return sym
	}
	key := sym
	generic := false
	for _, t := range targs {
		generic = generic || types.ContainsTypeParam(t)
		key += " " + t.String()
	}
	if !generic && !e.passed(g, targs) {
		return e.concreteFn(g, targs)
	}
	if e.gen == nil || slices.ContainsFunc(targs, types.HasLocalType) || e.hidesAny(targs) {
		return sym
	}
	k, ok := e.gen.at[key]
	if !ok {
		k = len(e.gen.uses)
		e.gen.at[key] = k
		e.gen.uses = append(e.gen.uses, genericUse{sym, g.PkgPath, targs})
	}
	if e.inClosure {
		return fmt.Sprintf("((__typeof__(&%s))_fn[%d])", sym, k)
	}
	return fmt.Sprintf("((__typeof__(&%s))_f%d)", sym, k)
}

// concreteFn is what a call of g with targs, which mention no type parameter, calls: this package's version, if it has one.
func (e *Emitter) concreteFn(g *types.FnSig, targs []*types.Type) string {
	sym := e.fnCSymbol(g)
	if !e.perType {
		return sym
	}
	return e.version(sym, targs, nil)
}

// passed reports whether the body being emitted is given what it calls for g with targs, although targs mention no type
// parameter, such as a method of a Map<K, V>'s Vec<u64>. A version made in another package then calls one made there as
// well, which the C compiler can inline, rather than one of this package. That takes types that the other package can
// name. A g of this package may use others in turn, such as a private Slot<u64> for a Queue<u64>, so only this package is
// sure to have versions of all that it calls.
func (e *Emitter) passed(g *types.FnSig, targs []*types.Type) bool {
	return e.gen != nil && g.PkgPath != e.pkgName && !e.hidesAny(targs) &&
		!slices.ContainsFunc(targs, func(t *types.Type) bool { return !nameable(t) })
}

// hidesAny reports whether one of ts mentions a type that has the name of a type parameter of the function being emitted,
// which hides it there. Uses are told apart, and listed in the interface, by the names of their types, so such a one
// would be taken for the type parameter.
func (e *Emitter) hidesAny(ts []*types.Type) bool {
	var hidden func(t *types.Type) bool
	hidden = func(t *types.Type) bool {
		if t == nil || t.Kind == types.KindTypeParam {
			return false
		}
		return slices.ContainsFunc(e.gen.sig.TypeParams, func(tp *types.Type) bool { return tp.Name == t.String() }) ||
			hidden(t.Elem) || slices.ContainsFunc(t.InstArgs, hidden) || hidden(t.FnReturn) ||
			slices.ContainsFunc(t.FnParams, func(p types.ParamInfo) bool { return hidden(p.Type) })
	}
	return slices.ContainsFunc(ts, hidden)
}

// nameable reports whether every package can name t.
func nameable(t *types.Type) bool {
	switch t.Kind {
	case types.KindSlice, types.KindPtr, types.KindArray:
		return nameable(t.Elem)
	case types.KindStruct, types.KindEnum:
		return t.Pub && !slices.ContainsFunc(t.InstArgs, func(a *types.Type) bool { return !nameable(a) })
	case types.KindFnLent, types.KindFnOwned, types.KindCFn:
		return !slices.ContainsFunc(t.FnParams, func(p types.ParamInfo) bool { return !nameable(p.Type) }) && nameable(t.FnReturn)
	}
	return true
}

// version names the version for targs of the generic function with C symbol sym, which from calls, or gives sym if it
// cannot have one.
func (e *Emitter) version(sym string, targs []*types.Type, from *version) string {
	var tps []*types.Type
	if own := e.generics[sym]; own != nil {
		tps = own.sig.TypeParams
	} else if g := e.checked.ImportedGenerics[sym]; g != nil {
		tps = g.TypeParams()
	}
	if len(tps) == 0 || len(tps) != len(targs) {
		return sym
	}
	size := 0
	for i, tp := range tps {
		size += len(targs[i].String())
		for _, b := range tp.Bounds {
			if e.checked.LookupTraitImpl(b.Key(), targs[i]) == nil {
				return sym
			}
		}
	}
	growth := 0
	for v := from; v != nil; v = v.from {
		if v.sym == sym && v.size < size {
			growth++
		}
	}
	if growth > maxGrowth {
		return sym
	}
	hidden := e.hiddenArgs(tps, targs)
	key := sym + " " + strings.Join(hidden, " ") // types that code cannot tell apart, such as two Ptr, share one
	if name, ok := e.versions[key]; ok {
		return name
	}
	base := "aster_V_" + strings.TrimPrefix(sym, "aster_") + "_"
	for _, t := range targs {
		base += "_" + sanitizeIdent(t.String())
	}
	base = base[:min(len(base), 200)]
	name := base
	for n := 2; e.versionNames[name]; n++ {
		name = fmt.Sprintf("%s_%d", base, n)
	}
	e.versionNames[name] = true
	e.versions[key] = name
	fmt.Fprintf(&e.wrapProtos, "static %s_SIG(%s);\n", sym, name)
	e.pending = append(e.pending, &version{name, sym, targs, size, hidden, from})
	return name
}

// emitVersions emits the versions asked for, and those that they need in turn. It reports whether there were any.
func (e *Emitter) emitVersions() bool {
	some := len(e.pending) > 0
	for len(e.pending) > 0 {
		e.emitUsed() // what a body calls is known once it is emitted
		v := e.pending[0]
		e.pending = e.pending[1:]
		var fns []string
		if own := e.generics[v.sym]; own != nil {
			for _, u := range own.uses {
				args := make([]*types.Type, len(u.args))
				fn := u.sym
				if e.checked.Try(func() {
					for i, a := range u.args {
						args[i] = e.checked.Substitute(a, v.targs)
					}
				}) {
					fn = e.version(u.sym, args, v)
				}
				fns = append(fns, fn)
			}
		} else {
			g := e.checked.ImportedGenerics[v.sym]
			for _, u := range g.Uses {
				var args []*types.Type
				fn := u.Sym
				if e.checked.Try(func() { args = g.Resolve(u.Args, v.targs) }) && args != nil {
					fn = e.version(u.Sym, args, v)
				}
				fns = append(fns, fn)
			}
		}
		fmt.Fprintf(&e.wrapDefs, "%sstatic inline %s_SIG(%s) {\n    %s_DO(%s, %s);\n}\n\n",
			fnTable(v.name, fns), v.sym, v.name, v.sym, fnArgs(v.name, fns), strings.Join(v.hidden, ", "))
	}
	return some
}

// fnArgs passes a body the functions that it calls when it is the generic function, or version, name.
func fnArgs(name string, fns []string) string {
	if len(fns) == 0 {
		return "NULL"
	}
	return name + "_fns, (AsterFn)" + strings.Join(fns, ", (AsterFn)")
}

// fnTable defines the table of the same functions.
func fnTable(name string, fns []string) string {
	if len(fns) == 0 {
		return ""
	}
	return fmt.Sprintf("static const AsterFn %s_fns[] = { (AsterFn)%s };\n", name, strings.Join(fns, ", (AsterFn)"))
}

// genericDecl declares what makes versions of sig, a generic function defined here, for this package and others.
func (e *Emitter) genericDecl(sig *types.FnSig) string {
	sym := e.fnCSymbol(sig)
	ret, params, names := e.fnParts(sig, false)
	list := strings.Join(params, ", ")
	hc := e.hiddenCount(sig)
	var unusedHidden strings.Builder
	for _, n := range names[:hc] {
		fmt.Fprintf(&unusedHidden, "(void)%s; ", n)
	}
	args := ""
	for _, n := range names[hc:] {
		args += ", " + n
	}
	return fmt.Sprintf("%s %s(%s);\n#define %s_SIG(name) %s name(%s)\n#define %s_DO(...) %s%s%s_body(__VA_ARGS__%s)\n",
		ret, sym, list, sym, ret, list, sym, unusedHidden.String(), returning(ret), sym, args)
}

func returning(ret string) string {
	if ret == "void" {
		return ""
	}
	return "return "
}

func (e *Emitter) hiddenCount(sig *types.FnSig) int {
	n := 0
	for _, tp := range sig.TypeParams {
		n += 1 + len(tp.Bounds)
	}
	return n
}

// eachGenericSig calls f for every generic function, method, or inferred template method defined in this file.
func (e *Emitter) eachGenericSig(f func(sig *types.FnSig)) {
	visit := func(sig *types.FnSig) {
		if sig != nil && len(sig.TypeParams) > 0 {
			f(sig)
		}
	}
	for _, did := range e.file.Top {
		visit(e.checked.DeclSigs[did])
		for _, mid := range e.file.Decls[did].Methods {
			visit(e.checked.DeclSigs[mid])
		}
	}
	for _, tm := range e.checked.Templates {
		if tm.LocalID > 0 {
			continue // a local template's methods only use their shared bodies
		}
		for _, gi := range tm.Written() {
			for _, g := range gi.Methods {
				visit(g)
			}
		}
	}
	for _, gi := range e.checked.ArrayImpls {
		visit(gi.Methods[0])
	}
}

// genericDecls declares the generic functions of the source that this package's header is for. Private ones are there as
// well, since what other packages may call calls them.
func (e *Emitter) genericDecls() {
	if !e.perType {
		return
	}
	e.eachGenericSig(func(sig *types.FnSig) {
		e.sb.WriteString(e.genericDecl(sig))
	})
}

// genericDef defines generic function sig, whose statements body writes.
func (e *Emitter) genericDef(sig *types.FnSig, linkage string, body func()) {
	sym := e.fnCSymbol(sig)
	ret, params, names := e.fnParts(sig, false)
	g := e.generics[sym]
	if g == nil {
		e.line("%s%s %s(%s) {", linkage, ret, sym, strings.Join(params, ", "))
		body()
		e.line("}")
		e.sb.WriteByte('\n')
		return
	}
	saved := e.gen
	e.gen = g
	liftedBefore := e.lifted.Len()
	text := e.aside(body)
	e.gen = saved
	var fns []string
	bodyParams := "const AsterFn* _fn"
	for i, u := range g.uses {
		fn := u.sym
		if !slices.ContainsFunc(u.args, types.ContainsTypeParam) {
			fn = e.version(u.sym, u.args, nil)
		}
		fns = append(fns, fn)
		bodyParams += fmt.Sprintf(", AsterFn _f%d", i)
	}
	proto := fmt.Sprintf("%s %s_body(%s, %s)", ret, sym, bodyParams, strings.Join(params, ", "))
	if e.canInlineBodyInStdHeader(text, liftedBefore) {
		fmt.Fprintf(&e.bodyProtos, "static ASTER_BODY %s;\n", proto)
		fmt.Fprintf(&e.bodyDefs, "static ASTER_BODY %s {\n    (void)_fn;\n%s}\n\n", proto, stripLineDirectives(text))
	} else {
		if linkage == "" {
			fmt.Fprintf(&e.bodyProtos, "%s;\n", proto)
		}
		e.line("%sASTER_BODY %s {", linkage, proto)
		e.line("    (void)_fn;")
		e.sb.WriteString(text)
		e.line("}")
	}
	e.sb.WriteString(fnTable(sym, fns))
	e.line("%s%s %s(%s) {", linkage, ret, sym, strings.Join(params, ", "))
	e.line("    %s%s_body(%s, %s);", returning(ret), sym, fnArgs(sym, fns), strings.Join(names, ", "))
	e.line("}")
	e.sb.WriteByte('\n')
}

// registerGenerics notes the generic functions that are emitted here, before anything calls them.
func (e *Emitter) registerGenerics() {
	if !e.perType {
		return
	}
	e.eachGenericSig(func(sig *types.FnSig) {
		sym := e.symbolOf(sig)
		g := &genericFn{sym: sym, sig: sig, at: map[string]int{}}
		e.generics[sym] = g
		e.genericOrder = append(e.genericOrder, g)
	})
}

// listGenerics lists the generic functions emitted here in iface.
func (e *Emitter) listGenerics(iface *pkg.Interface) {
	for _, g := range e.genericOrder {
		gi := pkg.GenericIface{Sym: g.sym}
		for _, tp := range g.sig.TypeParams {
			types.MentionType(iface, tp)
			gi.Params = append(gi.Params, types.EncodeTypeParam(e.pkgName, tp))
		}
		for _, u := range g.uses {
			ui := pkg.GenericUse{Sym: u.sym}
			iface.Mention(u.pkg)
			for _, a := range u.args {
				types.MentionType(iface, a)
				ui.Args = append(ui.Args, a.String())
			}
			gi.Uses = append(gi.Uses, ui)
		}
		iface.Generics = append(iface.Generics, gi)
	}
}

// emitLateTypes emits what the package has for each of its types for those that only a version turned out to need, such
// as Vec<Option<i64>> when a generic function has a Vec<Option<T>>. It reports whether there were any.
func (e *Emitter) emitLateTypes() bool {
	late := e.checked.TypeOrder[e.typesDone:]
	if len(late) == 0 {
		return false
	}
	seen := make(map[*types.Type]bool)
	for _, t := range e.checked.TypeOrder[:e.typesDone] {
		seen[t] = true
	}
	e.typesDone = len(e.checked.TypeOrder)
	e.lateTypes.WriteString(e.aside(func() {
		e.emitTypesOf(late, seen)
		e.dropProtos(late)
	}))
	e.wrapDefs.WriteString(e.aside(func() { e.emitDropHelpers(late, true) }))
	return true
}
