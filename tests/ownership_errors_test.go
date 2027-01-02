package tests

import (
	"strings"
	"testing"
)

// ownershipPrelude defines a droppable move-only type and a few helpers used by most programs below.
const ownershipPrelude = `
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

const holdsPrelude = ownershipPrelude + `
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

// mustPass wants the compiler to accept a program.
func mustPass(t *testing.T, src string) {
	t.Helper()
	if _, err := checkSource(t, "test.aster", src); err != nil {
		t.Fatalf("expected program to compile, got:\n%v", err)
	}
}

// mustFail wants an error with this text.
func mustFail(t *testing.T, src, want string) {
	t.Helper()
	text, err := checkSource(t, "test.aster", src)
	if err == nil {
		t.Fatalf("expected an error containing %q, but the program compiled", want)
	}
	if !strings.Contains(text, want) {
		t.Fatalf("expected an error containing %q, got:\n%s", want, text)
	}
}

func TestUseAfterMove(t *testing.T) {
	mustFail(t, ownershipPrelude+`
fn t() -> i32 {
    let r = mk(1)
    take(sink r)
    return r.id
}
`, "use of moved value")
}

func TestMoveInElseOnlyIsConditional(t *testing.T) {
	mustFail(t, ownershipPrelude+`
fn t(c: bool) {
    let r = mk(1)
    if c {
    } else {
        take(sink r)
    }
}
`, "conditional move")
}

func TestMatchArmsMustAgreeOnMoves(t *testing.T) {
	mustFail(t, ownershipPrelude+`
fn t(e: E) {
    let r = mk(1)
    match e {
        E.A => { take(sink r) }
        E.B => { }
    }
}
`, "moved inconsistently across match arms")
}

func TestMatchArmsThatAllMoveAreAllowed(t *testing.T) {
	mustPass(t, ownershipPrelude+`
fn t(e: E) {
    let r = mk(1)
    match e {
        E.A => { take(sink r) }
        E.B => { take(sink r) }
    }
}
`)
}

func TestVariableDeclaredInsideLoopCanBeMoved(t *testing.T) {
	mustPass(t, ownershipPrelude+`
fn t() {
    var i = 0
    while i < 3 {
        let r = mk(i)
        take(sink r)
        i += 1
    }
}
`)
}

func TestMoveOfOuterVariableInForLoop(t *testing.T) {
	mustFail(t, ownershipPrelude+`
fn t() {
    let r = mk(1)
    for i in 0..3 {
        take(sink r)
    }
}
`, "defined outside loop")
}

func TestCannotMoveBorrowedParameter(t *testing.T) {
	mustFail(t, ownershipPrelude+`
fn t(r: R) {
    take(sink r)
}
`, "borrowed parameter")
}

func TestCannotMoveOutOfSliceIndex(t *testing.T) {
	mustFail(t, ownershipPrelude+`
fn t(s: Slice<R>) {
    let x = s[0]
}
`, "slice index")
}

func TestMoveIntoStructLiteralMovesTheSource(t *testing.T) {
	mustFail(t, ownershipPrelude+`
struct W { r: R }
fn t() -> i32 {
    let r = mk(1)
    let w = W { r: r }
    return r.id
}
`, "use of moved value")
}

func TestExclusivityAccepted(t *testing.T) {
	cases := map[string]string{
		"two lets of the same variable": `
fn f(a: R, b: R) {}
fn t() { let r = mk(1)  f(r, r) }`,
		"disjoint fields": `
struct P { x: i32, y: i32 }
fn f(inout a: i32, inout b: i32) {}
fn t() { var p = P { x: 1, y: 2 }  f(inout p.x, inout p.y) }`,
		"inout and a different variable": `
fn f(inout a: R, b: R) {}
fn t() { var r = mk(1)  let s = mk(2)  f(inout r, s) }`,
		"nested disjoint paths": `
struct In { a: i32, b: i32 }
struct Out { l: In, r: In }
fn f(inout a: i32, inout b: i32) {}
fn t() { var o = Out { l: In { a: 1, b: 2 }, r: In { a: 3, b: 4 } }  f(inout o.l.a, inout o.r.a) }`,
		"sibling fields under one parent": `
struct In { a: i32, b: i32 }
struct Out { l: In }
fn f(inout a: i32, inout b: i32) {}
fn t() { var o = Out { l: In { a: 1, b: 2 } }  f(inout o.l.a, inout o.l.b) }`,
	}
	for name, src := range cases {
		t.Run(name, func(t *testing.T) { mustPass(t, ownershipPrelude+src) })
	}
}

