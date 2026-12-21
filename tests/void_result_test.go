package tests

import (
	"path/filepath"
	"testing"

	"aster-lang/internal/driver"
)

// These programs use the result of a call that returns nothing where generated C must not declare a void variable: a
// method that returns T on an instance whose T is void (SPEC §3.1: 1 byte in descriptors), and return with a void call.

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

var voidResultPrograms = []struct{ name, src, want string }{
	{"join", voidJoinProgram, voidJoinWant},
	{"method", voidMethodProgram, voidMethodWant},
	{"return", voidReturnProgram, voidReturnWant},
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
