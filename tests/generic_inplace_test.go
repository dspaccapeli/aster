package tests

import "testing"

// Generic code builds a returned Option or Result where the caller wants it (out_ret), and a match reads a scrutinee
// that no arm can change where it is, binding a payload of a type parameter as a pointer into it. A scrutinee an arm
// can change, a var, is copied first; a value taken from a Ptr is in storage of its own, so an arm may free or
// overwrite the slot. Res prints when it is dropped, so the output shows that every value is dropped once, and when.
const genericInPlaceProgram = `import "std/io"
import "std/vec"

struct Res { name: str, }

impl Drop for Res {
    fn drop(inout self) {
        io.print("drop ")
        io.println(self.name)
    }
}

fn res(name: str) -> Res { return Res { name: name } }
fn name_of(r: Res) -> str { return r.name }

fn show(sink o: Option<Res>) {
    match sink o {
        Option.Some(r) => { io.println(r.name) },
        Option.None => { io.println("none") },
    }
}

// Variants returned into out_ret, from a function and from an expression-bodied closure.
fn wrap<T>(sink x: T, keep: bool) -> Option<T> {
    if keep { return Option.Some(x) }
    return Option.None
}
fn nest<T>(sink x: T) -> Option<Option<T>> { return Option.Some(Option.Some(x)) }
fn apply<T>(sink x: T, f: borrow fn(sink T) -> Option<T>) -> Option<T> { return f(sink x) }
fn lift<T>(sink x: T) -> Option<T> { return apply(sink x, |y| Option.Some(y)) }

// Scrutinees read in place: a sink parameter, a let parameter.
fn pick<T>(sink r: Result<T, T>) -> T {
    match sink r { Result.Ok(v) => { return v }, Result.Err(e) => { return e } }
}
fn dropped<T>(sink o: Option<T>) {
    match sink o { Option.None => { io.println("was none") }, _ => { io.println("was some") } }
}
fn peek<T>(o: Option<T>, f: borrow fn(T) -> str) -> str {
    match o { Option.Some(v) => { return f(v) }, Option.None => { return "none" } }
}

// Scrutinees an arm changes, which must be copied first: a var given to match sink, and a value taken from a Ptr.
fn replace_bound<T>(sink first: Option<T>, sink y: T, f: borrow fn(T) -> str) {
    var o = first
    match sink o {
        Option.Some(v) => {
            o = Option.Some(y)
            io.println(f(v))
            io.println(peek(o, f))
        },
        Option.None => { o = Option.Some(y) },
    }
    io.println(peek(o, f))
}
fn replace_unbound<T>(sink first: Option<T>, sink y: T, f: borrow fn(T) -> str) {
    var o = first
    match sink o {
        Option.None => { o = Option.Some(y) },
        _ => { o = Option.Some(y) },
    }
    io.println(peek(o, f))
}
fn take_free<T>(p: Ptr<Option<T>>, f: borrow fn(T) -> str) {
    unsafe {
        match p.take() {
            Option.Some(v) => {
                p.free()
                io.println(f(v))
            },
            Option.None => { p.free() },
        }
    }
}
fn take_overwrite<T>(p: Ptr<Option<T>>, sink y: T) {
    unsafe {
        match p.take() {
            Option.None => { p.write(Option.Some(y)) },
            _ => { p.write(Option.Some(y)) },
        }
    }
}

fn main() -> i32 {
    show(wrap(res("a"), true))
    show(wrap(res("b"), false))
    match nest(res("c")) { Option.Some(inner) => { show(sink inner) }, Option.None => {} }
    show(lift(res("d")))
    let e = pick(Result<Res, Res>.Ok(res("e")))
    let f = pick(Result<Res, Res>.Err(res("f")))
    io.println(e.name)
    io.println(f.name)
    dropped(Option.Some(res("g")))
    dropped(Option<Res>.None)
    let h = Option.Some(res("h"))
    io.println(peek(h, name_of))
    replace_bound(Option.Some(res("i-old")), res("i-new"), name_of)
    replace_unbound(Option.Some(res("j-old")), res("j-new"), name_of)
    unsafe {
        let p: Ptr<Option<Res>> = ptr_alloc(1)
        p.write(Option.Some(res("k")))
        take_free(p, name_of)
        let q: Ptr<Option<Res>> = ptr_alloc(1)
        q.write(Option.Some(res("l-old")))
        take_overwrite(q, res("l-new"))
        show(q.take())
        q.free()
    }
    var v = vec.Vec<Res>.new()
    v.push(res("m1"))
    v.push(res("m2"))
    var going = true
    while going {
        match v.pop() {
            Option.Some(r) => { io.println(r.name) },
            Option.None => { going = false },
        }
    }
    return 0
}
`

const genericInPlaceWant = `a
drop a
drop b
none
c
drop c
d
drop d
e
f
was some
drop g
was none
h
i-old
i-new
drop i-old
i-new
drop i-new
drop j-old
j-new
drop j-new
k
drop k
drop l-old
l-new
drop l-new
m2
drop m2
m1
drop m1
drop h
drop f
drop e
`

func TestGenericResultsAndMatchesInPlace(t *testing.T) {
	for _, san := range append([]string{""}, sanitizerModes()...) {
		code, out := runSanitized(t, sanitizedProgram(t, genericInPlaceProgram, san))
		if code != 0 || hasSanitizerReport(out) || out != genericInPlaceWant {
			t.Fatalf("%q: exit %d, output:\n%s\nwant:\n%s", san, code, out, genericInPlaceWant)
		}
	}
}
