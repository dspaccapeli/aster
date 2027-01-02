package tests

import (
	"strings"
	"testing"
)

func TestMultiSpanDiagnostics(t *testing.T) {
	tests := []struct {
		name string
		src  string
		want []string
	}{
		{
			name: "use after move shows move site",
			src: `
struct Box { v: i32 }
fn consume(sink b: Box) {}
fn read(b: Box) {}
fn main() {
    let b = Box { v: 1 }
    consume(sink b)
    read(b)
}
`,
			want: []string{
				`error: use of moved value "b"`,
				`note: value moved here`,
			},
		},
		{
			name: "closure captures moved value shows move site",
			src: `
struct Box { v: i32 }
fn consume(sink b: Box) {}
fn run(f: fn() -> i32) -> i32 { return f() }
fn main() {
    let b = Box { v: 1 }
    consume(sink b)
    _ = run([b] || b.v)
}
`,
			want: []string{
				`error: closure captures "b", which has been moved`,
				`note: value moved here`,
			},
		},
		{
			name: "exclusivity aliasing shows first argument",
			src: `
struct Box { v: i32 }
fn both(a: Box, inout b: Box) {}
fn main() {
    var b = Box { v: 1 }
    both(b, inout b)
}
`,
			want: []string{
				`error: aliasing violation: cannot pass "b" as inout while it is already passed as read-only in the same call`,
				`note: first passed as read-only here`,
			},
		},
		{
			name: "conditional move in if/else shows move site",
			src: `
struct Box { v: i32 }
fn consume(sink b: Box) {}
fn main() {
    let b = Box { v: 1 }
    if true {
        consume(sink b)
    }
}
`,
			want: []string{
				`error: conditional move: variable "b" is moved in only one branch of if/else`,
				`note: value moved here`,
			},
		},
		{
			name: "use after move points to the branch that reaches the use",
			src: `struct Box { v: i32 }
fn consume(sink b: Box) {}
fn read(b: Box) {}
fn main() {
    let b = Box { v: 1 }
    if true {
        consume(sink b)
    } else {
        consume(sink b)
        return
    }
    read(b)
}
`,
			want: []string{
				`error: use of moved value "b"`,
				`test.aster:7:22: note: value moved here`,
			},
		},
		{
			name: "conditional move points to the branch that leaves the value moved",
			src: `struct Box { v: i32 }
fn consume(sink b: Box) {}
fn main() {
    var b = Box { v: 1 }
    if true {
        consume(sink b)
    } else {
        consume(sink b)
        b = Box { v: 2 }
    }
}
`,
			want: []string{
				`error: conditional move: variable "b" is moved in only one branch of if/else`,
				`test.aster:6:22: note: value moved here`,
			},
		},
		{
			name: "mutation inside borrowing match arm shows match",
			src: `
struct Box { v: i32 }
enum Maybe { Some(Box), None }
fn main() {
    var m = Maybe.Some(Box { v: 1 })
    match m {
        Maybe.Some(b) => {
            m = Maybe.None
            _ = b.v
        }
        Maybe.None => {}
    }
}
`,
			want: []string{
				`error: cannot assign to "m" inside this match arm`,
				`note: match borrows "m" here`,
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			errs, _ := checkSource(t, "test.aster", tc.src)
			for _, w := range tc.want {
				if !strings.Contains(errs, w) {
					t.Errorf("expected diagnostic containing %q, got:\n%s", w, errs)
				}
			}
		})
	}
}
