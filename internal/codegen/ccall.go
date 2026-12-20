package codegen

import (
	"fmt"
	"strings"

	"aster-lang/internal/ast"
	"aster-lang/internal/pkg"
	"aster-lang/internal/types"
)

// isForeign reports whether sig is an `extern "C"` function of some C library, rather than one written for Aster.
func isForeign(sig *types.FnSig) bool {
	return sig != nil && sig.IsExtern && !types.IsRuntimeSymbol(sig.Name)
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
func (e *Emitter) emitCCalls(libs []pkg.CLibrary, localHeaders []string) {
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
	for _, lib := range libs {
		if len(lib.Headers) > 0 {
			for _, h := range lib.Headers {
				e.line("#include <%s>", h)
			}
			continue
		}
		e.line("#ifdef __has_include")
		directive := "#if"
		for _, h := range headerGuesses(lib.Name) {
			e.line("%s __has_include(<%s>)", directive, h)
			e.line("#include <%s>", h)
			directive = "#elif"
		}
		e.line("#endif")
		e.line("#endif")
	}
	for _, h := range localHeaders {
		e.line(`#include "%s"`, h)
	}
	e.sb.WriteString(cCallDiagnostics)

	for _, did := range e.file.Top {
		sig := e.checked.DeclSigs[did]
		if e.file.Decls[did].Kind != ast.DeclExternFn || !isForeign(sig) {
			continue
		}
		e.emitCCall(sig)
	}
}

// headerGuesses lists common names such as sqlite3.h for sqlite3 and curl/curl.h for libcurl.
func headerGuesses(lib string) []string {
	out := []string{lib + ".h", lib + "/" + lib + ".h"}
	if short := strings.TrimPrefix(lib, "lib"); short != lib && short != "" {
		out = append(out, short+".h", short+"/"+short+".h")
	}
	return out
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
#pragma GCC diagnostic error "-Wincompatible-function-pointer-types"
#pragma GCC diagnostic ignored "-Wincompatible-pointer-types-discards-qualifiers"
#else
#pragma GCC diagnostic ignored "-Wdiscarded-qualifiers"
#endif
`

// emitCCall emits the function that calls the C function sig declares, on one line, so that a C compiler error names the
// line of the declaration.
func (e *Emitter) emitCCall(sig *types.FnSig) {
	var params, args []string
	for i, p := range sig.Params {
		name := fmt.Sprintf("a%d", i)
		params = append(params, e.cParamType(p, true)+" "+name)
		switch {
		case p.Type.Kind == types.KindStruct:
			name = convertCStruct(p.Type, p.Type.Name, name, true)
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
	var body string
	switch t := sig.Return; {
	case t == nil || t.Kind == types.KindVoid:
		body = "(void)" + call + ";"
	case t.Kind == types.KindStruct:
		body = fmt.Sprintf("%s c = %s; return %s;", t.Name, call, convertCStruct(t, ret, "c", false))
	case passAsVoidPtr(t):
		body = fmt.Sprintf("void* r = %s; return r;", call)
	default:
		body = "return " + call + ";"
	}
	e.emitLineDirective(sig.Span)
	e.lastLine = 0
	e.line("%s %s(%s) { %s }", ret, e.fnCSymbol(sig), strings.Join(params, ", "), body)
}

// convertCStruct constructs a value by copying fields by name. C owns the layout and ABI of both values.
func convertCStruct(t *types.Type, target, value string, toC bool) string {
	var fields []string
	for _, f := range t.Fields {
		dst, src := f.Name, MangleField(f.Name)
		if !toC {
			dst, src = src, dst
		}
		fields = append(fields, fmt.Sprintf(".%s = %s.%s", dst, value, src))
	}
	return fmt.Sprintf("(%s){ %s }", target, strings.Join(fields, ", "))
}

// passAsVoidPtr reports whether the C compiler would reject a correct pointer of type t, so that it is passed unchecked.
// C has several 64-bit integer types, and treats pointers to them as different though which one int64_t is varies by
// platform. Aster cannot name the C types behind pointers to pointers.
func passAsVoidPtr(t *types.Type) bool {
	if t == nil || t.Kind != types.KindPtr {
		return false
	}
	switch t.Elem.Kind {
	case types.KindI64, types.KindU64, types.KindIsize, types.KindUsize, types.KindPtr, types.KindRawPtr, types.KindFn:
		return true
	case types.KindStruct:
		return true // an opaque handle; the checker disallows pointers to nonempty structs
	}
	return false
}
