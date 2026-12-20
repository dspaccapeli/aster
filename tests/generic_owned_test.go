package tests

import "testing"

// genericOwnedProgram creates closures that own their captures inside generic functions and methods (SPEC §3.5). They
// hold values known only through a descriptor, are returned to code that knows nothing of T, and run after the call
// that made them, whose stack held descriptors and witness tables they need. Each Res must be dropped exactly once.
const genericOwnedProgram = `
import "std/core"
import "std/io"
import "std/thread"
import "std/time"
import "std/vec"

struct Res { name: str }
impl Drop for Res {
    fn drop(inout self) {
        io.print("drop ")
        io.println(self.name)
    }
}
impl core.Display for Res {
    fn write(self, inout b: core.Builder) { b.push(self.name) }
}

// An owned fn keeps a T for every call, and returns to code that knows nothing of T.
fn shower<T: core.Display>(sink x: T) -> owned fn(i32) -> i32 {
    return [sink x] |n| {
        io.print(x)
        io.print(" ")
        io.println(n)
        return n + 1
    }
}

// A once fn moves its T out, or drops it at the end.
fn pass<T>(sink x: T) -> T { return x }
fn consumer<T: core.Display>(sink x: T) -> once fn() -> i32 {
    return [sink x] || {
        let y = pass(sink x)
        io.println(y)
        return 3
    }
}
fn holder<T>(sink x: T) -> once fn() -> i32 {
    return [sink x] || 7
}

// Parts whose layout depends on T, between parts that do not.
fn mixed<T: core.Display>(sink a: Option<T>, n: i64, sink b: T, s: str) -> once fn() -> i64 {
    return [sink a, n, sink b, s] || {
        match sink a {
            Option.Some(v) => { io.println(v) }
            Option.None => { io.println("none") }
        }
        io.println(b)
        io.println(s)
        return n
    }
}

// No captures, but the body needs T.
fn width<T: core.Display + Clone>(x: T) -> i32 {
    let f: owned fn(T) -> i32 = |v| {
        let c = v.clone()
        io.println(c)
        return 1
    }
    return f(x) + f(x)
}

// Closures in closures, and T results handed on to other generic code.
fn in_thread<T: Sendable>(sink x: T) -> T {
    let h = thread.spawn([sink x] || x)
    return h.join()
}
fn nested<T: core.Display>(sink x: T) -> once fn() -> i32 {
    return [sink x] || {
        let y = x
        let inner: owned fn() -> i32 = [sink y] || {
            io.println(y)
            return 5
        }
        return inner() + inner()
    }
}

// Here Option<T>'s descriptor and its Display table are built on the stack of a call that is over when the closure runs.
fn deep<T: core.Display>(sink x: T) -> owned fn(i32) -> i32 {
    return shower(Option.Some(Option.Some(x)))
}
fn start<T: Sendable>(sink f: @sendable once fn() -> Option<T>) {
    let h = thread.spawn(sink f)                  // detached, so the thread drops the result
}
fn clobber(n: i32) -> i32 {
    if n == 0 { return 0 }
    return clobber(n - 1) + n
}

struct Cell<T> { v: T }
impl<T: core.Display> Cell<T> {
    fn into_printer(sink self) -> once fn() {
        let me = self
        return [sink me] || io.println(me.v)
    }
}

fn main() -> i32 {
    let s = shower(Res { name: "a" })
    io.println(s(1) + s(2))
    let s2 = shower(1.5)
    s2(9)
    io.println(consumer(Res { name: "b" })())
    let unused = holder(Res { name: "c" })
    io.println(holder(Res { name: "d" })())
    io.println(mixed(Option.Some(Res { name: "e" }), 77 as i64, Res { name: "f" }, "text")())
    io.println(mixed(Option<Res>.None, 78 as i64, Res { name: "j" }, "text")())
    io.println(width("w"))
    let r = in_thread(Res { name: "g" })
    io.println(in_thread(41))
    io.println(nested(Res { name: "h" })())
    Cell<Res> { v: Res { name: "i" } }.into_printer()()
    var fs: vec.Vec<once fn() -> i32> = vec.Vec.new()
    fs.push(holder(1))
    fs.push(nested(Option.Some(2)))
    while true {
        match fs.pop() {
            Option.Some(f) => { io.println(f()) }
            Option.None => { break }
        }
    }
    let d = deep(Res { name: "k" })
    let d2 = deep(3)
    io.println(clobber(200))
    io.println(d(1) + d2(2))
    start(|| {
        time.sleep(time.Duration.from_millis(30))
        return Option.Some(Res { name: "l" })
    })
    io.println(clobber(200))
    time.sleep(time.Duration.from_millis(300))
    io.println("end")
    return 0
}
`

