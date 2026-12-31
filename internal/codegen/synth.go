package codegen

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"aster-lang/internal/types"
)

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
				f(impl, e.checked.Methods(impl)[tm.Name])
			}
		}
	}
}

// private reports whether only this package calls the methods of impl, which is not written in the source: those of a
// primitive type are in every package that uses them.
func private(impl *types.TraitImpl) bool {
	return impl.IsBuiltin || !impl.Target.Pub
}

// implMethod is the method called name of t's impl of the trait with this key.
func (e *Emitter) implMethod(trait string, t *types.Type, name string) *types.FnSig {
	return e.checked.Methods(e.checked.LookupTraitImpl(trait, t))[name]
}

func (e *Emitter) emitSynthesizedMethod(impl *types.TraitImpl, sig *types.FnSig, linkage string) {
	_, _, names := e.fnParts(sig, false)
	e.sb.WriteString(linkage)
	e.emitFnProto(sig, false)
	e.sb.WriteString(" {\n")
	e.indent++
	for _, name := range names {
		e.line("(void)%s;", name)
	}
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
	case "Decode":
		e.emitArrayDecode(impl.Target, sig, false)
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
			if e.inlineStd {
				e.privateSyms = append(e.privateSyms, name)
			}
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
				if e.inlineStd && tm.LocalID > 0 {
					e.privateSyms = append(e.privateSyms, name)
				}
				linkage := "static "
				decl := linkage + e.fnProtoString(g, name, false) + ";\n"
				if e.perType && tm.LocalID == 0 {
					linkage, decl = "", "" // the header declares it, for the versions that other packages make of what calls it
				}
				add(name, decl, func() { e.emitInferredMethod(gi, g, linkage) })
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
		return fmt.Sprintf("(*%s)", mangleLocal(name))
	}
	return mangleLocal(name)
}

// partOf is the type and name of field or variant i of t.
func partOf(t *types.Type, i int) (*types.Type, string) {
	if t.Kind == types.KindStruct {
		return t.Fields[i].Type, t.Fields[i].Name
	}
	return t.Variants[i].Payload, t.Variants[i].Name
}

// emitEqBody emits the body of Eq.eq for struct or enum t, shared between concrete and generic impls.
func (e *Emitter) emitEqBody(t *types.Type, tagA, tagB string, part func(i int) string) {
	if t.Kind == types.KindStruct {
		if len(t.Fields) == 0 {
			e.line("return true;")
			return
		}
		var conds []string
		for i := range t.Fields {
			conds = append(conds, part(i))
		}
		e.line("return %s;", strings.Join(conds, " && "))
		return
	}
	e.line("if (%s != %s) return false;", tagA, tagB)
	if !t.HasPayloads() {
		e.line("return true;")
		return
	}
	e.line("switch (%s) {", tagA)
	e.indent++
	for i, v := range t.Variants {
		if v.Payload == nil || v.Payload == types.Unit {
			e.line("case %d: return true;", i)
		} else {
			e.line("case %d: return %s;", i, part(i))
		}
	}
	e.line("default: return false;")
	e.indent--
	e.line("}")
}

// emitHashBody emits the body of Hash.hash for struct or enum t, shared between concrete and generic impls.
func (e *Emitter) emitHashBody(t *types.Type, tag string, part func(i int) string) {
	if t.Kind == types.KindStruct {
		e.line("uint64_t h = aster_hash_u64(%d);", len(t.Fields))
		for i := range t.Fields {
			e.line("h = aster_hash_mix(h, %s);", part(i))
		}
		e.line("return h;")
		return
	}
	e.line("uint64_t h = aster_hash_u64((uint64_t)%s);", tag)
	if t.HasPayloads() {
		e.line("switch (%s) {", tag)
		for i, v := range t.Variants {
			if v.Payload != nil && v.Payload != types.Unit {
				e.line("case %d: h = aster_hash_mix(h, %s); break;", i, part(i))
			}
		}
		e.line("default: break;")
		e.line("}")
	}
	e.line("return h;")
}

