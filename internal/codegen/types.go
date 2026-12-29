package codegen

import (
	"fmt"
	"strings"

	"aster-lang/internal/types"
)

func (e *Emitter) cType(t *types.Type, isExtern bool) string {
	if t == nil {
		return "void"
	}
	if e.named != nil {
		e.named[t] = true
	}
	switch t.Kind {
	case types.KindUnit:
		return "AsterUnit" // a value like any other; as a function's return type see cReturnType
	case types.KindBool:
		return "bool"
	case types.KindI8:
		return "int8_t"
	case types.KindI16:
		return "int16_t"
	case types.KindI32:
		return "int32_t"
	case types.KindI64:
		return "int64_t"
	case types.KindIsize:
		return "ptrdiff_t"
	case types.KindU8:
		return "uint8_t"
	case types.KindU16:
		return "uint16_t"
	case types.KindU32:
		return "uint32_t"
	case types.KindU64:
		return "uint64_t"
	case types.KindUsize:
		return "size_t"
	case types.KindF32:
		return "float"
	case types.KindF64:
		return "double"
	case types.KindStr:
		if isExtern {
			return "const char*"
		}
		return "AsterStr"
	case types.KindCFn:
		return e.cFnType(t)
	case types.KindFnLent:
		return "AsterClosure"
	case types.KindFnOwned:
		return "AsterOwnedClosure"
	case types.KindSlice:
		return mangleSliceType(e.cType(t.Elem, false))
	case types.KindArray:
		if opaque(t) {
			return "void"
		}
		return mangleArrayType(e.cType(t.Elem, false), t.ArrayLen)
	case types.KindPtr:
		if t.Elem.Kind == types.KindUnit {
			return "void*" // an opaque pointer, not one to an AsterUnit
		}
		return e.cType(t.Elem, false) + "*"
	case types.KindStruct, types.KindEnum:
		if opaque(t) && !fixed(t) {
			return "void" // generic code knows it only through its descriptor
		}
		if t.InstArgs != nil {
			// An instance of a generic struct is named by its arguments alone, so every package that
			// instantiates Vec<i32> agrees on one C type.
			argsC := make([]string, len(t.InstArgs))
			for i, a := range t.InstArgs {
				argsC[i] = e.cType(a, false)
			}
			base := "Inst_" + SanitizePkgName(t.OriginPkg) + "_" + t.BaseName
			if t.OriginLocalID > 0 {
				base = fmt.Sprintf("Inst_L%d_%s_%s", t.OriginLocalID, SanitizePkgName(t.OriginPkg), t.BaseName)
			}
			return mangleGenericInst(base, argsC...)
		}
		if t.LocalID > 0 {
			return mangleLocalType(e.pkgOf(t.PkgPath), t.LocalID, t.Name)
		}
		return mangleType(e.pkgOf(t.PkgPath), t.Name)
	default:
		return "void"
	}
}

func (e *Emitter) emitTypes() {
	e.emitTypesOf(e.checked.TypeOrder, make(map[*types.Type]bool))
}

