package codegen

import (
	"fmt"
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

// SanitizePkgName returns the C-safe filename stem for a package path.
func SanitizePkgName(pkgPath string) string {
	return sanitizeIdent(pkgPath)
}

// MangleFn produces a deterministic, C-safe symbol name for an Aster function.
func MangleFn(pkgName, fnName string) string {
	return fmt.Sprintf("aster_%s_%s", sanitizeIdent(pkgName), sanitizeIdent(fnName))
}

// MangleMethod produces a deterministic, C-safe symbol name for a method on a type.
func MangleMethod(pkgName, typeName, traitName, methodName string) string {
	if traitName != "" {
		return fmt.Sprintf("aster_%s_M_%s_%s_%s", sanitizeIdent(pkgName), sanitizeIdent(typeName), sanitizeIdent(traitName), sanitizeIdent(methodName))
	}
	return fmt.Sprintf("aster_%s_M_%s_%s", sanitizeIdent(pkgName), sanitizeIdent(typeName), sanitizeIdent(methodName))
}

// MangleDrop produces the C helper name for dropping values of a type.
func MangleDrop(pkgName, typeName string) string {
	return fmt.Sprintf("aster_%s_drop_%s", sanitizeIdent(pkgName), sanitizeIdent(typeName))
}

func MangleTypeInfo(pkgName, typeName string) string {
	return fmt.Sprintf("aster_%s_TI_%s", sanitizeIdent(pkgName), sanitizeIdent(typeName))
}

func MangleDropThunk(pkgName, typeName string) string {
	return fmt.Sprintf("aster_%s_DT_%s", sanitizeIdent(pkgName), sanitizeIdent(typeName))
}

func MangleWitnessType(pkgName, traitName string) string {
	return fmt.Sprintf("aster_%s_W_%s", sanitizeIdent(pkgName), sanitizeIdent(traitName))
}

func MangleWitnessInst(pkgName, typeName, traitName string) string {
	return fmt.Sprintf("aster_%s_WI_%s_%s", sanitizeIdent(pkgName), sanitizeIdent(typeName), sanitizeIdent(traitName))
}

func MangleThunk(pkgName, typeName, traitName, methodName string) string {
	return fmt.Sprintf("aster_%s_TH_%s_%s_%s", sanitizeIdent(pkgName), sanitizeIdent(typeName), sanitizeIdent(traitName), sanitizeIdent(methodName))
}

// MangleType produces a deterministic, C-safe typedef name for an Aster struct/enum/slice.
func MangleType(pkgName, typeName string) string {
	return fmt.Sprintf("aster_%s_T_%s", sanitizeIdent(pkgName), sanitizeIdent(typeName))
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