const genericOwnedWant = `a 1
a 2
5
1.5 9
b
drop b
3
drop d
7
e
drop e
f
text
drop f
77
none
j
text
drop j
78
w
w
2
41
h
h
drop h
10
i
drop i
Some(2)
Some(2)
10
7
20100
Some(Some(k)) 1
Some(Some(3)) 2
5
20100
drop l
end
drop k
drop g
drop c
drop a
`

func TestGenericOwnedClosures(t *testing.T) {
	for _, san := range append([]string{""}, sanitizerModes()...) {
		code, out := runSanitized(t, sanitizedProgram(t, genericOwnedProgram, san))
		if code != 0 || out != genericOwnedWant {
			t.Fatalf("sanitizer %q: exit %d, output:\n%s\nwant:\n%s", san, code, out, genericOwnedWant)
		}
	}
}

// Closure expressions passed to the methods of a generic type, whose parameters mention its T.
const genericMethodClosures = `
import "std/io"
struct Reg<T> { v: T }
impl<T> Reg<T> {
    fn put(inout self, sink v: T, sink f: once fn(T, i64) -> i64) -> i64 { return f(v, 2) }
    fn lazy(self, sink f: once fn() -> Option<T>) -> bool { match f() { Option.Some(x) => return true
      Option.None => return false } }
    fn each(self, f: owned fn(T) -> T) -> T { let a = f(self.v)
      return f(a) }
}
struct R { s: str }
fn mk<T>(sink x: T, sink y: T) -> i64 {
    var r = Reg<T> { v: x }
    return r.put(sink y, |v, n| n + 5)
}
fn main() -> i32 {
    var r = Reg<i64> { v: 40 }
    let k = 1 as i64
    io.println(r.each([k] |x| x + k))
    io.println(r.put(7, |v, n| v * n))
    io.println(r.lazy(|| Option.Some(3 as i64)))
    var q = Reg<R> { v: R { s: "a" } }
    io.println(q.put(R { s: "abc" }, |v, n| v.s.len() as i64 + n))
    io.println(mk(R { s: "abc" }, R { s: "d" }))
    return 0
}
`

func TestOwnedClosuresToGenericMethods(t *testing.T) {
	const want = "42\n14\ntrue\n5\n7\n"
	for _, san := range []string{"", "address"} {
		code, out := runSanitized(t, sanitizedProgram(t, genericMethodClosures, san))
		if code != 0 || out != want {
			t.Fatalf("sanitizer %q: exit %d, output %q, want %q", san, code, out, want)
		}
	}
}

// A borrow fn nested inside a generic once fn capturing an opaque T must read T from the moved local, not the freed env.
const borrowInsideGenericOnce = `
import "std/io"
trait Label {
    fn label(self) -> str
}
struct Boxed { name: str }
impl Drop for Boxed {
    fn drop(inout self) {
        io.print("drop ")
        io.println(self.name)
    }
}
impl Label for Boxed {
    fn label(self) -> str { return self.name }
}
fn run_borrow(f: borrow fn() -> str) -> str { return f() }
fn make_once<T: Label>(sink x: T) -> once fn() -> str {
    return [sink x] || {
        return run_borrow(|| x.label())
    }
}
fn main() -> i32 {
    let f = make_once(Boxed { name: "ok" })
    io.println(f())
    return 0
}
`

func TestBorrowClosureInsideGenericOnceFn(t *testing.T) {
	const want = "drop ok\nok\n"
	for _, san := range []string{"", "address"} {
		code, out := runSanitized(t, sanitizedProgram(t, borrowInsideGenericOnce, san))
		if code != 0 || out != want {
			t.Fatalf("sanitizer %q: exit %d, output %q, want %q", san, code, out, want)
		}
	}
}
