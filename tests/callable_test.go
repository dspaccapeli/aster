package tests

import (
	"path/filepath"
	"strings"
	"testing"

	"aster-lang/internal/driver"
)

// Callable types say how a call uses what the closure holds: `fn` reads it, `inout fn` may change it and `sink fn` uses
// it up. Where a type stands says who owns the closure (SPEC §3.5): a plain parameter is lent one for the call, and
// everything else owns it.

// One of each kind, lent, kept, returned, replaced, held in fields and containers, and taken out of an Option.
const callablesProgram = `
import "std/io"
import "std/vec"
import "std/core"
import "std/thread"

struct Res { name: str }
impl Drop for Res { fn drop(inout self) { io.print("~")
    io.println(self.name) } }
fn res(name: str) -> Res { return Res { name: name } }
fn eat(sink r: Res) -> i32 { io.print("eat ")
    io.println(r.name)
    return 1 }

fn repeat(n: i32, f: inout fn()) { for i in 0..n { f() } }
fn apply<T>(x: T, f: fn(T) -> bool) -> bool { return f(x) }
struct Button { on_click: fn() }
fn button(sink action: fn()) -> Button { return Button { on_click: action } }
fn adder(n: i32) -> fn(i32) -> i32 { return [sink n] |x| x + n }
fn counter() -> inout fn() -> i32 {
    let n = 0
    return [sink n] || {
        n += 1
        return n
    }
}
fn execute(sink job: sink fn()) { job() }
fn execute_twice(sink job: fn()) {
    job()
    job()
}
fn twice(inout n: i32, f: fn(inout i32)) {
    f(inout n)
    f(inout n)
}
fn replace(inout f: fn() -> i32) { f = || 42 }
fn double(x: i32) -> i32 { return x * 2 }
struct Job { run: Option<sink fn()> }
fn run_t<T>(sink f: sink fn() -> T) -> T { return f() }
fn lend(f: inout fn() -> i32) -> i32 { return f() + f() }
fn relay(f: inout fn() -> i32) -> i32 { return lend(inout f) + lend([f] || f()) }
fn use_slot(inout f: inout fn() -> i32) -> i32 {
    let a = f()
    f = [sink a] || a * 100
    return f()
}
struct Gen { next: inout fn() -> i32, n: i32 }
fn never(f: fn()) {}
fn mixed(f: inout fn(i32)) { f(1)
    f(2) }

fn main() -> i32 {
    var count = 0
    repeat(10, [count] || { count += 1 })
    io.println(count)
    let limit = 10
    io.println(apply(12, [limit] |x| x > limit))
    let message = "Clicked!"
    let b = button([sink message] || io.println(message))
    b.on_click()
    b.on_click()
    io.println(adder(3)(4))
    var next = counter()
    next()
    next()
    io.println(next())
    let file = res("file")
    let close_file: sink fn() = [sink file] || { eat(sink file) }
    execute(sink close_file)
    execute_twice(|| io.println("twice"))
    var n = 0
    twice(inout n, |x| { x += 1 })
    io.println(n)
    var f: fn() -> i32 = || 1
    replace(inout f)
    io.println(f())
    let d = double
    io.println(d(5) + d(10))
    var job = Job { run: Option.Some(|| io.println("job")) }
    let run = job.run.take().unwrap()
    run()
    io.println(run_t(|| "str"))
    io.println(relay(inout next))
    io.println(use_slot(inout next))
    var g = Gen { next: counter(), n: 1 }
    g.next()
    io.println(g.next())
    io.println(lend(inout g.next))
    var fs = vec.Vec<inout fn() -> i32>.new()
    fs.push(counter())
    fs.push(counter())
    fs[0]()
    fs[0]()
    fs[1]()
    io.println(fs[0]() * 10 + fs[1]())
    io.println(lend(inout fs[1]))
    let cfg = res("config")
    var total = 0
    mixed([total, sink cfg] |x| { total += x + (cfg.name.len() as i32) })
    io.println(total)
    let c2 = res("never")
    never([sink c2] || io.println(c2.name))
    io.println("end")
    return 0
}
`

const callablesOutput = `10
true
Clicked!
Clicked!
7
3
eat file
~file
twice
twice
2
42
30
job
str
22
800
2
7
32
7
~config
15
~never
end
`

func TestCallables(t *testing.T) {
	t.Parallel()
	runClosureProgram(t, map[string]string{"app/main.aster": callablesProgram}, callablesOutput)
}

// What a closure owns is dropped exactly once: after the call that it was written for, whether or not it ran and also if a
// later argument returns early, when a callable that is kept is dropped or replaced, or by the body of a sink fn.
const callableDropsProgram = `
import "std/io"
import "std/vec"
import "std/core"
struct Res { n: i32 }
impl Drop for Res { fn drop(inout self) { io.print("~")
    io.println(self.n) } }
fn res(n: i32) -> Res { return Res { n: n } }
fn eat(sink r: Res) -> i32 { return r.n }
fn none() -> Option<i32> { return Option.None }
fn some(n: i32) -> Option<i32> { return Option.Some(n) }
fn say(s: str) { io.println(s) }

fn lend(f: fn() -> i32, n: i32) -> i32 { return f() + n }
fn lend_mut(f: inout fn() -> i32, n: i32) -> i32 { return f() + f() + n }
fn ignore(f: fn() -> i32) { say("ignored") }
fn take_once(sink f: sink fn() -> i32, n: i32) -> i32 { return f() + n }
fn drop_it(sink f: sink fn() -> i32) { say("dropping") }

fn early(o: Option<i32>) -> Option<i32> {
    let a = res(1)
    let b = res(2)
    var c = 0
    let r = lend_mut([b, c, sink a] || { c += 1
        return a.n + b.n + c }, o?)
    say("after")
    return Option.Some(r)
}
fn early_sink(o: Option<i32>) -> Option<i32> {
    let a = res(3)
    let r = take_once([sink a] || eat(sink a), o?)
    say("after")
    return Option.Some(r)
}
fn early_callable(o: Option<i32>) -> Option<i32> {
    let a = res(4)
    let f: sink fn(i32) -> i32 = [sink a] |x| eat(sink a) + x
    let r = f(o?)
    say("after")
    return Option.Some(r)
}
fn show(o: Option<i32>) { match o {
    Option.Some(n) => io.println(n)
    Option.None => say("none")
} }
struct Holder { f: inout fn() -> i32, r: Res }
fn make(n: i32) -> inout fn() -> i32 {
    var r = res(n)
    return [sink r] || {
        r = res(r.n + 1)
        return r.n
    }
}
fn swap_in(inout f: inout fn() -> i32) {
    say("swap")
    f = make(100)
    say("swapped")
}
fn main() -> i32 {
    show(early(some(10)))
    show(early(none()))
    show(early_sink(some(10)))
    show(early_sink(none()))
    show(early_callable(some(10)))
    show(early_callable(none()))
    say("-- ignored")
    let r = res(5)
    ignore([sink r] || r.n)
    say("-- never consumed")
    let q = res(6)
    drop_it([sink q] || eat(sink q))
    let q2 = res(7)
    drop_it([sink q2] || 1)
    say("-- replaced in env")
    var m = make(20)
    io.println(m())
    io.println(m())
    say("-- replaced callable")
    swap_in(inout m)
    io.println(m())
    m = make(50)
    say("-- field")
    var h = Holder { f: make(60), r: res(70) }
    h.f()
    h.f = make(80)
    let s = "abc"
    say("-- str")
    let g: fn() -> str = [sink s] || s
    io.println(g())
    io.println(s)
    say("-- expression")
    let k = res(9)
    let total = lend([sink k] || k.n, lend(|| 1, 2)) + lend(|| 5, 5)
    io.println(total)
    say("-- in condition")
    var i = 0
    while lend([sink i] || i, 0) < 2 { i += 1 }
    io.println(i)
    let j = res(11)
    if lend([sink j] || j.n, 0) > 0 { say("no") }
    say("-- end")
    return 0
}
`

const callableDropsOutput = `~1
after
~2
19
~1
~2
none
~3
after
13
~3
none
~4
after
14
~4
none
-- ignored
ignored
~5
-- never consumed
dropping
~6
dropping
~7
-- replaced in env
~20
21
~21
22
-- replaced callable
swap
~22
swapped
~100
101
~101
-- field
~60
~61
-- str
abc
abc
-- expression
~9
22
-- in condition
2
~11
no
-- end
~70
~80
~50
`

func TestCallableDrops(t *testing.T) {
	t.Parallel()
	runClosureProgram(t, map[string]string{"app/main.aster": callableDropsProgram}, callableDropsOutput)
}

