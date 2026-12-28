package codegen

import "testing"

func TestParseSymbol(t *testing.T) {
	for _, path := range []string{"app", "std/vec", "a_b/c", "a/b_", "@acme/lib-1.0", "lam", "sx/x_s"} {
		for symbol, closure := range map[string]bool{
			mangleFn(path, "f_1"):                          false,
			mangleMethod(path, "T_1", "", "f", false):      false,
			mangleMethod(path, "T", "Show", "show", false): false,
			mangleMethod(path, "T", "Show", "show", true):  false,
			"aster_lam_" + SanitizePkgName(path) + "_12":   true,
		} {
			if got, c := ParseSymbol(symbol); got != path || c != closure {
				t.Errorf("%s: got %q, closure %v, want %q, %v", symbol, got, c, path, closure)
			}
		}
	}
	for _, symbol := range []string{"main", "aster_panic", "aster_std_sthread_start", mangleDrop("app", "T"), mangleTypeInfo("app", "T"),
		"aster_IW_aster_Inst_std_svec_Vec_int32_t__get", "aster_", "aster_x_x4"} {
		if got, _ := ParseSymbol(symbol); got != "" {
			t.Errorf("%s: got package %q, want none", symbol, got)
		}
	}
}
