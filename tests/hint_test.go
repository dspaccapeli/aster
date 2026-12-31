package tests

import "testing"

// What the errors about Rust syntax and names say to write (internal/parser/hints.go, internal/types/hints.go) has to
// be Aster.
func TestWhatHintsSuggestCompiles(t *testing.T) {
	t.Parallel()
	code, out := buildAndRun(t, `import "std/core"
import "std/io"
import "std/map"
import "std/sync"
import "std/test"
import "std/text"
import "std/vec"

struct Stock { items: vec.Vec<i32>, names: map.Map<str, i32> }
struct loop { value: i32 }
impl loop { fn show(self) { io.println(self.value) } }

fn first(xs: Slice<i32>) -> i32 { return xs[0] }
fn grow(inout x: i32) { x += 1 }
fn later() -> i32 { return todo() }
fn build(inout b: core.Builder) { b.push("built") }
fn guarded(m: sync.Mutex<i32>, s: sync.Shared<i32>) {}

fn main() {
    var x = 1
    grow(inout x)
    io.println(x)
    io.eprint("")
    let s = Stock { items: vec.from([7, 8]), names: map.Map<str, i32>.new() }
    io.println(first(s.items.as_slice()))
    io.println(vec.Vec<i32>.new().len() + s.names.len())
    io.println(text.format("{} of {}", [core.to_str(1), core.to_str(x)]))
    var b = core.Builder.new()
    build(inout b)
    io.println(b.into_str())
    test.assert(x == 2, "x")
    test.eq(x, 2)
    test.ne(x, 3)
    if !(x == 2) { panic("...") }
    for i in 0..x + 1 { io.print(i) }
    var xs = vec.from([5, 6])
    while true {
        let Option.Some(v) = xs.pop() else { break }
        io.print(v)
    }
    io.println("")
    loop { value: 11 }.show()
    let result = Result<i32, str>.Ok(42)
    match result { Result.Ok(value) => { io.println(value) }, _ => {} }
}
`)
	if want := "2\n7\n0\n1 of 2\nbuilt\n01265\n11\n42\n"; code != 0 || out != want {
		t.Fatalf("exit code %d, output:\n%s\nwant:\n%s", code, out, want)
	}
}
