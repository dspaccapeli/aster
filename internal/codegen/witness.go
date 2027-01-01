package codegen

import (
	"fmt"
	"strings"

	"aster-lang/internal/ast"
	"aster-lang/internal/types"
)

// witnessName names the witness table a generic function receives for type parameter tp's bound tr.
func witnessName(tp *types.Type, tr *types.TraitInfo) string {
	return "w_" + tp.Name + "_" + traitSym("", tr.PkgPath, tr.Name)
}

// hidden is a C parameter a generic function receives for one of its type parameters. keep is the runtime's function that
// gives a copy of it which outlives the call.
type hidden struct{ decl, name, keep string }

// hidden is what the function being emitted, a generic one or a closure in it, receives besides its parameters.
func (e *Emitter) hidden() []hidden {
	var hs []hidden
	for _, tp := range e.tparams {
		hs = append(hs, e.hiddenParams(tp)...)
	}
	if e.gen != nil {
		hs = append(hs, hidden{decl: "const AsterFn* _fn", name: "_fn"}) // a constant table: see pertype.go
	}
	return hs
}

// hiddenParams lists what a generic function receives for type parameter tp: its descriptor, then one witness
// table per bound.
func (e *Emitter) hiddenParams(tp *types.Type) []hidden {
	hs := []hidden{{"const AsterTypeInfo* " + e.typeInfoExpr(tp), e.typeInfoExpr(tp), "aster_type_keep"}}
	for _, b := range tp.Bounds {
		w := witnessName(tp, b)
		hs = append(hs, hidden{fmt.Sprintf("const %s* %s", e.witnessType(b), w), w, "aster_witness_keep"})
	}
	return hs
}

// hiddenArgs are the descriptors and witness tables that a call of a generic function passes for its type parameters tps,
// bound to targs.
func (e *Emitter) hiddenArgs(tps, targs []*types.Type) []string {
	var args []string
	for i, tp := range tps {
		t := targs[i]
		args = append(args, e.typeInfoExpr(t))
		for _, b := range tp.Bounds {
			args = append(args, e.witnessExpr(t, b))
		}
	}
	return args
}

// witnessExpr is a pointer to the witness table of t's impl of tr.
func (e *Emitter) witnessExpr(t *types.Type, tr *types.TraitInfo) string {
	if t.Kind == types.KindTypeParam {
		return witnessName(t, tr)
	}
	impl := e.checked.LookupTraitImpl(tr.Key(), t)
	if impl == nil {
		panic(fmt.Sprintf("codegen: no impl of %s for %s", tr.Name, t))
	}
	if types.ContainsTypeParam(t) {
		return e.localWitness(impl)
	}
	return e.concreteWitness(impl)
}

// witnessType names the C struct of tr's witness tables. A built-in trait's belongs to no package, so that every
// package agrees on it.
func (e *Emitter) witnessType(tr *types.TraitInfo) string {
	if e.named != nil {
		e.traits = append(e.traits, tr)
	}
	if tr.PkgPath == "" {
		return "aster_W_" + sanitizeIdent(tr.Name)
	}
	return mangleWitnessType(tr.PkgPath, tr.Name)
}

// emitWitnessDecls emits witness struct typedefs for all traits defined in this package, and the built-in ones.
func (e *Emitter) emitWitnessDecls(onlyLocal bool) {
	for _, tr := range e.checked.TraitOrder {
		if onlyLocal && tr.PkgPath != "" && tr.PkgPath != e.pkgName {
			continue
		}
		if tr.PkgPath == "" {
			e.line("#ifndef %s_DEFINED", e.witnessType(tr))
			e.line("#define %s_DEFINED", e.witnessType(tr))
		}
		e.line("typedef struct {")
		e.indent++
		e.line("const AsterWitnessCtx* ctx;")
		for _, m := range tr.Methods {
			e.line("%s;", e.witnessMethodField(m))
		}
		e.indent--
		e.line("} %s;", e.witnessType(tr))
		if tr.PkgPath == "" {
			e.line("#endif")
		}
		e.sb.WriteByte('\n')
	}
}

// witnessOpaque reports whether a trait method's parameter or return type t is passed or returned
// via void* in the trait's witness table: Self, or a struct/enum mentioning Self (such as Option<Self>).
func witnessOpaque(t *types.Type) bool {
	if t == nil {
		return false
	}
	if t.Kind == types.KindSelf {
		return true
	}
	return (t.Kind == types.KindEnum || t.Kind == types.KindStruct || t.Kind == types.KindArray) && types.ContainsSelf(t)
}