// Every callable type survives the .iface file: grouped and nested ones, in traits, generic types and results.
const callableLib = `
import "std/core"
import "std/vec"
pub struct Res { pub n: i32 }
impl Drop for Res { fn drop(inout self) { say(self.n) } }
fn say(n: i32) { unsafe { putchar(126)
    putchar(48 + n)
    putchar(10) } }
extern "C" fn putchar(c: i32) -> i32

// Grouped and nested callable types in every public position.
pub fn own_reusable(f: fn(sink (fn()))) { f(|| {}) }
pub fn own_once(f: fn(sink (sink fn()))) { f(|| {}) }
pub fn lend_mut(f: fn((inout fn() -> i32)) -> i32) -> i32 {
    var n = 0
    return f([n] || {
        n += 1
        return n
    })
}
pub fn slot_of(f: fn(inout (fn() -> i32))) -> i32 {
    var g: fn() -> i32 = || 1
    f(inout g)
    return g()
}
pub fn maker() -> fn(i32) -> inout fn() -> i32 { return |start| {
    let n = start
    return [sink n] || {
        n += 1
        return n
    }
} }
pub struct Hooks<T> {
    pub seen: vec.Vec<inout fn(T) -> i32>,
    pub last: Option<sink fn(sink T) -> i32>,
    pub job: @sendable sink fn() -> i32,
}
impl<T> Hooks<T> {
    pub fn new(sink job: @sendable sink fn() -> i32) -> Hooks<T> {
        return Hooks<T> { seen: vec.Vec.new(), last: Option.None, job: job }
    }
    pub fn add(inout self, sink f: inout fn(T) -> i32) { self.seen.push(sink f) }
    pub fn fire(inout self, x: T) -> i32 {
        var sum = 0
        for i in 0..self.seen.len() { sum += self.seen[i](x) }
        return sum
    }
    pub fn finish(inout self, sink x: T) -> i32 {
        let f = self.last.take().unwrap()
        return f(sink x)
    }
}
pub trait Visitor {
    fn visit(self, f: fn(i32) -> i32) -> i32
    fn change(inout self, f: inout fn(i32) -> i32) -> i32
    fn keep(inout self, sink f: inout fn() -> i32)
    fn once(self, sink f: sink fn() -> i32) -> i32
}
pub fn drive<V: Visitor>(inout v: V) -> i32 {
    var n = 0
    let a = v.visit(|x| x * 2)
    let b = v.change([n] |x| {
        n += x
        return n
    })
    v.keep([sink n] || {
        n += 1
        return n
    })
    return a * 10000 + b * 100 + n + v.once([sink a] || a)
}
pub fn compose<A, B, C>(sink f: fn(A) -> B, sink g: fn(B) -> C) -> fn(A) -> C { return [sink f, sink g] |x| g(f(x)) }
pub fn once_t<T>(sink f: sink fn() -> T) -> T { return f() }
pub fn hold<T>(sink x: T) -> sink fn() -> T { return [sink x] || x }
pub fn stateful<T>(sink x: T) -> inout fn(sink T) -> T { return [sink x] |y| {
    var old = y
    core.swap(inout x, inout old)
    return old
} }
pub fn cset(f: extern "C" fn(i32) -> i32) -> extern "C" fn(i32) -> i32 { return f }
`

const callableLibUser = `
import "lib"
import "std/io"
import "std/vec"
struct Box { n: i32, kept: Option<inout fn() -> i32> }
impl lib.Visitor for Box {
    fn visit(self, f: fn(i32) -> i32) -> i32 { return f(self.n) }
    fn change(inout self, f: inout fn(i32) -> i32) -> i32 { f(self.n)
        return f(1) }
    fn keep(inout self, sink f: inout fn() -> i32) { self.kept = Option.Some(f) }
    fn once(self, sink f: sink fn() -> i32) -> i32 { return f() }
}
fn inc(x: i32) -> i32 { return x + 1 }
fn main() -> i32 {
    lib.own_reusable(|g| { g()
        g() })
    lib.own_once(|g| g())
    io.println(lib.lend_mut(|g| g() + g() + g()))
    io.println(lib.slot_of(|g| { g = || 42 }))
    var c = lib.maker()(10)
    c()
    io.println(c())
    var h = lib.Hooks<lib.Res>.new(|| 5)
    var calls = 0
    h.add([sink calls] |r| {
        calls += 1
        return r.n * calls
    })
    h.add(|r| 100)
    h.fire(lib.Res { n: 3 })
    io.println(h.fire(lib.Res { n: 4 }))
    h.last = Option.Some(|r| r.n)
    io.println(h.finish(lib.Res { n: 5 }))
    var b = Box { n: 7, kept: Option.None }
    io.println(lib.drive(inout b))
    var k = b.kept.take().unwrap()
    k()
    io.println(k())
    let f = lib.compose(inc, |y| { if y > 5 { return "big" }
        return "small" })
    io.println(f(5))
    io.println(f(1))
    let r = lib.once_t(lib.hold(lib.Res { n: 6 }))
    io.println(r.n)
    var s = lib.stateful("a")
    s("b")
    io.println(s("c"))
    var t = lib.stateful(lib.Res { n: 8 })
    let old = t(lib.Res { n: 9 })
    io.println(old.n)
    return 0
}
`

const callableLibOutput = `6
42
12
~3
108
~4
~5
5
140822
10
big
small
6
b
8
~8
~9
~6
`

func TestCallablesAcrossPackages(t *testing.T) {
	t.Parallel()
	runClosureProgram(t, map[string]string{"lib/lib.aster": callableLib, "app/main.aster": callableLibUser}, callableLibOutput)
}

// An `extern "C" fn` is a bare C function pointer: it can be copied and compared, comes from C or from a named function,
// and is checked against the C header.
func TestCFunctionPointers(t *testing.T) {
	t.Parallel()
	runClosureProgram(t, map[string]string{
		"app/c.h": `#include <stdint.h>
typedef int32_t (*op_t)(int32_t);
int32_t apply_c(op_t f, int32_t x);
op_t pick_c(int32_t which);
void set_hook(void (*f)(void*, int32_t), void* data);
void fire(int32_t n);
`,
		"app/c.c": `#include "c.h"
static int32_t neg(int32_t x) { return -x; }
static int32_t sq(int32_t x) { return x * x; }
int32_t apply_c(op_t f, int32_t x) { return f(x); }
op_t pick_c(int32_t w) { return w ? sq : neg; }
static void (*hook)(void*, int32_t); static void* hd;
void set_hook(void (*f)(void*, int32_t), void* d) { hook = f; hd = d; }
void fire(int32_t n) { hook(hd, n); }
`,
		"app/main.aster": `
import "std/io"
extern "C" fn apply_c(f: extern "C" fn(i32) -> i32, x: i32) -> i32
extern "C" fn pick_c(w: i32) -> extern "C" fn(i32) -> i32
extern "C" fn set_hook(f: extern "C" fn(Ptr<unit>, i32), data: Ptr<unit>)
extern "C" fn fire(n: i32)
fn double(x: i32) -> i32 { return x * 2 }
struct Table { f: extern "C" fn(i32) -> i32, n: i32 }
fn hook(p: Ptr<unit>, n: i32) { io.println(n)
 io.println(p.is_null()) }
fn same(a: extern "C" fn(i32) -> i32, b: extern "C" fn(i32) -> i32) -> bool { return a == b }

fn call(f: extern "C" fn(i32) -> i32, x: i32) -> i32 { unsafe { return f(x) } }
fn main() -> i32 {
    unsafe {
        io.println(apply_c(double, 21))
        let p = pick_c(1)
        let q = p
        io.println(p(5) + q(2))
        io.println(p == q)
        io.println(p == pick_c(0))
        io.println(apply_c(pick_c(0), 9))
        let d: extern "C" fn(i32) -> i32 = double
        io.println(d == d)
        io.println(same(d, double))
        io.println(call(double, 4))
        let t = Table { f: double, n: 3 }
        io.println((t.f)(t.n))
        let n = Ptr<i32>.alloc(1)
        n.write(0)
        set_hook(hook, n.as_raw())
        fire(3)
        fire(4)
        n.free()
    }
    return 0
}
`,
	}, `42
29
true
false
-9
true
true
8
6
3
false
4
false
`)
}

const reusableAsSinkOutput = `~argument
argument 8
~counted
counted 3
~temporary
temporary 9
~unused
~variable
variable 8
~replaced
~replacement
replacement 1
~result
result 6
~field
field dropped
~generic
generic 7
~given
~captured
captured 13
~kept by generic code
~option
option 1
~last in a Vec
last 1
~nested
nested 6
~chain
chain 5
~returned early
thread 11
~on a thread
thread 11
~eaten
named 5
~in a Vec
~kept and unused
`

