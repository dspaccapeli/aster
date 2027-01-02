package borrow_test

import (
	"path/filepath"
	"strings"
	"testing"

	"aster-lang/internal/ast"
	"aster-lang/internal/borrow"
	"aster-lang/internal/diag"
	"aster-lang/internal/driver"
	"aster-lang/internal/lexer"
	"aster-lang/internal/parser"
	"aster-lang/internal/pkg"
	"aster-lang/internal/types"
)

// prelude defines a droppable move-only type and a few helpers used by most programs below.
const prelude = `
struct R { id: i32 }
impl Drop for R {
    fn drop(inout self) {}
}
fn mk(id: i32) -> R { return R { id: id } }
fn take(sink r: R) {}
fn peek(r: R) -> i32 { return r.id }
fn bump(inout r: R) { r.id += 1 }

enum E { A, B }
`

// stdDir is the repository's std, whose std/core declares Option and Result.
func stdDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.Abs("../../std")
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

type analysis struct {
	file *ast.File
	plan *borrow.DropPlan
	errs string // formatted diagnostics from any stage; empty on success
}

// analyze runs lexer -> parser -> type checker -> ownership checker on src.
func analyze(t *testing.T, src string) analysis {
	t.Helper()
	fs := diag.NewFileSet()
	diags := &diag.Bag{}
	f := fs.AddFile("test.aster", []byte(src))

	toks := lexer.Scan(f, diags)
	file := parser.Parse(f.ID, toks, diags)
	if diags.HasErrors() {
		return analysis{file: file, errs: diags.Format(fs)}
	}
	core, err := driver.PreludeInterface(stdDir(t))
	if err != nil {
		t.Fatal(err)
	}
	checked := types.CheckWithImports("main", file, map[string]*pkg.Interface{types.PreludeAlias: core}, fs, diags)
	if diags.HasErrors() {
		return analysis{file: file, errs: diags.Format(fs)}
	}
	plan := borrow.Check(checked, diags)
	return analysis{file: file, plan: plan, errs: diags.FormatErrors(fs)}
}

func mustPass(t *testing.T, src string) analysis {
	t.Helper()
	a := analyze(t, src)
	if a.errs != "" {
		t.Fatalf("expected program to compile, got:\n%s", a.errs)
	}
	return a
}

// --- helpers for inspecting the drop plan ---

func (a analysis) fn(t *testing.T, name string) (ast.DeclID, ast.Decl) {
	t.Helper()
	for _, id := range a.file.Top {
		if d := a.file.Decls[id]; d.Kind == ast.DeclFn && d.Name == name {
			return id, d
		}
	}
	t.Fatalf("function %q not found", name)
	return 0, ast.Decl{}
}

func (a analysis) mustBody(t *testing.T, name string) ast.StmtID {
	t.Helper()
	_, d := a.fn(t, name)
	return d.Body
}

// stmts returns every statement reachable from the body of fn `t`, in source order.
func (a analysis) stmts(t *testing.T, kind ast.StmtKind) []ast.StmtID {
	t.Helper()
	_, d := a.fn(t, "t")
	var out []ast.StmtID
	var walk func(ast.StmtID)
	walk = func(id ast.StmtID) {
		if id == ast.NoStmt {
			return
		}
		s := a.file.Stmts[id]
		if s.Kind == kind {
			out = append(out, id)
		}
		// Body/ElseBody are only meaningful for some kinds; unset fields are zero, not NoStmt.
		switch s.Kind {
		case ast.StmtBlock:
			for _, c := range s.Stmts {
				walk(c)
			}
		case ast.StmtIf:
			walk(s.Body)
			walk(s.ElseBody)
		case ast.StmtWhile, ast.StmtFor:
			walk(s.Body)
		case ast.StmtMatch:
			for _, arm := range s.Arms {
				walk(arm.Body)
			}
		}
	}
	walk(d.Body)
	return out
}

func names(ops []borrow.DropOp) string {
	var n []string
	for _, op := range ops {
		n = append(n, op.Name)
	}
	return strings.Join(n, ",")
}

// --- drop schedule ---

func TestDropOrderIsReverseDeclaration(t *testing.T) {
	a := mustPass(t, prelude+`
fn t() {
    let a = mk(1)
    let b = mk(2)
    let c = mk(3)
}
`)
	_, d := a.fn(t, "t")
	if got := names(a.plan.BlockExits[d.Body]); got != "c,b,a" {
		t.Fatalf("block exit drops = %q, want c,b,a", got)
	}
}

func TestMovedVariablesAreNotDropped(t *testing.T) {
	a := mustPass(t, prelude+`
fn t() {
    let a = mk(1)
    let b = mk(2)
    take(sink a)
}
`)
	_, d := a.fn(t, "t")
	if got := names(a.plan.BlockExits[d.Body]); got != "b" {
		t.Fatalf("block exit drops = %q, want only b", got)
	}
}

func TestCopyAndBorrowedValuesAreNeverDropped(t *testing.T) {
	a := mustPass(t, prelude+`
@copy
struct P { x: i32 }
fn t(r: R, inout w: R, sink o: R) {
    let p = P { x: 1 }
    let n = 5
}
`)
	_, d := a.fn(t, "t")
	if got := names(a.plan.BlockExits[d.Body]); got != "" {
		t.Fatalf("body drops = %q, want none (p and n are @copy)", got)
	}
	// Only the sink parameter is owned by the callee.
	id, _ := a.fn(t, "t")
	if got := names(a.plan.FnParamDrops[id]); got != "o" {
		t.Fatalf("param drops = %q, want only the sink param o", got)
	}
}

