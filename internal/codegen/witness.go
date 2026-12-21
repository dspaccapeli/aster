package codegen

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"aster-lang/internal/ast"
	"aster-lang/internal/types"
)

// witnessName names the witness table a generic function receives for type parameter tp's bound tr.
func witnessName(tp *types.Type, tr *types.TraitInfo) string {
	return "w_" + tp.Name + "_" + tr.Name
}

// hidden is a C parameter a generic function receives for one of its type parameters.
type hidden struct{ decl, name string }

// hiddenParams lists what a generic function receives for type parameter tp: its descriptor, then one witness
// table per bound.
func (e *Emitter) hiddenParams(tp *types.Type) []hidden {
	hs := []hidden{{"const AsterTypeInfo* " + e.typeInfoExpr(tp), e.typeInfoExpr(tp)}}
	for _, b := range tp.Bounds {
		w := witnessName(tp, b)
		hs = append(hs, hidden{fmt.Sprintf("const %s* %s", e.witnessType(b), w), w})
	}
	return hs
}

// witnessType names the C struct of tr's witness tables. A built-in trait's belongs to no package, so that every
// package agrees on it.
func (e *Emitter) witnessType(tr *types.TraitInfo) string {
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

// emitSynthesizedImpls emits concrete C functions for @derive(Eq, Clone, Debug) and primitive built-ins.
func (e *Emitter) emitSynthesizedImpls() {
	for _, impl := range e.checked.TraitImplOrder {
		if !impl.Synthesized || impl.Imported {
			continue
		}
		for _, tm := range impl.Trait.Methods {
			sig := impl.Methods[tm.Name]
			if impl.IsBuiltin {
				e.sb.WriteString("static ")
			}
			e.emitFnProto(sig, false)
			e.sb.WriteString(" {\n")
			e.indent++
			switch impl.Trait.Name {
			case "Eq":
				e.emitSynthEq(impl.Target)
			case "Clone":
				e.emitSynthClone(impl.Target)
			case "Debug":
				e.emitSynthDebug(impl.Target)
			case "Hash":
				e.emitSynthHash(impl.Target)
			}
			e.indent--
			e.line("}")
			e.sb.WriteByte('\n')
		}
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
		e.line("return (%s).len == (%s).len && ((%s).len == 0 || memcmp((%s).ptr, (%s).ptr, (%s).len) == 0);", a, b, a, a, b, a)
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
			// void has no Eq, Hash or Debug and @derive rejects it, so a void payload never reaches this witness.
			if v.Payload == nil || v.Payload == types.Void {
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
			// void has no Eq, Hash or Debug and @derive rejects it, so a void payload never reaches this witness.
			if v.Payload == nil || v.Payload == types.Void {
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

func (e *Emitter) emitSynthDebug(t *types.Type) {
	a := e.synthValAccess("self", t)
	switch t.Kind {
	case types.KindBool:
		e.line("printf(\"%%s\", (%s) ? \"true\" : \"false\");", a)
	case types.KindI8, types.KindI16, types.KindI32:
		e.line("printf(\"%%d\", (int)(%s));", a)
	case types.KindI64, types.KindIsize:
		e.line("printf(\"%%lld\", (long long)(%s));", a)
	case types.KindU8, types.KindU16, types.KindU32:
		e.line("printf(\"%%u\", (unsigned int)(%s));", a)
	case types.KindU64, types.KindUsize:
		e.line("printf(\"%%llu\", (unsigned long long)(%s));", a)
	case types.KindF32, types.KindF64:
		e.line("aster_print_float((double)(%s), %t);", a, t.Kind == types.KindF32)
	case types.KindStr:
		e.line("printf(\"\\\"%%.*s\\\"\", (int)(%s).len, (%s).ptr);", a, a)
	case types.KindStruct:
		e.line("printf(\"%s { \");", t.Name)
		for i, f := range t.Fields {
			if i > 0 {
				e.line("printf(\", \");")
			}
			e.line("printf(\"%s: \");", f.Name)
			impl := e.checked.LookupTraitImpl("Debug", f.Type)
			dbgSig := impl.Methods["debug_print"]
			fa := fmt.Sprintf("(%s).%s", a, MangleField(f.Name))
			if !passByValue(f.Type) {
				fa = "&" + fa
			}
			e.line("%s(%s);", e.fnCSymbol(dbgSig), fa)
		}
		e.line("printf(\" }\");")
	case types.KindEnum:
		e.line("switch ((%s).tag) {", a)
		e.indent++
		for i, v := range t.Variants {
			// void has no Eq, Hash or Debug and @derive rejects it, so a void payload never reaches this witness.
			if v.Payload == nil || v.Payload == types.Void {
				e.line("case %d: printf(\"%s.%s\"); break;", i, t.Name, v.Name)
			} else {
				impl := e.checked.LookupTraitImpl("Debug", v.Payload)
				dbgSig := impl.Methods["debug_print"]
				fa := fmt.Sprintf("(%s).%s", a, MangleField(v.Name))
				if !passByValue(v.Payload) {
					fa = "&" + fa
				}
				e.line("case %d: printf(\"%s.%s(\"); %s(%s); printf(\")\"); break;", i, t.Name, v.Name, e.fnCSymbol(dbgSig), fa)
			}
		}
		e.line("default: break;")
		e.indent--
		e.line("}")
	}
}

// emitWitnessInstances emits AsterTypeInfo, void* thunks, and static/exported TraitWitness tables.
func (e *Emitter) emitWitnessInstances(exportPub bool) {
	// 1. Descriptors: of the types with impls here (an exported type's is exported), and of the type arguments of calls.
	emitTI := func(t *types.Type) {
		if t != nil && !types.ContainsTypeParam(t) && t.Kind != types.KindVoid && t.Kind != types.KindInvalid {
			e.needTI(t, exportPub)
		}
	}
	for _, t := range e.checked.TypeOrder {
		if t.Pub && t.PkgPath == e.pkgName && (t.Kind == types.KindStruct || t.Kind == types.KindEnum) {
			emitTI(t) // its header declares it, for other packages to pass to generic code
		}
	}
	for _, impl := range e.checked.TraitImplOrder {
		if !impl.Imported && impl.Target.InstArgs == nil {
			emitTI(impl.Target)
		}
	}
	for _, eid := range slices.Sorted(maps.Keys(e.checked.GenericCalls)) { // sorted, so that every build emits the same C
		for _, ta := range e.checked.GenericCalls[eid] {
			emitTI(ta)
		}
	}
	e.sb.WriteByte('\n')

	// 2. Emit thunks + witness instances for every local TraitImpl. A thunk takes the table it is called through first.
	// Those of a concrete instance, such as Option<i32>: Eq, are emitted when something passes them to generic code.
	for _, impl := range e.checked.TraitImplOrder {
		if impl.Imported || types.ContainsTypeParam(impl.Target) || impl.Target.InstArgs != nil {
			continue // a witness table for an instance of type parameters is built at run time
		}
		linkage := "static "
		if exportPub && !impl.IsBuiltin && (impl.Target.Pub || impl.Target.PkgPath == "") {
			linkage = ""
		}
		e.emitWitnessTable(impl, linkage)
	}
}

// instanceWitness names the witness table of impl, a trait impl of a concrete instance of a generic type, emitting it
// on first use. Every package that uses it has its own.
func (e *Emitter) instanceWitness(impl *types.TraitImpl) string {
	name := MangleWitnessInst(e.pkgName, targetSym(e.pkgName, impl.Target), impl.Trait.Name)
	if !e.tiDone[name] {
		e.tiDone[name] = true
		saved, savedIndent := e.sb, e.indent
		e.sb, e.indent = &strings.Builder{}, 0
		e.emitWitnessTable(impl, "static ")
		e.witDefs.WriteString(e.sb.String())
		e.sb, e.indent = saved, savedIndent
	}
	return "(&" + name + ")"
}

// emitWitnessTable emits the thunks and the witness table of impl.
func (e *Emitter) emitWitnessTable(impl *types.TraitImpl, linkage string) {
	t := impl.Target
	ct := e.cType(t, false)
	tsym := targetSym(e.pkgName, t)
	for _, tm := range impl.Trait.Methods {
		sig := impl.Methods[tm.Name]
		thunkName := MangleThunk(e.pkgName, tsym, impl.Trait.Name, tm.Name)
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
		} else if tm.Return == types.Void {
			e.line("%s;", callStr)
		} else {
			e.line("return %s;", callStr)
		}
		e.indent--
		e.line("}")
	}

	var fields []string
	for _, tm := range impl.Trait.Methods {
		fields = append(fields, fmt.Sprintf(".m_%s = %s", tm.Name, MangleThunk(e.pkgName, tsym, impl.Trait.Name, tm.Name)))
	}
	if len(fields) == 0 {
		fields = []string{"NULL"}
	}
	e.line("%sconst %s %s = { %s };",
		linkage,
		e.witnessType(impl.Trait),
		MangleWitnessInst(e.pkgName, tsym, impl.Trait.Name),
		strings.Join(fields, ", "))
	e.sb.WriteByte('\n')
}

// emitSynthHash emits a built-in or derived Hash: numbers and text through the runtime, structs and enums by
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
		e.line("return aster_hash_bytes((%s).ptr, (%s).len);", a, a)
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
				// void has no Eq, Hash or Debug and @derive rejects it, so a void payload never reaches this witness.
				if v.Payload != nil && v.Payload != types.Void {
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
	case types.KindPtr, types.KindFn, types.KindRawPtr:
		return "(&aster_ti_ptr)"
	case types.KindSlice:
		return "(&aster_ti_slice)"
	case types.KindClosure:
		return "(&aster_ti_closure)"
	case types.KindOwnedFn:
		return "(&aster_ti_owned_fn)"
	case types.KindVoid:
		return "(&aster_ti_void)"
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
