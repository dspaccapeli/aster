package tests

import (
	"strings"
	"testing"

	"aster-lang/internal/driver"
)

const eqOperatorProgram = `
import "std/io"
import "std/core"

@copy
struct Point {
    x: i32,
    y: i32,
}

struct Named {
    name: str,
    id: i32,
}

struct Mod10 {
    v: i32,
}

impl Eq for Mod10 {
    fn eq(self, other: Mod10) -> bool {
        return (self.v % 10) == (other.v % 10)
    }
}

enum Color {
    Red,
    Rgb(i32),
}

fn same<T: Eq>(a: T, b: T) -> bool {
    return a == b
}

fn diff<T: Eq>(a: T, b: T) -> bool {
    return a != b
}

fn opt_same<T: Eq>(a: Option<T>, b: Option<T>) -> bool {
    return a == b
}

fn make_named(tag: i32) -> Named {
    var b = core.Builder.new()
    b.push("n")
    b.push(tag)
    return Named { name: b.into_str(), id: tag }
}

fn main() -> i32 {
    let p1 = Point { x: 1, y: 2 }
    let p2 = Point { x: 1, y: 2 }
    let p3 = Point { x: 1, y: 3 }
    if !(p1 == p2) || (p1 != p2) || (p1 == p3) || !(p1 != p3) { return 1 }

    let n1 = make_named(7)
    let n2 = make_named(7)
    let n3 = make_named(8)
    if !(n1 == n2) || (n1 != n2) || (n1 == n3) || !(n1 != n3) { return 2 }

    // Temporaries with Drop on both sides.
    if !(make_named(42) == make_named(42)) { return 3 }
    if !(make_named(42) != make_named(43)) { return 4 }

    // Explicit impl Eq.
    if !(Mod10 { v: 13 } == Mod10 { v: 23 }) { return 5 }
    if !(Mod10 { v: 13 } != Mod10 { v: 24 }) { return 6 }

    // Enums.
    if !(Color.Red == Color.Red) || (Color.Red != Color.Red) { return 7 }
    if !(Color.Rgb(5) == Color.Rgb(5)) || !(Color.Rgb(5) != Color.Rgb(6)) { return 8 }
    if Color.Red == Color.Rgb(0) { return 9 }

    // Generic Option and type-parameter witness dispatch.
    let o1: Option<i32> = Option.Some(9)
    let o2: Option<i32> = Option.Some(9)
    let o3: Option<i32> = Option.None
    if !(o1 == o2) || (o1 == o3) || !(o3 == Option.None) { return 10 }
    if !same(p1, p2) || diff(p1, p2) || !diff(p1, p3) { return 11 }
    if !same(n1, n2) || !diff(n1, n3) { return 12 }
    if !opt_same(o1, o2) || opt_same(o1, o3) { return 13 }

    io.println("eq-ok")
    return 0
}
`

const sliceSubsliceProgram = `
import "std/io"
import "std/vec"
import "std/core"

fn sum(xs: Slice<i32>) -> i32 {
    var total: i32 = 0
    for x in xs {
        total += x
    }
    return total
}

fn add_one(inout xs: Slice<i32>) {
    for i in 0..xs.len() {
        xs[i] += 1
    }
}

fn count_elems<T>(xs: Slice<T>, lo: usize, hi: usize) -> usize {
    return xs[lo..hi].len()
}

fn swap_ends<T>(inout xs: Slice<T>) {
    if xs.len() >= 2 {
        core.split_at(inout xs, 1, |left, right| {
            core.swap(inout left[0], inout right[right.len() - 1])
        })
    }
}

fn main() -> i32 {
    var five = vec.from([10, 20, 30, 40, 50])
    let failed = check(inout five.as_slice())
    if failed == 0 { io.println("subslice-ok") }
    return failed
}

fn check(inout nums: Slice<i32>) -> i32 {
    if sum(nums[1..4]) != 90 { return 1 }
    if sum(nums[0..0]) != 0 { return 2 }
    if sum(nums[5..5]) != 0 { return 3 }
    if sum(nums[1..5][1..3]) != 70 { return 4 }

    // Mutate through sub-slice (inout parameter and direct element assign).
    add_one(inout nums[1..4])
    if nums[0] != 10 || nums[1] != 21 || nums[2] != 31 || nums[3] != 41 || nums[4] != 50 { return 5 }
    nums[2..5][1] = 99
    if nums[3] != 99 { return 6 }

    // Vec view sub-slicing including empty Vec (NULL+0 UBSan check).
    var empty: vec.Vec<i32> = vec.Vec.new()
    if empty.as_slice()[0..0].len() != 0 { return 7 }

    var v: vec.Vec<i32> = vec.Vec.new()
    v.push(1)
    v.push(2)
    v.push(3)
    v.push(4)
    add_one(inout v.as_slice()[1..3])
    if v[0] != 1 || v[1] != 3 || v[2] != 4 || v[3] != 4 { return 8 }

    // Generic Slice<T> sub-slicing (concrete and opaque T).
    if count_elems(nums[0..5], 1, 4) != 3 { return 9 }
    swap_ends(inout nums[1..4])
    if nums[1] != 99 || nums[3] != 21 { return 10 }

    // Non-@copy elements (str) and for-loop over sub-slice.
    var words: vec.Vec<str> = vec.Vec.new()
    words.push("a")
    words.push("b")
    words.push("c")
    words.push("d")
    swap_ends(inout words.as_slice()[1..3])
    var joined = core.Builder.new()
    for w in words.as_slice()[1..4] {
        joined.push(w)
    }
    if joined.into_str() != "cbd" { return 11 }

    return 0
}
`