// emitCloneBody emits the body of Clone.clone for struct or enum t, shared between concrete (outRet=false)
// and generic (outRet=true) impls.
func (e *Emitter) emitCloneBody(t *types.Type, selfVal, tag string, outRet bool, part func(i int) string) {
	if t.Kind == types.KindStruct {
		if outRet {
			for i := range t.Fields {
				e.line("%s;", part(i))
			}
			if len(t.Fields) == 0 {
				e.line("(void)out_ret; (void)%s;", selfVal)
			}
			return
		}
		var parts []string
		for i, f := range t.Fields {
			parts = append(parts, fmt.Sprintf(".%s = %s", mangleField(f.Name), part(i)))
		}
		if len(parts) == 0 {
			e.line("return (%s){ 0 };", e.cType(t, false))
		} else {
			e.line("return (%s){ %s };", e.cType(t, false), strings.Join(parts, ", "))
		}
		return
	}
	if outRet {
		e.line("*(uint32_t*)out_ret = %s;", tag)
		e.line("switch (%s) {", tag)
		for i, v := range t.Variants {
			if v.Payload != nil && v.Payload != types.Unit {
				e.line("case %d: %s; break;", i, part(i))
			}
		}
		e.line("default: break;")
		e.line("}")
		return
	}
	if !t.HasPayloads() {
		e.line("return %s;", selfVal)
		return
	}
	e.line("switch (%s) {", tag)
	e.indent++
	for i, v := range t.Variants {
		if v.Payload == nil || v.Payload == types.Unit {
			e.line("case %d: return (%s){ .tag = %d };", i, e.cType(t, false), i)
		} else {
			e.line("case %d: return (%s){ .tag = %d, .%s = %s };", i, e.cType(t, false), i, mangleField(v.Name), part(i))
		}
	}
	e.line("default: return %s;", selfVal)
	e.indent--
	e.line("}")
}

func (e *Emitter) concretePartArg(base string, pt *types.Type, member string) string {
	val := fmt.Sprintf("(%s).%s", base, mangleField(member))
	if !passByValue(pt) {
		return "&" + val
	}
	return val
}

func (e *Emitter) concreteElemArg(base string, elemT *types.Type) string {
	val := fmt.Sprintf("(%s).data[_i]", base)
	if !passByValue(elemT) {
		return "&" + val
	}
	return val
}

func (e *Emitter) emitArrayEq(t *types.Type, compare func() string) {
	if t.ArrayLen > 0 {
		e.line("for (size_t _i = 0; _i < %d; _i++) {", t.ArrayLen)
		e.indent++
		e.line("if (!%s) return false;", compare())
		e.indent--
		e.line("}")
	}
	e.line("return true;")
}

func (e *Emitter) emitSynthEq(t *types.Type) {
	a := e.synthValAccess("self", t)
	b := e.synthValAccess("other", t)
	switch t.Kind {
	case types.KindStr:
		e.line("return aster_str_eq(%s, %s);", a, b)
	case types.KindArray:
		e.emitArrayEq(t, func() string {
			eqSig := e.implMethod("Eq", t.Elem, "eq")
			return fmt.Sprintf("%s(%s, %s)", e.fnCSymbol(eqSig), e.concreteElemArg(a, t.Elem), e.concreteElemArg(b, t.Elem))
		})
	case types.KindStruct, types.KindEnum:
		e.emitEqBody(t, fmt.Sprintf("(%s).tag", a), fmt.Sprintf("(%s).tag", b), func(i int) string {
			pt, member := partOf(t, i)
			eqSig := e.implMethod("Eq", pt, "eq")
			return fmt.Sprintf("%s(%s, %s)", e.fnCSymbol(eqSig), e.concretePartArg(a, pt, member), e.concretePartArg(b, pt, member))
		})
	default:
		e.line("return (%s) == (%s);", a, b)
	}
}

// cloneCall is the C expression for a clone of arg, a part of type t.
func (e *Emitter) cloneCall(t *types.Type, arg string) string {
	if t == types.Unit {
		return "0" // its clone returns nothing in C
	}
	return fmt.Sprintf("%s(%s)", e.fnCSymbol(e.implMethod("Clone", t, "clone")), arg)
}

func (e *Emitter) emitSynthClone(t *types.Type) {
	a := e.synthValAccess("self", t)
	switch t.Kind {
	case types.KindArray:
		ct := e.cType(t, false)
		if t.ArrayLen == 0 {
			e.line("return (%s){ 0 };", ct)
			return
		}
		e.line("%s _out;", ct)
		e.line("for (size_t _i = 0; _i < %d; _i++) {", t.ArrayLen)
		e.indent++
		e.line("_out.data[_i] = %s;", e.cloneCall(t.Elem, e.concreteElemArg(a, t.Elem)))
		e.indent--
		e.line("}")
		e.line("return _out;")
	case types.KindStruct, types.KindEnum:
		e.emitCloneBody(t, a, fmt.Sprintf("(%s).tag", a), false, func(i int) string {
			pt, member := partOf(t, i)
			return e.cloneCall(pt, e.concretePartArg(a, pt, member))
		})
	case types.KindStr:
		e.line("return aster_str_retain(%s);", a)
	case types.KindUnit:
		e.line("(void)%s;", a) // a function that returns a unit is void in C
	default:
		e.line("return %s;", a)
	}
}