// witnessSig builds the C return type and parameter list of a witness table entry for trait method m.
// When named is true, parameters are named _w, [out_ret,] a0, a1, ... for function definitions.
func (e *Emitter) witnessSig(m *types.FnSig, named bool) (retC string, params []string) {
	retC = e.cReturnType(m.Return, false)
	if named {
		params = []string{"const void* _w"}
	} else {
		params = []string{"const void*"}
	}
	if witnessOpaque(m.Return) {
		retC = "void"
		if named {
			params = append(params, "void* out_ret")
		} else {
			params = append(params, "void*")
		}
	}
	for i, p := range m.Params {
		var pt string
		switch {
		case witnessOpaque(p.Type) && p.Mode == ast.ModeLet:
			pt = "const void*"
		case witnessOpaque(p.Type):
			pt = "void*"
		default:
			pt = e.cParamType(p, false)
		}
		if named {
			pt += fmt.Sprintf(" a%d", i)
		}
		params = append(params, pt)
	}
	return retC, params
}

func (e *Emitter) witnessMethodField(m *types.FnSig) string {
	retC, params := e.witnessSig(m, false)
	return fmt.Sprintf("%s (*m_%s)(%s)", retC, m.Name, strings.Join(params, ", "))
}

// witnessFnProto is the prototype of a function stored in a witness table for trait method m.
func (e *Emitter) witnessFnProto(m *types.FnSig, name string) string {
	retC, params := e.witnessSig(m, true)
	return fmt.Sprintf("%s %s(%s)", retC, name, strings.Join(params, ", "))
}

// witnessInst names the witness table of impl.
func (e *Emitter) witnessInst(impl *types.TraitImpl) string {
	pkg := e.pkgOf(impl.PkgPath)
	return mangleWitnessInst(pkg, targetSym(pkg, impl.Target), traitSym(pkg, impl.Trait.PkgPath, impl.Trait.Name), types.HasLocalType(impl.Target))
}

// concreteWitness points to the witness table of impl, a trait impl of a concrete type, emitting it on first use. Every
// package that uses it has its own.
func (e *Emitter) concreteWitness(impl *types.TraitImpl) string {
	name := e.witnessInst(impl)
	if !e.tiDone[name] {
		e.tiDone[name] = true
		if e.inlineStd {
			e.privateSyms = append(e.privateSyms, name)
		}
		e.witDefs.WriteString(e.aside(func() { e.emitWitnessTable(impl) }))
	}
	return "(&" + name + ")"
}

// emitWitnessTable emits the thunks and the witness table of impl.
func (e *Emitter) emitWitnessTable(impl *types.TraitImpl) {
	t := impl.Target
	tsym := targetSym(e.pkgName, t)
	thunkKind := symbolKind("TH", types.HasLocalType(t))
	trsym := traitSym(e.pkgName, impl.Trait.PkgPath, impl.Trait.Name)
	for _, tm := range impl.Trait.Methods {
		sig := e.checked.Methods(impl)[tm.Name]
		thunkName := mangleTraitMember(e.pkgName, tsym, trsym, tm.Name, thunkKind)
		var callArgs []string
		for i, p := range tm.Params {
			pName := fmt.Sprintf("a%d", i)
			pt := sig.Params[i].Type
			pct := e.cType(pt, false)
			switch {
			case witnessOpaque(p.Type):
				switch {
				case p.Mode == ast.ModeLet && passByValue(pt):
					callArgs = append(callArgs, fmt.Sprintf("*(const %s*)%s", pct, pName))
				case p.Mode == ast.ModeLet:
					callArgs = append(callArgs, fmt.Sprintf("(const %s*)%s", pct, pName))
				case p.Mode == ast.ModeInout:
					callArgs = append(callArgs, fmt.Sprintf("(%s*)%s", pct, pName))
				default: // ModeSink
					callArgs = append(callArgs, fmt.Sprintf("*(%s*)%s", pct, pName))
				}
			case p.Type.Kind == types.KindSlice && e.cType(p.Type, false) != pct:
				if p.Mode == ast.ModeInout {
					callArgs = append(callArgs, fmt.Sprintf("(%s*)%s", pct, pName))
				} else {
					callArgs = append(callArgs, retypeSlice(pct, pName))
				}
			case p.Type.Kind == types.KindPtr && types.ContainsSelf(p.Type):
				callArgs = append(callArgs, fmt.Sprintf("(%s)%s", e.cParamType(sig.Params[i], false), pName))
			default:
				callArgs = append(callArgs, pName)
			}
		}

		e.line("static %s {", e.witnessFnProto(tm, thunkName))
		e.indent++
		e.line("(void)_w;")
		callStr := fmt.Sprintf("%s(%s)", e.fnCSymbol(sig), strings.Join(callArgs, ", "))
		switch {
		case witnessOpaque(tm.Return) && sig.Return == types.Unit: // void in C
			e.line("%s;", callStr)
			e.line("*(AsterUnit*)out_ret = 0;")
		case witnessOpaque(tm.Return):
			rct := e.cType(sig.Return, false)
			e.line("%s _r = %s;", rct, callStr)
			e.line("memcpy(out_ret, &_r, sizeof(%s));", rct)
		case tm.Return == types.Unit:
			e.line("%s;", callStr)
		case tm.Return.Kind == types.KindPtr && types.ContainsSelf(tm.Return):
			e.line("return (void*)(%s);", callStr)
		default:
			e.line("return %s;", callStr)
		}
		e.indent--
		e.line("}")
	}

	var fields []string
	for _, tm := range impl.Trait.Methods {
		fields = append(fields, fmt.Sprintf(".m_%s = %s", tm.Name, mangleTraitMember(e.pkgName, tsym, trsym, tm.Name, thunkKind)))
	}
	if len(fields) == 0 {
		fields = []string{"NULL"}
	}
	e.line("static const %s %s = { %s };",
		e.witnessType(impl.Trait),
		e.witnessInst(impl),
		strings.Join(fields, ", "))
	e.sb.WriteByte('\n')
}