// An owned fn or inout fn can be used wherever an owned sink fn is expected, also after it was called. It moves there, and
// what it captured is dropped once: after the call, or with a sink fn that is never called.
func TestReusableCallablesAsSinkFns(t *testing.T) {
	t.Parallel()
	runClosureProgram(t, map[string]string{
		"lib/lib.aster": `
pub struct Job { pub run: sink fn() -> i32 }
pub fn run(sink f: sink fn() -> i32) -> i32 { return f() }
pub fn run_t<T>(sink f: sink fn() -> T) -> T { return f() }
pub fn ignore(sink f: sink fn() -> i32) {}
pub fn once<T>(sink f: fn(sink T) -> i32) -> sink fn(sink T) -> i32 { return f }
pub fn keep<T>(sink x: T) -> sink fn(i32) -> bool {
    let f: fn(i32) -> bool = [sink x] |n| n > 0
    f(1)
    return f
}
`,
		"app/main.aster": `
import "lib"
import "std/io"
import "std/thread"
import "std/vec"

struct Res { name: str }
impl Drop for Res { fn drop(inout self) { io.print("~")
    io.println(self.name) } }
fn res(name: str) -> Res { return Res { name: name } }
fn eat(sink r: Res) -> i32 { return r.name.len() as i32 }

fn length(name: str) -> fn() -> i32 {
    let r = res(name)
    return [sink r] || r.name.len() as i32
}
fn count(name: str) -> inout fn() -> i32 {
    let r = res(name)
    let n = 0
    return [sink r, sink n] || {
        n += 1
        return n
    }
}
fn as_result(sink f: fn() -> i32) -> sink fn() -> i32 { return f }
fn fail() -> Result<i32, str> { return Result.Err("no") }
fn two(sink f: sink fn() -> i32, n: i32) -> i32 { return f() + n }
fn early() -> Result<i32, str> {
    let f = length("returned early")
    return Result.Ok(two(sink f, fail()?))
}
fn show(what: str, n: i32) { io.print(what)
    io.print(" ")
    io.println(n) }

fn main() -> i32 {
    let a = length("argument")
    a()
    show("argument", lib.run(sink a))
    var b = count("counted")
    b()
    b()
    show("counted", lib.run(sink b))
    show("temporary", lib.run(length("temporary")))
    let c = length("unused")
    lib.ignore(sink c)

    let d: sink fn() -> i32 = length("variable")
    show("variable", d())
    var e: sink fn() -> i32 = length("replaced")
    e = count("replacement")
    show("replacement", e())
    let f = length("result")
    let g = as_result(sink f)
    show("result", g())
    let h = length("field")
    lib.Job { run: h }
    io.println("field dropped")

    let i = length("generic")
    show("generic", lib.run_t(sink i))
    let j = res("captured")
    let with: fn(sink Res) -> i32 = [sink j] |r| eat(sink r) + j.name.len() as i32
    let k = lib.once(sink with)
    show("captured", k(res("given")))
    let l = lib.keep(res("kept by generic code"))
    l(1)
    let m = lib.keep(res("kept and unused"))

    let n = count("option")
    var o: Option<sink fn() -> i32> = Option.Some(n)
    let p = o.take().unwrap()
    show("option", p())
    let q = length("in a Vec")
    var v = vec.Vec<sink fn() -> i32>.new()
    v.push(sink q)
    v.push(count("last in a Vec"))
    show("last", v.pop().unwrap()())

    let r = length("nested")
    let s: sink fn() -> i32 = [sink r] || lib.run(sink r)
    show("nested", s())
    let t = length("chain")
    var u: inout fn() -> i32 = t
    u()
    let w: sink fn() -> i32 = u
    show("chain", w())
    _ = early()

    let x = "on a thread"
    let y: @sendable fn() -> i32 = [sink x] || x.len() as i32
    y()
    show("thread", thread.spawn(sink y).join())
    let z = res("on a thread")
    var aa: @sendable inout fn() -> i32 = [sink z] || z.name.len() as i32
    aa()
    show("thread", thread.spawn(sink aa).join())
    let named: fn(sink Res) -> i32 = eat
    let bb: sink fn(sink Res) -> i32 = named
    show("named", bb(res("eaten")))
    return 0
}
`,
	}, reusableAsSinkOutput)
}

// C that is given a sink fn ends it with aster_owned_fn_called after the call: the closure has dropped its captures by
// then, and this frees its environment. One that is dropped without a call drops them itself.
func TestSinkFnCalledByC(t *testing.T) {
	t.Parallel()
	runClosureProgram(t, map[string]string{
		"app/c.h": `#include "runtime.h"
void run_once(void* f, void* out);
`,
		"app/c.c": `#include "c.h"
void run_once(void* f, void* out) {
    AsterOwnedClosure c = *(AsterOwnedClosure*)f;
    ((void (*)(void*, void*))c.fn)(c.env, out);
    aster_owned_fn_called(&c);
}
`,
		"app/main.aster": `
import "std/io"
extern "C" fn run_once(f: Ptr<unit>, out: Ptr<unit>)
struct Res { name: str }
impl Drop for Res { fn drop(inout self) { io.print("~")
    io.println(self.name) } }
fn eat(sink r: Res) -> i32 { return r.name.len() as i32 }
fn in_c(sink f: @sendable sink fn() -> i32) -> i32 {
    unsafe {
        let p = Ptr<@sendable sink fn() -> i32>.alloc(1)
        let out = Ptr<i32>.alloc(1)
        p.write(sink f)
        run_once(p.as_raw(), out.as_raw())
        let n = out.take()
        p.free()
        out.free()
        return n
    }
}
fn main() -> i32 {
    let a = Res { name: "given away" }
    io.println(in_c([sink a] || eat(sink a)))
    let b = Res { name: "read" }
    io.println(in_c([sink b] || b.name.len() as i32))
    io.println(in_c(|| 3))
    let c = Res { name: "never called" }
    let f: sink fn() -> i32 = [sink c] || eat(sink c)
    return 0
}
`,
	}, "~given away\n10\n~read\n4\n3\n~never called\n")
}

// C may build an owned fn. Used as a sink fn it is like any other, since what frees it is told that it was called.
func TestFnBuiltByCAsSinkFn(t *testing.T) {
	t.Parallel()
	runClosureProgram(t, map[string]string{
		"app/c.h": `#include "runtime.h"
AsterOwnedClosure adder(int32_t n);
`,
		"app/c.c": `#include "c.h"
static void add(void* env, void* out, const void* x) { *(int32_t*)out = *(int32_t*)env + *(const int32_t*)x; }
static void drop(void* env, bool called) {
    (void)called;
    aster_free(env);
}
AsterOwnedClosure adder(int32_t n) {
    int32_t* env = (int32_t*)aster_alloc(sizeof(int32_t));
    *env = n;
    return (AsterOwnedClosure){ (void (*)(void))add, env, drop };
}
`,
		"app/main.aster": `
import "std/io"
extern "C" fn adder(n: i32) -> fn(i32) -> i32
fn once(sink f: sink fn(i32) -> i32) -> i32 { return f(1) }
fn main() -> i32 {
    unsafe {
        let f = adder(10)
        io.println(f(5))
        io.println(once(sink f))
        let unused: sink fn(i32) -> i32 = adder(20)
    }
    return 0
}
`,
	}, "15\n11\n")
}

const callablePrelude = `import "std/core"
import "std/io"
import "std/map"
import "std/sync"
import "std/vec"
import "std/thread"
struct R { id: i32 }
impl Drop for R { fn drop(inout self) {} }
fn mk(n: i32) -> R { return R { id: n } }
fn eat(sink r: R) -> i32 { return r.id }
fn peek(r: R) -> i32 { return r.id }
struct P { a: i32, b: i32 }
fn identity<T>(sink x: T) -> T { return x }
fn run(f: fn()) { f() }
fn run_mut(f: inout fn()) { f() }
fn run_sink(sink f: sink fn()) { f() }
fn keep(sink f: fn()) {}
fn keep_mut(sink f: inout fn()) {}
fn slot(inout f: fn()) {}
fn slot_mut(inout f: inout fn()) {}
fn both(inout n: i32, f: inout fn()) {}
fn par(f: @sendable inout fn(), g: @sendable inout fn()) {}
fn counter() -> inout fn() -> i32 { let n = 0
 return [sink n] || { n += 1
 return n } }
`

func callableMain(body string) string { return "fn main() -> i32 {\n " + body + "\n return 0 }\n" }

func checkCallables(t *testing.T, src string) error {
	t.Helper()
	if !strings.Contains(src, "fn main()") {
		src += "\n" + callableMain("")
	}
	root := writeProject(t, map[string]string{"test.aster": callablePrelude + src})
	return driver.CheckFile(filepath.Join(root, "test.aster"), packageOptions(t))
}