func TestExclusivityRejected(t *testing.T) {
	cases := map[string]string{
		"inout and let of the same variable": `
fn f(inout a: R, b: R) {}
fn t() { var r = mk(1)  f(inout r, r) }`,
		"let first then inout": `
fn f(a: R, inout b: R) {}
fn t() { var r = mk(1)  f(r, inout r) }`,
		"inout parent and inout child": `
struct P { x: i32, y: i32 }
fn f(inout a: P, inout b: i32) {}
fn t() { var p = P { x: 1, y: 2 }  f(inout p, inout p.x) }`,
		"nested same path": `
struct In { a: i32, b: i32 }
struct Out { l: In }
fn f(inout a: i32, inout b: i32) {}
fn t() { var o = Out { l: In { a: 1, b: 2 } }  f(inout o.l.a, inout o.l.a) }`,
		"method receiver and argument": `
impl R {
    fn merge(inout self, other: R) {}
}
fn t() { var r = mk(1)  r.merge(r) }`,
	}
	for name, src := range cases {
		t.Run(name, func(t *testing.T) { mustFail(t, ownershipPrelude+src, "aliasing violation") })
	}
}

func TestMoveBeforeLoopThatCanEndIsConditional(t *testing.T) {
	for name, loop := range map[string]string{
		"break":     `while true { if c { break } }`,
		"condition": `while c {}`,
	} {
		t.Run(name, func(t *testing.T) {
			mustFail(t, ownershipPrelude+`
fn t(c: bool) {
    let r = mk(1)
    if c {
        take(sink r)
        `+loop+`
    }
}
`, "conditional move")
		})
	}
}

