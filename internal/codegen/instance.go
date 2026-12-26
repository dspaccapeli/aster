package codegen

import (
	"fmt"
	"strings"

	"aster-lang/internal/ast"
	"aster-lang/internal/types"
)

// The methods of a generic struct are compiled once, in the package that declares it (D3). Inside generic code an
// instance whose arguments mention type parameters, such as Vec<T>, is opaque: a pointer to its bytes. If its layout
// does not depend on them, as Vec<T>'s does not (a pointer and two sizes), the code reads its fields through a C struct
// with the type parameters erased; otherwise through the offsets in its descriptor. Concrete code calls a method of a
// concrete instance, such as Vec<i32>.push, through a small wrapper with the instance's C types, which passes the
// arguments' descriptors and witness tables to the one compiled body.

// layoutDepends reports whether the size or the offsets of t's parts depend on a type parameter.
func layoutDepends(t *types.Type) bool {
	switch {
	case t == nil:
		return false
	case t.Kind == types.KindTypeParam:
		return true
	case t.Kind == types.KindEnum:
		return types.ContainsTypeParam(t) // generic code knows an enum of T through its descriptor only
	case t.Kind == types.KindStruct && t.InstArgs != nil:
		for _, f := range t.Fields {
			if layoutDepends(f.Type) {
				return true
			}
		}
	}
	return false
}

// fixed reports whether t is an opaque struct whose layout does not depend on its type parameters, so that generic code
// can reach its fields through a C struct.
func fixed(t *types.Type) bool {
	return t != nil && t.Kind == types.KindStruct && opaque(t) && !layoutDepends(t)
}

// valCType is the C type of an expression of type t: a pointer to the storage for an opaque value.
func (e *Emitter) valCType(t *types.Type) string {
	if opaque(t) {
		return "void*"
	}
	return e.cType(t, false)
}

// fieldPlace renders field f of the opaque struct value at base (a pointer): a pointer to it if the field is opaque
// too, else the field as a C lvalue.
func (e *Emitter) fieldPlace(st *types.Type, base, name string) string {
	f, idx := st.FieldByName(name)
	var at string
	if fixed(st) && !opaque(f.Type) {
		return fmt.Sprintf("(((%s*)(%s))->%s)", e.cType(st, false), base, MangleField(name))
	}
	if fixed(st) {
		at = fmt.Sprintf("(&((%s*)(%s))->%s)", e.cType(st, false), base, MangleField(name))
	} else {
		at = fmt.Sprintf("((uint8_t*)(%s) + %s->layout->off[%d])", base, e.typeInfoExpr(st), idx)
	}
	if opaque(f.Type) {
		return "((void*)" + at + ")"
	}
	return fmt.Sprintf("(*(%s*)%s)", e.cType(f.Type, false), at)
}

// renderOpaqueStructLit builds a struct value whose layout depends on a type parameter, in storage of its descriptor's
// size, and returns a pointer to it.
func (e *Emitter) renderOpaqueStructLit(eid ast.ExprID, ex ast.Expr) string {
	st := e.checked.ExprTypes[eid]
	ids := make([]ast.ExprID, len(ex.Fields))
	for i, fi := range ex.Fields {
		ids[i] = fi.Expr
	}
	vals := e.renderOrdered(ids, func(i int) (string, string) {
		return e.renderExpr(ids[i]), e.valCType(e.checked.ExprTypes[ids[i]])
	})
	buf := e.freshTmp("sl")
	e.preStmts = append(e.preStmts, e.opaqueStorage(st, buf))
	for i, fi := range ex.Fields {
		f, _ := st.FieldByName(fi.Name)
		place := e.fieldPlace(st, buf, fi.Name)
		if opaque(f.Type) {
			e.preStmts = append(e.preStmts, fmt.Sprintf("memcpy(%s, %s, %s->size);", place, vals[i], e.typeInfoExpr(f.Type)))
		} else {
			e.preStmts = append(e.preStmts, fmt.Sprintf("%s = %s;", place, vals[i]))
		}
	}
	for _, d := range e.checked.Defaulted[eid] {
		e.preStmts = append(e.preStmts, fmt.Sprintf("%s = %s;", e.fieldPlace(st, buf, d.Name), e.renderConst(d.Type, d.Value)))
	}
	return buf
}