func TestCallableUsesAccepted(t *testing.T) {
	t.Parallel()
	m := callableMain
	for _, tc := range []struct{ name, src string }{
		{"a closure and an argument that change two fields", m(`var p = P { a: 1, b: 2 }
 both(inout p.a, [p] || { p.b += 1 })`)},
		{"an inout fn replaces what it owns", m(`let r = mk(1)
 keep_mut([sink r] || { r = mk(2) })`)},
		{"a @copy option changed while a copy of it is mapped", m(`var a = Option.Some(1)
 let b = a.map([a] |v| { a = Option.None
 return v })`)},
		{"unused capture", m(`let n = 1
 run([n] || {})`)},
		{"two closures that read one variable", m(`var a = 0
 par([a] || { let y = a }, [a] || { let z = a })`)},
		{"two closures that change two variables", m(`var a = 0
 var b = 0
 par([a] || { a += 1 }, [b] || { b += 1 })`)},
		{"a lent fn run by two closures", `fn parallel(f: @sendable fn()) { par([f] || f(), [f] || f()) }`},
		{"the same, two closures deep", `fn parallel(f: @sendable fn()) { par([f] || par([f] || f(), f), [f] || f()) }`},
		{"an owned fn run by two closures", m(`let f: @sendable fn() = || {}
 par([f] || f(), [f] || f())`)},
		{"an inout fn captured twice and never called", m(`var f: @sendable inout fn() = || {}
 par([f] || {}, [f] || {})`)},
		{"generic capture with bound", `fn make<T: Sendable>(sink x: T) -> @sendable sink fn() -> T { return [sink x] || x }`},
		{"an @sendable fn kept as a plain one", `fn weak(sink f: @sendable fn()) -> fn() { return f }`},
		{"nested: outer writes captured by inner", `fn nest(f: inout fn(i32)) {}
` + m(`var n = 0
 run_mut([n] || { nest([n] |x| { n += x }) })`)},
		{"nested sink of borrowed copy", m(`let n = 1
 run([n] || { run_sink([sink n] || { let z = n }) })`)},
		{"nested owned borrowing owned env", m(`let r = mk(1)
 run_sink([sink r] || { run([r] || { peek(r) })
 eat(sink r) })`)},
		{"self capture", `struct C { n: i32 }
impl C { fn go(inout self) { run_mut([self] || { self.n += 1 }) } }`},
		{"an inout fn field called by a method", `struct C { f: inout fn() }
impl C { fn go(inout self) { self.f() } }`},
		{"callable receives own capture", m(`var n = 0
 var f: inout fn(inout i32) = |x| { x += 1 }
 f(inout n)`)},
		{"capture slice in a lent closure", `fn e(s: Slice<i32>) { run([s] || { let z = s[0] }) }`},
		{"reinit of var after sink", m(`var r = mk(1)
 keep([sink r] || { peek(r) })
 r = mk(2)
 peek(r)`)},
		{"wrap C ptr", `extern "C" fn pick() -> extern "C" fn(i32) -> i32
fn ap(f: fn(i32) -> i32) {}
` + m(`unsafe { let p = pick()
 ap([p] |x| p(x)) }`)},
		{"mutable callable moved across thread", m(`var f: @sendable inout fn() -> i32 = || 1
 let h = thread.spawn([sink f] || f())`)},
		{"generic binding owned callable by let", `fn ap<T>(x: T) {}
` + m(`let f: fn() = || {}
 ap(f)`)},
		{"calling callable borrowed through generic then given to a lent fn", `fn ap<T>(x: T, g: fn(T)) { g(x) }
` + m(`let f: fn() = || {}
 ap(f, |h| h())`)},
		{"the same with its type written", `fn ap<T>(x: T, g: fn(T)) { g(x) }
` + m(`let f: fn() = || {}
 ap(f, |h: fn()| h())`)},
		{"two closures that change two fields of what is not Sendable", `struct C { a: i32, b: i32, p: Ptr<i32> }
impl C { fn go(inout self) { par([self] || { self.a += 1 }, [self] || { self.b += 1 }) } }`},
		{"a pointer in a type that its package vouches for", `struct Own { p: Ptr<i32> }
@because("only this test uses it")
unsafe impl Sendable for Own {}
struct C { own: Own, q: Ptr<i32> }
fn go(c: C) { par([c] || { let p = c.own.p }, || {}) }`},
		{"vec iteration of fns", m(`var v = vec.Vec<fn()>.new()
 for f in v { f() }`)},
		{"match borrowed option of fn", `fn e(o: Option<fn()>) { match o { Option.Some(f) => f()
 Option.None => {} } }`},
		{"captured owned callable called in inout closure", m(`var c = counter()
 keep_mut([sink c] || { c() })`)},
		{"captured let inout callable moved into sink closure", m(`let c = counter()
 run_sink([sink c] || { c() })`)},
		{"pass a lent fn as an inout fn", `fn e(f: fn()) { run_mut(f) }`},
		{"pass an owned fn as an inout fn", m(`let f: fn() = || {}
 run_mut(f)`)},
		{"pass a closure and a name as an inout fn", `fn nop() {}
` + m(`var n = 0
 run_mut([n] || { n += 1 })
 run_mut(nop)`)},
		{"pass what a call gives as an inout fn", `fn make() -> fn() { return || {} }
` + m(`run_mut(make())`)},
		{"keep an fn as an inout fn", `struct H { f: inout fn() }
fn give(sink f: @sendable fn()) -> inout fn() { return f }
fn keep_any<T>(sink f: inout fn(T)) {}
` + m(`let f: fn() = || {}
 keep_mut(sink f)
 let g: @sendable fn() = || {}
 var h = H { f: g }
 h.f = give(|| {})
 let i: @sendable fn(i32) = |x| {}
 keep_any(sink i)`)},
		{"capture const/function no list", `const K = 3
` + m(`run(|| { let z = K + mk(1).id })`)},
		{"`match` binding captured", `fn e(o: Option<R>) { match o { Option.Some(r) => run([r] || { peek(r) })
 Option.None => {} } }`},
		{"loop var captured by sink", m(`for i in 0..3 { keep([sink i] || { let z = i }) }`)},
		{"return callable by match in owned", `fn e(sink f: fn(), sink g: fn(), c: bool) -> fn() { if c { return f }
 return g }`},
		{"a callback that is lent an inout fn", `fn hi(f: fn((inout fn()))) { run_mut(|| {}) }
` + m(`hi(|g| g())`)},
		{"a callback that is given an fn", `fn hi(f: fn(sink (fn()))) {}
` + m(`hi(|g| { run_mut(g) })`)},
		{"swap owned", m(`var a: fn() = || {}
 var b: fn() = || {}
 core.swap(inout a, inout b)`)},
		{"lend an fn twice at once", `fn two(f: inout fn(), g: inout fn()) {}
` + m(`let a: fn() = || {}
 two(a, a)`)},
		{"callable receiver disjoint", `struct H { f: fn(inout i32), n: i32 }
` + m(`var h = H { f: |x| { x = 1 }, n: 0 }
 h.f(inout h.n)`)},
		{"self captured by sink whole", `struct C { r: R }
fn eat_c(sink c: C) {}
impl C { fn go(sink self) -> sink fn() { return [sink self] || eat_c(sink self) } }`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := checkCallables(t, tc.src); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestCallableRejections(t *testing.T) {
	t.Parallel()
	m := callableMain
	lent := func(name string) string { return `"` + name + `" is only lent to this function for the call` }
	for _, tc := range []struct{ name, src, want string }{
		{"a lent fn returned through a generic function", `fn escape(f: fn()) -> fn() { return identity(f) }`, lent("f")},
		{"a lent fn in Option", `fn e(f: fn()) { let o = Option.Some(f) }`, lent("f")},
		{"a lent fn in vec", `fn e(f: fn(), inout v: vec.Vec<fn()>) { v.push(f) }`, lent("f")},
		{"a lent fn in struct", `struct B { f: fn() }
fn e(f: fn()) -> B { return B { f: f } }`, lent("f")},
		{"a lent fn in Ptr", `fn e(f: fn(), p: Ptr<fn()>) { unsafe { p.write(f) } }`, lent("f")},
		{"a lent fn into inout slot", `fn e(f: fn(), inout s: fn()) { s = f }`, lent("f")},
		{"a lent fn as inout slot arg", `fn e(f: fn()) { slot(inout f) }`, lent("f")},
		{"a lent inout fn as slot", `fn e(f: inout fn()) { slot_mut(inout f) }`, lent("f")},
		{"swap lent", `fn e(f: inout fn(), inout g: inout fn()) { core.swap(inout f, inout g) }`, lent("f")},
		{"a lent fn to sink param", `fn e(f: fn()) { keep(f) }`, lent("f")},
		{"a lent fn captured with sink by a kept closure", `fn e(f: fn()) { keep([sink f] || f()) }`, `a closure cannot own "f": it is only lent to this function, for the call`},
		{"a lent fn captured with borrow by a kept closure", `fn e(f: fn()) { keep([f] || f()) }`, `a closure cannot own "f": it is only lent to this function, for the call`},
		{"a lent fn captured with sink by a lent closure", `fn e(f: fn()) { run([sink f] || f()) }`, `a closure cannot own "f": it is only lent to this function, for the call`},
		{"a lent fn replaced", `fn e(f: inout fn()) { f = || {} }`, lent("f")},
		{"a lent fn returned directly", `fn e(f: inout fn()) -> inout fn() { return f }`, lent("f")},
		{"borrow in returned", `fn e(n: i32) -> fn(i32) -> i32 { return [n] |x| x + n }`, "`[n]` only borrows \"n\", but this closure is kept as fn(i32) -> i32 and must own what it captures: write `[sink n]`"},
		{"borrow in stored field", `struct B { f: fn() }
` + m(`let n = 1
 let b = B { f: [n] || { let z = n } }`), "`[n]` only borrows \"n\", but this closure is kept as fn() -> unit and must own what it captures: write `[sink n]`"},
		{"an inout fn called through let", m(`let next = counter()
 next()`), `calling an inout fn changes what it captured, but "next" cannot change`},
		{"an inout fn called through a parameter", `fn e(sink f: inout fn() -> i32) { f() }`, `calling an inout fn changes what it captured, but "f" cannot change`},
		{"an inout fn called without a name", m(`counter()()`), "calling an inout fn changes what it captured, so it must be in a variable or field that can change: give this one a name with `var`"},
		{"call sink fn through field", `struct J { f: sink fn() }
` + m(`let j = J { f: || {} }
 j.f()`), `cannot call the sink fn in field "f": the call would use it up and leave a hole`},
		{"call sink fn through borrow", `fn e(f: sink fn()) { f() }`, `cannot call "f": a sink fn is used up by its call, and here it is only borrowed`},
		{"call sink fn through inout slot", `fn e(inout f: sink fn()) { f() }`, `cannot call "f": a sink fn is used up by its call, and here it is only borrowed`},
		{"sink fn twice", m(`let f: sink fn() = || {}
 f()
 f()`), `use of moved value "f"`},
		{"sink fn in loop", m(`let f: sink fn() = || {}
 for i in 0..2 { f() }`), `cannot move variable "f" defined outside loop`},
		{"an inout fn in a field that only reads", `struct G { f: inout fn() }
fn e(g: G) { g.f() }`, `calling an inout fn changes what it captured, but "g" cannot change`},
		{"an inout fn in a Vec that is only read", `fn e(v: vec.Vec<inout fn()>) { v[0]() }`, `calling an inout fn changes what it captured, but "v" cannot change`},
		{"an fn changes a capture", m(`var n = 0
 run([n] || { n += 1 })`), "this closure is called as a `fn`, which only reads what it captured, but here it changes \"n\""},
		{"an inout fn changes a let", m(`let n = 0
 run_mut([n] || { n += 1 })`), `cannot assign to immutable variable "n" (declared with let)`},
		{"an inout fn lent without inout", m(`var f: inout fn() = || {}
 run_mut(f)`), `argument 1 to "run_mut" requires 'inout' at call site: calling it may change what it captured`},
		{"a lent inout fn lent without inout", `fn e(f: inout fn()) { run_mut(f) }`, `argument 1 to "run_mut" requires 'inout' at call site: calling it may change what it captured`},
		{"an inout fn in a field lent without inout", `struct H { f: inout fn() }
` + m(`var h = H { f: || {} }
 run_mut(h.f)`), `argument 1 to "run_mut" requires 'inout' at call site: calling it may change what it captured`},
		{"inout for a closure", m(`run_mut(inout || {})`), `argument 1 to "run_mut" is a closure, not a variable that holds one: write it without 'inout'`},
		{"inout for a function's name", `fn nop() {}
` + m(`run_mut(inout nop)`), `argument 1 to "run_mut" is a function's name, not a variable: write it without 'inout'`},
		{"inout for a variable that holds an fn", m(`var f: fn() = || {}
 run_mut(inout f)`), `argument 1 to "run_mut" is an fn, whose calls change nothing: write it without 'inout'`},
		{"an inout fn that a call gives", `fn make() -> inout fn() { return || {} }
` + m(`run_mut(make())`), "it must be in a variable or field that can change: give this one a name with `var`"},
		{"inout for an fn", m(`run(inout || {})`), `argument 1 to "run" is a closure, not a variable that holds one: write it without 'inout'`},
		{"inout for a sink parameter", m(`run_sink(inout || {})`), `argument 1 to "run_sink" is a sink parameter, cannot pass inout: write it without 'inout'`},
		{"inout fn to fn", m(`var f: inout fn() = || {}
 run(f)`), `an inout fn changes what it captured when it is called, so it cannot be passed as fn() -> unit, whose calls only read`},
		{"an fn kept as an inout fn and used again", m(`let f: fn() = || {}
 keep_mut(sink f)
 f()`), `use of moved value "f"`},
		{"an inout fn kept as an fn", m(`var f: inout fn() = || {}
 keep(f)`), `argument 1 to "keep" has type inout fn() -> unit, expected fn() -> unit`},
		{"an fn kept as a @sendable inout fn", `fn keep_send(sink f: @sendable inout fn()) {}
` + m(`let f: fn() = || {}
 keep_send(f)`), `argument 1 to "keep_send" has type fn() -> unit, expected @sendable inout fn() -> unit`},
		{"an optional fn as an optional inout fn", `fn a(sink f: Option<fn()>) { let g: Option<inout fn()> = f }`, `with value of type Option<fn() -> unit>`},
		{"a pointer to an fn as one to an inout fn", `fn a(p: Ptr<fn()>) { let q: Ptr<inout fn()> = p }`, `with value of type Ptr<fn() -> unit>`},
		{"an fn used after it became a sink fn", m(`let f: fn() = || {}
 run_sink(sink f)
 f()`), `use of moved value "f"`},
		{"an fn that becomes a sink fn in a loop", m(`let f: fn() = || {}
 for i in 0..2 { run_sink(sink f) }`), `cannot move variable "f" defined outside loop`},
		{"an fn in a struct as a sink fn", `struct S { f: fn() }
` + m(`let s = S { f: || {} }
 run_sink(s.f)`), `partial move out of struct field "f" is not allowed`},
		{"a lent fn as a sink fn", `fn e(f: fn()) { run_sink(f) }`, lent("f")},
		{"a lent inout fn as a sink fn", `fn e(f: inout fn()) -> sink fn() { return f }`, lent("f")},
		{"an fn as an @sendable sink fn", m(`let f: fn() -> i32 = || 1
 let h = thread.spawn(f)`), `argument 1 to "spawn" has type fn() -> i32, expected @sendable @linear sink fn() -> T`},
		{"an fn variable where a sink fn may be put in", `fn slot_once(inout f: sink fn()) {}
` + m(`var f: fn() = || {}
 slot_once(inout f)`), `argument 1 to "slot_once" has type fn() -> unit, expected sink fn() -> unit`},
		{"a Vec of fns as one of sink fns", `fn a(sink v: vec.Vec<fn()>) -> vec.Vec<sink fn()> { return v }`, `cannot return value of type std/vec.Vec<fn() -> unit>`},
		{"a callback that keeps an fn as one that keeps a sink fn", `fn hi(f: fn(sink (sink fn()))) {}
` + m(`hi(keep)`), `function "keep" is fn(sink (fn() -> unit)) -> unit, but fn(sink (sink fn() -> unit)) -> unit is expected`},
		{"sink fn to fn", m(`let f: sink fn() = || {}
 run(f)`), `a sink fn is used up by its call, so it cannot be passed as fn() -> unit, which may be called more than once`},
		{"sink fn to a lent inout fn", m(`var f: sink fn() = || {}
 run_mut(inout f)`), `a sink fn is used up by its call, so it cannot be passed as inout fn() -> unit, which may be called more than once`},
		{"an fn variable where an inout fn may be put in", m(`var f: fn() = || {}
 slot_mut(inout f)`), `argument 1 to "slot_mut" has type fn() -> unit, expected inout fn() -> unit`},
		{"a closure where a callable may be replaced", m(`slot(inout || {})`), `the parameter is an inout callable, which the call may replace: pass a variable or field that holds one, not a closure`},
		{"a function where a callable may be replaced", `fn nop() {}
` + m(`slot(inout nop)`), `cannot change function "nop"`},
		{"a closure and an argument that change one variable", m(`var n = 0
 both(inout n, [n] || { n += 1 })`), `aliasing violation: this closure captures "n" as inout while it is already passed as inout in the same call`},
		{"a closure and an argument that change one field", m(`var p = P { a: 1, b: 2 }
 both(inout p.a, [p] || { p.a += 1 })`), `aliasing violation: this closure captures "p" as inout while it is already passed as inout in the same call`},
		{"sink then used", m(`let r = mk(1)
 run_sink([sink r] || { eat(sink r) })
 peek(r)`), `use of moved value "r"`},
		{"move out of reusable", m(`let r = mk(1)
 keep([sink r] || { eat(sink r) })`), `cannot move "r" out of this closure: it can be called again and needs it then; only a sink fn may use up what it captured`},
		{"move out of inout fn", m(`let r = mk(1)
 keep_mut([sink r] || { eat(sink r) })`), `cannot move "r" out of this closure: it can be called again and needs it then`},
		{"move borrowed out", `fn e(r: R) { keep([sink r] || { peek(r) }) }`, `cannot move out of borrowed parameter "r"`},
		{"a capture listed twice", m(`let n = 1
 run([n, n] || { let z = n })`), `"n" is listed twice`},
		{"a kept closure that leaves a capture out of its list", m(`let r = mk(1)
 keep([] || { peek(r) })`), "this closure uses \"r\" without capturing it: write `[sink r] |...|`"},
		{"a kept closure without a list", m(`let r = mk(1)
 keep(|| { peek(r) })`), "this closure uses \"r\" without capturing it: write `[sink r] |...|`"},
		{"an fn changes what it owns", m(`var n = 0
 keep([sink n] || { n += 1 })`), "this closure is called as a `fn`, which only reads what it captured, but here it changes \"n\"; only an `inout fn` can"},
		{"a closure used after it moved", m(`let f: fn() = || {}
 let g = f
 f()`), `use of moved value "f"`},
		{"unknown capture", m(`run([zz] || {})`), `undefined variable "zz" in capture list`},
		{"capture a function", m(`run([mk] || {})`), `"mk" is not a variable, so a closure uses it without capturing it: leave it out of the list`},
		{"sink fn borrow capture", m(`let n = 1
 run_sink([n] || { let z = n })`), "`[n]` only borrows \"n\", but this closure is kept as sink fn() -> unit and must own what it captures: write `[sink n]`"},
		{"a lent fn in a variable", `fn e(f: fn()) { let g = f }`, lent("f")},
		{"two closures that change one variable", m(`var a = 0
 par([a] || { a += 1 }, [a] || { a += 1 })`), `aliasing violation: two closure arguments capture "a" as inout and inout in the same call`},
		{"one closure reads what the other changes", m(`var a = 0
 par([a] || { a += 1 }, [a] || { let z = a })`), `aliasing violation: two closure arguments capture "a" as read-only and inout in the same call`},
		{"a lent inout fn run by two closures", `fn parallel(f: @sendable inout fn()) { par([f] || f(), [f] || f()) }`, `aliasing violation: two closure arguments capture "f" as inout and inout in the same call`},
		{"a mutex replaced while it is locked", m(`var a = sync.Mutex<i32>.new(1)
 a.lock([a] |n| { a = sync.Mutex<i32>.new(2) })`), `aliasing violation: this closure captures "a" as inout while it is already passed as read-only in the same call`},
		{"a map changed while it is updated", m(`var a = map.Map<i32, i32>.new()
 a.update(1, || 0, [a] |v| { a.insert(2, 2) })`), `aliasing violation: this closure captures "a" as inout while it is already passed as inout in the same call`},
		{"an option changed while it is mapped", m(`var a = Option.Some(mk(1))
 let b = a.map([a] |v| { a = Option.None
 return v })`), `aliasing violation: this closure captures "a" as inout while it is already passed as sink in the same call`},
		{"a captured value moved into a mutex", m(`let a = sync.Mutex<vec.Vec<R>>.new(vec.Vec<R>.new())
 let r = mk(1)
 a.lock([sink r] |v| { v.push(sink r) })`), `cannot move "r" out of this closure`},
		{"a lock in an fn changes what the fn captured", m(`let a = sync.Mutex<i32>.new(1)
 var n = 0
 run([a, n] || { a.lock([n] |v| { n = v }) })`), "this closure is called as a `fn`, which only reads what it captured, but here it changes \"n\""},
		{"the same, two closures deep", `fn parallel(f: @sendable inout fn()) { par([f] || par([f] || f(), || {}), [f] || f()) }`, `aliasing violation: two closure arguments capture "f" as inout and inout in the same call`},
		{"an owned inout fn run by two closures", m(`var f: @sendable inout fn() = || {}
 par([f] || f(), [f] || f())`), `aliasing violation: two closure arguments capture "f" as inout and inout in the same call`},
		{"generic capture without bound", `fn make<T>(sink x: T) -> @sendable sink fn() -> T { return [sink x] || x }`, `this closure may run on another thread, so it cannot capture "x": T is not Sendable: it is the type parameter T, which has no Sendable bound`},
		{"generic borrowed no bound", `fn make<T>(x: T, f: fn(T)) { par([x] || {}, || {}) }`, `this closure may run on another thread, so it cannot capture "x": T is not Sendable: it is the type parameter T, which has no Sendable bound`},
		{"a plain fn kept as an @sendable one", `fn strong(sink f: fn()) -> @sendable fn() { return f }`, `cannot return value of type fn() -> unit from function returning @sendable fn() -> unit`},
		{"a container of @sendable fns as one of plain fns", `fn weak(sink v: vec.Vec<@sendable fn()>) -> vec.Vec<fn()> { return v }`, `cannot return value of type std/vec.Vec<@sendable fn() -> unit> from function returning std/vec.Vec<fn() -> unit>`},
		{"nested missing outer capture", m(`var n = 0
 run_mut(|| { run_mut([n] || { n += 1 }) })`), "this closure uses \"n\" without capturing it: write `[n] |...|` (`n` borrows it for this call, `sink n` takes it)"},
		{"nested inner writes via fn", m(`var n = 0
 run([n] || { run_mut([n] || { n += 1 }) })`), "this closure is called as a `fn`, which only reads what it captured, but here it changes \"n\""},
		{"nested sink of borrowed move-only", m(`let r = mk(1)
 run([r] || { run_sink([sink r] || { eat(sink r) }) })`), `cannot move "r" out of a closure that only borrows it`},
		{"self capture missing", `struct C { n: i32 }
impl C { fn go(inout self) { run_mut(|| { self.n += 1 }) } }`, "this closure uses \"self\" without capturing it: write `[self] |...|` (`self` borrows it for this call, `sink self` takes it)"},
		{"self capture read-only write", `struct C { n: i32 }
impl C { fn go(self) { run_mut([self] || { self.n += 1 }) } }`, `cannot assign to immutable variable "self" (declared with let)`},
		{"an inout fn field called by a method that reads self", `struct C { f: inout fn() }
impl C { fn go(self) { self.f() } }`, "calling an inout fn changes what it captured, but this method only reads self: declare it with `inout self`"},
		{"later arg moves captured", `fn two(f: fn(), n: i32) {}
` + m(`let r = mk(1)
 two([r] || { peek(r) }, eat(sink r))`), `cannot move "r" here: it is already in use in the same call`},
		{"earlier arg uses what later captures by sink", `fn two(r: R, sink f: sink fn()) {}
` + m(`let r = mk(1)
 two(r, [sink r] || { eat(sink r) })`), `aliasing violation: this closure captures "r" as sink while it is already passed as read-only in the same call`},
		{"two sinks of same", `fn two(sink f: sink fn(), sink g: sink fn()) {}
` + m(`let r = mk(1)
 two([sink r] || { eat(sink r) }, [sink r] || { eat(sink r) })`), `aliasing violation: two closure arguments capture "r" as sink and sink in the same call`},
		{"inout fn arg using itself", `fn ap(f: inout fn(i32) -> i32) { f(f(1)) }`, `cannot change "f" here: it is already in use in the same call`},
		{"capture slice by owned", `fn e(s: Slice<i32>) { keep([sink s] || { let z = s[0] }) }`, `a closure cannot own the slice "s": a slice only borrows its elements`},
		{"conditional init closure", m(`let r = mk(1)
 if true { keep([sink r] || { peek(r) }) }
 peek(r)`), `conditional move: variable "r" is moved in only one branch of if/else`},
		{"loops moving", m(`let r = mk(1)
 for i in 0..2 { keep([sink r] || { peek(r) }) }`), `cannot move variable "r" defined outside loop`},
		{"sink into a lent closure then used", m(`let r = mk(1)
 run([sink r] || { peek(r) })
 peek(r)`), `use of moved value "r"`},
		{"no conditional move in closure", m(`let r = mk(1)
 run_sink([sink r] || { if true { eat(sink r) } })`), `conditional move: variable "r" is moved in only one branch of if/else`},
		{"capturing closure to C", `extern "C" fn reg(f: extern "C" fn(i32) -> i32)
` + m(`let k = 1
 unsafe { reg([k] |x| x + k) }`), `extern "C" fn(i32) -> i32 is a bare C function pointer, which a closure cannot become: pass the name of a function`},
		{"captureless closure to C", `extern "C" fn reg(f: extern "C" fn(i32) -> i32)
` + m(`unsafe { reg(|x| x + 1) }`), `extern "C" fn(i32) -> i32 is a bare C function pointer, which a closure cannot become: pass the name of a function`},
		{"aster fn value to C ptr", `extern "C" fn reg(f: extern "C" fn(i32) -> i32)
fn dbl(x: i32) -> i32 { return x }
` + m(`let f = dbl
 unsafe { reg(f) }`), `argument 1 to "reg" has type fn(i32) -> i32, expected extern "C" fn(i32) -> i32`},
		{"C ptr to aster fn", `extern "C" fn pick() -> extern "C" fn(i32) -> i32
fn ap(f: fn(i32) -> i32) {}
` + m(`unsafe { ap(pick()) }`), `argument 1 to "ap" has type extern "C" fn(i32) -> i32, expected fn(i32) -> i32`},
		{"a str in a C signature", `fn g(p: extern "C" fn(str)) {}`, `an extern "C" fn cannot take str: use numbers, bool, Ptr<T> or another extern "C" fn`},
		{"a mode in a C signature", `fn g(p: extern "C" fn(inout i32)) {}`, `an extern "C" fn parameter cannot be inout: C knows no modes`},
		{"a type parameter in a C signature", `fn g<T>(p: extern "C" fn(T)) {}`, `an extern "C" fn cannot take T: use numbers, bool, Ptr<T> or another extern "C" fn`},
		{"a named function with another signature as a C pointer", `fn h(x: i64) -> i32 { return 1 }
fn g(p: extern "C" fn(i32) -> i32) {}
` + m(`g(h)`), `function "h" is fn(i64) -> i32, but extern "C" fn(i32) -> i32 is expected`},
		{"unsafe extern named fn as C pointer", `extern "C" fn abs(x: i32) -> i32
fn g(p: extern "C" fn(i32) -> i32) {}
` + m(`g(abs)`), `unsafe function "abs" cannot be used as a value: call it from a function or closure that says why that is safe`},
		{"copy struct with fn", `@copy
struct C { f: fn() }`, `type "C" cannot be @copy because field "f" of type fn() -> unit is not @copy`},
		{"thread spawn borrow", m(`let r = mk(1)
 let h = thread.spawn([r] || peek(r))`), "`[r]` only borrows \"r\", but this closure is kept as @sendable @linear sink fn() -> _ and must own what it captures: write `[sink r]`"},
		{"mutable callable non-sendable across thread", m(`var f: inout fn() -> i32 = || 1
 let h = thread.spawn([sink f] || f())`), `this closure may run on another thread, so it cannot capture "f": inout fn() -> i32 is not Sendable: it is a callable whose type does not say @sendable, inout fn() -> i32`},
		{"a lent fn for a type parameter", `fn ap<T>(x: T) {}
fn e(f: fn()) { ap(f) }`, lent("f")},
		{"calling inout callable borrowed through generic", `fn ap<T>(x: T, g: fn(T)) { g(x) }
` + m(`var f: inout fn() = || {}
 ap(f, |h| h())`), `calling an inout fn changes what it captured, but "h" cannot change`},
		{"vec iteration of inout fns", m(`var v = vec.Vec<inout fn()>.new()
 for f in v { f() }`), `calling an inout fn changes what it captured, but "f" cannot change`},
		{"match owned option of sink fn", `fn e(sink o: Option<sink fn()>) { match o { Option.Some(f) => f()
 Option.None => {} } }`, `cannot move "f": it borrows from the value being matched`},
		{"match borrowed option of sink fn", `fn e(o: Option<sink fn()>) { match o { Option.Some(f) => f()
 Option.None => {} } }`, `cannot move "f": it borrows from the value being matched`},
		{"match borrowed option of inout fn", `fn e(o: Option<inout fn()>) { match o { Option.Some(f) => f()
 Option.None => {} } }`, `calling an inout fn changes what it captured, but "f" cannot change`},
		{"captured callable called in fn closure (inout)", m(`var c = counter()
 run([c] || { c() })`), "this closure is called as a `fn`, which only reads what it captured, but here it changes \"c\""},
		{"captured owned inout callable called in fn closure", m(`var c = counter()
 keep([sink c] || { c() })`), "this closure is called as a `fn`, which only reads what it captured, but here it changes \"c\""},
		{"captured owned sink callable called in inout closure", m(`let c: sink fn() = || {}
 keep_mut([sink c] || { c() })`), `cannot move "c" out of this closure: it can be called again and needs it then`},
		{"a callback parameter with another call mode", `fn hi(f: fn((inout fn()))) {}
fn takes_ro(g: fn()) { g() }
` + m(`hi(takes_ro)`), `function "takes_ro" is fn(fn() -> unit) -> unit, but fn((inout fn() -> unit)) -> unit is expected`},
		{"a callback result that says more", `fn mk2() -> @sendable fn() { return || {} }
fn hi(f: fn() -> fn()) {}
` + m(`hi(mk2)`), `function "mk2" is fn() -> @sendable fn() -> unit, but fn() -> fn() -> unit is expected`},
		{"a function that is lent a callable, as a callback that borrows one", `fn ap<T>(x: T, g: fn(T)) { g(x) }
fn call(f: fn()) { f() }
` + m(`let f: fn() = || {}
 ap(f, call)`), `function "call" is fn(fn() -> unit) -> unit, but fn(borrowed (fn() -> unit)) -> unit is expected`},
		{"a borrowed inout fn written as a lent one", `fn ap<T>(x: T, g: fn(T)) { g(x) }
` + m(`var f: inout fn() = || {}
 ap(f, |h: (inout fn())| h())`), `calling an inout fn changes what it captured, but "h" cannot change`},
		{"a closure for a type parameter", m(`let n = 1
 identity([sink n] || n)`), "the type of this closure is not known here: pass it where a parameter has a callable type, or write the type, as in `let f: fn(i32) -> i32 = ...`"},
		{"`match` binding captured by sink", `fn e(o: Option<R>) { match o { Option.Some(r) => run([sink r] || { peek(r) })
 Option.None => {} } }`, `cannot move "r": it borrows from the value being matched`},
		{"loop var of move-only by sink", `fn e(v: vec.Vec<R>) { for r in v { keep([sink r] || { peek(r) }) } }`, `cannot move "r" out of the container it belongs to`},
		{"a callback keeps what it is lent", `fn hi(f: inout fn((fn()))) {}
` + m(`var s: fn() = || {}
 hi([s] |g| { s = g })`), lent("g")},
		{"a lent fn in an Option argument", `fn hi(o: Option<fn()>, f: fn()) { hi(Option.Some(f), f) }`, lent("f")},
		{"lend twice inout", `fn two(f: inout fn(), g: inout fn()) {}
` + m(`var a: inout fn() = || {}
 two(inout a, inout a)`), `aliasing violation: cannot pass "a" as inout while it is already passed as inout in the same call`},
		{"lend callable and move it", `fn two(f: fn(), sink g: fn()) {}
` + m(`let a: fn() = || {}
 two(a, sink a)`), `aliasing violation: cannot pass "a" as sink while it is already passed as read-only in the same call`},
		{"lend and replace", `fn two(f: fn(), inout g: fn()) {}
` + m(`var a: fn() = || {}
 two(a, inout a)`), `aliasing violation: cannot pass "a" as inout while it is already passed as read-only in the same call`},
		{"callable receiver and its struct", `struct H { f: fn(inout H), n: i32 }
` + m(`var h = H { f: |x| { x.n = 1 }, n: 0 }
 h.f(inout h)`), `aliasing violation: cannot pass "h" as inout while it is already passed as read-only in the same call`},
		{"self captured by sink", `struct C { r: R }
impl C { fn go(sink self) -> sink fn() -> i32 { return [sink self] || eat(self.r) } }`, `partial move out of struct field "r" is not allowed`},
		{"self borrowed captured by sink", `struct C { r: R }
impl C { fn go(self) -> fn() -> i32 { return [sink self] || peek(self.r) } }`, `cannot move out of borrowed parameter "self"`},
		{"a C pointer called in safe code", `fn g(p: extern "C" fn(i32) -> i32) -> i32 { return p(1) }`, "call through a C function pointer is unsafe"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := checkCallables(t, tc.src)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want an error with %q", err, tc.want)
			}
		})
	}
}

// Only a closure that is kept and owns something needs an allocation, once, when it is made: named functions, closures
// with no captures and closures lent to a call need none, and neither does calling any of them.
func TestCallableAllocations(t *testing.T) {
	t.Parallel()
	const pre = `struct S { f: fn(i32) -> i32 }
fn double(x: i32) -> i32 { return x * 2 }
fn lend(f: fn(i32) -> i32) -> i32 { return f(1) }
fn lend_mut(f: inout fn(i32) -> i32) -> i32 { return f(1) }
fn keep(sink f: fn(i32) -> i32) -> S { return S { f: f } }
fn apply<T>(x: T, f: fn(T) -> T) -> T { return f(x) }
fn once<T>(sink f: sink fn() -> T) -> T { return f() }
fn five() -> i32 { return 5 }
`
	for _, tc := range []struct {
		name, body string
		allocs     int
	}{
		{"named functions", `let f = double
 let g = keep(double)
 var h: inout fn(i32) -> i32 = double
 let n = f(1) + g.f(1) + h(1) + lend(double) + lend_mut(inout h) + apply(1, double) + once(five)`, 0},
		{"no captures", `let f: fn(i32) -> i32 = |x| x + 1
 let g = keep(|x| x + 2)
 let n = f(1) + g.f(1) + lend(|x| x) + apply(1, |x| x) + once(|| 1)`, 0},
		{"lent closures", `var k = 1
 let n = lend([k] |x| x + k) + lend([sink k] |x| x + k) + apply(1, [k] |x| x + k)
 let m = lend_mut([k] |x| { k += x
 return k })`, 0},
		{"a kept closure called often", `let k = 1
 var f: inout fn(i32) -> i32 = [sink k] |x| { k += x
 return k }
 for i in 0..10 { f(1) }
 lend_mut(inout f)`, 1},
		{"an fn kept as an inout fn", `let k = 1
 let f: fn(i32) -> i32 = [sink k] |x| x + k
 var g: inout fn(i32) -> i32 = f
 g(1)`, 1},
		{"an fn and an inout fn used as sink fns", `let k = 1
 let f: fn() -> i32 = [sink k] || k
 var g: inout fn() -> i32 = [sink k] || { k += 1
 return k }
 let n = f() + g() + once(sink f) + once(sink g)`, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, diags, err := driver.CheckSource("t.aster", []byte(pre+callableMain(tc.body)))
			if err != nil {
				t.Fatal(diags)
			}
			if n := strings.Count(c, "aster_alloc("); n != tc.allocs {
				t.Fatalf("%d allocations in the generated C, want %d:\n%s", n, tc.allocs, c)
			}
		})
	}
}