// localWitness builds, on entry to the function being emitted, the witness table of impl for an instance whose
// arguments mention type parameters, such as Clone for Entry<K, V> inside a generic function. The table is followed by
// what the generic impl's methods need besides their arguments: the descriptors and witness tables of its type
// parameters, which the impl's adapter functions read back.
func (e *Emitter) localWitness(impl *types.TraitImpl) string {
	key := descriptorKey{typ: impl.Target, trait: impl.Trait}
	if name, ok := e.descs.names[key]; ok {
		return name
	}
	var ctx []string
	kinds := "" // a 't' for each descriptor in ctx, a 'w' for each witness table
	for _, m := range e.checked.Methods(impl) {
		ctx = e.hiddenArgs(m.Generic.TypeParams, m.TypeArgs)
		for _, tp := range m.Generic.TypeParams {
			kinds += "t" + strings.Repeat("w", len(tp.Bounds))
		}
		break
	}
	if len(ctx) == 0 {
		ctx = []string{"NULL"}
	}
	n := len(e.descs.names)
	fields := []string{fmt.Sprintf(".ctx = &_gi%d", n)}
	for _, m := range impl.Trait.Methods {
		g := e.checked.Methods(impl)[m.Name].Generic
		fields = append(fields, fmt.Sprintf(".m_%s = %s", m.Name, e.adapter(impl.Trait, m, g)))
	}
	wt := e.witnessType(impl.Trait)
	c := &e.descs.code
	fmt.Fprintf(c, "static const AsterWitnessCtx _gi%d = { %d, \"%s\", sizeof(%s), sizeof(%s) + %d * sizeof(void*) };\n", n, len(kinds), kinds, wt, wt, len(ctx))
	fmt.Fprintf(c, "struct { %s w; const void* ctx[%d]; } _gw%d = { { %s }, { %s } };\n", wt, len(ctx), n, strings.Join(fields, ", "), strings.Join(ctx, ", "))
	name := fmt.Sprintf("(&_gw%d.w)", n)
	e.descs.names[key] = name
	return name
}

// adapter names the function through which a witness table built at run time calls generic trait method g, which its
// trait declares as decl, emitting it on first use. It takes the table and reads back the descriptors and witnesses that
// g needs. Every package that uses it has its own.
func (e *Emitter) adapter(tr *types.TraitInfo, decl, g *types.FnSig) string {
	name := "aster_WA_" + e.symbolOf(g)
	if e.wrappers[name] {
		return name
	}
	e.wrappers[name] = true
	if e.inlineStd {
		e.privateSyms = append(e.privateSyms, name)
	}
	proto := "static " + e.witnessFnProto(decl, name)
	fmt.Fprintf(&e.wrapProtos, "%s;\n", proto)
	e.wrapDefs.WriteString(e.aside(func() {
		e.line("%s {", proto)
		e.indent++
		e.line("const void* const* ctx = (const void* const*)((const char*)_w + sizeof(%s));", e.witnessType(tr))
		var args []string
		k := 0
		for _, tp := range g.TypeParams {
			args = append(args, fmt.Sprintf("(const AsterTypeInfo*)ctx[%d]", k))
			k++
			for _, b := range tp.Bounds {
				args = append(args, fmt.Sprintf("(const %s*)ctx[%d]", e.witnessType(b), k))
				k++
			}
		}
		if witnessOpaque(decl.Return) {
			args = append(args, "out_ret")
		}
		for i := range decl.Params {
			args = append(args, fmt.Sprintf("a%d", i))
		}
		call := fmt.Sprintf("%s(%s)", e.fnCSymbol(g), strings.Join(args, ", "))
		if decl.Return == types.Unit || witnessOpaque(decl.Return) {
			e.line("%s;", call)
		} else {
			e.line("return %s;", call)
		}
		e.indent--
		e.line("}")
		e.sb.WriteByte('\n')
	}))
	return name
}