func (e *Emitter) emitSynthHash(t *types.Type) {
	a := e.synthValAccess("self", t)
	switch t.Kind {
	case types.KindStr:
		e.line("return aster_str_hash(%s);", a)
	case types.KindArray:
		e.line("uint64_t h = aster_hash_u64(%d);", t.ArrayLen)
		if t.ArrayLen > 0 {
			hSig := e.implMethod("Hash", t.Elem, "hash")
			e.line("for (size_t _i = 0; _i < %d; _i++) {", t.ArrayLen)
			e.indent++
			e.line("h = aster_hash_mix(h, %s(%s));", e.fnCSymbol(hSig), e.concreteElemArg(a, t.Elem))
			e.indent--
			e.line("}")
		}
		e.line("return h;")
	case types.KindStruct, types.KindEnum:
		e.emitHashBody(t, fmt.Sprintf("(%s).tag", a), func(i int) string {
			pt, member := partOf(t, i)
			hSig := e.implMethod("Hash", pt, "hash")
			return fmt.Sprintf("%s(%s)", e.fnCSymbol(hSig), e.concretePartArg(a, pt, member))
		})
	default:
		e.line("return aster_hash_u64((uint64_t)(%s));", a)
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
		pushStr: e.fnCSymbol(e.implMethod(tr.Key(), types.Str, name)),
		builder: mangleLocal(sig.Params[1].Name),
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

func (e *Emitter) emitArrayDisplay(t *types.Type, w *displayWriter, writeElem func() string) {
	w.text = "["
	w.flush()
	if t.ArrayLen > 0 {
		e.line("for (size_t _i = 0; _i < %d; _i++) {", t.ArrayLen)
		e.indent++
		e.line("if (_i > 0) { %s(aster_str_lit(\", \", 2), %s); }", w.pushStr, w.builder)
		e.line("%s;", writeElem())
		e.indent--
		e.line("}")
	}
	w.text = "]"
	w.flush()
}

func (e *Emitter) emitArrayEncode(sig *types.FnSig, t *types.Type, encodeElem func(out string) string) {
	out := mangleLocal(sig.Params[1].Name)
	event := sig.Params[1].Type.FnParams[0].Type
	ct := e.cType(event, false)
	listIdx := slices.IndexFunc(event.Variants, func(v types.VariantInfo) bool { return v.Name == "List" })
	endIdx := slices.IndexFunc(event.Variants, func(v types.VariantInfo) bool { return v.Name == "EndList" })
	evList := fmt.Sprintf("&(%s){ .tag = %d, .%s = (size_t)%dULL }", ct, listIdx, mangleField("List"), t.ArrayLen)
	e.line("%s;", closureCallExpr(out, []string{"void*"}, []string{evList}))
	if t.ArrayLen > 0 {
		e.line("for (size_t _i = 0; _i < %d; _i++) {", t.ArrayLen)
		e.indent++
		e.line("%s;", encodeElem(out))
		e.indent--
		e.line("}")
	}
	evEnd := fmt.Sprintf("&(%s){ .tag = %d }", ct, endIdx)
	e.line("%s;", closureCallExpr(out, []string{"void*"}, []string{evEnd}))
}

// emitArrayDecode writes the body of sig, the core.Decode.decode of array t: core.read_array reads the elements into the
// result. In generic code the result is at out_ret, if generic. The Decode of other types is written as Aster code
// (types/decode.go).
func (e *Emitter) emitArrayDecode(t *types.Type, sig *types.FnSig, generic bool) {
	read, ret, elem := e.checked.ReadArray, sig.Return, []*types.Type{t.Elem}
	var items, place string
	if generic {
		place = fmt.Sprintf("((uint8_t*)out_ret + %s)", payloadOffset(e.typeInfoExpr(ret)))
		items = place
	} else {
		e.line("%s _r;", e.cType(ret, false))
		items = fmt.Sprintf("&_r.%s", mangleField("Ok"))
		place = fmt.Sprintf("&_r.%s", mangleField("Err"))
	}
	args := e.hiddenArgs(read.TypeParams, elem)
	args = append(args, fmt.Sprintf("(%s)%s", e.cParamType(read.Params[0], false), items), strconv.FormatInt(t.ArrayLen, 10))
	for i, p := range sig.Params {
		arg := mangleLocal(p.Name)
		if i == 0 {
			arg = "&" + arg // read_array borrows it
		}
		args = append(args, arg)
	}
	e.line("%s _e = %s(%s);", e.cType(read.Return, false), e.genericFn(read, elem), strings.Join(args, ", "))
	e.line("if (_e.tag == 1) memcpy(%s, &_e.%s, sizeof(_e.%s));", place, mangleField("Err"), mangleField("Err"))
	if generic {
		e.line("*(uint32_t*)out_ret = _e.tag;")
		return
	}
	e.line("_r.tag = _e.tag;")
	e.line("return _r;")
}

func (e *Emitter) emitSynthDisplay(impl *types.TraitImpl, sig *types.FnSig) {
	t := impl.Target
	a := e.synthValAccess("self", t)
	w := e.newDisplayWriter(impl.Trait, sig)
	if t.Kind == types.KindArray {
		e.emitArrayDisplay(t, w, func() string {
			write := e.implMethod(impl.Trait.Key(), t.Elem, sig.Name)
			return fmt.Sprintf("%s(%s, %s)", e.fnCSymbol(write), e.concreteElemArg(a, t.Elem), w.builder)
		})
		return
	}
	w.value(t, t.Name, fmt.Sprintf("(%s).tag", a), func(i int) string {
		pt, member := partOf(t, i)
		write := e.implMethod(impl.Trait.Key(), pt, sig.Name)
		return fmt.Sprintf("%s(%s, %s)", e.fnCSymbol(write), e.concretePartArg(a, pt, member), w.builder)
	})
}

func (e *Emitter) emitSynthEncode(impl *types.TraitImpl, sig *types.FnSig) {
	t := impl.Target
	a := e.synthValAccess("self", t)
	if t.Kind == types.KindArray {
		e.emitArrayEncode(sig, t, func(out string) string {
			enc := e.implMethod(impl.Trait.Key(), t.Elem, sig.Name)
			return fmt.Sprintf("%s(%s, %s)", e.fnCSymbol(enc), e.concreteElemArg(a, t.Elem), out)
		})
		return
	}
	e.encodeValue(sig, t, t.Name, fmt.Sprintf("(%s).tag", a), func(i int, out string) string {
		pt, member := partOf(t, i)
		encode := e.implMethod(impl.Trait.Key(), pt, sig.Name)
		return fmt.Sprintf("%s(%s, %s)", e.fnCSymbol(encode), e.concretePartArg(a, pt, member), out)
	})
}

// encodeValue writes the body of sig, a core.Encode.encode that the compiler writes, for a value of type t that is called
// name where it is declared. tag is the C expression for an enum's variant, and part gives the C call that encodes the
// field or payload with index i to out.
func (e *Emitter) encodeValue(sig *types.FnSig, t *types.Type, name, tag string, part func(i int, out string) string) {
	out := mangleLocal(sig.Params[1].Name)
	event := sig.Params[1].Type.FnParams[0].Type
	ct := e.cType(event, false)
	say := func(variant, text string) {
		i := slices.IndexFunc(event.Variants, func(v types.VariantInfo) bool { return v.Name == variant })
		payload := ""
		if event.Variants[i].Payload != nil {
			payload = fmt.Sprintf(", .%s = aster_str_lit(%s, %d)", mangleField(variant), quoteCString(text), len(text))
		}
		ev := fmt.Sprintf("&(%s){ .tag = %d%s }", ct, i, payload)
		e.line("%s;", closureCallExpr(out, []string{"void*"}, []string{ev}))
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

// emitInferredGeneric emits the methods of inferred impls of pub generic types and arrays, or declares them in the
// header. Those of private types are emitted on first use.
func (e *Emitter) emitInferredGeneric(header bool) {
	emit := func(gi *types.GenericImpl, g *types.FnSig) {
		if header {
			e.line("%s;", e.fnProtoString(g, e.fnCSymbol(g), false))
		} else {
			e.emitInferredMethod(gi, g, "")
		}
	}
	for _, gi := range e.checked.ArrayImpls {
		emit(gi, gi.Methods[0])
	}
	for _, tm := range e.checked.Templates {
		if !tm.Pub {
			continue
		}
		for _, gi := range tm.Written() {
			for _, g := range gi.Methods {
				emit(gi, g)
			}
		}
	}
}

// emitInferredMethod emits method g of gi, an inferred impl of a generic type, compiled once like the others: a part
// whose type mentions a type parameter is reached through the descriptor, and every part's method is called through its
// witness table.
func (e *Emitter) emitInferredMethod(gi *types.GenericImpl, g *types.FnSig, linkage string) {
	_, _, names := e.fnParts(g, false)
	e.genericDef(g, linkage, func() {
		e.indent++
		for _, name := range names {
			e.line("(void)%s;", name)
		}
		e.tparams = gi.Params
		e.withDescriptors(func() { e.inferredBody(gi, g) })
		e.tparams = nil
		e.indent--
	})
}

// inferredBody writes the body of method g of gi, an inferred impl.
func (e *Emitter) inferredBody(gi *types.GenericImpl, g *types.FnSig) {
	t := gi.Target
	tr := gi.Trait
	call := func(pt *types.Type, args ...string) string {
		w := e.witnessExpr(pt, tr)
		return fmt.Sprintf("%s->m_%s(%s)", w, g.Name, strings.Join(append([]string{w}, args...), ", "))
	}
	partAddr := func(base string, i int) string {
		if t.Kind == types.KindEnum {
			return fmt.Sprintf("((uint8_t*)%s + %s)", base, payloadOffset(e.typeInfoExpr(t)))
		}
		f := t.Fields[i]
		at := e.fieldPlace(t, base, f.Name)
		if opaque(f.Type) {
			return at
		}
		return "&" + at
	}
	tag := func(base string) string { return fmt.Sprintf("(*(const uint32_t*)%s)", base) }
	self, other := mangleLocal("self"), mangleLocal("other")

	if t.Kind == types.KindArray {
		offset := " + _i * " + e.typeInfoExpr(t.Elem) + "->size"
		switch tr.Name {
		case "Eq":
			e.emitArrayEq(t, func() string {
				return call(t.Elem, "(const uint8_t*)"+self+offset, "(const uint8_t*)"+other+offset)
			})
		case "Clone":
			if t.ArrayLen == 0 {
				e.line("*(uint8_t*)out_ret = 0;")
			} else {
				e.line("for (size_t _i = 0; _i < %d; _i++) {", t.ArrayLen)
				e.indent++
				e.line("%s;", call(t.Elem, "(uint8_t*)out_ret"+offset, "(const uint8_t*)"+self+offset))
				e.indent--
				e.line("}")
			}
		case "Hash":
			e.line("uint64_t h = aster_hash_u64(%d);", t.ArrayLen)
			if t.ArrayLen > 0 {
				e.line("for (size_t _i = 0; _i < %d; _i++) {", t.ArrayLen)
				e.indent++
				e.line("h = aster_hash_mix(h, %s);", call(t.Elem, "(const uint8_t*)"+self+offset))
				e.indent--
				e.line("}")
			}
			e.line("return h;")
		case "Encode":
			e.emitArrayEncode(g, t, func(out string) string {
				return call(t.Elem, "(const uint8_t*)"+self+offset, out)
			})
		case "Decode":
			e.emitArrayDecode(t, g, true)
		case "Display":
			w := e.newDisplayWriter(tr, g)
			e.emitArrayDisplay(t, w, func() string {
				return call(t.Elem, "(const uint8_t*)"+self+offset, w.builder)
			})
		}
		return
	}

	switch tr.Name {
	case "Eq":
		e.emitEqBody(t, tag(self), tag(other), func(i int) string {
			pt, _ := partOf(t, i)
			return call(pt, partAddr(self, i), partAddr(other, i))
		})
	case "Clone":
		e.emitCloneBody(t, self, tag(self), true, func(i int) string {
			pt, _ := partOf(t, i)
			return call(pt, partAddr("out_ret", i), partAddr(self, i))
		})
	case "Hash":
		e.emitHashBody(t, tag(self), func(i int) string {
			pt, _ := partOf(t, i)
			return call(pt, partAddr(self, i))
		})
	case "Encode":
		e.encodeValue(g, t, t.BaseName, tag(self), func(i int, out string) string {
			pt, _ := partOf(t, i)
			return call(pt, partAddr(self, i), out)
		})
	case "Display":
		w := e.newDisplayWriter(tr, g)
		w.value(t, t.BaseName, tag(self), func(i int) string {
			pt, _ := partOf(t, i)
			return call(pt, partAddr(self, i), w.builder)
		})
	}
	for _, p := range gi.Params {
		e.line("(void)%s;", e.typeInfoExpr(p))
	}
}