// emitTypesOf emits the C types of ts and of what they hold, except those in visited.
func (e *Emitter) emitTypesOf(ts []*types.Type, visited map[*types.Type]bool) {
	var emitOne func(t *types.Type)
	emitOne = func(t *types.Type) {
		if t != nil && t.Kind == types.KindPtr {
			// Structs, enums and arrays are already forward-declared, which is all a pointer to one needs.
			// Defining the element here could come too early: it may contain the type being defined.
			if k := t.Elem.Kind; k == types.KindSlice || k == types.KindCFn || k == types.KindPtr {
				emitOne(t.Elem)
			}
			return
		}
		if t != nil && t.Kind == types.KindCFn && !visited[t] {
			visited[t] = true
			// Slices and nested fn types need their typedefs first; structs, enums and arrays are already
			// forward-declared, which is all a function pointer type needs.
			var params []string
			for _, p := range t.FnParams {
				if p.Type.Kind == types.KindSlice || p.Type.Kind == types.KindCFn || p.Type.Kind == types.KindPtr {
					emitOne(p.Type)
				}
				params = append(params, e.cParamType(p, false))
			}
			if t.FnReturn.Kind == types.KindSlice || t.FnReturn.Kind == types.KindCFn || t.FnReturn.Kind == types.KindPtr {
				emitOne(t.FnReturn)
			}
			if len(params) == 0 {
				params = []string{"void"}
			}
			name := e.cFnType(t)
			e.line("#ifndef %s_DEFINED", name)
			e.line("#define %s_DEFINED", name)
			e.line("typedef %s (*%s)(%s);", e.cReturnType(t.FnReturn, false), name, strings.Join(params, ", "))
			e.line("#endif")
			e.sb.WriteByte('\n')
			return
		}
		if t == nil || visited[t] || types.ContainsSelf(t) || types.ContainsTypeParam(t) && !fixed(t) {
			return
		}
		if t.Kind != types.KindStruct && t.Kind != types.KindEnum && t.Kind != types.KindSlice && t.Kind != types.KindArray {
			return
		}
		if (t.Kind == types.KindStruct || t.Kind == types.KindEnum) && t.PkgPath != "" && t.PkgPath != e.pkgName {
			return
		}
		visited[t] = true
		switch t.Kind {
		case types.KindSlice:
			emitOne(t.Elem)
			// Slice typedefs are package-independent and guarded, so each package header can emit them.
			name := e.cType(t, false)
			e.line("#ifndef %s_DEFINED", name)
			e.line("#define %s_DEFINED", name)
			e.line("typedef struct { %s* ptr; size_t len; } %s;", e.cType(t.Elem, false), name)
			e.line("#endif")
		case types.KindArray:
			emitOne(t.Elem)
			name := e.cType(t, false)
			e.line("#ifndef %s_DEFINED", name)
			e.line("#define %s_DEFINED", name)
			if t.ArrayLen == 0 {
				e.line("struct %s { uint8_t _empty; };", name)
			} else {
				e.line("struct %s { %s data[%d]; };", name, e.cType(t.Elem, false), t.ArrayLen)
			}
			e.line("#endif")
		case types.KindStruct:
			for _, f := range t.Fields {
				emitOne(f.Type)
			}
			if t.InstArgs != nil {
				e.line("#ifndef %s_DEFINED", e.cType(t, false))
				e.line("#define %s_DEFINED", e.cType(t, false))
			}
			e.line("struct %s {", e.cType(t, false))
			e.indent++
			if len(t.Fields) == 0 {
				e.line("uint8_t _empty;")
			}
			for _, f := range t.Fields {
				e.line("%s %s;", e.cType(f.Type, false), mangleField(f.Name))
			}
			e.indent--
			e.line("};")
			if t.InstArgs != nil {
				e.line("#endif")
			}
		case types.KindEnum:
			for _, v := range t.Variants {
				if v.Payload != nil {
					emitOne(v.Payload)
				}
			}
			guarded := t.InstArgs != nil
			if guarded {
				e.line("#ifndef %s_DEFINED", e.cType(t, false))
				e.line("#define %s_DEFINED", e.cType(t, false))
			}
			e.line("struct %s {", e.cType(t, false))
			e.indent++
			e.line("uint32_t tag;")
			if t.HasPayloads() {
				e.line("union {")
				e.indent++
				for _, v := range t.Variants {
					if v.Payload != nil {
						e.line("%s %s;", e.cType(v.Payload, false), mangleField(v.Name))
					}
				}
				e.indent--
				e.line("};")
			}
			e.indent--
			e.line("};")
			if guarded {
				e.line("#endif")
			}
		}
		e.sb.WriteByte('\n')
	}

	// Forward-declare every struct, enum and array first, so a type can hold a Ptr to itself or to a type
	// declared after it.
	for _, t := range ts {
		if (t.Kind == types.KindStruct || t.Kind == types.KindEnum || t.Kind == types.KindArray) && !types.ContainsSelf(t) && (!types.ContainsTypeParam(t) || fixed(t)) &&
			(t.PkgPath == "" || t.PkgPath == e.pkgName) {
			e.line("typedef struct %s %s;", e.cType(t, false), e.cType(t, false))
		}
	}
	for _, t := range ts {
		emitOne(t)
	}
}
