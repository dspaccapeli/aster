package borrow_test

import (
	"testing"

	"aster-lang/internal/borrow"
	"aster-lang/internal/diag"
	"aster-lang/internal/lexer"
	"aster-lang/internal/parser"
	"aster-lang/internal/types"
)

func checkBorrow(t *testing.T, src string) (*borrow.DropPlan, string) {
	t.Helper()
	fs := diag.NewFileSet()
	f := fs.AddFile("test.aster", []byte(src))
	diags := &diag.Bag{}
	toks := lexer.Scan(f, diags)
	file := parser.Parse(f.ID, toks, diags)
	checked := types.Check(file, diags)
	if diags.HasErrors() {
		t.Fatalf("unexpected type/parse error:\n%s", diags.Format(fs))
	}
	plan := borrow.Check(checked, diags)
	return plan, diags.FormatErrors(fs)
}

func TestHardeningBClosureEnvironmentsAndRvalueTemps(t *testing.T) {
	src := `
struct R { id: i32 }
impl Drop for R { fn drop(inout self) {} }
enum DropEnum { Empty, Full(R) }
impl Drop for DropEnum { fn drop(inout self) {} }

fn inspect(f: fn() -> i32) -> i32 { return f() }
fn peek(e: DropEnum) {}

fn main() -> i32 {
    let r = R { id: 7 }
    _ = inspect([sink r] || r.id)
    peek(DropEnum.Empty)
    return 0
}
`
	plan, errMsg := checkBorrow(t, src)
	if errMsg != "" {
		t.Fatalf("unexpected borrow error:\n%s", errMsg)
	}
	if len(plan.CallDrops) != 1 || len(plan.TempDrops) != 1 {
		t.Fatalf("want one drop of a closure's environment after its call and one of the enum at the end of its statement, got %+v and %+v", plan.CallDrops, plan.TempDrops)
	}
}