// Generic code that takes, makes, keeps and calls closures has one body, however many types it is used with.
func TestGenericCallablesCompileOnce(t *testing.T) {
	t.Parallel()
	const pre = `struct Cell<T> { f: inout fn(sink T) }
impl<T> Cell<T> { fn call(inout self, sink x: T) { self.f(sink x) } }
fn hold<T>(sink x: T) -> Cell<T> { return Cell<T> { f: [sink x] |y| { x = y } } }
fn make<T>(f: fn() -> T) -> T { return f() }
fn apply<T>(x: T, f: fn(T) -> bool) -> bool { return f(x) }
`
	bodies := func(uses string) int {
		c, diags, err := driver.CheckSource("t.aster", []byte(pre+callableMain(uses)))
		if err != nil {
			t.Fatal(diags)
		}
		n := 0
		for _, line := range strings.Split(c, "\n") {
			if strings.Contains(line, "(const AsterTypeInfo* ti_T") && strings.HasSuffix(line, "{") {
				n++
			}
		}
		return n
	}
	one := bodies(`var a = hold(1)
 a.call(2)
 make(|| 1)
 apply(1, |x| x > 0)`)
	three := bodies(`var a = hold(1)
 a.call(2)
 make(|| 1)
 apply(1, |x| x > 0)
 var b = hold("s")
 b.call("t")
 make(|| "u")
 apply("s", |x| x.len() > 0)
 var c = hold(1.5)
 c.call(2.5)
 make(|| 3.5)
 apply(1.5, |x| x > 0.0)`)
	if one != 4 || three != 4 {
		t.Fatalf("%d generic bodies for one type and %d for three, want 4", one, three)
	}
}