func TestMoveInsideInnerLoopOfOuterLoopVariableIsRejected(t *testing.T) {
	mustFail(t, ownershipPrelude+`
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

func TestMatchWhereEveryArmReturnsLeavesNothingToMerge(t *testing.T) {
	mustPass(t, ownershipPrelude+`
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

func TestUseOfOuterValueAfterInnerShadowIsMoved(t *testing.T) {
	mustFail(t, ownershipPrelude+`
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
	mustFail(t, ownershipPrelude+`
fn t(c: bool) {
    var r = mk(1)
    take(sink r)
    if c {
        r = mk(2)
    }
}
`, "conditional move")
}

func TestMoveThenReinitializeThenMoveAgain(t *testing.T) {
	mustPass(t, ownershipPrelude+`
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
	mustFail(t, ownershipPrelude+`
fn t() {
    var r = mk(1)
    take(sink r)
    r.id = 5
}
`, "use of moved value")
}

func TestUseOfMovedValueInLoopCondition(t *testing.T) {
	mustFail(t, ownershipPrelude+`
fn t() {
    let r = mk(1)
    take(sink r)
    while peek(r) > 0 { }
}
`, "use of moved value")
}

func TestMovingInoutParameterIsRejected(t *testing.T) {
	mustFail(t, ownershipPrelude+`
fn t(inout r: R) {
    take(sink r)
}
`, "borrowed parameter")
}

func TestSinkReceiverConsumesTheVariable(t *testing.T) {
	mustFail(t, ownershipPrelude+`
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
	mustFail(t, ownershipPrelude+`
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
	mustPass(t, ownershipPrelude+`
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
	mustFail(t, ownershipPrelude+`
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
	mustFail(t, ownershipPrelude+`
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
	mustFail(t, ownershipPrelude+`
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
	mustFail(t, ownershipPrelude+`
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

func TestLoopThatLeavesMovedVariableMovedIsAccepted(t *testing.T) {
	mustPass(t, ownershipPrelude+`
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

// `?` hands out the payload of its operand, so the operand must be moved or left alone meanwhile.
func TestTryRejections(t *testing.T) {
	const same = "in the same statement"
	cases := []struct{ name, body, want string }{
		{"twice as a value", "let a = o?\n let b = o?", `use of moved value "o"`},
		{"used after", "let a = o?\n let n = clear(inout o)", `use of moved value "o"`},
		{"in a loop", "for i in 0..2 { let a = o? }", "defined outside loop"},
		{"moved by a loop condition", "while eat(sink o?) > 0 { }", "defined outside loop"},
		{"changed before", "let n = clear(inout o) + peek(o?)", same},
		{"changed after", "let n = peek(o?) + clear(inout o)", same},
		{"moved after", "let n = peek(o?) + eat(sink o?)", same},
		{"changed before a move", "let n = clear(inout o) + eat(sink o?)", same},
		{"changed in a nested call", "let n = two(o?, clear(inout o))", same},
		{"changed by an earlier closure", "let n = call([o] || clear(inout o)) + peek(o?)", same},
		{"changed by a later closure", "let n = peek(o?) + call([o] || clear(inout o))", same},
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

// A match binding refers to the contents of the matched variable for the whole arm.
func TestMatchedValueCannotChangeInsideItsArm(t *testing.T) {
	const want = "inside this match arm"
	cases := []struct{ name, scrut, arm string }{
		{"assigned", "o", "o = Option.None"},
		{"assigned in a nested block", "o", "if true { while true { o = Option.None\n break } }"},
		{"passed inout", "o", "let n = clear(inout o)"},
		{"moved", "o", "let p = o"},
		{"moved by ?", "o", "let p = o?"},
		{"changed by a closure", "o", "let n = call([o] || clear(inout o))"},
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

func TestHardeningBCrossArgMoveAndHoldRejections(t *testing.T) {
	prelude := `
struct R { pub id: i32 }
impl Drop for R { fn drop(inout self) {} }
impl R {
    fn method(self, n: i32) -> i32 { return self.id + n }
}
fn take_r(sink r: R) -> i32 { return r.id }
fn mutate_r(inout r: R) -> i32 { r.id += 1; return r.id }
fn take_s(inout s: Slice<R>) -> i32 { return 0 }
fn use_two(a: R, b: i32) {}
fn use_inout(inout a: R, b: i32) {}
fn drop_g(sink h: fn(i32) -> i32) -> i32 { return 0 }
struct Holder { f: fn(inout Holder) -> i32 }
`
	cases := []struct {
		name string
		body string
		want string
	}{
		{
			"move in later arg while earlier arg borrows",
			`let r = R { id: 1 }
use_two(r, take_r(r))`,
			"already in use in the same call",
		},
		{
			"move in arg while receiver borrows",
			`let r = R { id: 1 }
_ = r.method(take_r(r))`,
			"already in use in the same call",
		},
		{
			"move in later arg while earlier arg passes inout",
			`var r = R { id: 1 }
use_inout(inout r, take_r(r))`,
			"already in use in the same call",
		},
		{
			"mutate in later arg while earlier arg borrows",
			`var r = R { id: 1 }
use_two(r, mutate_r(inout r))`,
			"already in use in the same call",
		},
		{
			"slice element borrowed while later arg mutates slice",
			`return 0
}
fn other(inout xs: Slice<R>) -> i32 {
use_two(xs[0], take_s(inout xs))`,
			"already in use in the same call",
		},
		{
			"callee moved in its own argument",
			`let g: fn(i32) -> i32 = |x| x
_ = g(drop_g(g))`,
			"already in use in the same call",
		},
		{
			"callable field with inout parent arg",
			`var h = Holder { f: |x| 1 }
_ = h.f(inout h)`,
			"aliasing violation",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			src := prelude + "\nfn main() -> i32 {\n" + tc.body + "\nreturn 0\n}\n"
			errMsg, _ := checkSource(t, "test.aster", src)
			if tc.want == "" {
				if errMsg != "" {
					t.Fatalf("unexpected borrow error:\n%s", errMsg)
				}
				return
			}
			if !strings.Contains(errMsg, tc.want) {
				t.Fatalf("got %q, want error containing %q", errMsg, tc.want)
			}
		})
	}
}

func TestHardeningBFieldChainAcrossIndexAndView(t *testing.T) {
	prelude := `
struct Num { n: i32 }
struct Pair { pub a: Num, pub b: i32 }
struct Bag { pub items: Ptr<Pair>, pub other: i32 }
impl Bag {
    borrow [i: usize](self) -> Pair { unsafe { return self.items.add(i) } }
    borrow as_slice(inout self) -> Slice<Pair> { unsafe { return self.items.as_slice(1) } }
}
struct Wrap { pub bag: Bag, pub other: i32 }
fn touch(x: Num, inout y: Ptr<Pair>) {}
fn touch_other(x: Num, inout y: i32) {}
fn run(inout y: Ptr<Pair>, f: fn()) { f() }
`
	t.Run("bag[0].a vs inout bag.items rejected", func(t *testing.T) {
		src := prelude + `
fn main() -> i32 {
    var bag = Bag { items: Ptr<Pair>.null(), other: 0 }
    touch(bag[0].a, inout bag.items)
    return 0
}`
		errMsg, _ := checkSource(t, "test.aster", src)
		if !strings.Contains(errMsg, "aliasing violation") {
			t.Fatalf("expected aliasing violation, got %q", errMsg)
		}
	})

	t.Run("bag.as_slice()[0].a vs inout bag.items rejected", func(t *testing.T) {
		src := prelude + `
fn main() -> i32 {
    var bag = Bag { items: Ptr<Pair>.null(), other: 0 }
    touch(bag.as_slice()[0].a, inout bag.items)
    return 0
}`
		errMsg, _ := checkSource(t, "test.aster", src)
		if !strings.Contains(errMsg, "aliasing violation") {
			t.Fatalf("expected aliasing violation, got %q", errMsg)
		}
	})

	t.Run("closure reading bag[0].a vs inout bag.items rejected", func(t *testing.T) {
		src := prelude + `
fn main() -> i32 {
    var bag = Bag { items: Ptr<Pair>.null(), other: 0 }
    run(inout bag.items, [bag] || { _ = bag[0].a.n })
    return 0
}`
		errMsg, _ := checkSource(t, "test.aster", src)
		if !strings.Contains(errMsg, "aliasing violation") {
			t.Fatalf("expected aliasing violation, got %q", errMsg)
		}
	})

	t.Run("disjoint field before index still accepted", func(t *testing.T) {
		src := prelude + `
fn main() -> i32 {
    var w = Wrap { bag: Bag { items: Ptr<Pair>.null(), other: 0 }, other: 1 }
    touch_other(w.bag[0].a, inout w.other)
    return 0
}`
		errMsg, _ := checkSource(t, "test.aster", src)
		if errMsg != "" {
			t.Fatalf("expected disjoint fields before index to pass, got:\n%s", errMsg)
		}
	})
}
