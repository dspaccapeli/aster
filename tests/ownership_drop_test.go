package tests

import (
	"strings"
	"testing"

	"aster-lang/internal/driver"
)

func TestSlice03OwnershipAndDropOrder(t *testing.T) {
	t.Parallel()
	src := `
extern "C" fn putchar(c: i32) -> i32

struct Resource {
    tag: i32, // ASCII char printed on drop
}

impl Drop for Resource {
    fn drop(inout self) {
        unsafe { putchar(self.tag) }
    }
}

fn inspect(r: Resource) -> i32 {
    return r.tag
}

fn bump(inout r: Resource) {
    r.tag += 1
}

fn consume(sink r: Resource) -> i32 {
    return r.tag
}

fn early_return_test() -> i32 {
    let x = Resource { tag: 88 } // 'X'
    let y = Resource { tag: 89 } // 'Y'
    if x.tag == 88 {
        return 10 // drops Y then X
    }
    return 0
}

fn main() -> i32 {
    // 1. inout mutate + let borrow + sink move
    var r = Resource { tag: 65 } // 'A'
    bump(inout r)                // now 'B'
    let t = inspect(r)
    let consumed = consume(sink r) // drops 'B' inside consume

    // 2. Re-initialize moved var + overwrite alive var (drops old 'C', then 'D' at exit)
    r = Resource { tag: 67 } // 'C'
    r = Resource { tag: 68 } // drops 'C', now holds 'D'

    // 3. Reverse declaration order inside inner block: drops 'F' then 'E'
    {
        let e = Resource { tag: 69 } // 'E'
        let f = Resource { tag: 70 } // 'F'
    }

    // 4. Break inside loop drops loop-local 'G'
    var i = 0
    while i < 3 {
        let g = Resource { tag: 71 } // 'G'
        break
    }

    // 5. Early return drops 'Y' then 'X'
    let k = early_return_test()

    if t == 66 && consumed == 66 && k == 10 {
        return 42 // drops 'D' before returning 42
    }
    return 1
}
`
	code, out := buildAndRun(t, src)
	if code != 42 {
		t.Fatalf("expected exit code 42, got %d (output=%q)", code, out)
	}
	wantDropSeq := "BCFEGYXD"
	if out != wantDropSeq {
		t.Fatalf("expected exact drop sequence %q, got %q", wantDropSeq, out)
	}
}

func TestSlice03DisjointFieldsAndCopy(t *testing.T) {
	t.Parallel()
	src := `
@copy
struct Pair {
    x: i32,
    y: i32,
}

fn swap_i32(inout a: i32, inout b: i32) {
    let tmp = a
    a = b
    b = tmp
}

fn sum_pair(sink p: Pair) -> i32 {
    return p.x + p.y
}

fn main() -> i32 {
    var p = Pair { x: 12, y: 30 }
    swap_i32(inout p.x, inout p.y) // disjoint fields: allowed!
    let p2 = p                     // @copy: p remains alive
    let s1 = sum_pair(p)
    let s2 = sum_pair(p2)
    if p.x == 30 && s1 == 42 && s2 == 42 {
        return 42
    }
    return 1
}
`
	code, out := buildAndRun(t, src)
	if code != 42 {
		t.Fatalf("expected exit code 42, got %d (output=%q)", code, out)
	}
}

func TestSlice03InoutReplaceAndTryDrop(t *testing.T) {
	t.Parallel()
	src := `
extern "C" fn putchar(c: i32) -> i32

struct Resource {
    tag: i32,
}

impl Drop for Resource {
    fn drop(inout self) {
        unsafe { putchar(self.tag) }
    }
}

fn replace(inout r: Resource, new_tag: i32) {
    r = Resource { tag: new_tag } // drops old *r before overwriting
}

fn try_fail() -> Option<i32> {
    let local = Resource { tag: 84 } // 'T'
    let none = Option<i32>.None
    let v = none? // must drop 'T' before returning None
    return Option.Some(v)
}

fn main() -> i32 {
    var r = Resource { tag: 65 } // 'A'
    replace(inout r, 66)         // drops 'A', now 'B'
    _ = try_fail()           // drops 'T'
    return 42                    // drops 'B'
}
`
	code, out := buildAndRun(t, src)
	if code != 42 {
		t.Fatalf("expected exit code 42, got %d (output=%q)", code, out)
	}
	if out != "ATB" {
		t.Fatalf("expected drop sequence %q, got %q", "ATB", out)
	}
}

