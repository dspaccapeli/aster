package codegen

import (
	"fmt"
	"slices"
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

// witnessType names the C struct of tr's witness tables. A built-in trait's belongs to no package, so that every
// package agrees on it.
func (e *Emitter) witnessType(tr *types.TraitInfo) string {
	if e.named != nil {
		e.traits = append(e.traits, tr)
	}
	if tr.PkgPath == "" {
		return "aster_W_" + sanitizeIdent(tr.Name)
	}
	return MangleWitnessType(tr.PkgPath, tr.Name)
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

func (e *Emitter) witnessMethodField(m *types.FnSig) string {
	retC := e.cReturnType(m.Return, false)
	params := []string{"const void*"} // the table itself, for one built at run time

	if m.Return == types.SelfType {
		retC = "void"
		params = append(params, "void* out_ret")
	}
	for _, p := range m.Params {
		if p.Type == types.SelfType {
			if p.Mode == ast.ModeLet {
				params = append(params, "const void*")
			} else {
				params = append(params, "void*")
			}
		} else {
			params = append(params, e.cParamType(p, false))
		}
	}
	return fmt.Sprintf("%s (*m_%s)(%s)", retC, m.Name, strings.Join(params, ", "))
}

// emitSynthesizedImpls emits concrete C functions for the inferred impls of pub types. Those of the others, and the impls
// of primitive types, are emitted on first use.
func (e *Emitter) emitSynthesizedImpls() {
	e.eachSynthesized(func(impl *types.TraitImpl, sig *types.FnSig) {
		if !private(impl) {
			e.emitSynthesizedMethod(impl, sig, "")
		}
	})
}

// eachSynthesized calls f for each method of the inferred impls of this package's types and of primitive types.
func (e *Emitter) eachSynthesized(f func(impl *types.TraitImpl, sig *types.FnSig)) {
	for _, impl := range e.checked.TraitImplOrder {
		if impl.Synthesized && !impl.Imported {
			for _, tm := range impl.Trait.Methods {
				f(impl, impl.Methods[tm.Name])
			}
		}
	}
}

// private reports whether only this package calls the methods of impl, which is not written in the source: those of a
// primitive type are in every package that uses them.
func private(impl *types.TraitImpl) bool {
	return impl.IsBuiltin || !impl.Target.Pub
}

func (e *Emitter) emitSynthesizedMethod(impl *types.TraitImpl, sig *types.FnSig, linkage string) {
	e.sb.WriteString(linkage)
	e.emitFnProto(sig, false)
	e.sb.WriteString(" {\n")
	e.indent++
	switch impl.Trait.Name {
	case "Eq":
		e.emitSynthEq(impl.Target)
	case "Clone":
		e.emitSynthClone(impl.Target)
	case "Display":
		e.emitSynthDisplay(impl, sig)
	case "Hash":
		e.emitSynthHash(impl.Target)
	case "Encode":
		e.emitSynthEncode(impl, sig)
	}
	e.indent--
	e.line("}")
	e.sb.WriteByte('\n')
}

// deferPrivate notes how to emit what only this package can use, and may not: the methods of the inferred impls of types
// that are not pub, and those of primitive types. use has them emitted.
func (e *Emitter) deferPrivate() {
	add := func(name, decl string, emit func()) { e.unused[name] = deferred{decl, emit} }
	e.eachSynthesized(func(impl *types.TraitImpl, sig *types.FnSig) {
		if private(impl) {
			name := e.fnCSymbol(sig)
			add(name, "static "+e.fnProtoString(sig, name, false)+";\n", func() { e.emitSynthesizedMethod(impl, sig, "static ") })
		}
	})
	for _, tm := range e.checked.Templates {
		if tm.Pub {
			continue
		}
		for _, gi := range tm.Written() {
			for _, g := range gi.Methods {
				name := e.fnCSymbol(g)
				linkage := "static "
				decl := linkage + e.fnProtoString(g, name, false) + ";\n"
				if e.perType {
					linkage, decl = "", "" // the header declares it, for the versions that other packages make of what calls it
				}
				add(name, decl, func() { e.emitInferredMethod(tm, gi, g, linkage) })
			}
		}
	}
}

// deferred is a C function that is emitted once something uses it.
type deferred struct {
	decl string
	emit func()
}

// use returns name, a C function's, and has it emitted if deferPrivate put that off.
func (e *Emitter) use(name string) string {
	if d, ok := e.unused[name]; ok {
		delete(e.unused, name)
		e.wrapProtos.WriteString(d.decl)
		e.used = append(e.used, d.emit)
	}
	return name
}

// emitUsed emits the functions that use asked for, and those that they use in turn.
func (e *Emitter) emitUsed() {
	for len(e.used) > 0 {
		emit := e.used[0]
		e.used = e.used[1:]
		e.wrapDefs.WriteString(e.aside(emit))
	}
}

func (e *Emitter) synthValAccess(name string, t *types.Type) string {
	if !passByValue(t) {
		return fmt.Sprintf("(*%s)", MangleLocal(name))
	}
	return MangleLocal(name)
}

func (e *Emitter) emitSynthEq(t *types.Type) {
	a := e.synthValAccess("self", t)
	b := e.synthValAccess("other", t)
	switch t.Kind {
	case types.KindStr:
		e.line("return aster_str_eq(%s, %s);", a, b)
	case types.KindStruct:
		if len(t.Fields) == 0 {
			e.line("return true;")
			return
		}
		var conds []string
		for _, f := range t.Fields {
			impl := e.checked.LookupTraitImpl("Eq", f.Type)
			eqSig := impl.Methods["eq"]
			fa := fmt.Sprintf("(%s).%s", a, MangleField(f.Name))
			fb := fmt.Sprintf("(%s).%s", b, MangleField(f.Name))
			if !passByValue(f.Type) {
				fa = "&" + fa
				fb = "&" + fb
			}
			conds = append(conds, fmt.Sprintf("%s(%s, %s)", e.fnCSymbol(eqSig), fa, fb))
		}
		e.line("return %s;", strings.Join(conds, " && "))
	case types.KindEnum:
		e.line("if ((%s).tag != (%s).tag) return false;", a, b)
		if !t.HasPayloads() {
			e.line("return true;")
			return
		}
		e.line("switch ((%s).tag) {", a)
		e.indent++
		for i, v := range t.Variants {
			if v.Payload == nil || v.Payload == types.Unit {
				e.line("case %d: return true;", i)
				continue
			}
			impl := e.checked.LookupTraitImpl("Eq", v.Payload)
			eqSig := impl.Methods["eq"]
			fa := fmt.Sprintf("(%s).%s", a, MangleField(v.Name))
			fb := fmt.Sprintf("(%s).%s", b, MangleField(v.Name))
			if !passByValue(v.Payload) {
				fa = "&" + fa
				fb = "&" + fb
			}
			e.line("case %d: return %s(%s, %s);", i, e.fnCSymbol(eqSig), fa, fb)
		}
		e.line("default: return false;")
		e.indent--
		e.line("}")
	default:
		e.line("return (%s) == (%s);", a, b)
	}
}

func (e *Emitter) emitSynthClone(t *types.Type) {
	a := e.synthValAccess("self", t)
	switch t.Kind {
	case types.KindStruct:
		var parts []string
		for _, f := range t.Fields {
			impl := e.checked.LookupTraitImpl("Clone", f.Type)
			clSig := impl.Methods["clone"]
			fa := fmt.Sprintf("(%s).%s", a, MangleField(f.Name))
			if !passByValue(f.Type) {
				fa = "&" + fa
			}
			parts = append(parts, fmt.Sprintf(".%s = %s(%s)", MangleField(f.Name), e.fnCSymbol(clSig), fa))
		}
		if len(parts) == 0 {
			e.line("return (%s){ 0 };", e.cType(t, false))
		} else {
			e.line("return (%s){ %s };", e.cType(t, false), strings.Join(parts, ", "))
		}
	case types.KindEnum:
		if !t.HasPayloads() {
			e.line("return %s;", a)
			return
		}
		e.line("switch ((%s).tag) {", a)
		e.indent++
		for i, v := range t.Variants {
			if v.Payload == nil || v.Payload == types.Unit {
				e.line("case %d: return (%s){ .tag = %d };", i, e.cType(t, false), i)
				continue
			}
			impl := e.checked.LookupTraitImpl("Clone", v.Payload)
			clSig := impl.Methods["clone"]
			fa := fmt.Sprintf("(%s).%s", a, MangleField(v.Name))
			if !passByValue(v.Payload) {
				fa = "&" + fa
			}
			e.line("case %d: return (%s){ .tag = %d, .%s = %s(%s) };", i, e.cType(t, false), i, MangleField(v.Name), e.fnCSymbol(clSig), fa)
		}
		e.line("default: return %s;", a)
		e.indent--
		e.line("}")
	case types.KindStr:
		e.line("return aster_str_retain(%s);", a)
	default:
		e.line("return %s;", a)
	}
}

// displayWriter puts together the C statements of an inferred core.Display, which writes text and parts into the
// core.Builder that its method takes.
type displayWriter struct {
	e       *Emitter
	pushStr string // the C function that writes a str
	builder string
	text    string // not written yet: what is next to each other is written at once
}

func (e *Emitter) newDisplayWriter(tr *types.TraitInfo, sig *types.FnSig) *displayWriter {
	name := tr.Methods[0].Name
	return &displayWriter{
		e:       e,
		pushStr: e.fnCSymbol(e.checked.LookupTraitImpl(tr.Key(), types.Str).Methods[name]),
		builder: MangleLocal(sig.Params[1].Name),
	}
}

// part writes a part of the value: call is the C call that does.
func (w *displayWriter) part(call string) {
	w.flush()
	w.e.line("%s;", call)
}

func (w *displayWriter) flush() {
	if w.text != "" {
		w.e.line("%s(aster_str_lit(%s, %d), %s);", w.pushStr, quoteCString(w.text), len(w.text), w.builder)
		w.text = ""
	}
}

// value writes a value of type t, called name where it is declared, as in `Point { x: 1, y: 2 }`, `Shape.Dot` or
// `Shape.Circle(3)`. tag is the C expression for an enum's variant, and part gives the C call that writes the field or
// payload with index i.
func (w *displayWriter) value(t *types.Type, name, tag string, part func(i int) string) {
	if t.Kind == types.KindStruct {
		w.text = name + " {"
		for i, f := range t.Fields {
			sep := ", "
			if i == 0 {
				sep = " "
			}
			w.text += sep + f.Name + ": "
			w.part(part(i))
		}
		if len(t.Fields) > 0 {
			w.text += " "
		}
		w.text += "}"
		w.flush()
		return
	}
	w.e.line("switch (%s) {", tag)
	for i, v := range t.Variants {
		w.e.line("case %d:", i)
		w.e.indent++
		w.text = name + "." + v.Name
		if v.Payload != nil {
			w.text += "("
			w.part(part(i))
			w.text += ")"
		}
		w.flush()
		w.e.line("break;")
		w.e.indent--
	}
	w.e.line("default: break;")
	w.e.line("}")
}

func (e *Emitter) emitSynthDisplay(impl *types.TraitImpl, sig *types.FnSig) {
	t := impl.Target
	a := e.synthValAccess("self", t)
	w := e.newDisplayWriter(impl.Trait, sig)
	w.value(t, t.Name, fmt.Sprintf("(%s).tag", a), func(i int) string {
		pt, member := partOf(t, i)
		val := fmt.Sprintf("(%s).%s", a, MangleField(member))
		if !passByValue(pt) {
			val = "&" + val
		}
		write := e.checked.LookupTraitImpl(impl.Trait.Key(), pt).Methods[sig.Name]
		return fmt.Sprintf("%s(%s, %s)", e.fnCSymbol(write), val, w.builder)
	})
}

func (e *Emitter) emitSynthEncode(impl *types.TraitImpl, sig *types.FnSig) {
	t := impl.Target
	a := e.synthValAccess("self", t)
	e.encodeValue(sig, t, t.Name, fmt.Sprintf("(%s).tag", a), func(i int, out string) string {
		pt, member := partOf(t, i)
		val := fmt.Sprintf("(%s).%s", a, MangleField(member))
		if !passByValue(pt) {
			val = "&" + val
		}
		encode := e.checked.LookupTraitImpl(impl.Trait.Key(), pt).Methods[sig.Name]
		return fmt.Sprintf("%s(%s, %s)", e.fnCSymbol(encode), val, out)
	})
}

// encodeValue writes the body of sig, a core.Encode.encode that the compiler writes, for a value of type t that is called
// name where it is declared. tag is the C expression for an enum's variant, and part gives the C call that encodes the
// field or payload with index i to out.
func (e *Emitter) encodeValue(sig *types.FnSig, t *types.Type, name, tag string, part func(i int, out string) string) {
	out := MangleLocal(sig.Params[1].Name)
	event := sig.Params[1].Type.FnParams[0].Type
	ct := e.cType(event, false)
	say := func(variant, text string) {
		i := slices.IndexFunc(event.Variants, func(v types.VariantInfo) bool { return v.Name == variant })
		payload := ""
		if event.Variants[i].Payload != nil {
			payload = fmt.Sprintf(", .%s = aster_str_lit(%s, %d)", MangleField(variant), quoteCString(text), len(text))
		}
		e.line("((void (*)(void*, void*, void*))%s.fn)(%s.env, NULL, &(%s){ .tag = %d%s });", out, out, ct, i, payload)
	}
	if t.Kind == types.KindStruct {
		say("Begin", name)
		for i, f := range t.Fields {
			say("Field", f.Name)
			e.line("%s;", part(i, out))
		}
		say("End", "")
		return
	}
	e.line("switch (%s) {", tag)
	for i, v := range t.Variants {
		e.line("case %d:", i)
		e.indent++
		if v.Payload == nil {
			say("Text", v.Name)
		} else {
			say("Begin", name)
			say("Field", v.Name)
			e.line("%s;", part(i, out))
			say("End", "")
		}
		e.line("break;")
		e.indent--
	}
	e.line("default: break;")
	e.line("}")
}

// partOf is the type and name of field or variant i of t.
func partOf(t *types.Type, i int) (*types.Type, string) {
	if t.Kind == types.KindStruct {
		return t.Fields[i].Type, t.Fields[i].Name
	}
	return t.Variants[i].Payload, t.Variants[i].Name
}

// emitExportedTIs emits the descriptors of the pub types declared here: the header declares them, for other packages to
// pass to generic code. The others are emitted on first use.
func (e *Emitter) emitExportedTIs() {
	for _, t := range e.checked.TypeOrder {
		if t.Pub && t.PkgPath == e.pkgName && (t.Kind == types.KindStruct || t.Kind == types.KindEnum) && !types.ContainsTypeParam(t) {
			e.needTI(t, true)
		}
	}
}

// witnessInst names the witness table of impl.
func (e *Emitter) witnessInst(impl *types.TraitImpl) string {
	pkg := e.pkgOf(impl.PkgPath)
	return MangleWitnessInst(pkg, targetSym(pkg, impl.Target), traitSym(pkg, impl.Trait.PkgPath, impl.Trait.Name))
}

// concreteWitness points to the witness table of impl, a trait impl of a concrete type, emitting it on first use. Every
// package that uses it has its own.
func (e *Emitter) concreteWitness(impl *types.TraitImpl) string {
	name := e.witnessInst(impl)
	if !e.tiDone[name] {
		e.tiDone[name] = true
		e.witDefs.WriteString(e.aside(func() { e.emitWitnessTable(impl) }))
	}
	return "(&" + name + ")"
}

// emitWitnessTable emits the thunks and the witness table of impl.
func (e *Emitter) emitWitnessTable(impl *types.TraitImpl) {
	t := impl.Target
	ct := e.cType(t, false)
	tsym := targetSym(e.pkgName, t)
	trsym := traitSym(e.pkgName, impl.Trait.PkgPath, impl.Trait.Name)
	for _, tm := range impl.Trait.Methods {
		sig := impl.Methods[tm.Name]
		thunkName := MangleThunk(e.pkgName, tsym, trsym, tm.Name)
		retC := e.cReturnType(tm.Return, false)
		thunkParams := []string{"const void* _w"}
		var callArgs []string
		if tm.Return == types.SelfType {
			retC = "void"
			thunkParams = append(thunkParams, "void* out_ret")
		}
		for i, p := range tm.Params {
			pName := fmt.Sprintf("a%d", i)
			if p.Type == types.SelfType {
				if p.Mode == ast.ModeLet {
					thunkParams = append(thunkParams, "const void* "+pName)
					if passByValue(t) {
						callArgs = append(callArgs, fmt.Sprintf("*(const %s*)%s", ct, pName))
					} else {
						callArgs = append(callArgs, fmt.Sprintf("(const %s*)%s", ct, pName))
					}
				} else if p.Mode == ast.ModeInout {
					thunkParams = append(thunkParams, "void* "+pName)
					callArgs = append(callArgs, fmt.Sprintf("(%s*)%s", ct, pName))
				} else { // ModeSink
					thunkParams = append(thunkParams, "void* "+pName)
					callArgs = append(callArgs, fmt.Sprintf("*(%s*)%s", ct, pName))
				}
			} else {
				thunkParams = append(thunkParams, e.cParamType(p, false)+" "+pName)
				callArgs = append(callArgs, pName)
			}
		}

		e.line("static %s %s(%s) {", retC, thunkName, strings.Join(thunkParams, ", "))
		e.indent++
		callStr := fmt.Sprintf("%s(%s)", e.fnCSymbol(sig), strings.Join(callArgs, ", "))
		if tm.Return == types.SelfType {
			e.line("%s _r = %s;", ct, callStr)
			e.line("memcpy(out_ret, &_r, sizeof(%s));", ct)
		} else if tm.Return == types.Unit {
			e.line("%s;", callStr)
		} else {
			e.line("return %s;", callStr)
		}
		e.indent--
		e.line("}")
	}

	var fields []string
	for _, tm := range impl.Trait.Methods {
		fields = append(fields, fmt.Sprintf(".m_%s = %s", tm.Name, MangleThunk(e.pkgName, tsym, trsym, tm.Name)))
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

// emitSynthHash emits a built-in or inferred Hash: numbers and text through the runtime, structs and enums by
// mixing the hashes of their parts (and an enum's tag).
func (e *Emitter) emitSynthHash(t *types.Type) {
	a := e.synthValAccess("self", t)
	part := func(pt *types.Type, val string) string {
		impl := e.checked.LookupTraitImpl("Hash", pt)
		if !passByValue(pt) {
			val = "&" + val
		}
		return fmt.Sprintf("%s(%s)", e.fnCSymbol(impl.Methods["hash"]), val)
	}
	switch t.Kind {
	case types.KindStr:
		e.line("return aster_str_hash(%s);", a)
	case types.KindStruct:
		e.line("uint64_t h = aster_hash_u64(%d);", len(t.Fields))
		for _, f := range t.Fields {
			e.line("h = aster_hash_mix(h, %s);", part(f.Type, fmt.Sprintf("(%s).%s", a, MangleField(f.Name))))
		}
		e.line("return h;")
	case types.KindEnum:
		e.line("uint64_t h = aster_hash_u64((uint64_t)(%s).tag);", a)
		if t.HasPayloads() {
			e.line("switch ((%s).tag) {", a)
			for i, v := range t.Variants {
				if v.Payload != nil && v.Payload != types.Unit {
					e.line("case %d: h = aster_hash_mix(h, %s); break;", i, part(v.Payload, fmt.Sprintf("(%s).%s", a, MangleField(v.Name))))
				}
			}
			e.line("default: break;")
			e.line("}")
		}
		e.line("return h;")
	default:
		e.line("return aster_hash_u64((uint64_t)(%s));", a)
	}
}

// needTI emits the descriptor of concrete type t on first use and names it. The descriptor of an exported type of this
// package is exported; that of an imported type is declared by its package's header.
func (e *Emitter) needTI(t *types.Type, exportPub bool) string {
	switch t.Kind {
	case types.KindPtr, types.KindCFn:
		return "(&aster_ti_ptr)"
	case types.KindSlice:
		return "(&aster_ti_slice)"
	case types.KindFnLent:
		return "(&aster_ti_closure)"
	case types.KindFnOwned:
		return "(&aster_ti_owned_fn)"
	case types.KindUnit:
		return "(&aster_ti_unit)"
	}
	name := MangleTypeInfo(e.pkgOf(t.PkgPath), t.Name)
	if t.PkgPath != "" && t.PkgPath != e.pkgName || e.tiDone[name] {
		return "(&" + name + ")"
	}
	e.tiDone[name] = true
	ct := e.cType(t, false)
	dropRef := "NULL"
	if t.NeedsDrop() {
		dt := MangleDropThunk(e.pkgName, t.Name)
		fmt.Fprintf(&e.tiDefs, "static void %s(const AsterTypeInfo* ti, void* p) { (void)ti; %s((%s*)p); }\n", dt, e.dropFn(t), ct)
		dropRef = dt
	}
	linkage := "static "
	if exportPub && t.Pub && t.PkgPath == e.pkgName {
		linkage = ""
	}
	fmt.Fprintf(&e.tiDefs, "%sconst AsterTypeInfo %s = { sizeof(%s), _Alignof(%s), %s, NULL };\n", linkage, name, ct, ct, dropRef)
	return "(&" + name + ")"
}
