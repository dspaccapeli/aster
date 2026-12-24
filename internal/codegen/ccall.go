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
	// Diagnose old-style declarations in regular headers, including those used by macros.
	e.line(`#pragma GCC diagnostic error "-Wstrict-prototypes"`)
	for _, h := range []string{"ctype", "errno", "fenv", "inttypes", "locale", "math", "signal", "wchar", "wctype"} {
		e.line("#include <%s.h>", h) // runtime.h includes the rest of the standard ones
	}
	for _, lib := range libs {
		if lib.Path != "" {
			continue // its header comes with the package too, and one of that name on this machine may be of another version
		}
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
	e.sb.WriteString(cCallChecks)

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

// cCallChecks makes what C would only warn about, or not mention, an error where a declaration does not fit the
// header: a conversion that can lose part of a value, a pointer to something else, and a function no header declares.
// Signedness and const are let through: C's char* is a Ptr<u8> or a str, and an enum or a flag may be either sign.
const cCallChecks = `#pragma GCC diagnostic error "-Wconversion"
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
#define ASTER_C_UNPROTOTYPED(f, R) ( \
    __builtin_types_compatible_p(__typeof__(*(f)), R (void)) && \
    __builtin_types_compatible_p(__typeof__(*(f)), R (int)))
#define ASTER_C_REQUIRE_PROTOTYPE(f, R) _Static_assert(!( \
    ASTER_C_UNPROTOTYPED(f, R) || ASTER_C_UNPROTOTYPED(f, const R) || \
    ASTER_C_UNPROTOTYPED(f, volatile R) || ASTER_C_UNPROTOTYPED(f, const volatile R)), \
    "C function " #f " needs a prototype")
`

// emitCCall emits the wrapper and maps its checks and call to the Aster declaration.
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
	ret := e.cReturnType(sig.Return, true)
	var body string
	switch t := sig.Return; {
	case t == nil || t.Kind == types.KindUnit:
		body = "(void)" + call + ";"
	case t.Kind == types.KindStruct:
		body = fmt.Sprintf("%s c = %s; return %s;", t.Name, call, convertCStruct(t, ret, "c", false))
	case passAsVoidPtr(t):
		body = fmt.Sprintf("void* r = %s; return r;", call)
	default:
		body = "return " + call + ";"
	}
	e.lastLine = 0
	e.emitLineDirective(sig.Span)
	e.line("%s %s(%s) {", ret, e.fnCSymbol(sig), strings.Join(params, ", "))
	// In C11 an unprototyped function type is compatible with both R(void) and R(int).
	// A real prototype cannot match both. The check works even when system headers suppress warnings.
	// A call may drop return qualifiers, so the assertion also checks qualified result types.
	// Macros may have no function type to test, but the C compiler still checks their expansion.
	e.line("#ifndef %s", sig.Name)
	e.lastLine = 0
	e.emitLineDirective(sig.Span)
	e.line("typedef __typeof__(%s) AsterCResult; ASTER_C_REQUIRE_PROTOTYPE(%s, AsterCResult);", call, sig.Name)
	e.line("#endif")
	e.lastLine = 0
	e.emitLineDirective(sig.Span)
	e.line("%s }", body)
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
	case types.KindI64, types.KindU64, types.KindIsize, types.KindUsize, types.KindPtr, types.KindCFn:
		return true
	case types.KindStruct:
		return true // an opaque handle; the checker disallows pointers to nonempty structs
	}
	return false
}
