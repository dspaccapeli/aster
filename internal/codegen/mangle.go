package codegen

import (
	"fmt"
	"strings"
)

// MangleFn produces a deterministic, C-safe symbol name for an Aster function.
func MangleFn(pkgName, fnName string) string {
	cleanPkg := strings.NewReplacer("/", "_", "-", "_", ".", "_").Replace(pkgName)
	return fmt.Sprintf("aster_%s_%s", cleanPkg, fnName)
}

// MangleLocal prevents Aster local variable names from colliding with C keywords.
func MangleLocal(name string) string {
	return "v_" + name
}
