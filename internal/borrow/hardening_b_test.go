package borrow_test

import (
	"strings"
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
	return plan, diags.Format(fs)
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
fn use_once_and_int(f: owned fn() -> i32, n: i32) {}
fn take_owned(sink f: owned fn() -> i32) -> i32 { return f() }
fn drop_g(sink h: owned fn(i32) -> i32) -> i32 { return 0 }
struct Holder { f: owned fn(inout Holder) -> i32 }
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
let _ = r.method(take_r(r))`,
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
			`var xs = [R { id: 1 }]
use_two(xs[0], take_s(inout xs))`,
			"already in use in the same call",
		},
		{
			"owned fn callee moved in its own argument",
			`let g: owned fn(i32) -> i32 = |x| x
let _ = g(drop_g(g))`,
			"already in use in the same call",
		},
		{
			"owned fn field callee with inout parent arg",
			`var h = Holder { f: |x| 1 }
let _ = h.f(inout h)`,
			"aliasing violation",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			src := prelude + "\nfn main() -> i32 {\n" + tc.body + "\nreturn 0\n}\n"
			_, errMsg := checkBorrow(t, src)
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
struct Pair { pub a: i32, pub b: i32 }
struct Bag { pub items: Ptr<Pair>, pub other: i32 }
impl Bag {
    borrow [i: usize](self) -> Pair { unsafe { return self.items.add(i) } }
    borrow as_slice(inout self) -> Slice<Pair> { unsafe { return self.items.as_slice(1) } }
}
struct Wrap { pub bag: Bag, pub other: i32 }
fn touch(x: i32, inout y: Ptr<Pair>) {}
fn touch_other(x: i32, inout y: i32) {}
fn run(inout y: Ptr<Pair>, f: borrow fn()) { f() }
`
	t.Run("bag[0].a vs inout bag.items rejected", func(t *testing.T) {
		src := prelude + `
fn main() -> i32 {
    var bag = Bag { items: Ptr<Pair>.null(), other: 0 }
    touch(bag[0].a, inout bag.items)
    return 0
}`
		_, errMsg := checkBorrow(t, src)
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
		_, errMsg := checkBorrow(t, src)
		if !strings.Contains(errMsg, "aliasing violation") {
			t.Fatalf("expected aliasing violation, got %q", errMsg)
		}
	})

	t.Run("closure reading bag[0].a vs inout bag.items rejected", func(t *testing.T) {
		src := prelude + `
fn main() -> i32 {
    var bag = Bag { items: Ptr<Pair>.null(), other: 0 }
    run(inout bag.items, || { let _ = bag[0].a })
    return 0
}`
		_, errMsg := checkBorrow(t, src)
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
		_, errMsg := checkBorrow(t, src)
		if errMsg != "" {
			t.Fatalf("expected disjoint fields before index to pass, got:\n%s", errMsg)
		}
	})
}

func TestHardeningBOwnedRvalueTempsAndOnceFnTryDrops(t *testing.T) {
	src := `
struct R { id: i32 }
impl Drop for R { fn drop(inout self) {} }
enum DropEnum { Empty, Full(R) }
impl Drop for DropEnum { fn drop(inout self) {} }

fn inspect(f: owned fn() -> i32) -> i32 { return f() }
fn peek(e: DropEnum) {}

fn main() -> i32 {
    let r = R { id: 7 }
    let _ = inspect([sink r] || r.id)
    peek(DropEnum.Empty)
    return 0
}
`
	plan, errMsg := checkBorrow(t, src)
	if errMsg != "" {
		t.Fatalf("unexpected borrow error:\n%s", errMsg)
	}
	if len(plan.TempDrops) < 2 {
		t.Fatalf("expected TempDrops for both owned closure temp and unit drop-enum temp, got %d: %+v", len(plan.TempDrops), plan.TempDrops)
	}
}
