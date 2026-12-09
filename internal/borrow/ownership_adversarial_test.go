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
	cont := a.stmts(t, "t", ast.StmtContinue)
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
	brk := a.stmts(t, "t", ast.StmtBreak)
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
	rets := a.stmts(t, "t", ast.StmtReturn)
	if got := names(a.plan.EarlyExits[rets[0]]); got != "c,b,a" {
		t.Fatalf("return drops = %q, want c,b,a", got)
	}
}

func TestMoveInsideInnerLoopOfOuterLoopVariableIsRejected(t *testing.T) {
	mustFail(t, prelude+`
fn t() {
    let a = mk(1)
    while true {
        let b = mk(2)
        for i in 0..3 {
            take(sink b)
        }
    }
}
`, "defined outside loop")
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

func TestMatchWhereEveryArmReturnsLeavesNothingToMerge(t *testing.T) {
	mustPass(t, prelude+`
fn t(e: E) -> i32 {
    let r = mk(1)
    match e {
        E.A => { take(sink r)
                 return 1 }
        E.B => { take(sink r)
                 return 2 }
    }
}
`)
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
	rets := a.stmts(t, "t", ast.StmtReturn)
	if got := names(a.plan.EarlyExits[rets[0]]); got != "r" {
		t.Fatalf("return drops = %q, want the outer r", got)
	}
	for _, blk := range a.stmts(t, "t", ast.StmtBlock) {
		if blk == a.mustBody(t, "t") {
			continue
		}
		if got := names(a.plan.BlockExits[blk]); got != "" {
			t.Fatalf("inner block drops = %q, want none", got)
		}
	}
}

func TestUseOfOuterValueAfterInnerShadowIsMoved(t *testing.T) {
	mustFail(t, prelude+`
fn t() -> i32 {
    let r = mk(1)
    take(sink r)
    {
        let r = mk(2)
    }
    return peek(r)
}
`, "use of moved value")
}

func TestReinitializationOnOnlyOneBranchIsConditional(t *testing.T) {
	mustFail(t, prelude+`
fn t(c: bool) {
    var r = mk(1)
    take(sink r)
    if c {
        r = mk(2)
    }
}
`, "conditional move")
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

func TestMoveThenReinitializeThenMoveAgain(t *testing.T) {
	mustPass(t, prelude+`
fn t() {
    var r = mk(1)
    take(sink r)
    r = mk(2)
    take(sink r)
    r = mk(3)
}
`)
}

func TestFieldAssignmentOnMovedValueIsRejected(t *testing.T) {
	mustFail(t, prelude+`
fn t() {
    var r = mk(1)
    take(sink r)
    r.id = 5
}
`, "use of moved value")
}

func TestUseOfMovedValueInLoopCondition(t *testing.T) {
	mustFail(t, prelude+`
fn t() {
    let r = mk(1)
    take(sink r)
    while peek(r) > 0 { }
}
`, "use of moved value")
}

func TestMovingInoutParameterIsRejected(t *testing.T) {
	mustFail(t, prelude+`
fn t(inout r: R) {
    take(sink r)
}
`, "borrowed parameter")
}

func TestInoutParameterReassignmentDropsTheOldValue(t *testing.T) {
	a := mustPass(t, prelude+`
fn t(inout r: R) {
    r = mk(2)
}
`)
	assigns := a.stmts(t, "t", ast.StmtAssign)
	if op := a.plan.AssignDrops[assigns[0]]; op == nil || op.Name != "r" {
		t.Fatalf("assigning through an inout parameter must drop the old value, got %v", op)
	}
}

func TestSinkReceiverConsumesTheVariable(t *testing.T) {
	mustFail(t, prelude+`
impl R {
    fn finish(sink self) -> i32 { return self.id }
}
fn t() -> i32 {
    let r = mk(1)
    let a = r.finish()
    return r.id
}
`, "use of moved value")
}

func TestMovedInOneArmOfNestedIfIsConditional(t *testing.T) {
	mustFail(t, prelude+`
fn t(a: bool, b: bool) {
    let r = mk(1)
    if a {
        if b {
            take(sink r)
        }
    }
}
`, "conditional move")
}

func TestBothBranchesTerminateSoNothingFollowsToCheck(t *testing.T) {
	mustPass(t, prelude+`
fn t(c: bool) -> i32 {
    let r = mk(1)
    if c {
        take(sink r)
        return 1
    } else {
        return 2
    }
}
`)
}

// Regression: a variable moved before a loop and re-initialized inside it used to compile, but the
// checker analysed the body once, believing the variable was Moved on every iteration. The assignment
// therefore recorded no drop of the previous iteration's value, and the variable was not dropped after
// the loop, so every value but the first was leaked. The merge rule in SPEC.md section 4.5 forbids it.
func TestReassignInsideLoopOfVariableMovedBeforeTheLoopIsRejected(t *testing.T) {
	mustFail(t, prelude+`
fn t() {
    var r = mk(1)
    take(sink r)
    var i = 0
    while i < 3 {
        r = mk(i)
        i += 1
    }
}
`, "same ownership state on every path through this loop")
}

func TestReassignInsideForLoopOfVariableMovedBeforeTheLoopIsRejected(t *testing.T) {
	mustFail(t, prelude+`
fn t() {
    var r = mk(1)
    take(sink r)
    for i in 0..3 {
        r = mk(i)
    }
}
`, "same ownership state on every path through this loop")
}

// The same hazard through an early exit: the value is re-initialized and the loop is left with `break`,
// while a zero-iteration run leaves it moved.
func TestReinitializeThenBreakIsRejected(t *testing.T) {
	mustFail(t, prelude+`
fn t(c: bool) {
    var r = mk(1)
    take(sink r)
    while c {
        r = mk(2)
        break
    }
}
`, "same ownership state on every path through this loop")
}

func TestReinitializeThenContinueIsRejected(t *testing.T) {
	mustFail(t, prelude+`
fn t() {
    var r = mk(1)
    take(sink r)
    var i = 0
    while i < 3 {
        i += 1
        if i == 2 {
            r = mk(i)
            continue
        }
    }
}
`, "same ownership state on every path through this loop")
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
	assigns := a.stmts(t, "t", ast.StmtAssign)
	found := false
	for _, id := range assigns {
		if tgt := a.file.Exprs[a.file.Stmts[id].Target]; tgt.Text == "r" {
			found = true
			if a.plan.AssignDrops[id] == nil {
				t.Error("overwriting an alive r inside the loop must drop the old value")
			}
		}
	}
	if !found {
		t.Fatal("assignment to r not found")
	}
}

func TestLoopThatLeavesMovedVariableMovedIsAccepted(t *testing.T) {
	mustPass(t, prelude+`
fn t() {
    var r = mk(1)
    take(sink r)
    var i = 0
    while i < 3 {
        i += 1
        if i == 2 {
            continue
        }
    }
}
`)
}
