package borrow_test

import (
	"testing"

	"aster-lang/internal/ast"
)

// These tests target the places an ownership checker usually breaks: control-flow merges,
// loops with break/continue, early exits from nested scopes, shadowing and re-initialization.

func TestNestedLoopsWithContinueAfterMove(t *testing.T) {
	a := mustPass(t, prelude+`
fn t() {
    var i = 0
    while i < 3 {
        let r = mk(i)
        var j = 0
        while j < 2 {
            j += 1
            if j == 1 {
                continue
            }
        }
        take(sink r)
        i += 1
    }
}
`)
	cont := a.stmts(t, ast.StmtContinue)
	if got := names(a.plan.EarlyExits[cont[0]]); got != "" {
		t.Fatalf("inner continue drops = %q, want none (r belongs to the outer loop body and j is @copy)", got)
	}
}

func TestBreakAfterMoveDoesNotDropTheMovedValue(t *testing.T) {
	a := mustPass(t, prelude+`
fn t() {
    while true {
        let r = mk(1)
        take(sink r)
        break
    }
}
`)
	brk := a.stmts(t, ast.StmtBreak)
	if got := names(a.plan.EarlyExits[brk[0]]); got != "" {
		t.Fatalf("break drops = %q, want none", got)
	}
}

func TestReturnInsideNestedLoopsDropsEveryLiveLocal(t *testing.T) {
	a := mustPass(t, prelude+`
fn t() {
    let a = mk(1)
    while true {
        let b = mk(2)
        for i in 0..3 {
            let c = mk(3)
            return
        }
    }
}
`)
	rets := a.stmts(t, ast.StmtReturn)
	if got := names(a.plan.EarlyExits[rets[0]]); got != "c,b,a" {
		t.Fatalf("return drops = %q, want c,b,a", got)
	}
}

func TestMatchArmThatReturnsMayMoveWhileLaterArmUsesTheValue(t *testing.T) {
	a := mustPass(t, prelude+`
fn t(e: E) {
    let r = mk(1)
    match e {
        E.A => {
            take(sink r)
            return
        }
        E.B => {
            let n = peek(r)
        }
    }
}
`)
	_, d := a.fn(t, "t")
	if got := names(a.plan.BlockExits[d.Body]); got != "r" {
		t.Fatalf("fallthrough drops = %q, want r (alive on the only path that falls through)", got)
	}
}

func TestTryAfterMoveDoesNotDropMovedValue(t *testing.T) {
	a := mustPass(t, prelude+`
fn t(o: Option<i32>) -> Option<i32> {
    let a = mk(1)
    let b = mk(2)
    take(sink a)
    let v = o?
    return Option.Some(v)
}
`)
	for _, ops := range a.plan.TryDrops {
		if got := names(ops); got != "b" {
			t.Fatalf("? drops = %q, want only b", got)
		}
	}
}

func TestShadowingInInnerScope(t *testing.T) {
	a := mustPass(t, prelude+`
fn t() -> i32 {
    let r = mk(1)
    {
        let r = mk(2)
        take(sink r)
    }
    return peek(r)
}
`)
	// The inner r was moved, so the inner block drops nothing; the outer r is only read, and is
	// dropped on the return.
	rets := a.stmts(t, ast.StmtReturn)
	if got := names(a.plan.EarlyExits[rets[0]]); got != "r" {
		t.Fatalf("return drops = %q, want the outer r", got)
	}
	for _, blk := range a.stmts(t, ast.StmtBlock) {
		if blk == a.mustBody(t, "t") {
			continue
		}
		if got := names(a.plan.BlockExits[blk]); got != "" {
			t.Fatalf("inner block drops = %q, want none", got)
		}
	}
}

func TestReinitializationOnBothBranchesRestoresTheValue(t *testing.T) {
	a := mustPass(t, prelude+`
fn t(c: bool) {
    var r = mk(1)
    take(sink r)
    if c {
        r = mk(2)
    } else {
        r = mk(3)
    }
}
`)
	_, d := a.fn(t, "t")
	if got := names(a.plan.BlockExits[d.Body]); got != "r" {
		t.Fatalf("exit drops = %q, want r (re-initialized on every path)", got)
	}
}

func TestInoutParameterReassignmentDropsTheOldValue(t *testing.T) {
	a := mustPass(t, prelude+`
fn t(inout r: R) {
    r = mk(2)
}
`)
	assigns := a.stmts(t, ast.StmtAssign)
	if !a.plan.AssignDrops[assigns[0]] {
		t.Fatalf("assigning through an inout parameter must drop the old value")
	}
}

// Loops that leave every outer variable in the state it started in are unaffected.
func TestLoopThatOverwritesAnAliveVariableIsAccepted(t *testing.T) {
	a := mustPass(t, prelude+`
fn t() {
    var r = mk(0)
    var i = 1
    while i < 3 {
        r = mk(i)
        i += 1
    }
}
`)
	assigns := a.stmts(t, ast.StmtAssign)
	found := false
	for _, id := range assigns {
		if tgt := a.file.Exprs[a.file.Stmts[id].Target]; tgt.Text == "r" {
			found = true
			if !a.plan.AssignDrops[id] {
				t.Error("overwriting an alive r inside the loop must drop the old value")
			}
		}
	}
	if !found {
		t.Fatal("assignment to r not found")
	}
}