func TestSinkParamMovedAwayIsNotDroppedAtExit(t *testing.T) {
	a := mustPass(t, prelude+`
fn t(sink r: R) {
    take(sink r)
}
`)
	id, _ := a.fn(t, "t")
	if got := names(a.plan.FnParamDrops[id]); got != "" {
		t.Fatalf("param drops = %q, want none", got)
	}
}

func TestEarlyReturnDropsAllLiveScopes(t *testing.T) {
	a := mustPass(t, prelude+`
fn t(c: bool) {
    let a = mk(1)
    if c {
        let b = mk(2)
        return
    }
    let d = mk(3)
}
`)
	rets := a.stmts(t, ast.StmtReturn)
	if len(rets) != 1 {
		t.Fatalf("found %d returns, want 1", len(rets))
	}
	if got := names(a.plan.EarlyExits[rets[0]]); got != "b,a" {
		t.Fatalf("early-return drops = %q, want b,a (inner scope first)", got)
	}
	_, d := a.fn(t, "t")
	if got := names(a.plan.BlockExits[d.Body]); got != "d,a" {
		t.Fatalf("fallthrough drops = %q, want d,a", got)
	}
}

func TestReturnedValueIsNotDropped(t *testing.T) {
	a := mustPass(t, prelude+`
fn t() -> R {
    let a = mk(1)
    let b = mk(2)
    return b
}
`)
	rets := a.stmts(t, ast.StmtReturn)
	if got := names(a.plan.EarlyExits[rets[0]]); got != "a" {
		t.Fatalf("return drops = %q, want only a (b is moved out)", got)
	}
}

func TestBreakAndContinueDropOnlyLoopLocals(t *testing.T) {
	a := mustPass(t, prelude+`
fn t() {
    let outer = mk(1)
    var i = 0
    while i < 3 {
        let x = mk(2)
        if i == 1 {
            let y = mk(3)
            continue
        }
        let z = mk(4)
        break
    }
}
`)
	cont := a.stmts(t, ast.StmtContinue)
	brk := a.stmts(t, ast.StmtBreak)
	if got := names(a.plan.EarlyExits[cont[0]]); got != "y,x" {
		t.Fatalf("continue drops = %q, want y,x (not outer)", got)
	}
	if got := names(a.plan.EarlyExits[brk[0]]); got != "z,x" {
		t.Fatalf("break drops = %q, want z,x (not outer)", got)
	}
}

func TestReassignmentDropsOldValueOnlyWhenAlive(t *testing.T) {
	a := mustPass(t, prelude+`
fn t() {
    var r = mk(1)
    r = mk(2)
    take(sink r)
    r = mk(3)
}
`)
	assigns := a.stmts(t, ast.StmtAssign)
	if len(assigns) != 2 {
		t.Fatalf("found %d assignments, want 2", len(assigns))
	}
	if !a.plan.AssignDrops[assigns[0]] {
		t.Fatalf("first reassignment should drop the old r")
	}
	if a.plan.AssignDrops[assigns[1]] {
		t.Fatalf("assigning to a moved variable must not drop")
	}
	_, d := a.fn(t, "t")
	if got := names(a.plan.BlockExits[d.Body]); got != "r" {
		t.Fatalf("exit drops = %q, want r (re-initialized)", got)
	}
}

func TestTryDropsLiveLocalsBeforeEarlyReturn(t *testing.T) {
	a := mustPass(t, prelude+`
fn t(o: Option<i32>) -> Option<i32> {
    let a = mk(1)
    let v = o?
    return Option.Some(v)
}
`)
	found := false
	for _, ops := range a.plan.TryDrops {
		found = true
		if got := names(ops); got != "a" {
			t.Fatalf("? drops = %q, want a", got)
		}
	}
	if !found {
		t.Fatal("no drops recorded for the ? operator")
	}
}

// --- moves and control-flow merges ---

func TestMoveInTerminatingBranchIsAllowed(t *testing.T) {
	a := mustPass(t, prelude+`
fn t(c: bool) {
    let r = mk(1)
    if c {
        take(sink r)
        return
    }
    let n = peek(r)
}
`)
	_, d := a.fn(t, "t")
	if got := names(a.plan.BlockExits[d.Body]); got != "r" {
		t.Fatalf("fallthrough drops = %q, want r (it is alive on this path)", got)
	}
}

func TestMoveInBothBranchesIsAllowed(t *testing.T) {
	a := mustPass(t, prelude+`
fn t(c: bool) {
    let r = mk(1)
    if c {
        take(sink r)
    } else {
        take(sink r)
    }
}
`)
	_, d := a.fn(t, "t")
	if got := names(a.plan.BlockExits[d.Body]); got != "" {
		t.Fatalf("drops = %q, want none (moved on every path)", got)
	}
}

func TestMoveBeforePathEndsIsNotConditional(t *testing.T) {
	for name, end := range map[string]string{
		"return":            `return`,
		"panic":             `panic("x")`,
		"todo":              `todo()`,
		"endless loop":      `while true {}`,
		"panic in a block":  `{ panic("x") }`,
		"panic in branches": `if c { panic("x") } else { while true {} }`,
	} {
		t.Run(name, func(t *testing.T) {
			a := mustPass(t, prelude+`
fn t(c: bool, e: E) {
    let r = mk(1)
    if c {
        take(sink r)
        `+end+`
    }
    match e {
        E.A => {
            take(sink r)
            `+end+`
        }
        E.B => {}
    }
    for i in 0..3 {
        if i == 1 {
            take(sink r)
            `+end+`
        }
    }
    peek(r)
}
`)
			_, d := a.fn(t, "t")
			if got := names(a.plan.BlockExits[d.Body]); got != "r" {
				t.Errorf("drops at the end = %q, want r, which the path that goes on still owns", got)
			}
		})
	}
}
