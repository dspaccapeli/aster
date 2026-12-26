package codegen

import (
	"fmt"
	"strconv"
	"strings"
)

func sanitizeIdent(s string) string {
	var sb strings.Builder
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') {
			sb.WriteByte(ch)
		} else {
			sb.WriteByte('_')
		}
	}
	return sb.String()
}

// SanitizePkgName returns an injective, C-safe identifier and filename stem for a package path
// so distinct paths like "a/b" and "a_b" never collide.
func SanitizePkgName(pkgPath string) string {
	var sb strings.Builder
	for i := 0; i < len(pkgPath); i++ {
		ch := pkgPath[i]
		switch {
		case (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9'):
			sb.WriteByte(ch)
		case ch == '/':
			sb.WriteString("_s")
		case ch == '_':
			sb.WriteString("__")
		default:
			fmt.Fprintf(&sb, "_x%02x", ch)
		}
	}
	return sb.String()
}

// MangleFn produces a deterministic, C-safe symbol name for an Aster function. The F keeps it apart from what C code calls
// aster_<package>_<function>, in the runtime or in the package's own .c file. It also shows where the package's name ends,
// since SanitizePkgName never writes _F: a function sb_c of package a is not c of package a/b.
func MangleFn(pkgName, fnName string) string {
	return fmt.Sprintf("aster_%s_F_%s", SanitizePkgName(pkgName), sanitizeIdent(fnName))
}

// MangleMethod produces a deterministic, C-safe symbol name for a method on a type.
func MangleMethod(pkgName, typeName, traitName, methodName string) string {
	if traitName != "" {
		return fmt.Sprintf("aster_%s_M_%s_%s_%s", SanitizePkgName(pkgName), sanitizeIdent(typeName), sanitizeIdent(traitName), sanitizeIdent(methodName))
	}
	return fmt.Sprintf("aster_%s_M_%s_%s", SanitizePkgName(pkgName), sanitizeIdent(typeName), sanitizeIdent(methodName))
}

// traitSym names a trait in the symbols of package pkg. A type may implement two traits of one name, such as its package's
// own Display and core.Display, so a trait that is neither built in nor declared in pkg is named with its package.
func traitSym(pkg, traitPkg, trait string) string {
	if traitPkg == "" || traitPkg == pkg {
		return sanitizeIdent(trait)
	}
	return SanitizePkgName(traitPkg) + "_" + sanitizeIdent(trait)
}

// MangleDrop produces the C helper name for dropping values of a type.
func MangleDrop(pkgName, typeName string) string {
	return fmt.Sprintf("aster_%s_drop_%s", SanitizePkgName(pkgName), sanitizeIdent(typeName))
}

func MangleTypeInfo(pkgName, typeName string) string {
	return fmt.Sprintf("aster_%s_TI_%s", SanitizePkgName(pkgName), sanitizeIdent(typeName))
}

func MangleDropThunk(pkgName, typeName string) string {
	return fmt.Sprintf("aster_%s_DT_%s", SanitizePkgName(pkgName), sanitizeIdent(typeName))
}

func MangleWitnessType(pkgName, traitName string) string {
	return fmt.Sprintf("aster_%s_W_%s", SanitizePkgName(pkgName), sanitizeIdent(traitName))
}

func MangleWitnessInst(pkgName, typeName, traitName string) string {
	return fmt.Sprintf("aster_%s_WI_%s_%s", SanitizePkgName(pkgName), sanitizeIdent(typeName), sanitizeIdent(traitName))
}

func MangleThunk(pkgName, typeName, traitName, methodName string) string {
	return fmt.Sprintf("aster_%s_TH_%s_%s_%s", SanitizePkgName(pkgName), sanitizeIdent(typeName), sanitizeIdent(traitName), sanitizeIdent(methodName))
}

// MangleType produces a deterministic, C-safe typedef name for an Aster struct/enum/slice.
func MangleType(pkgName, typeName string) string {
	return fmt.Sprintf("aster_%s_T_%s", SanitizePkgName(pkgName), sanitizeIdent(typeName))
}

// MangleLocal prevents Aster local variable names from colliding with C keywords.
func MangleLocal(name string) string {
	return "v_" + name
}

// MangleField prevents Aster struct/enum field names from colliding with C keywords.
func MangleField(name string) string {
	return "f_" + name
}

// MangleSliceType names the C struct for a slice by its element's C type alone, so every package
// that mentions Slice<T> agrees on one type.
func MangleSliceType(elemC string) string {
	return "aster_Slice_" + sanitizeIdent(elemC)
}

// MangleBuiltinGeneric names the C struct of an instance of a generic type, such as Option<i32>, by the C types of
// its arguments, independent of the package that mentions it.
func MangleBuiltinGeneric(base string, argsC ...string) string {
	name := "aster_" + base
	for _, a := range argsC {
		name += "_" + sanitizeIdent(a)
	}
	return name
}

// ParseSymbol returns the path of the package that a function's symbol names, and whether it is that of a closure's body,
// aster_lam_<package>_<number>. The path is "" if the symbol is not of a function or closure of Aster.
func ParseSymbol(symbol string) (pkgPath string, closure bool) {
	s, ok := strings.CutPrefix(symbol, "aster_")
	if !ok {
		return "", false
	}
	if pkgPath, rest := cutPkgName(s); strings.HasPrefix(rest, "_F_") || strings.HasPrefix(rest, "_M_") {
		return pkgPath, false
	}
	if s, ok = strings.CutPrefix(s, "lam_"); ok {
		pkgPath, rest := cutPkgName(s)
		if _, err := strconv.ParseUint(strings.TrimPrefix(rest, "_"), 10, 64); err == nil {
			return pkgPath, true
		}
	}
	return "", false
}

// cutPkgName undoes SanitizePkgName at the start of s, and returns what follows.
func cutPkgName(s string) (pkgPath, rest string) {
	var sb strings.Builder
	for s != "" {
		n := 2
		switch {
		case s[0] != '_':
			sb.WriteByte(s[0])
			n = 1
		case strings.HasPrefix(s, "_s"):
			sb.WriteByte('/')
		case strings.HasPrefix(s, "__"):
			sb.WriteByte('_')
		case strings.HasPrefix(s, "_x") && len(s) >= 4:
			ch, _ := strconv.ParseUint(s[2:4], 16, 8)
			sb.WriteByte(byte(ch))
			n = 4
		default:
			return sb.String(), s
		}
		s = s[n:]
	}
	return sb.String(), ""
}

// IsSymbolOf reports whether symbol, that of a function or method of Aster, is of one with this name.
func IsSymbolOf(symbol, name string) bool {
	return strings.HasSuffix(symbol, "_"+sanitizeIdent(name))
}
