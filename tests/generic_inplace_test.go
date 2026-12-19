package tests

import (
	"strings"
	"testing"
)

// Generic code builds a returned Option or Result where the caller wants it (out_ret), and a match reads a scrutinee
// that no arm can change where it is, binding a payload of a type parameter as a pointer into it. These programs move
// heap-owning payloads through both paths, and through the copying path that a scrutinee an arm can change still
// takes. Each runs plainly and, when ASTER_TEST_SANITIZERS=1, under AddressSanitizer.
func TestGenericResultsAndMatchesInPlace(t *testing.T) {
	const prelude = `
import "std/mem"
import "std/vec"

fn wrap<T>(sink x: T, keep: bool) -> Option<T> {
    if keep { return Option.Some(x) }
    return Option.None
}
fn nest<T>(sink x: T) -> Option<Option<T>> { return Option.Some(Option.Some(x)) }
fn pick<T>(sink r: Result<T, T>) -> T {
    match sink r { Result.Ok(v) => { return v }, Result.Err(e) => { return e } }
}
fn again<T>(sink o: Option<T>) -> Option<T> {
    match sink o { Option.Some(v) => { return Option.Some(v) }, Option.None => { return Option.None } }
}
fn dropped<T>(sink o: Option<T>) -> i32 {
    match sink o { Option.None => { return 0 }, _ => { return 1 } }
}
fn size_of<T>(o: Option<T>, f: borrow fn(T) -> i32) -> i32 {
    match o { Option.Some(v) => { return f(v) }, Option.None => { return -1 } }
}
fn refill<T>(inout o: Option<T>, sink y: T, f: borrow fn(T) -> i32) -> i32 {
    var n = 0
    match o { Option.Some(v) => { n = f(v) }, Option.None => {} }
    match o {
        Option.Some(_) => {
            o = Option.Some(y)
            return n + 1000
        },
        Option.None => {
            o = Option.Some(y)
            return n
        },
    }
}
fn blen(b: mem.Buffer) -> i32 { return b.len() as i32 }
fn olen(o: Option<mem.Buffer>) -> i32 {
    match o { Option.Some(b) => { return b.len() as i32 }, Option.None => { return 100 } }
}
`
	cases := []struct {
		name, src string
		want      int
	}{
		{"variants returned into out_ret, and the argument dropped on the early exit", `fn main() -> i32 {
    return olen(wrap(mem.new_buffer(3), true)) + olen(wrap(mem.new_buffer(5), false))
}`, 103},

		{"a nested variant evaluates its payload before writing", `fn main() -> i32 {
    match nest(mem.new_buffer(7)) {
        Option.Some(inner) => { return olen(inner) },
        Option.None => { return 99 },
    }
}`, 7},

		{"match sink binds payloads in place and moves them out", `fn main() -> i32 {
    let a = pick(Result<mem.Buffer, mem.Buffer>.Ok(mem.new_buffer(2)))
    let b = pick(Result<mem.Buffer, mem.Buffer>.Err(mem.new_buffer(4)))
    return a.len() as i32 + b.len() as i32 + olen(again(Option.Some(mem.new_buffer(6))))
}`, 12},

		{"an arm that does not bind drops the whole value once", `fn main() -> i32 {
    return dropped(Option.Some(mem.new_buffer(9))) + dropped(Option<mem.Buffer>.None) * 10
}`, 1},

		{"a let parameter is read in place and left to its owner", `fn main() -> i32 {
    let o = Option.Some(mem.new_buffer(5))
    let n = size_of(o, blen) + size_of(o, blen)
    return n + olen(o)
}`, 15},

		{"an inout scrutinee that an arm replaces is copied first", `fn main() -> i32 {
    var o = Option.Some(mem.new_buffer(2))
    let first = refill(inout o, mem.new_buffer(30), blen)
    var e = Option<mem.Buffer>.None
    let none = refill(inout e, mem.new_buffer(4), blen)
    return first + none + olen(o) + olen(e)
}`, 1036 % 256},

		{"popping a Vec of heap values", `fn main() -> i32 {
    var v = vec.Vec<mem.Buffer>.new()
    for i in 0..5 { v.push(mem.new_buffer(i as usize)) }
    var n = 0
    var going = true
    while going {
        match v.pop() {
            Option.Some(b) => { n = n * 10 + b.len() as i32 },
            Option.None => { going = false },
        }
    }
    return n % 256
}`, 43210 % 256},
	}
	for _, tc := range cases {
		modes := []string{""}
		if len(sanitizerModes()) > 0 {
			modes = append(modes, "address")
		}
		for _, san := range modes {
			t.Run(tc.name+"/"+san, func(t *testing.T) {
				code, out := runSanitized(t, sanitizedProgram(t, prelude+tc.src, san))
				if code != tc.want || strings.Contains(out, "Sanitizer") {
					t.Fatalf("exit %d, want %d:\n%s", code, tc.want, out)
				}
			})
		}
	}
}