func TestSlice03NegativeCases(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		src     string
		wantErr string
	}{
		{
			name: "use after move",
			src: `
struct Res { id: i32 }
fn consume(sink r: Res) {}
fn inspect(r: Res) -> i32 { return r.id }
fn main() -> i32 {
    let r = Res { id: 1 }
    consume(sink r)
    return inspect(r)
}
`,
			wantErr: "use of moved value",
		},
		{
			name: "pass let as inout",
			src: `
struct Res { id: i32 }
fn bump(inout r: Res) { r.id += 1 }
fn main() -> i32 {
    let r = Res { id: 1 }
    bump(inout r)
    return 0
}
`,
			wantErr: "immutable",
		},
		{
			name: "aliasing inout and inout",
			src: `
struct Pair { x: i32, y: i32 }
fn f(inout a: Pair, inout b: Pair) {}
fn main() -> i32 {
    var p = Pair { x: 1, y: 2 }
    f(inout p, inout p)
    return 0
}
`,
			wantErr: "aliasing violation",
		},
		{
			name: "aliasing let field and inout field",
			src: `
struct N { n: i32 }
struct Pair { x: N, y: N }
fn f(a: N, inout b: N) {}
fn main() -> i32 {
    var p = Pair { x: N { n: 1 }, y: N { n: 2 } }
    f(p.x, inout p.x)
    return 0
}
`,
			wantErr: "aliasing violation",
		},
		{
			name: "aliasing inout root and inout field",
			src: `
struct Pair { x: i32, y: i32 }
fn f(inout a: Pair, inout b: i32) {}
fn main() -> i32 {
    var p = Pair { x: 1, y: 2 }
    f(inout p, inout p.x)
    return 0
}
`,
			wantErr: "aliasing violation",
		},
		{
			name: "partial move out of struct",
			src: `
struct Res { id: i32 }
struct Wrap { res: Res }
fn main() -> i32 {
    let w = Wrap { res: Res { id: 1 } }
    let r = w.res
    return 0
}
`,
			wantErr: "partial move",
		},
		{
			name: "conditional move in if without else",
			src: `
struct Res { id: i32 }
fn consume(sink r: Res) {}
fn main() -> i32 {
    let r = Res { id: 1 }
    if true {
        consume(sink r)
    }
    return 0
}
`,
			wantErr: "conditional move",
		},
		{
			name: "copy struct with non-copy field",
			src: `
struct Res { id: i32 }
@copy
struct Bad { r: Res }
fn main() -> i32 { return 0 }
`,
			wantErr: "cannot be @copy",
		},
		{
			name: "copy struct implementing Drop",
			src: `
@copy
struct Bad { id: i32 }
impl Drop for Bad {
    fn drop(inout self) {}
}
fn main() -> i32 { return 0 }
`,
			wantErr: "cannot be @copy",
		},
		{
			name: "move outer variable inside loop",
			src: `
struct Res { id: i32 }
fn consume(sink r: Res) {}
fn main() -> i32 {
    let r = Res { id: 1 }
    var i = 0
    while i < 2 {
        consume(sink r)
        i += 1
    }
    return 0
}
`,
			wantErr: "defined outside loop",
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

// What a path moved before it ended in a panic is still owned, and dropped once, on the paths that go on.
func TestMoveBeforePanicDropsOnce(t *testing.T) {
	t.Parallel()
	code, out := buildAndRun(t, `
extern "C" fn putchar(c: i32) -> i32

struct Resource { tag: i32 }

impl Drop for Resource {
    fn drop(inout self) {
        unsafe { putchar(self.tag) }
    }
}

fn consume(sink r: Resource) {}

fn give<T>(sink x: T) {}

fn branch(c: bool) {
    let a = Resource { tag: 65 } // 'A'
    if c {
        consume(sink a)
        panic("branch")
    }
    unsafe { putchar(49) } // '1': a is still alive
}

fn or_default<T>(sink x: Option<T>, sink other: T) -> T {
    match sink x {
        Option.Some(v) => return v
        Option.None => {
            give(sink other)
            panic("none")
        }
    }
}

fn main() -> i32 {
    branch(false)
    let b = or_default(Option.Some(Resource { tag: 66 }), Resource { tag: 67 }) // drops 'C'
    unsafe { putchar(50) } // '2'
    return b.tag
}
`)
	if code != 66 || out != "1AC2B" {
		t.Fatalf("got exit code %d and drops %q, want 66 and %q", code, out, "1AC2B")
	}
}
