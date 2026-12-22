package tests

import (
	"path/filepath"
	"testing"

	"aster-lang/internal/driver"
)

// void is a type like any other (SPEC §3.1), with one value, which a call that returns nothing gives. These programs
// use such values: as the T of a method that returns T, in return, and wherever else a value can go.

// voidJoinProgram joins threads that return nothing, and drops the handles of others.
const voidJoinProgram = `
import "std/io"
import "std/sync"
import "std/thread"

fn work() { io.println("work") }

fn main() -> i32 {
    let h = thread.spawn(|| { work() })
    h.join()
    let done = sync.Atomic.new(0)
    for i in 0..50 {
        let d = done.clone()
        let t = thread.spawn([sink d] || { d.add(1) })
        t.join()
    }
    io.println(done.load())
    for i in 0..50 {
        let d = done.clone()
        thread.spawn([sink d] || { d.add(1) })
    }
    while done.load() < 100 { thread.spawn(|| {}).join() }
    io.println(done.load())
    return 0
}
`

const voidJoinWant = "work\n50\n100\n"

// voidMethodProgram does the same without threads, and also calls the method from generic code and with a T that is
// not void.
const voidMethodProgram = `
import "std/io"

struct Later<T> { f: owned fn() -> T }
fn later<T>(sink f: owned fn() -> T) -> Later<T> { return Later<T> { f: f } }
impl<T> Later<T> {
    fn run(self) -> T { return self.f() }
    fn twice(self) -> T {
        self.run()
        return self.run()
    }
}

fn work() { io.println("work") }

fn main() -> i32 {
    let b = later(|| { work() })
    b.run()
    b.twice()
    let c = later(|| { return 7 })
    io.println(c.twice())
    return 0
}
`

const voidMethodWant = "work\nwork\nwork\n7\n"

// voidReturnProgram returns void calls from functions that return nothing. The call runs before the function's values
// are dropped, and a value moved into the call is dropped there.
const voidReturnProgram = `
import "std/io"

struct Res { name: str }
impl Drop for Res {
    fn drop(inout self) {
        io.print("drop ")
        io.println(self.name)
    }
}
impl Res {
    fn finish(sink self) { return say("finish") }
}

fn say(s: str) { io.println(s) }
fn call<T>(f: borrow fn() -> T) -> T { return f() }

fn plain() { return say("plain") }
fn pending() {
    let a = Res { name: "a" }
    let b = Res { name: "b" }
    return say("pending")
}
fn early(stop: bool) {
    let c = Res { name: "c" }
    if stop { return say("early") }
    io.println("late")
}
fn moved() {
    let d = Res { name: "d" }
    let e = Res { name: "e" }
    return d.finish()
}
fn generic() { return call(|| { say("generic") }) }
fn generic_pending() {
    let f = Res { name: "f" }
    return call(|| { say("generic pending") })
}

fn main() {
    let g = Res { name: "g" }
    plain()
    pending()
    early(true)
    early(false)
    moved()
    generic()
    generic_pending()
    return say("main")
}
`

const voidReturnWant = `plain
pending
drop b
drop a
early
drop c
late
drop c
finish
drop d
drop e
generic
generic pending
drop f
main
drop g
`

// voidValueProgram stores and passes void values, in code that knows the type and in generic code, which must agree on
// their size. Every call that gives one still runs, once and in order.
const voidValueProgram = `
import "std/io"
import "std/vec"

struct Pair { a: void, b: i32 }
struct Box<T> { a: T, b: i32 }
enum Event { Done(void), Count(i64) }
trait Go { fn go(self) }
struct Car { id: i32 }
impl Go for Car { fn go(self) { io.println(self.id) } }

fn say(s: str) { io.println(s) }
fn n(i: i32) -> i32 { io.println(i); return i }

fn id<T>(sink x: T) -> T { return x }
fn some<T>(f: borrow fn() -> T) -> Option<T> { return Option.Some(f()) }
fn box<T>(sink a: T) -> Box<T> { return Box<T> { a: a, b: 5 } }
fn wrap<T>(sink f: owned fn() -> T) -> owned fn() -> T { return [sink f] || f() }
fn go<T: Go>(x: T) { let r = x.go(); return r }

fn middle(a: void, b: i32, sink c: void) -> i32 { return b }
fn reset(inout x: void) { x = say("reset") }
fn local() { let x = say("local"); return x }

fn check(ok: bool) -> Result<void, str> {
    if ok { return Result.Ok(say("check")) }
    return Result.Err("bad")
}
fn twice(ok: bool) -> Result<i32, str> {
    check(ok)?
    let v = check(ok)?
    return Result.Ok(2)
}

fn main() -> i32 {
    var x = say("let")
    x = say("assign")
    let y: void = x
    reset(inout x)
    local()
    io.println(middle(say("first"), n(2), say("third")))
    let z = id(id(say("generic")))
    go(Car { id: 7 })

    let p = Pair { a: say("field"), b: 3 }
    let a = p.a
    let b = box(say("box"))
    io.println(p.b + b.b)

    match Event.Done(say("payload")) {
        Event.Done(v) => { let w = v; io.println("done") }
        Event.Count(c) => { io.println(c) }
    }
    match some(|| { say("some") }) {
        Option.Some(v) => { io.println("is some") }
        Option.None => { io.println("is none") }
    }
    match twice(true) { Result.Ok(k) => { io.println(k) } Result.Err(e) => { io.println(e) } }
    match twice(false) { Result.Ok(k) => { io.println(k) } Result.Err(e) => { io.println(e) } }

    let s = [say("s0"), say("s1")]
    let s1 = s[1]
    for e in s { io.println("each") }
    var v: vec.Vec<void> = vec.Vec.new()
    v.push(say("push"))
    v.push(z)
    let element = v[0]
    v[0] = say("set")
    match v.pop() { Option.Some(e) => { io.println("pop") } Option.None => { io.println("empty") } }
    io.println(v.len())

    let f = wrap(|| { say("wrapped") })
    let r = f()
    let g: owned fn() -> void = [r] || r
    g()
    return 0
}
`

