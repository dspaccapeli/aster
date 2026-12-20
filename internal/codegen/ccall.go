package codegen

import (
	"fmt"
	"strings"

	"aster-lang/internal/ast"
	"aster-lang/internal/types"
)

// CHeader is a C header that declares functions a package calls.
type CHeader struct {
	Name string // as written between < > for an installed header, or the path of one of the package's own
	Own  bool
	// Guesses, in place of a Name, are what the header of a linked library may be called. The first that exists is used.
	Guesses []string
}

// isForeign reports whether sig is an `extern "C"` function of some C library, rather than one written for Aster.
func isForeign(sig *types.FnSig) bool {
	return sig != nil && sig.IsExtern && !isRuntimeExtern(sig)
}

// CallsC reports whether a package declares functions of C libraries, whose headers its C file therefore includes.
func CallsC(checked *types.CheckedFile) bool {
	for _, did := range checked.File.Top {
		if checked.File.Decls[did].Kind == ast.DeclExternFn && isForeign(checked.DeclSigs[did]) {
			return true
		}
	}
	return false
}

// emitCCalls defines, for each foreign function the package declares, the function that Aster code calls for it. It takes
// the declared types and calls the C function as its header declares it, so the C compiler checks one against the
// other, and converts arguments and results as C does. The headers come after all other code, which their macros
// therefore cannot change.
func (e *Emitter) emitCCalls(headers []CHeader) {
	if !CallsC(e.checked) {
		return
	}
	e.sb.WriteString("\n#line 1 \"<C headers>\"\n")
	e.lastLine, e.lastFile = 0, ""
	// In C11, f() accepts arbitrary arguments. Diagnose it at the declaration, before the wrappers.
	e.line(`#pragma GCC diagnostic error "-Wstrict-prototypes"`)
	for _, h := range []string{"ctype", "errno", "fenv", "inttypes", "locale", "math", "signal", "wchar", "wctype"} {
		e.line("#include <%s.h>", h) // runtime.h includes the rest of the standard ones
	}
	for _, h := range headers {
		if h.Own {
			e.line(`#include "%s"`, h.Name)
			continue
		}
		if len(h.Guesses) > 0 {
			e.line("#ifdef __has_include")
			for i, g := range h.Guesses {
				directive := "#elif"
				if i == 0 {
					directive = "#if"
				}
				e.line("%s __has_include(<%s>)", directive, g)
				e.line("#include <%s>", g)
			}
			e.line("#endif")
			e.line("#endif")
			continue
		}
		// Another package of the project may be the one that has this header. If it is missing here, and needed, the
		// functions it declares are reported, and this warning with them.
		e.line("#ifdef __has_include")
		e.line("#if __has_include(<%s>)", h.Name)
		e.line("#include <%s>", h.Name)
		e.line("#else")
		e.line("#warning C header %s, named in aster.pkg, was not found", h.Name)
		e.line("#endif")
		e.line("#else")
		e.line("#include <%s>", h.Name)
		e.line("#endif")
	}
	e.sb.WriteString(cCallDiagnostics)

	checkedStructs := map[*types.Type]bool{}
	for _, did := range e.file.Top {
		sig := e.checked.DeclSigs[did]
		if e.file.Decls[did].Kind != ast.DeclExternFn || !isForeign(sig) {
			continue
		}
		for _, p := range sig.Params {
			e.emitCLayoutCheck(sig, p.Type, checkedStructs)
		}
		e.emitCLayoutCheck(sig, sig.Return, checkedStructs)
		e.emitCCall(sig)
	}
}

// cCallDiagnostics makes what C would only warn about, or not mention, an error where a declaration does not fit the
// header: a conversion that can lose part of a value, a pointer to something else, and a function no header declares.
// Signedness and const are let through: C's char* is a Ptr<u8> or a str, and an enum or a flag may be either sign.
const cCallDiagnostics = `#pragma GCC diagnostic error "-Wconversion"
#pragma GCC diagnostic error "-Wint-conversion"
#pragma GCC diagnostic error "-Wincompatible-pointer-types"
#pragma GCC diagnostic error "-Wimplicit-function-declaration"
#pragma GCC diagnostic ignored "-Wsign-conversion"
#pragma GCC diagnostic ignored "-Wpointer-sign"
#ifdef __clang__
#pragma GCC diagnostic ignored "-Wincompatible-pointer-types-discards-qualifiers"
#else
#pragma GCC diagnostic ignored "-Wdiscarded-qualifiers"
#endif
`