// Two bugs from before callables were reworked: a later argument could move what a lent closure had captured, and
// assigning to a str that a closure captured generated wrong C.
func TestCapturedPlaces(t *testing.T) {
	t.Parallel()
	err := checkCallables(t, `fn show(f: fn() -> i32, n: i32) -> i32 { return f() + n }
`+callableMain(`let r = mk(1)
 show([r] || r.id, eat(sink r))`))
	if err == nil || !strings.Contains(err.Error(), `cannot move "r" here: it is already in use in the same call`) {
		t.Fatal(err)
	}
	runClosureProgram(t, map[string]string{"app/main.aster": `
import "std/io"
struct W { s: str }
fn run(f: inout fn()) { f()
    f() }
fn main() -> i32 {
    var s = "a"
    var w = W { s: "b" }
    var n = 0
    run([s, w, n] || { s = "c"
        if n == 1 { w.s = s }
        n += 1 })
    io.println(s)
    io.println(w.s)
    return 0
}
`}, "c\nc\n")
}

// C runs two closures on two threads: they may change different variables, and may both run one @sendable fn.
func TestCallablesOnTwoThreads(t *testing.T) {
	t.Parallel()
	runClosureProgram(t, map[string]string{
		"app/c.h": `#include "runtime.h"
void run_both(AsterClosure f, AsterClosure g);
`,
		"app/c.c": `#include "c.h"
#include <pthread.h>
static void* start(void* p) {
    AsterClosure* f = (AsterClosure*)p;
    ((void (*)(void*, void*))f->fn)(f->env, NULL);
    return NULL;
}
void run_both(AsterClosure f, AsterClosure g) {
    pthread_t t;
    if (pthread_create(&t, NULL, start, &f) != 0) abort();
    start(&g);
    pthread_join(t, NULL);
}
`,
		"app/main.aster": `
import "std/io"
import "std/sync"
import "std/thread"
extern "C" fn run_both(f: @sendable inout fn(), g: @sendable inout fn())
fn join(f: @sendable inout fn(), g: @sendable inout fn()) { unsafe { run_both(inout f, inout g) } }
fn parallel(f: @sendable fn()) { join([f] || f(), [f] || join(f, [f] || f())) }
fn main() -> i32 {
    var a = 0
    var b = 0
    join([a] || { for i in 0..1000 { a += 1 } }, [b] || { for i in 0..1000 { b += 2 } })
    io.println(a + b)
    let hits = sync.Atomic.new(0)
    let names = "abc"
    let seen: @sendable fn() = [sink names, sink hits] || { hits.add(names.len() as i64) }
    parallel([seen] || seen())
    parallel(seen)
    io.println("ran")
    let n = 0
    var count: @sendable inout fn() -> i32 = [sink n] || { n += 1
        return n }
    count()
    let h = thread.spawn([sink count] || count() * 10 + count())
    io.println(h.join())
    return 0
}
`}, "3000\nran\n23\n")
}