// opaqueStorage declares name as storage for a value of opaque type t, aligned for any type. In a release build a small
// value gets a buffer of a fixed size: the C compiler can keep it in registers in a version for one type, which it cannot
// do with an array whose size it only finds out after it has inlined the body.
func (e *Emitter) opaqueStorage(t *types.Type, name string) string {
	size := e.typeInfoExpr(t) + "->size"
	if e.perType {
		return fmt.Sprintf("ASTER_STORAGE(%s, %s);", name, size)
	}
	return fmt.Sprintf("_Alignas(max_align_t) uint8_t %s[%s];", name, size)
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

// instanceFn names the C function for method s of a concrete instance, emitting it on first use: a wrapper with the
// instance's C types that calls the generic method compiled once.
func (e *Emitter) instanceFn(s *types.FnSig) string {
	name := "aster_IW_" + sanitizeIdent(e.cType(s.OwnerType, false)) + "_" + traitSym(s.PkgPath, s.TraitPkg, s.TraitName) + "_" + sanitizeIdent(s.Name)
	if e.wrappers[name] {
		return name
	}
	e.wrappers[name] = true
	g := s.Generic
	proto := "static " + e.fnProtoString(s, name, false)
	fmt.Fprintf(&e.wrapProtos, "%s;\n", proto)

	var args []string
	args = append(args, e.hiddenArgs(g.TypeParams, s.TypeArgs)...)
	var pre, post []string
	ret := ""
	switch {
	case opaque(g.Return):
		pre = append(pre, fmt.Sprintf("%s r;", e.cType(s.Return, false)))
		args = append(args, "&r")
		if s.Return != types.Unit {
			post = append(post, "return r;")
		}
	case g.Return.Kind == types.KindSlice && e.cType(g.Return, false) != e.cType(s.Return, false):
		ret = fmt.Sprintf("%s s = ", e.cType(g.Return, false))
		post = append(post, fmt.Sprintf("return (%s){ .ptr = s.ptr, .len = s.len };", e.cType(s.Return, false)))
	case genericPtr(g.Return):
		ret = fmt.Sprintf("return (%s)", e.cType(s.Return, false))
	case g.Return != types.Unit:
		ret = "return "
	}
	for i := range s.Params {
		p := sigParam(s, i)
		gp := sigParam(g, i)
		v := MangleLocal(p.Name)
		switch {
		case opaque(gp.Type):
			if !e.paramIsPtr(p, false) {
				v = "&" + v
			}
		case gp.Type.Kind == types.KindSlice && e.cType(gp.Type, false) != e.cType(p.Type, false):
			gct := e.cType(gp.Type, false)
			if p.Mode == ast.ModeInout {
				v = fmt.Sprintf("(%s*)%s", gct, v)
			} else {
				v = fmt.Sprintf("(%s){ .ptr = %s.ptr, .len = %s.len }", gct, v, v)
			}
		}
		if genericPtr(gp.Type) {
			v = fmt.Sprintf("(%s)%s", e.cParamType(gp, false), v)
		}
		args = append(args, v)
	}
	if s.CallLine() {
		args = append(args, "_file", "_line")
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "%s {\n", proto)
	for _, l := range pre {
		fmt.Fprintf(&sb, "    %s\n", l)
	}
	fmt.Fprintf(&sb, "    %s%s(%s);\n", ret, e.concreteFn(g, s.TypeArgs), strings.Join(args, ", "))
	for _, l := range post {
		fmt.Fprintf(&sb, "    %s\n", l)
	}
	sb.WriteString("}\n\n")
	e.wrapDefs.WriteString(sb.String())
	return name
}

// genericCall renders a call of g, a function or method compiled once, with targs for its type parameters. args are the
// expressions for its parameters in order, a method's receiver first, and tail is passed after them.
func (e *Emitter) genericCall(g *types.FnSig, targs []*types.Type, args []ast.ExprID, tail ...string) string {
	cargs := e.hiddenArgs(g.TypeParams, targs)
	retTmp := ""
	if opaque(g.Return) {
		retT := e.checked.Substitute(g.Return, targs)
		retTmp = e.freshTmp("gret")
		if opaque(retT) {
			e.preStmts = append(e.preStmts, e.opaqueStorage(retT, retTmp))
			cargs = append(cargs, retTmp)
		} else {
			e.preStmts = append(e.preStmts, fmt.Sprintf("%s %s;", e.cType(retT, false), retTmp))
			cargs = append(cargs, "&"+retTmp)
		}
	}
	cargs = append(cargs, e.renderOrdered(args, func(i int) (string, string) {
		arg, p := args[i], sigParam(g, i)
		ct := e.cParamType(p, false)
		switch {
		case opaque(p.Type):
			return e.renderGenericValueArg(arg, p), ct
		case p.Type.Kind == types.KindSlice:
			return e.renderGenericSliceArg(arg, p), ct
		case genericPtr(p.Type):
			// A Ptr mentioning a type parameter (such as Ptr<Holder<T>>, Ptr<Ptr<T>>, or inout Ptr<T>) has an erased
			// pointer type in generic code that differs from the caller's concrete pointer type: C converts it only
			// with an explicit cast.
			return fmt.Sprintf("((%s)%s)", ct, e.renderCallArg(arg, p, false)), ct
		}
		return e.renderCallArg(arg, p, false), ct
	})...)
	cargs = append(cargs, tail...)
	call := fmt.Sprintf("%s(%s)", e.genericFn(g, targs), strings.Join(cargs, ", "))
	if retTmp != "" {
		e.preStmts = append(e.preStmts, call+";")
		return retTmp
	}
	if g.Return.Kind == types.KindSlice {
		if want := e.cType(e.checked.Substitute(g.Return, targs), false); want != e.cType(g.Return, false) {
			tmp := e.freshTmp("gsl")
			e.preStmts = append(e.preStmts, fmt.Sprintf("%s %s = %s;", e.cType(g.Return, false), tmp, call))
			return fmt.Sprintf("((%s){ .ptr = %s.ptr, .len = %s.len })", want, tmp, tmp)
		}
	}
	if genericPtr(g.Return) {
		return fmt.Sprintf("((%s)%s)", e.cType(e.checked.Substitute(g.Return, targs), false), call)
	}
	return call
}

// genericPtr reports whether t is a Ptr that mentions a type parameter. Its C type in generic code may point to an
// erased struct (such as Holder_void*) or be void** (for Ptr<Ptr<T>> or inout Ptr<T>), differing from the caller's
// concrete pointer type.
func genericPtr(t *types.Type) bool {
	return t.Kind == types.KindPtr && types.ContainsTypeParam(t)
}

// callsGeneric reports whether a call of s, a method of an instance, goes straight to the generic method: when the
// instance's arguments mention type parameters, so that the code making the call is generic itself, or when the call is
// one that the versions of such code make to versions of their own.
func (e *Emitter) callsGeneric(s *types.FnSig) bool {
	if s == nil || s.Generic == nil {
		return false
	}
	for _, a := range s.TypeArgs {
		if types.ContainsTypeParam(a) {
			return true
		}
	}
	return e.passed(s.Generic, s.TypeArgs)
}

// localWitness builds, on entry to the function being emitted, the witness table of impl for an instance whose
// arguments mention type parameters, such as Clone for Entry<K, V> inside a generic function. The table is followed by
// what the generic impl's methods need besides their arguments: the descriptors and witness tables of its type
// parameters, which the impl's adapter functions read back.
func (e *Emitter) localWitness(impl *types.TraitImpl) string {
	key := "w:" + impl.Trait.Key() + ":" + impl.Target.String()
	if name, ok := e.descs.names[key]; ok {
		return name
	}
	var ctx []string
	kinds := "" // a 't' for each descriptor in ctx, a 'w' for each witness table
	for _, m := range impl.Methods {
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
		g := impl.Methods[m.Name].Generic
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
	name := "aster_" + SanitizePkgName(g.PkgPath) + "_WA_" + sanitizeIdent(g.OwnerType.BaseName) + "_" + traitSym(g.PkgPath, g.TraitPkg, g.TraitName) + "_" + sanitizeIdent(g.Name)
	if e.wrappers[name] {
		return name
	}
	e.wrappers[name] = true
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
		if decl.Return == types.SelfType {
			args = append(args, "out_ret")
		}
		for i := range decl.Params {
			args = append(args, fmt.Sprintf("a%d", i))
		}
		call := fmt.Sprintf("%s(%s)", e.fnCSymbol(g), strings.Join(args, ", "))
		if decl.Return == types.Unit || decl.Return == types.SelfType {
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

// aside returns the C that emit writes at the top level, whatever is being emitted now.
func (e *Emitter) aside(emit func()) string {
	saved, savedIndent := e.sb, e.indent
	e.sb, e.indent = &strings.Builder{}, 0
	emit()
	text := e.sb.String()
	e.sb, e.indent = saved, savedIndent
	return text
}

// witnessFnProto is the prototype of a function stored in a witness table for trait method m.
func (e *Emitter) witnessFnProto(m *types.FnSig, name string) string {
	retC := e.cReturnType(m.Return, false)
	params := []string{"const void* _w"}
	if m.Return == types.SelfType {
		retC = "void"
		params = append(params, "void* out_ret")
	}
	for i, p := range m.Params {
		pn := fmt.Sprintf("a%d", i)
		switch {
		case p.Type == types.SelfType && p.Mode == ast.ModeLet:
			params = append(params, "const void* "+pn)
		case p.Type == types.SelfType:
			params = append(params, "void* "+pn)
		default:
			params = append(params, e.cParamType(p, false)+" "+pn)
		}
	}
	return fmt.Sprintf("%s %s(%s)", retC, name, strings.Join(params, ", "))
}

// dropGName names the function that drops any instance of generic struct base of package pkg, given its descriptor.
func dropGName(pkg, base string) string {
	return "aster_" + SanitizePkgName(pkg) + "_DG_" + sanitizeIdent(base)
}

// emitTemplateDrops emits, for each generic struct declared here, the function that drops an instance known through its
// descriptor: the struct's Drop, then its fields in reverse order. The descriptor's layout gives the type arguments and
// the fields' offsets.
func (e *Emitter) emitTemplateDrops(header, privProtos bool) {
	for _, tm := range e.checked.Templates {
		self := tm.Self
		if self == nil || self == types.Invalid || (tm.Enum && self.DropFn == nil) {
			continue // a generic enum's descriptor drops it through aster_drop_enum unless it has a Drop of its own
		}
		linkage := "static "
		if tm.Pub {
			linkage = ""
		}
		proto := fmt.Sprintf("%svoid %s(const AsterTypeInfo* _ti, void* self)", linkage, dropGName(e.pkgName, tm.Name))
		if header {
			if tm.Pub {
				e.line("%s;", proto)
			}
			continue
		}
		if privProtos {
			if !tm.Pub {
				e.line("%s;", proto)
			}
			continue
		}
		e.line("%s {", proto)
		e.indent++
		first := 0 // a struct's descriptor holds its type arguments; an enum's, its payloads and then those
		if tm.Enum {
			first = len(self.Variants)
		}
		for i, a := range self.InstArgs {
			e.line("const AsterTypeInfo* %s = _ti->layout->args[%d];", e.typeInfoExpr(a), first+i)
		}
		e.tparams = self.InstArgs
		e.withDescriptors(func() {
			if self.DropFn != nil {
				e.line("%s(%s);", e.fnCSymbol(self.DropFn.Generic), strings.Join(append(e.hiddenArgs(self.DropFn.Generic.TypeParams, self.DropFn.TypeArgs), "self"), ", "))
			}
			if tm.Enum {
				e.line("aster_drop_enum(_ti, self);")
			}
			for i := len(self.Fields) - 1; i >= 0; i-- {
				f := self.Fields[i]
				if !f.Type.NeedsDrop() {
					continue
				}
				at := fmt.Sprintf("((uint8_t*)self + _ti->layout->off[%d])", i)
				if !opaque(f.Type) {
					at = fmt.Sprintf("((%s*)%s)", e.cType(f.Type, false), at)
				}
				e.line("%s", e.dropPlaceStmt(f.Type, at))
			}
			for _, a := range self.InstArgs {
				e.line("(void)%s;", e.typeInfoExpr(a))
			}
		})
		e.tparams = nil
		e.indent--
		e.line("}")
		e.sb.WriteByte('\n')
	}
}

// emitInferredGeneric emits the methods of the inferred impls of each pub generic struct or enum declared here, or
// declares them in the header. Those of the others are emitted on first use.
func (e *Emitter) emitInferredGeneric(header bool) {
	for _, tm := range e.checked.Templates {
		if !tm.Pub {
			continue
		}
		for _, gi := range tm.Written() {
			for _, g := range gi.Methods {
				if header {
					e.line("%s;", e.fnProtoString(g, e.fnCSymbol(g), false))
				} else {
					e.emitInferredMethod(tm, gi, g, "")
				}
			}
		}
	}
}

// emitInferredMethod emits method g of gi, an inferred impl of generic type tm, compiled once like the others: a part
// whose type mentions a type parameter is reached through the descriptor, and every part's method is called through its
// witness table.
func (e *Emitter) emitInferredMethod(tm *types.Template, gi *types.GenericImpl, g *types.FnSig, linkage string) {
	e.genericDef(g, linkage, func() {
		e.indent++
		e.tparams = gi.Params
		e.withDescriptors(func() { e.inferredBody(tm, gi, g) })
		e.tparams = nil
		e.indent--
	})
}

// inferredBody writes the body of method g of gi, an inferred impl.
func (e *Emitter) inferredBody(tm *types.Template, gi *types.GenericImpl, g *types.FnSig) {
	t := gi.Target
	tr := gi.Trait
	call := func(pt *types.Type, args ...string) string {
		w := e.witnessExpr(pt, tr)
		return fmt.Sprintf("%s->m_%s(%s)", w, g.Name, strings.Join(append([]string{w}, args...), ", "))
	}
	// field is a pointer to field f of the value at base.
	field := func(base string, f types.FieldInfo) string {
		at := e.fieldPlace(t, base, f.Name)
		if opaque(f.Type) {
			return at
		}
		return "&" + at
	}
	payload := func(base string) string {
		return fmt.Sprintf("((uint8_t*)%s + %s)", base, payloadOffset(e.typeInfoExpr(t)))
	}
	tag := func(base string) string { return fmt.Sprintf("(*(const uint32_t*)%s)", base) }
	self, other := MangleLocal("self"), MangleLocal("other")
	parts := func(each func(i int, pt *types.Type, at func(base string) string, name string)) {
		if t.Kind == types.KindStruct {
			for i, f := range t.Fields {
				f := f
				each(i, f.Type, func(base string) string { return field(base, f) }, f.Name)
			}
			return
		}
		for i, v := range t.Variants {
			if v.Payload != nil && v.Payload != types.Unit {
				each(i, v.Payload, payload, v.Name)
			}
		}
	}
	isEnum := t.Kind == types.KindEnum
	switch tr.Name {
	case "Eq":
		if !isEnum {
			conds := []string{"true"}
			parts(func(_ int, pt *types.Type, at func(string) string, _ string) {
				conds = append(conds, call(pt, at(self), at(other)))
			})
			e.line("return %s;", strings.Join(conds, " && "))
			return
		}
		e.line("if (%s != %s) return false;", tag(self), tag(other))
		e.line("switch (%s) {", tag(self))
		parts(func(i int, pt *types.Type, at func(string) string, _ string) {
			e.line("case %d: return %s;", i, call(pt, at(self), at(other)))
		})
		e.line("default: return true;")
		e.line("}")
	case "Clone":
		if !isEnum {
			parts(func(_ int, pt *types.Type, at func(string) string, _ string) {
				e.line("%s;", call(pt, at("out_ret"), at(self)))
			})
			if len(t.Fields) == 0 {
				e.line("(void)out_ret; (void)%s;", self)
			}
			return
		}
		e.line("*(uint32_t*)out_ret = %s;", tag(self))
		e.line("switch (%s) {", tag(self))
		parts(func(i int, pt *types.Type, at func(string) string, _ string) {
			e.line("case %d: %s; break;", i, call(pt, at("out_ret"), at(self)))
		})
		e.line("default: break;")
		e.line("}")
	case "Hash":
		if !isEnum {
			e.line("uint64_t h = aster_hash_u64(%d);", len(t.Fields))
			parts(func(_ int, pt *types.Type, at func(string) string, _ string) {
				e.line("h = aster_hash_mix(h, %s);", call(pt, at(self)))
			})
			e.line("return h;")
			return
		}
		e.line("uint64_t h = aster_hash_u64((uint64_t)%s);", tag(self))
		e.line("switch (%s) {", tag(self))
		parts(func(i int, pt *types.Type, at func(string) string, _ string) {
			e.line("case %d: h = aster_hash_mix(h, %s); break;", i, call(pt, at(self)))
		})
		e.line("default: break;")
		e.line("}")
		e.line("return h;")
	case "Encode":
		e.encodeValue(g, t, tm.Name, tag(self), func(i int, out string) string {
			at := payload(self)
			if !isEnum {
				at = field(self, t.Fields[i])
			}
			pt, _ := partOf(t, i)
			return call(pt, at, out)
		})
	case "Display":
		w := e.newDisplayWriter(tr, g)
		w.value(t, tm.Name, tag(self), func(i int) string {
			at := payload(self)
			if !isEnum {
				at = field(self, t.Fields[i])
			}
			pt, _ := partOf(t, i)
			return call(pt, at, w.builder)
		})
	}
	for _, p := range gi.Params {
		e.line("(void)%s;", e.typeInfoExpr(p))
	}
}