// emitCCall emits the function that calls the C function sig declares, on one line, so that a C compiler error names the
// line of the declaration.
func (e *Emitter) emitCCall(sig *types.FnSig) {
	var params, args []string
	var body strings.Builder
	for i, p := range sig.Params {
		name := fmt.Sprintf("a%d", i)
		params = append(params, e.cParamType(p, true)+" "+name)
		switch {
		case isCStruct(p.Type):
			fmt.Fprintf(&body, "%s c%d; memcpy(&c%d, &%s, sizeof c%d); ", p.Type.Name, i, i, name, i)
			name = fmt.Sprintf("c%d", i)
		case p.Type.Kind == types.KindPtr && isCStruct(p.Type.Elem):
			name = fmt.Sprintf("(%s*)%s", p.Type.Elem.Name, name)
		case passAsVoidPtr(p.Type):
			name = "(void*)" + name
		}
		args = append(args, name)
	}
	if len(params) == 0 {
		params = []string{"void"}
	}
	call := fmt.Sprintf("%s(%s)", sig.Name, strings.Join(args, ", "))
	ret := e.cType(sig.Return, true)
	switch t := sig.Return; {
	case t == nil || t.Kind == types.KindVoid:
		fmt.Fprintf(&body, "(void)%s;", call)
	case isCStruct(t):
		fmt.Fprintf(&body, "%s c = %s; %s r; memcpy(&r, &c, sizeof r); return r;", t.Name, call, ret)
	case t.Kind == types.KindPtr && isCStruct(t.Elem):
		fmt.Fprintf(&body, "%s* r = %s; return (void*)r;", t.Elem.Name, call)
	case passAsVoidPtr(t):
		fmt.Fprintf(&body, "void* r = %s; return r;", call)
	default:
		fmt.Fprintf(&body, "return %s;", call)
	}
	e.emitLineDirective(sig.Span)
	e.lastLine = 0
	e.line("%s %s(%s) { %s }", ret, e.fnCSymbol(sig), strings.Join(params, ", "), body.String())
}

// isCStruct reports whether t is a struct that stands for the C struct of the same name.
func isCStruct(t *types.Type) bool {
	return t != nil && t.Kind == types.KindStruct && t.InstArgs == nil && len(t.Fields) > 0
}

// passAsVoidPtr reports whether the C compiler would reject a correct pointer of type t, so that it is passed unchecked.
// C has several 64-bit integer types, and treats pointers to them as different though which one int64_t is varies by
// platform. Aster cannot name the C types behind pointers to pointers, nor const in a callback's parameters.
func passAsVoidPtr(t *types.Type) bool {
	if t == nil || t.Kind == types.KindFn {
		return t != nil
	}
	if t.Kind != types.KindPtr {
		return false
	}
	switch t.Elem.Kind {
	case types.KindI64, types.KindU64, types.KindIsize, types.KindUsize, types.KindPtr, types.KindRawPtr, types.KindFn:
		return true
	case types.KindStruct:
		return !isCStruct(t.Elem) // an empty struct: a handle whose C type is only known by pointer
	}
	return false
}

// emitCLayoutCheck emits assertions that a struct which t is, or points to, is laid out as the C struct of its name.
func (e *Emitter) emitCLayoutCheck(sig *types.FnSig, t *types.Type, done map[*types.Type]bool) {
	if t != nil && t.Kind == types.KindPtr {
		t = t.Elem
	}
	if !isCStruct(t) || done[t] {
		return
	}
	done[t] = true
	asterC := e.cType(t, false)
	var sb strings.Builder
	fmt.Fprintf(&sb, "_Static_assert(sizeof(%s) == sizeof(%s), \"struct %s has another size in C\");", t.Name, asterC, t.Name)
	var fields func(st *types.Type, cPath, asterPath string)
	fields = func(st *types.Type, cPath, asterPath string) {
		for _, f := range st.Fields {
			c, a := cPath+f.Name, asterPath+MangleField(f.Name)
			cv, av := fmt.Sprintf("((%s*)0)->%s", t.Name, c), fmt.Sprintf("((%s*)0)->%s", asterC, a)
			// GCC and Clang distinguish pointers, integers, floats and records even when their sizes match.
			fmt.Fprintf(&sb, " _Static_assert(offsetof(%s, %s) == offsetof(%s, %s) && sizeof(%s) == sizeof(%s) && __builtin_classify_type(%s) == __builtin_classify_type(%s), \"field %s of struct %s has another type or place in C\");",
				t.Name, c, asterC, a, cv, av, cv, av, c, t.Name)
			if isCStruct(f.Type) {
				fields(f.Type, c+".", a+".")
			}
		}
	}
	fields(t, "", "")
	e.emitLineDirective(sig.Span)
	e.lastLine = 0
	e.line("%s", sb.String())
}
