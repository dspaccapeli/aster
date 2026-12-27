package tests

import (
	"strings"
	"testing"

	"aster-lang/internal/driver"
)

func TestSlice02StructsEnumsMatch(t *testing.T) {
	t.Parallel()
	src := `
struct Point {
    x: i32,
    y: i32,
}

enum ParseErr {
    Empty,
    TooLarge(i32),
}

enum IntResult {
    Ok(i32),
    Err(ParseErr),
}

fn check_point(p: Point) -> IntResult {
    if p.x == 0 {
        return IntResult.Err(ParseErr.Empty)
    }
    return IntResult.Ok(p.x + p.y)
}

fn main() -> i32 {
    var p = Point { x: 5, y: 32 }
    p.x += 5
    match check_point(p) {
        IntResult.Ok(v) => return v,
        IntResult.Err(_) => return 1,
    }
    return 0
}
`
	code, out := buildAndRun(t, src)
	if code != 42 {
		t.Fatalf("expected exit code 42, got %d (output=%q)", code, out)
	}
}

func TestSlice02OptionResultTry(t *testing.T) {
	t.Parallel()
	src := `
enum ErrKind {
    Neg,
    Zero,
}

fn checked_pos(x: i32) -> Result<i32, ErrKind> {
    if x < 0 {
        return Result.Err(ErrKind.Neg)
    }
    if x == 0 {
        return Result.Err(ErrKind.Zero)
    }
    return Result.Ok(x)
}

fn double_pos(a: i32, b: i32) -> Result<i32, ErrKind> {
    let x = checked_pos(a)?
    let y = checked_pos(b)?
    return Result.Ok(x + y)
}

fn maybe_inc(opt: Option<i32>) -> Option<i32> {
    let v = opt?
    return Option.Some(v + 2)
}

fn main() -> i32 {
    var total = 0
    match double_pos(15, 25) {
        Result.Ok(v) => { total += v }
        Result.Err(_) => return 1,
    }
    match double_pos(-1, 5) {
        Result.Ok(_) => return 2,
        Result.Err(e) => {
            match e {
                ErrKind.Neg => { total += 0 }
                ErrKind.Zero => return 3,
            }
        }
    }
    match maybe_inc(Option<i32>.Some(total)) {
        Option.Some(v) => return v, // 40 + 2 = 42
        Option.None => return 4,
    }
    return 5
}
`
	code, out := buildAndRun(t, src)
	if code != 42 {
		t.Fatalf("expected exit code 42, got %d (output=%q)", code, out)
	}
}

func TestSlice02SliceForCast(t *testing.T) {
	t.Parallel()
	src := `
import "std/vec"
fn main() -> i32 {
    var nums = vec.from([5, 10, 17, 99])
    nums[1] += 5
    var sum = 0
    for i in 0..nums.len() {
        if i == 3 {
            break
        }
        sum += nums[i]
    }
    // 5 + 15 + 17 = 37
    let s = "A" // ASCII 65
    let extra = (s[0] as i32) - 60 // 5
    return sum + extra // 42
}
`
	code, out := buildAndRun(t, src)
	if code != 42 {
		t.Fatalf("expected exit code 42, got %d (output=%q)", code, out)
	}
}

func TestSlice02BoundsCheckPanic(t *testing.T) {
	t.Parallel()
	src := `
fn at(nums: Slice<i32>, i: usize) -> i32 { return nums[i] }
fn main() -> i32 { return at([1, 2, 3], 5) }
`
	code, out := buildAndRun(t, src)
	if code == 0 {
		t.Fatalf("expected non-zero abort exit code on OOB index, got 0")
	}
	if !strings.Contains(out, "out of bounds") {
		t.Fatalf("expected bounds check panic message, got %q", out)
	}
}

func TestSlice02ExplicitPanic(t *testing.T) {
	t.Parallel()
	src := `
fn main() -> i32 {
    panic("kaboom")
    return 0
}
`
	code, out := buildAndRun(t, src)
	if code == 0 {
		t.Fatalf("expected non-zero abort exit code on panic, got 0")
	}
	if !strings.Contains(out, "kaboom") {
		t.Fatalf("expected panic message 'kaboom', got %q", out)
	}
}

func TestSlice02NegativeCases(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		src     string
		wantErr string
	}{
		{
			name: "non-exhaustive match",
			src: `
enum Color { Red, Green, Blue }
fn main() -> i32 {
    let c = Color.Red
    match c {
        Color.Red => return 1,
        Color.Green => return 2,
    }
    return 0
}
`,
			wantErr: "non-exhaustive match",
		},
		{
			name: "unknown struct field",
			src: `
struct Point { x: i32 }
fn main() -> i32 {
    let p = Point { x: 1 }
    return p.z
}
`,
			wantErr: "no field",
		},
		{
			name: "mutate field of let struct",
			src: `
struct Point { x: i32 }
fn main() -> i32 {
    let p = Point { x: 1 }
    p.x = 2
    return p.x
}
`,
			wantErr: "immutable",
		},
		{
			name: "try in non-Result function",
			src: `
fn main() -> i32 {
    let o = Option<i32>.Some(1)
    let v = o?
    return v
}
`,
			wantErr: "requires enclosing function to return Option",
		},
		{
			name: "slice inside struct forbidden",
			src: `
struct Bad {
    items: Slice<i32>,
}
fn main() -> i32 { return 0 }
`,
			wantErr: "cannot store Slice<i32> inside struct",
		},
		{
			name: "break outside loop",
			src: `
fn main() -> i32 {
    break
    return 0
}
`,
			wantErr: "break outside of loop",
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