// The callbacks of std take an inout fn, so what a closure learns or hands over goes through its captures. An fn that is
// kept as an inout fn is still dropped once.
func TestStdCallbacksChangeCaptures(t *testing.T) {
	t.Parallel()
	runClosureProgram(t, map[string]string{"app/main.aster": `
import "std/core"
import "std/io"
import "std/map"
import "std/sync"
import "std/thread"
import "std/vec"

struct Job { id: i32 }
impl Drop for Job { fn drop(inout self) { io.print("~")
    io.println(self.id) } }
fn job(id: i32) -> Job { return Job { id: id } }

struct Queue { jobs: sync.Mutex<vec.Vec<Job>>, pushes: i32 }
impl Queue {
    fn put(inout self, sink j: Job) {
        var slot: Option<Job> = Option.Some(j)
        self.jobs.lock([self, slot] |q| {
            q.push(slot.take().unwrap())
            self.pushes += 1
        })
    }
}
fn read_only(m: sync.Mutex<i32>, f: fn(inout i32)) { m.lock(f) }
fn changing(m: sync.Mutex<i32>, f: inout fn(inout i32)) { m.lock(inout f) }

struct Hook { run: inout fn() -> i32 }
fn keep(sink f: inout fn() -> i32) -> Hook { return Hook { run: f } }

fn main() -> i32 {
    var q = Queue { jobs: sync.Mutex<vec.Vec<Job>>.new(vec.Vec<Job>.new()), pushes: 0 }
    q.put(job(1))
    q.put(job(2))
    io.println(q.pushes)
    var last = 0
    q.jobs.lock([last] |v| { last = v[1].id })
    io.println(last)

    let m = sync.Mutex<i32>.new(1)
    read_only(m, |n| { n += 10 })
    var seen = 0
    changing(m, [seen] |n| { n += 10
        seen = n })
    io.println(seen)

    var hits = map.Map<str, i32>.new()
    var made = 0
    var bumped = 0
    for w in ["a", "b", "a"] { hits.update(w, [made] || { made += 1
        return 1 }, [bumped] |v| { v += 1
        bumped += 1 }) }
    io.println(made * 10 + bumped)

    var calls = 0
    let o: Option<i32> = Option.Some(4)
    io.println(o.map([calls] |v| { calls += 1
        return v * 2 }).unwrap())
    let e: Result<i32, str> = Result.Err("no")
    io.println(e.unwrap_or_else([calls] |s| { calls += 1
        return s.len() as i32 }))
    let sh = sync.Shared<i32>.new(7)
    sh.read([calls] |v| { calls += v })
    io.println(calls)

    let j = job(3)
    let f: @sendable fn() -> i32 = [sink j] || j.id
    var h = keep(sink f)
    io.println(h.run() + h.run())
    let k = job(4)
    let g: fn() -> i32 = [sink k] || k.id
    h.run = g
    io.println(h.run())
    return 0
}
`}, "2\n2\n21\n21\n8\n2\n9\n6\n~3\n4\n~4\n~2\n~1\n")
}
