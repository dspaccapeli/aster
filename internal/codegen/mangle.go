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

// MangleFn produces a deterministic, C-safe symbol name for an Aster function.
func MangleFn(pkgName, fnName string) string {
	return fmt.Sprintf("aster_%s_%s", sanitizeIdent(pkgName), sanitizeIdent(fnName))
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
