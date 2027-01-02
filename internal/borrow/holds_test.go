package borrow_test

import (
	"testing"

	"aster-lang/internal/ast"
)

const holdsPrelude = prelude + `
struct W { o: Option<R>, n: i32 }
fn mko() -> Option<R> { return Option.Some(mk(1)) }
fn clear(inout o: Option<R>) -> i32 {
    o = Option.None
    return 0
}
fn eat(sink r: R) -> i32 { return r.id }
fn two(r: R, n: i32) -> i32 { return r.id }
fn call(f: inout fn() -> i32) -> i32 { return f() }
`

func TestTryBorrowsWhenThePayloadIsOnlyRead(t *testing.T) {
	a := mustPass(t, holdsPrelude+`
fn t() -> Option<i32> {
    var o = mko()
    let n = peek(o?) + peek(o?)
    o = Option.Some(o?)
    if peek(o?) > 0 { o = Option.None }
    return Option.Some(n)
}
`)
	// The moving `?` drops nothing on its early return; every borrowing one still drops o.
	moved, borrowed := 0, 0
	for _, ops := range a.plan.TryDrops {
		if names(ops) == "o" {
			borrowed++
		} else {
			moved++
		}
	}
	if moved != 1 || borrowed != 3 {
		t.Fatalf("got %d moving and %d borrowing `?`, want 1 and 3", moved, borrowed)
	}
}

func TestBorrowingTryMovesTheErrorOnlyOnItsEarlyReturn(t *testing.T) {
	a := mustPass(t, holdsPrelude+`
fn t(sink r: Result<i32, R>) -> Result<i32, R> {
    let other = mk(2)
    let n = r?
    return Result.Ok(n)
}
`)
	for _, ops := range a.plan.TryDrops {
		if got := names(ops); got != "other" {
			t.Fatalf("? drops = %q, want only other", got)
		}
	}
	rets := a.stmts(t, ast.StmtReturn)
	if got := names(a.plan.EarlyExits[rets[0]]); got != "other,r" {
		t.Fatalf("return drops = %q, want other,r", got)
	}
}