func TestEqOperator(t *testing.T) {
	t.Parallel()
	code, out := buildAndRunProject(t, writeProject(t, map[string]string{"app/main.aster": eqOperatorProgram}), "app")
	if code != 0 || strings.TrimSpace(out) != "eq-ok" {
		t.Fatalf("exit %d, output %q", code, out)
	}
}

func TestEqOperatorErrors(t *testing.T) {
	t.Parallel()
	main := "\nfn main() -> i32 { return 0 }\n"
	cases := []struct {
		name string
		src  string
		want string
	}{
		{
			"struct without Eq",
			"struct S { x: fn() }\nfn f(a: S, b: S) -> bool { return a == b }" + main,
			"does not implement Eq",
		},
		{
			"enum without Eq",
			"enum E { A, B(fn()) }\nfn f(a: E, b: E) -> bool { return a != b }" + main,
			"does not implement Eq",
		},
		{
			"type param without Eq bound",
			"fn f<T>(a: T, b: T) -> bool { return a == b }" + main,
			"does not implement Eq",
		},
		{
			"Option of non-Eq",
			"struct S { x: fn() }\nfn f(a: Option<S>, b: Option<S>) -> bool { return a == b }" + main,
			"does not implement Eq",
		},
		{
			"borrow hold on LHS during RHS move",
			`struct Box { x: i32 }
fn take(sink b: Box) -> Box { return b }
fn f(sink b: Box) -> bool { return b == take(sink b) }` + main,
			"already in use",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := writeProject(t, map[string]string{"app/main.aster": tc.src})
			err := driver.CheckProject(root, "app", packageOptions(t))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("want error containing %q, got: %v", tc.want, err)
			}
		})
	}
}

func TestSliceSubslice(t *testing.T) {
	t.Parallel()
	code, out := buildAndRunProject(t, writeProject(t, map[string]string{"app/main.aster": sliceSubsliceProgram}), "app")
	if code != 0 || strings.TrimSpace(out) != "subslice-ok" {
		t.Fatalf("exit %d, output %q", code, out)
	}
}

func TestSliceSubslicePanic(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		expr string
	}{
		{"inverted", "let n = nums[3..2].len()"},
		{"past end", "let n = nums[1..6].len()"},
		{"negative start", "let neg: i64 = -1\n    let n = nums[neg..2].len()"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			src := `
fn part(nums: Slice<i32>) -> i32 {
    ` + tc.expr + `
    return n as i32
}
fn main() -> i32 { return part([1, 2, 3, 4]) }
`
			code, out := buildAndRun(t, src)
			if code == 0 || !strings.Contains(out, "slice bounds") {
				t.Fatalf("expected slice bounds panic for %s, got exit %d, output %q", tc.expr, code, out)
			}
		})
	}
}

func TestSliceSubsliceErrors(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		src  string
		want string
	}{
		{
			"store sub-slice in variable",
			`fn f(nums: Slice<i32>) -> i32 {
    let sub = nums[0..2]
    return sub.len() as i32
}`,
			"cannot be kept in a variable",
		},
		{
			"assign to sub-slice",
			`fn f(inout nums: Slice<i32>) { nums[0..2] = [4, 5] }`,
			"cannot be replaced",
		},
		{
			"inout sub-slice of immutable slice",
			`fn touch(inout xs: Slice<i32>) {}
fn f(nums: Slice<i32>) { touch(inout nums[0..2]) }`,
			"immutable variable",
		},
		{
			"aliasing two inout sub-slices",
			`fn both(inout a: Slice<i32>, inout b: Slice<i32>) {}
fn f(inout nums: Slice<i32>) { both(inout nums[0..2], inout nums[2..4]) }`,
			"aliasing violation",
		},
		{
			"aliasing let and inout sub-slices",
			`fn both(a: Slice<i32>, inout b: Slice<i32>) {}
fn f(inout nums: Slice<i32>) { both(nums[0..2], inout nums[2..4]) }`,
			"aliasing violation",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, text, err := driver.CheckSource("neg.aster", []byte(tc.src))
			if err == nil || !strings.Contains(text, tc.want) {
				t.Fatalf("want error containing %q, got:\n%s", tc.want, text)
			}
		})
	}
}

func TestEqAndSubsliceUnderSanitizers(t *testing.T) {
	t.Parallel()
	for _, san := range requireSanitizers(t) {
		code, out := runSanitized(t, sanitizedProgram(t, eqOperatorProgram, san))
		if code != 0 || strings.TrimSpace(out) != "eq-ok" {
			t.Fatalf("%s eq: exit %d, output %q", san, code, out)
		}
		code, out = runSanitized(t, sanitizedProgram(t, sliceSubsliceProgram, san))
		if code != 0 || strings.TrimSpace(out) != "subslice-ok" {
			t.Fatalf("%s subslice: exit %d, output %q", san, code, out)
		}
	}
}
