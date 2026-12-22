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

// `?` hands out the payload of its operand, so the operand must be moved or left alone meanwhile.
func TestTryRejections(t *testing.T) {
	const same = "in the same statement"
	cases := []struct{ name, body, want string }{
		{"twice as a value", "let a = o?\n let b = o?", `use of moved value "o"`},
		{"used after", "let a = o?\n let n = clear(inout o)", `use of moved value "o"`},
		{"in a loop", "for i in 0..2 { let a = o? }", "defined outside loop"},
		{"moved by a loop condition", "while eat(o?) > 0 { }", "defined outside loop"},
		{"changed before", "let n = clear(inout o) + peek(o?)", same},
		{"changed after", "let n = peek(o?) + clear(inout o)", same},
		{"moved after", "let n = peek(o?) + eat(o?)", same},
		{"changed before a move", "let n = clear(inout o) + eat(o?)", same},
		{"changed in a nested call", "let n = two(o?, clear(inout o))", same},
		{"changed by an earlier closure", "let n = call(inout [o] || clear(inout o)) + peek(o?)", same},
		{"changed by a later closure", "let n = peek(o?) + call(inout [o] || clear(inout o))", same},
		{"out of a field", "let w = W { o: mko(), n: 0 }\n let a = w.o?", "partial move"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mustFail(t, holdsPrelude+"fn t() -> Option<i32> { var o = mko()\n "+tc.body+"\n return Option.Some(0) }", tc.want)
		})
	}
	t.Run("out of a borrowed parameter", func(t *testing.T) {
		mustFail(t, holdsPrelude+"fn t(o: Option<R>) -> Option<R> { let r = o?\n return Option.Some(r) }", "borrowed parameter")
	})
	t.Run("error out of a borrowed parameter", func(t *testing.T) {
		mustFail(t, holdsPrelude+"fn t(o: Result<i32, R>) -> Result<i32, R> { return Result.Ok(o?) }", "would move the error out")
	})
}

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
	rets := a.stmts(t, "t", ast.StmtReturn)
	if got := names(a.plan.EarlyExits[rets[0]]); got != "other,r" {
		t.Fatalf("return drops = %q, want other,r", got)
	}
}

// A match binding refers to the contents of the matched variable for the whole arm.
func TestMatchedValueCannotChangeInsideItsArm(t *testing.T) {
	const want = "inside this match arm"
	cases := []struct{ name, scrut, arm string }{
		{"assigned", "o", "o = Option.None"},
		{"assigned in a nested block", "o", "if true { while true { o = Option.None\n break } }"},
		{"passed inout", "o", "let n = clear(inout o)"},
		{"moved", "o", "let p = o"},
		{"moved by ?", "o", "let p = o?"},
		{"changed by a closure", "o", "let n = call(inout [o] || clear(inout o))"},
		{"field assigned", "w.o", "w.o = Option.None"},
		{"owner of the field assigned", "w.o", "w = W { o: Option.None, n: 1 }"},
		{"field passed inout", "w.o", "let n = clear(inout w.o)"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mustFail(t, holdsPrelude+"fn t() -> Option<i32> { var o = mko()\n var w = W { o: mko(), n: 0 }\n match "+tc.scrut+
				" { Option.Some(r) => { "+tc.arm+" }, Option.None => {} }\n return Option.Some(0) }", want)
		})
	}
}

func TestMatchArmsThatDoNotDisturbTheBindingAreAllowed(t *testing.T) {
	mustPass(t, holdsPrelude+`
enum N { V(i32), Z }
fn whole(sink o: Option<R>) -> Option<R> {
    match o {
        Option.Some(r) => { return o }
        Option.None => { return mko() }
    }
}
fn t() {
    var o = mko()
    var w = W { o: mko(), n: 0 }
    var c = N.V(1)
    match w.o { Option.Some(r) => { w.n = r.id }, Option.None => {} }   // another field
    match o { Option.Some(_) => { o = Option.None }, Option.None => {} } // nothing bound
    match c { N.V(v) => { c = N.V(v + 1) }, N.Z => {} }                  // @copy payload
    match o { Option.Some(r) => { var o = mko()
                                  o = Option.None }, Option.None => {} } // a different o
    o = Option.None                                                      // after the match
}
`)
}
