package tests

import (
	"strings"
	"testing"

	"aster-lang/internal/driver"
)

func TestSlice04PolymorphicGenericsSingleBody(t *testing.T) {
	t.Parallel()
	src := `
trait Ord {
    fn cmp(self, other: Self) -> i32
}

@copy
struct Score {
    val: i32,
}

impl Ord for Score {
    fn cmp(self, other: Score) -> i32 {
        return self.val - other.val
    }
}

impl Ord for i32 {
    fn cmp(self, other: i32) -> i32 {
        return self - other
    }
}

// Compiled ONCE as a single polymorphic C function via Ord witness table
fn max<T: Ord>(sink a: T, sink b: T) -> T {
    if a.cmp(b) >= 0 {
        return a
    }
    return b
}

fn main() -> i32 {
    let best_score = max(Score { val: 10 }, Score { val: 30 })
    let best_int = max(5, 12)
    if best_score.eq(Score { val: 30 }) {
        return best_score.val + best_int // 30 + 12 = 42
    }
    return 1
}
`
	// Verify true witness-table polymorphism: only ONE C definition of `max`.
	cSrc, diagText, err := driver.CheckSource("poly.aster", []byte(src))
	if err != nil {
		t.Fatalf("CheckSource failed:\n%s", diagText)
	}
	defCount := strings.Count(cSrc, "aster_main_F_max(")
	// Expected: 1 forward proto + 1 function def + 2 call sites = 4 occurrences,
	// and specifically only 1 function body opening `aster_main_F_max(...) {`.
	bodyCount := strings.Count(cSrc, "void aster_main_F_max(")
	if bodyCount != 2 { // 1 prototype + 1 definition
		t.Fatalf("expected 1 prototype + 1 single polymorphic definition of max (2 matches), got %d (total refs=%d)\nC:\n%s", bodyCount, defCount, cSrc)
	}

	code, out := buildAndRun(t, src)
	if code != 42 {
		t.Fatalf("expected exit code 42, got %d (output=%q)", code, out)
	}
}

func TestSlice04GenericDropNoLeak(t *testing.T) {
	t.Parallel()
	src := `
extern "C" fn putchar(c: i32) -> i32

trait Ord {
    fn cmp(self, other: Self) -> i32
}

struct Token {
    val: i32, // ASCII char
}

impl Drop for Token {
    fn drop(inout self) {
        unsafe { putchar(self.val) }
    }
}

impl Ord for Token {
    fn cmp(self, other: Token) -> i32 {
        return self.val - other.val
    }
}

fn max<T: Ord>(sink a: T, sink b: T) -> T {
    if a.cmp(b) >= 0 {
        return a // drops b dynamically via w_T->type->drop!
    }
    return b // drops a dynamically via w_T->type->drop!
}

fn main() -> i32 {
    let lo = Token { val: 65 } // 'A' (loses -> dropped inside max)
    let hi = Token { val: 66 } // 'B' (wins -> returned, dropped at main exit)
    let winner = max(sink lo, sink hi)
    if winner.val == 66 {
        return 42
    }
    return 1
}
`
	code, out := buildAndRun(t, src)
	if code != 42 {
		t.Fatalf("expected exit code 42, got %d (output=%q)", code, out)
	}
	if out != "AB" {
		t.Fatalf("expected exact drop order %q (loser dropped in max, winner at main exit), got %q", "AB", out)
	}
}

func TestSlice04InferredEqCloneDisplay(t *testing.T) {
	t.Parallel()
	src := `
import "std/io"
struct Point {
    x: i32,
    y: i32,
}

fn dup<T: Clone>(x: T) -> T {
    return x.clone()
}

fn main() -> i32 {
    let p1 = Point { x: 20, y: 22 }
    let p2 = dup(p1)
    io.print(p2)
    if p1.eq(p2) {
        return p2.x + p2.y // 42
    }
    return 1
}
`
	code, out := buildAndRun(t, src)
	if code != 42 {
		t.Fatalf("expected exit code 42, got %d (output=%q)", code, out)
	}
	wantOut := "Point { x: 20, y: 22 }"
	if out != wantOut {
		t.Fatalf("expected %q, got %q", wantOut, out)
	}
}

func TestSlice04NegativeCases(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		src     string
		wantErr string
	}{
		{
			name: "missing trait bound impl",
			src: `
trait Ord { fn cmp(self, other: Self) -> i32 }
struct NoOrd { x: i32 }
fn max<T: Ord>(sink a: T, sink b: T) -> T {
    if a.cmp(b) >= 0 { return a }
    return b
}
fn main() -> i32 {
    let _ = max(NoOrd { x: 1 }, NoOrd { x: 2 })
    return 0
}
`,
			wantErr: "does not implement trait \"Ord\"",
		},
		{
			name: "impl missing required method",
			src: `
trait Ord { fn cmp(self, other: Self) -> i32 }
struct Bad { x: i32 }
impl Ord for Bad {}
fn main() -> i32 { return 0 }
`,
			wantErr: "missing method \"cmp\"",
		},
		{
			name: "impl wrong return type",
			src: `
trait Ord { fn cmp(self, other: Self) -> i32 }
struct Bad { x: i32 }
impl Ord for Bad {
    fn cmp(self, other: Bad) -> bool { return true }
}
fn main() -> i32 { return 0 }
`,
			wantErr: "returns bool, trait Ord expects i32",
		},
		{
			name: "comparing a type with a non-Eq field",
			src: `
struct Opaque { x: fn() }
struct Wrap { o: Opaque }
fn same(a: Wrap, b: Wrap) -> bool { return a == b }
fn main() -> i32 { return 0 }
`,
			wantErr: `type does not implement Eq: its field "o" of type Opaque does not implement Eq: its field "x" of type fn() -> unit does not implement Eq`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, diagText, err := driver.CheckSource("neg.aster", []byte(tc.src))
			if err == nil {
				t.Fatalf("expected compile error containing %q, but succeeded", tc.wantErr)
			}
			if !strings.Contains(diagText, tc.wantErr) {
				t.Fatalf("expected error containing %q, got:\n%s", tc.wantErr, diagText)
			}
		})
	}
}
