package codegen

import (
	"fmt"
	"strings"

	"aster-lang/internal/types"
)

// Generic code is compiled once (D3). It knows a value of type T, or of a type whose layout depends on T
// such as Option<T>, only through a descriptor: such a value is bytes, reached through a pointer, and its size,
// drop and the offsets of its parts come from the descriptor.

// opaque reports whether generic code knows t only through a descriptor.
func opaque(t *types.Type) bool {
	if t == nil {
		return false
	}
	if t.Kind == types.KindTypeParam {
		return true
	}
	return (t.Kind == types.KindEnum || t.Kind == types.KindStruct || t.Kind == types.KindArray) && types.ContainsTypeParam(t)
}

// layoutDepends reports whether the size or the offsets of t's parts depend on a type parameter.
func layoutDepends(t *types.Type) bool {
	switch {
	case t == nil:
		return false
	case t.Kind == types.KindTypeParam || t.Kind == types.KindSelf:
		return true
	case t.Kind == types.KindEnum:
		return types.ContainsTypeParam(t) // generic code knows an enum of T through its descriptor only
	case t.Kind == types.KindArray:
		return layoutDepends(t.Elem)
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

// descriptors are the descriptors a function computes on entry, for the types depending on its type parameters
// that it uses. They are collected while the body is emitted and put in front of it afterwards.
type descriptors struct {
	names map[descriptorKey]string
	code  strings.Builder
}

type descriptorKey struct {
	typ   *types.Type
	trait *types.TraitInfo // set for a witness table
}

// typeInfoExpr is a pointer to t's descriptor.
func (e *Emitter) typeInfoExpr(t *types.Type) string {
	switch {
	case t.Kind == types.KindTypeParam:
		return "ti_" + t.Name
	case opaque(t):
		return e.localDescriptor(t)
	default:
		return e.needTI(t)
	}
}

// localDescriptor computes the descriptor of t, a struct or enum whose parts depend on a type parameter, on entry to the
// function being emitted, and names it.
func (e *Emitter) localDescriptor(t *types.Type) string {
	if e.descs == nil {
		panic("codegen: a descriptor is needed outside a function")
	}
	key := descriptorKey{typ: t}
	if name, ok := e.descs.names[key]; ok {
		return name
	}
	if t.Kind == types.KindStruct {
		return e.structDescriptor(t)
	}
	if t.Kind == types.KindArray {
		return e.arrayDescriptor(t)
	}
	if t.Kind != types.KindEnum {
		panic(fmt.Sprintf("codegen: values of %s in generic code are not supported yet", t))
	}
	nparts := len(t.Variants)
	drop := "aster_drop_enum"
	if t.DropFn != nil {
		// Its own Drop needs the type arguments: they follow the payloads, which aster_drop_enum indexes by tag.
		drop = dropGName(t.OriginPkg, t.BaseName, t.OriginLocalID)
		nparts += len(t.InstArgs)
	}
	n := len(e.descs.names)
	name := fmt.Sprintf("ti_g%d", n)
	e.descs.names[key] = name
	c := &e.descs.code
	fmt.Fprintf(c, "const AsterTypeInfo* _gp%d[%d] = { NULL };\n", n, max(nparts, 1))
	fmt.Fprintf(c, "size_t _go%d[1];\n", n)
	fmt.Fprintf(c, "AsterLayout _gl%d = { %d, _go%d, _gp%d, 1, %d, false };\n", n, len(t.Variants), n, n, nparts)
	fmt.Fprintf(c, "AsterTypeInfo _gt%d = { 0, 0, %s, &_gl%d };\n", n, drop, n)
	fmt.Fprintf(c, "const AsterTypeInfo* %s = &_gt%d;\n", name, n)
	for i, v := range t.Variants {
		if v.Payload != nil {
			e.descriptorPart(n, i, v.Payload)
		}
	}
	for i := len(t.Variants); i < nparts; i++ {
		e.descriptorPart(n, i, t.InstArgs[i-len(t.Variants)])
	}
	fmt.Fprintf(c, "_gt%d.size = aster_layout_enum(_gp%d, %d, &_go%d[0], &_gt%d.align);\n", n, n, len(t.Variants), n, n)
	return name
}

// arrayDescriptor computes the descriptor of [T; N] when T mentions a type parameter.
func (e *Emitter) arrayDescriptor(t *types.Type) string {
	n := len(e.descs.names)
	name := fmt.Sprintf("ti_g%d", n)
	e.descs.names[descriptorKey{typ: t}] = name
	drop := "NULL"
	if t.ArrayLen > 0 && t.Elem.NeedsDrop() {
		drop = "aster_drop_array"
	}
	c := &e.descs.code
	fmt.Fprintf(c, "const AsterTypeInfo* _gp%d[1] = { NULL };\n", n)
	fmt.Fprintf(c, "AsterLayout _gl%d = { %d, NULL, _gp%d, 0, 1, false };\n", n, t.ArrayLen, n)
	fmt.Fprintf(c, "AsterTypeInfo _gt%d = { 0, 0, %s, &_gl%d };\n", n, drop, n)
	fmt.Fprintf(c, "const AsterTypeInfo* %s = &_gt%d;\n", name, n)
	e.descriptorPart(n, 0, t.Elem)
	if t.ArrayLen == 0 {
		fmt.Fprintf(c, "_gt%d.size = 1; _gt%d.align = 1;\n", n, n)
	} else {
		fmt.Fprintf(c, "_gt%d.size = %d * _gp%d[0]->size; _gt%d.align = _gp%d[0]->align;\n", n, t.ArrayLen, n, n, n)
	}
	return name
}

// structDescriptor computes the descriptor of an instance of a generic struct whose arguments mention type parameters:
// the descriptors of its arguments and the offsets of its fields, which C gives it if its layout does not depend on
// them, and which C's rules give it otherwise.
func (e *Emitter) structDescriptor(t *types.Type) string {
	n := len(e.descs.names)
	name := fmt.Sprintf("ti_g%d", n)
	e.descs.names[descriptorKey{typ: t}] = name
	nf := max(len(t.Fields), 1)
	drop := "NULL"
	if t.NeedsDrop() {
		drop = dropGName(t.OriginPkg, t.BaseName, t.OriginLocalID)
	}
	size, offs := "0, 0", ""
	if fixed(t) {
		ct := e.cType(t, false)
		size = fmt.Sprintf("sizeof(%s), _Alignof(%s)", ct, ct)
		var at []string
		for _, f := range t.Fields {
			at = append(at, fmt.Sprintf("offsetof(%s, %s)", ct, mangleField(f.Name)))
		}
		if len(at) == 0 {
			at = []string{"0"}
		}
		offs = " = { " + strings.Join(at, ", ") + " }"
	}
	c := &e.descs.code
	fmt.Fprintf(c, "const AsterTypeInfo* _gp%d[%d] = { NULL };\n", n, max(len(t.InstArgs), 1))
	fmt.Fprintf(c, "size_t _go%d[%d]%s;\n", n, nf, offs)
	fmt.Fprintf(c, "AsterLayout _gl%d = { %d, _go%d, _gp%d, %d, %d, false };\n", n, len(t.Fields), n, n, len(t.Fields), len(t.InstArgs))
	fmt.Fprintf(c, "AsterTypeInfo _gt%d = { %s, %s, &_gl%d };\n", n, size, drop, n)
	fmt.Fprintf(c, "const AsterTypeInfo* %s = &_gt%d;\n", name, n)
	for i, a := range t.InstArgs {
		e.descriptorPart(n, i, a)
	}
	if !fixed(t) {
		var fields []string
		for _, f := range t.Fields {
			fields = append(fields, e.typeInfoExpr(f.Type))
		}
		fmt.Fprintf(c, "const AsterTypeInfo* _gf%d[%d] = { %s };\n", n, nf, strings.Join(fields, ", "))
		fmt.Fprintf(c, "_gt%d.size = aster_layout_struct(_gf%d, %d, _go%d, &_gt%d.align);\n", n, n, len(t.Fields), n, n)
	}
	return name
}

// descriptorPart sets part i of descriptor n to the descriptor of t, which may need n itself: Tree<T> holds a Vec<Tree<T>>.
// So a descriptor has its name before its parts are computed, and one whose size does not depend on them has its size.
func (e *Emitter) descriptorPart(n, i int, t *types.Type) {
	ti := e.typeInfoExpr(t)
	fmt.Fprintf(&e.descs.code, "_gp%d[%d] = %s;\n", n, i, ti)
}

// withDescriptors emits a function body through emit, preceded by the descriptors it needed, indented like the body.
func (e *Emitter) withDescriptors(emit func()) {
	savedDescs, savedSB := e.descs, e.sb
	e.descs, e.sb = &descriptors{names: make(map[descriptorKey]string)}, &strings.Builder{}
	emit()
	code, body := e.descs.code.String(), e.sb.String()
	e.descs, e.sb = savedDescs, savedSB
	for l := range strings.Lines(code) {
		e.sb.WriteString(strings.Repeat("    ", e.indent+1))
		e.sb.WriteString(l)
	}
	e.sb.WriteString(body)
}

// payloadOffset is where an enum value's payload starts, for an enum known through descriptor ti.
func payloadOffset(ti string) string {
	return ti + "->layout->off[0]"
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

// emitExportedTIs emits the descriptors of the pub types declared here: the header declares them, for other packages to
// pass to generic code. The others are emitted on first use.
func (e *Emitter) emitExportedTIs() {
	for _, t := range e.checked.TypeOrder {
		if t.Pub && t.PkgPath == e.pkgName && (t.Kind == types.KindStruct || t.Kind == types.KindEnum) && !types.ContainsTypeParam(t) && !types.ContainsSelf(t) {
			e.needTI(t)
		}
	}
}

// needTI emits the descriptor of concrete type t on first use and names it. The descriptor of an exported type of this
// package is exported; that of an imported type is declared by its package's header.
func (e *Emitter) needTI(t *types.Type) string {
	switch t.Kind {
	case types.KindStr, types.KindBool,
		types.KindI8, types.KindI16, types.KindI32, types.KindI64, types.KindIsize,
		types.KindU8, types.KindU16, types.KindU32, types.KindU64, types.KindUsize:
		return "(&aster_ti_" + t.Name + ")"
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
	name := mangleTypeInfoType(e.pkgOf(t.PkgPath), t)
	if t.PkgPath != "" && t.PkgPath != e.pkgName || e.tiDone[name] {
		return "(&" + name + ")"
	}
	e.tiDone[name] = true
	ct := e.cType(t, false)
	dropRef := "NULL"
	if t.NeedsDrop() {
		dt := mangleDropThunkType(e.pkgName, t)
		fmt.Fprintf(&e.tiDefs, "static void %s(const AsterTypeInfo* ti, void* p) { (void)ti; %s((%s*)p); }\n", dt, e.dropFn(t), ct)
		dropRef = dt
	}
	linkage := "static "
	if t.Pub && t.PkgPath == e.pkgName {
		linkage = ""
	}
	fmt.Fprintf(&e.tiDefs, "%sconst AsterTypeInfo %s = { sizeof(%s), _Alignof(%s), %s, NULL };\n", linkage, name, ct, ct, dropRef)
	return "(&" + name + ")"
}

// dropGName names the function that drops any instance of generic struct base of package pkg, given its descriptor.
func dropGName(pkg, base string, localID int) string {
	if localID > 0 {
		return fmt.Sprintf("aster_%s_LDG_%d_%s", SanitizePkgName(pkg), localID, sanitizeIdent(base))
	}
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
		linkage := "static ASTER_UNUSED "
		if tm.Pub {
			linkage = ""
		}
		proto := fmt.Sprintf("%svoid %s(const AsterTypeInfo* _ti, void* self)", linkage, dropGName(e.pkgName, tm.Name, tm.LocalID))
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
		e.line("(void)_ti;")
		e.line("(void)self;")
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