const voidValueWant = `let
assign
reset
local
first
2
third
2
generic
7
field
box
8
payload
done
some
is some
check
check
2
bad
s0
s1
each
each
push
set
pop
1
wrapped
`

// voidPointerProgram uses Ptr<void> for C's void*: as a parameter, a result, a callback's parameter and behind another
// pointer. Each declaration is checked against the C header, which rejects a pointer to any other type.
const voidPointerProgram = `
import "std/io"

extern "C" fn tmpfile() -> Ptr<void>
extern "C" fn fclose(p: Ptr<void>) -> i32
extern "C" fn posix_memalign(out: Ptr<Ptr<void>>, align: usize, size: usize) -> i32
extern "C" fn free(p: Ptr<void>)
extern "C" fn pthread_key_create(key: Ptr<u64>, f: fn(Ptr<void>) -> void) -> i32

fn done(p: Ptr<void>) {}

fn main() -> i32 {
    unsafe {
        let file = tmpfile()
        io.println(file.is_null())
        io.println(fclose(file))

        let out: Ptr<Ptr<void>> = ptr_alloc(1)
        io.println(posix_memalign(out, 64, 64))
        let block = out.read()
        io.println(block.is_null())
        free(block)
        out.free()

        let key: Ptr<u64> = ptr_alloc(1)
        io.println(pthread_key_create(key, done))
        key.free()
    }
    return 0
}
`

const voidPointerWant = "false\n0\n0\nfalse\n0\n"

var voidResultPrograms = []struct{ name, src, want string }{
	{"join", voidJoinProgram, voidJoinWant},
	{"method", voidMethodProgram, voidMethodWant},
	{"return", voidReturnProgram, voidReturnWant},
	{"value", voidValueProgram, voidValueWant},
	{"pointer", voidPointerProgram, voidPointerWant},
}

func TestVoidResults(t *testing.T) {
	for _, p := range voidResultPrograms {
		t.Run(p.name+"/dev", func(t *testing.T) {
			code, out := buildAndRunProject(t, writeProject(t, map[string]string{"app/main.aster": p.src}), "app")
			if code != 0 || out != p.want {
				t.Fatalf("exit %d, output %q, want %q", code, out, p.want)
			}
		})
		t.Run(p.name+"/release", func(t *testing.T) {
			root := writeProject(t, map[string]string{"app/main.aster": p.src})
			opts := packageOptions(t)
			opts.Release = true
			opts.Output = filepath.Join(root, "bin")
			if _, err := driver.BuildProject(root, "app", opts); err != nil {
				t.Fatal(err)
			}
			code, out := runSanitized(t, opts.Output)
			if code != 0 || out != p.want {
				t.Fatalf("exit %d, output %q, want %q", code, out, p.want)
			}
		})
	}
}

func TestVoidResultsUnderSanitizers(t *testing.T) {
	for _, san := range requireSanitizers(t) {
		for _, p := range voidResultPrograms {
			t.Run(san+"/"+p.name, func(t *testing.T) {
				code, out := runSanitized(t, sanitizedProgram(t, p.src, san))
				if code != 0 || out != p.want {
					t.Fatalf("exit %d, output %q, want %q", code, out, p.want)
				}
			})
		}
	}
}
