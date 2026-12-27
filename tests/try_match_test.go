package tests

import (
	"strings"
	"testing"
)

// Programs that move, borrow and re-create heap-owning payloads through `?` and `match`. Each runs
// plainly and, when ASTER_TEST_SANITIZERS=1, under AddressSanitizer.
func TestTryAndMatchOwnership(t *testing.T) {
	t.Parallel()
	const prelude = `
import "std/mem"
fn mk() -> Option<mem.Buffer> { return Option.Some(mem.new_buffer(4)) }
fn none() -> Option<bool> { return Option.None }
fn eat(sink b: mem.Buffer) -> i32 { return b.len() as i32 }
fn res(ok: bool) -> Result<mem.Buffer, mem.Buffer> {
    if ok { return Result.Ok(mem.new_buffer(8)) }
    return Result.Err(mem.new_buffer(4))
}
`
	cases := []struct {
		name, src string
		want      int
	}{
		{"borrow, move and refill", `fn f() -> Option<i32> {
    var o = mk()
    let n = o?.len() + o?.len()
    o = Option.Some(o?)
    return Option.Some(n as i32 + eat(sink o?))
}
fn main() -> i32 { match f() { Option.Some(n) => { return n }, Option.None => { return 99 } } }`, 12},

		{"errors leave through ?", `fn f(ok: bool) -> Result<i32, mem.Buffer> {
    let r = res(ok)
    let n = r?.len()
    let b = r?
    return Result.Ok((n + b.len()) as i32)
}
fn n(r: Result<i32, mem.Buffer>) -> i32 {
    match r { Result.Ok(v) => { return v }, Result.Err(e) => { return 100 + e.len() as i32 } }
}
fn main() -> i32 { return n(f(true)) + n(f(false)) }`, 120},

		{"while condition with ? runs every iteration", `fn f() -> Option<i32> {
    var o = mk()
    var n = 0
    while o?.len() > 0 {
        n += 1
        if n == 3 { o = Option.Some(mem.new_buffer(0)) }
        if n > 5 { return Option.Some(50) }
    }
    return Option.Some(n)
}
fn main() -> i32 { match f() { Option.Some(n) => { return n }, Option.None => { return 99 } } }`, 3},

		{"break inside match leaves the loop", `fn main() -> i32 {
    var n = 0
    for k in 0..3 {
        var i = 0
        while true {
            let b = mem.new_buffer(4)
            match i {
                2 => {
                    match k {
                        1 => { break }
                        _ => {
                            n += 10
                            break
                        }
                    }
                }
                _ => {
                    i += 1
                    continue
                }
            }
            n += b.len() as i32 + 100
        }
    }
    return n
}`, 20},

		{"? on the right of && and || runs only when needed", `fn f(a: bool) -> Option<i32> {
    if a && none()? { return Option.Some(1) }
    if !a || none()? { return Option.Some(2) }
    return Option.Some(3)
}
fn main() -> i32 {
    var r = 0
    match f(false) { Option.Some(n) => { r += n }, Option.None => { r += 50 } }
    match f(true) { Option.Some(n) => { r += 50 }, Option.None => { r += 10 } }
    return r
}`, 12},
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
