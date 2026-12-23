package tests

import (
	"testing"
)

const fnAsTypeParamProgram = `
import "std/io"
import "std/vec"

fn add1(x: i32) -> i32 { return x + 1 }
fn mul2(x: i32) -> i32 { return x * 2 }

fn id<T>(sink x: T) -> T { return x }
fn pick_first<T>(a: T, b: T, f: fn(T) -> i32) -> i32 { return f(a) }

fn main() -> i32 {
    let f1 = id(add1)
    io.println(f1(41))

    let opt = Option.Some(mul2)
    let f2 = opt.unwrap()
    io.println(f2(21))

    var fns = vec.Vec<fn(i32) -> i32>.new()
    fns.push(add1)
    fns.push(mul2)
    io.println(fns[0](fns[1](10)))
    let g1 = fns.pop().unwrap()
    let g0 = fns.pop().unwrap()
    io.println(g0(g1(10)))

    // let parameter of type T receiving a named function directly (must not take &fn_sym).
    let r = pick_first(add1, mul2, |f| f(9))
    io.println(r)
    return 0
}
`

func TestPlainFnValueForTypeParam(t *testing.T) {
	const want = "42\n42\n21\n21\n10\n"
	for _, san := range append([]string{""}, sanitizerModes()...) {
		code, out := runSanitized(t, sanitizedProgram(t, fnAsTypeParamProgram, san))
		if code != 0 || out != want {
			t.Fatalf("sanitizer %q: exit %d, output %q, want %q", san, code, out, want)
		}
	}
}

const genericSliceLiteralProgram = `
import "std/io"

struct Tag { name: str }
impl Drop for Tag {
    fn drop(inout self) {
        io.print("drop ")
        io.println(self.name)
    }
}
impl Eq for Tag {
    fn eq(self, other: Tag) -> bool { return self.name == other.name }
}

fn count_matches<T: Eq>(xs: Slice<T>, target: T) -> i32 {
    var n = 0
    for x in xs {
        if x == target { n += 1 }
    }
    return n
}

fn pair_matches<T: Eq>(sink a: T, sink b: T, target: T) -> i32 {
    let xs = [a, b]
    return count_matches(xs, target)
}

fn count_some<T>(xs: Slice<Option<T>>) -> i32 {
    var n = 0
    for item in xs {
        match item {
            Option.Some(_) => { n += 1 }
            Option.None => {}
        }
    }
    return n
}

fn wrap_pair<T>(sink a: T, sink b: T) -> i32 {
    let opts = [Option.Some(a), Option<T>.None, Option.Some(b)]
    return count_some(opts)
}

fn main() -> i32 {
    io.println(pair_matches(1, 2, 2))
    io.println(pair_matches(Tag { name: "a" }, Tag { name: "b" }, Tag { name: "a" }))
    io.println(wrap_pair(Tag { name: "c" }, Tag { name: "d" }))
    return 0
}
`

func TestGenericSliceLiterals(t *testing.T) {
	const want = "1\ndrop a\ndrop b\n1\ndrop a\ndrop c\ndrop d\n2\n"
	for _, san := range append([]string{""}, sanitizerModes()...) {
		code, out := runSanitized(t, sanitizedProgram(t, genericSliceLiteralProgram, san))
		if code != 0 || out != want {
			t.Fatalf("sanitizer %q: exit %d, output:\n%s\nwant:\n%s", san, code, out, want)
		}
	}
}
