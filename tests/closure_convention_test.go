package tests

import "testing"

// Every closure is called by one C convention (SPEC §3.5), so code that knows T only through a descriptor and code that
// knows the type can hand each other closures. These programs do so in every way that mixes the two.

func runClosureProgram(t *testing.T, files map[string]string, want string) {
	t.Helper()
	root := writeProject(t, files)
	for _, san := range append([]string{""}, sanitizerModes()...) {
		code, out := runSanitized(t, sanitizedPackage(t, root+"/app", san))
		if code != 0 || out != want {
			t.Fatalf("sanitizer %q: exit %d, output:\n%s\nwant:\n%s", san, code, out, want)
		}
	}
}

// Closure types that mention a type parameter or Self in fields, results, containers and traits; named functions and
// existing closures given to generic code. Each Res is dropped exactly once.
func TestClosuresBetweenGenericAndConcreteCode(t *testing.T) {
	t.Parallel()
	runClosureProgram(t, map[string]string{"app/main.aster": `
import "std/core"
import "std/io"
import "std/thread"
import "std/vec"

struct Res { name: str }
impl Drop for Res {
    fn drop(inout self) { io.print("drop ")
        io.println(self.name) }
}
impl core.Display for Res {
    fn write(self, inout b: core.Builder) { b.push(self.name) }
}
@copy
struct P { a: i64, b: i64, c: i64 }

// Closures whose types mention a type parameter, in fields, results and containers.
struct Lazy<T> { f: fn() -> T }
impl<T> Lazy<T> {
    fn get(self) -> T { return self.f() }
}
struct Event<T> { hs: vec.Vec<fn(T) -> i64> }
impl<T> Event<T> {
    fn new() -> Event<T> { return Event { hs: vec.Vec.new() } }
    fn on(inout self, sink h: fn(T) -> i64) { self.hs.push(sink h) }
    fn fire(self, x: T) -> i64 {
        var sum = 0 as i64
        for h in self.hs { sum += h(x) }
        return sum
    }
}
fn same<T>(sink f: fn(T) -> T) -> fn(T) -> T { return f }
fn once_of<T>(sink x: T) -> sink fn() -> T { return [sink x] || x }
fn maybe<T>(sink x: T, yes: bool) -> Option<sink fn() -> Option<T>> {
    if !yes { return Option.None }
    return Option.Some([sink x] || Option.Some(x))
}
fn compose<A, B, C>(sink f: fn(sink A) -> B, sink g: fn(sink B) -> C) -> fn(sink A) -> C {
    return [sink f, sink g] |x| g(f(sink x))
}

// Existing closures and named functions handed to generic code.
fn inner<A, B>(a: A, f: fn(A) -> B) -> B { return f(a) }
fn outer<T>(x: T, f: fn(T) -> i64) -> i64 { return inner(x, f) }
fn give<A, B>(sink a: A, sink f: sink fn(sink A) -> B) -> B { return f(sink a) }
fn give2<T>(sink x: T, sink f: sink fn(sink T) -> i64) -> i64 { return give(sink x, sink f) }
fn each<T>(xs: Slice<T>, f: fn(T)) { for x in xs { f(x) } }
fn bump<T>(inout x: T, f: fn(inout T)) { f(inout x) }
fn over<T>(xs: Slice<T>, f: fn(Slice<T>) -> usize) -> usize { return f(xs) }
fn concrete(x: i64, f: fn(i64) -> i64) -> i64 { return inner(x, f) }
fn inc(x: i64) -> i64 { return x + 1 }
fn add1(inout x: i64) { x += 1 }
fn show(r: Res) {
    io.print("show ")
    io.println(r.name)
}
fn name_of(sink r: Res) -> str { return r.name.clone() }
fn count(xs: Slice<i64>) -> usize { return xs.len() }
fn third(p: P) -> i64 { return p.c }
fn make() -> Res { return Res { name: "made" } }
struct Reg<T> { v: T }
impl<T> Reg<T> {
    fn on(self, f: fn(T) -> i64) -> i64 { return f(self.v) }
    fn lend(self, f: fn(T) -> i64) -> i64 { return f(self.v) }
}

// Self inside the closure types of a trait.
trait Obs {
    fn each(self, sink f: fn(Self) -> i64) -> i64
    fn later(self) -> fn() -> Self
}
impl Obs for P {
    fn each(self, sink f: fn(P) -> i64) -> i64 { return f(self) }
    fn later(self) -> fn() -> P {
        let p = self
        return [sink p] || p
    }
}
impl Obs for i64 {
    fn each(self, sink f: fn(i64) -> i64) -> i64 { return f(self) }
    fn later(self) -> fn() -> i64 {
        let p = self
        return [sink p] || p
    }
}
trait Num { fn num(self) -> i64 }
impl Num for P { fn num(self) -> i64 { return self.a * 100 + self.b * 10 + self.c } }
impl Num for i64 { fn num(self) -> i64 { return self } }
fn watch<T: Obs + Num>(x: T) -> i64 {
    let f = x.later()
    let y = f()
    return x.each(|z| z.num() * 2) + y.num()
}

fn main() -> i32 {
    let k = 2 as i64
    let l = Lazy<i64> { f: [sink k] || k + 40 }
    io.println(l.get())
    io.println(l.f())
    let lr = Lazy<Res> { f: || Res { name: "lazy" } }
    io.println(lr.get())

    var e: Event<i64> = Event.new()
    e.on([sink k] |x| x * k)
    e.on(inc)
    let h: fn(i64) -> i64 = |x| x - 1
    e.on(sink h)
    io.println(e.fire(10))
    for g in e.hs { io.println(g(1)) }
    var ep: Event<P> = Event.new()
    ep.on(third)
    ep.on(|p| p.a)
    io.println(ep.fire(P { a: 1, b: 2, c: 3 }))

    let sf: fn(i64) -> i64 = [sink k] |x| x + k
    let s = same(sink sf)
    io.println(s(5))
    let o = once_of(Res { name: "once" })
    io.println(o())
    let unused = once_of(Res { name: "unused" })
    match maybe(Res { name: "maybe" }, true) {
        Option.Some(f) => match f() {
            Option.Some(r) => io.println(r)
            Option.None => return 1
        }
        Option.None => return 1
    }
    let len: fn(sink str) -> i64 = |t| t.len() as i64
    let twice: fn(sink i64) -> i64 = |n| n + n
    let both = compose(sink len, sink twice)
    io.println(both("abcd"))

    io.println(outer("abc", |t| t.len() as i64 + 39))
    io.println(give2("abcd", |t| t.len() as i64))
    io.println(inner(41 as i64, inc))
    io.println(concrete(1, [k] |x| x + k))
    io.println(inner(P { a: 4, b: 5, c: 6 }, third))
    let kept: fn(i64) -> i64 = [sink k] |x| x * k
    io.println(inner(8 as i64, kept))
    io.println(give(Res { name: "given" }, name_of))
    let ds: sink fn(sink Res) -> str = name_of
    io.println(give(Res { name: "moved" }, sink ds))
    each([Res { name: "x" }, Res { name: "y" }], show)
    var n = 1 as i64
    bump(inout n, add1)
    bump(inout n, |v| { v *= 10 })
    io.println(n)
    io.println(over([1 as i64, 2, 3], count))
    io.println(over([1 as i64, 2, 3], |v| v.len() + v[2] as usize))
    let r = Reg<i64> { v: 20 }
    io.println(r.on(inc) + r.lend(inc) + r.lend(kept))
    io.println(watch(P { a: 1, b: 2, c: 3 }))
    io.println(watch(7 as i64))
    let t = thread.spawn(make)
    io.println(t.join())
    io.println("end")
    return 0
}
`}, `42
42
lazy
drop lazy
40
2
2
0
4
7
once
drop once
maybe
drop maybe
8
42
4
42
3
6
16
drop given
given
drop moved
moved
show x
show y
drop x
drop y
20
3
6
82
369
21
made
drop made
end
drop unused
`)
}

func TestGenericClosuresAcrossPackages(t *testing.T) {
	t.Parallel()
	runClosureProgram(t, map[string]string{"lib/lib.aster": `
import "std/vec"
pub fn dbl(x: i64) -> i64 { return x * 2 }
pub struct Lazy<T> { pub f: fn() -> T }
impl<T> Lazy<T> {
    pub fn of(sink f: fn() -> T) -> Lazy<T> { return Lazy { f: f } }
    pub fn get(self) -> T { return self.f() }
    pub fn map<U>(sink self, sink g: fn(sink T) -> U) -> Lazy<U> {
        let me = self
        return Lazy { f: [sink me, sink g] || g(me.f()) }
    }
}
pub enum Step<T> { Done(T), More(sink fn() -> Step<T>) }
pub fn run<T>(sink s: Step<T>) -> T {
    match sink s {
        Step.Done(v) => return v
        Step.More(f) => return run(f())
    }
}
pub trait Same {
    fn all(self, n: i64) -> fn(Self) -> bool
}
pub fn chain<T>(fs: vec.Vec<fn(T) -> T>, x: T, n: usize) -> T { return fs[n](x) }
`, "app/main.aster": `
import "std/io"
import "std/vec"
import "lib"
fn conc(x: i64, f: fn(i64) -> i64) -> i64 { return f(x) }
fn gen<T>(x: T, f: fn(T) -> T) -> T { return f(x) }
@copy
struct N { pad: i64, v: i64 }
impl lib.Same for N {
    fn all(self, n: i64) -> fn(N) -> bool {
        let m = self
        return [sink m, sink n] |x| x.v == m.v + n
    }
}
fn go<T: lib.Same>(x: T, y: T) -> bool {
    let f = x.all(2)
    return f(y) && !f(x)
}
fn count(n: i64, sum: i64) -> lib.Step<i64> {
    if n == 0 { return lib.Step.Done(sum) }
    return lib.Step.More([sink n, sink sum] || count(n - 1, sum + n))
}
fn hi(f: fn(fn(i64) -> i64) -> i64) -> i64 {
    let k = 5 as i64
    let g: fn(i64) -> i64 = [sink k] |x| x + k
    return f(g)
}
fn hig<T>(x: T, sink g: fn(T) -> T, f: fn(fn(T) -> T, T) -> T) -> T { return f(g, x) }
fn main() -> i32 {
    io.println(conc(4, lib.dbl))
    io.println(gen(4 as i64, lib.dbl))
    let o: fn(i64) -> i64 = lib.dbl
    io.println(o(4))
    let l = lib.Lazy<i64> { f: || 21 }
    let m = l.map(|x| N { pad: x, v: x * 2 })
    io.println(m.get().v)
    io.println(m.f().v + m.f().pad)
    let z: lib.Lazy<str> = lib.Lazy.of(|| "zz")
    io.println(z.get())
    io.println(go(N { pad: 1, v: 40 }, N { pad: 1, v: 42 }))
    io.println(lib.run(count(1000, 0)))
    io.println(hi(|g| g(g(1))))
    io.println(hig("abcd", |t| t[1..t.len()], |g, t| g(g(t))))
    var fs: vec.Vec<fn(str) -> str> = vec.Vec.new()
    fs.push(|t| t[0..2])
    io.println(lib.chain(fs, "xyz", 0))
    return 0
}
`}, "8\n8\n8\n42\n63\nzz\ntrue\n500500\n11\ncd\nxy\n")
}

// Generic code can keep an fn(T) that it is given, call it and hand it back.
func TestGenericCodeCarriesFnValues(t *testing.T) {
	t.Parallel()
	runClosureProgram(t, map[string]string{"app/main.aster": `
import "std/io"
@copy
struct P { a: i64, b: i64, c: i64 }
struct Op<T> { f: fn(T) -> T }
impl<T> Op<T> {
    fn set(inout self, sink f: fn(T) -> T) { self.f = f }
    fn run(self, x: T) -> T { return self.f(x) }
    fn get(sink self) -> fn(T) -> T {
        var f = self.f_or_self()
        return f
    }
    fn f_or_self(sink self) -> fn(T) -> T { return [sink self] |x| self.f(x) }
}
fn keep<T>(x: T, sink f: fn(T) -> T) -> Op<T> { return Op { f: f } }
fn pick<T>(sink f: fn(T) -> T, sink g: fn(T) -> T, first: bool) -> fn(T) -> T {
    if first { return f }
    return g
}
fn both<T>(sink f: fn(T) -> T, sink g: fn(T) -> T) -> fn(T) -> T { return pick(sink g, sink f, true) }
fn inc(x: i64) -> i64 { return x + 1 }
fn dec(x: i64) -> i64 { return x - 1 }
fn flip(p: P) -> P { return P { a: p.c, b: p.b, c: p.a } }
fn main() -> i32 {
    var o = keep(1 as i64, inc)
    io.println((o.f)(41))
    io.println(o.run(41))
    o.set(dec)
    let g = o.get()
    io.println(g(43))
    let h = both(inc, sink g)
    io.println(h(43))
    let q = keep(P { a: 1, b: 2, c: 3 }, flip)
    let k = q.get()
    io.println(k(P { a: 1, b: 2, c: 42 }).a)
    return 0
}
`}, "42\n42\n42\n42\n42\n")
}

// A field of a call's result, passed on as an argument, is a value and not a place.
func TestFieldOfCallResultAsArgument(t *testing.T) {
	t.Parallel()
	runClosureProgram(t, map[string]string{"app/main.aster": `
import "std/io"
@copy
struct P { a: i64, b: i64 }
fn flip(p: P) -> P { return P { a: p.b, b: p.a } }
fn main() -> i32 { io.println(flip(P { a: 1, b: 42 }).a)
 deep()
 return 0 }
struct In { p: P }
struct Out { i: In, s: str }
fn out() -> Out { return Out { i: In { p: P { a: 7, b: 8 } }, s: "s" } }
fn deep() { io.println(out().i.p.b)
 io.println(out().s) }
`}, "42\n8\ns\n")
}

// An fn may return a type built from a type parameter, which a closure's body or a named function can fix.
func TestFnReturningOption(t *testing.T) {
	t.Parallel()
	runClosureProgram(t, map[string]string{"app/main.aster": `
import "std/io"
import "std/vec"
struct Res { name: str }
impl Drop for Res {
    fn drop(inout self) { io.println("drop") }
}
fn filter_map<T, U>(xs: Slice<T>, f: fn(T) -> Option<U>) -> vec.Vec<U> {
    var out: vec.Vec<U> = vec.Vec.new()
    for x in xs {
        match f(x) {
            Option.Some(v) => out.push(sink v)
            Option.None => {}
        }
    }
    return out
}
fn attempt<T, E>(f: fn() -> Result<T, E>, sink other: T) -> T {
    match f() {
        Result.Ok(v) => return v
        Result.Err(e) => return other
    }
}
fn half(x: i64) -> Option<i64> {
    if x % 2 == 0 { return Option.Some(x / 2) }
    return Option.None
}
fn twice(f: fn(i64) -> Option<i64>, x: i64) -> Option<i64> {
    let a = f(x)?
    return f(a)
}
fn bad() -> Result<Res, str> { return Result.Err("no") }
fn main() -> i32 {
    let ys = filter_map([1 as i64, 2, 3, 4], half)
    io.println(ys.len())
    io.println(ys[1])
    let rs = filter_map([1 as i64, 2, 3, 4], |x| {
        if x > 2 { return Option.Some(Res { name: "r" }) }
        return Option<Res>.None
    })
    io.println(rs.len())
    let made = attempt(|| bad(), Res { name: "other" })
    io.println(made.name)
    match twice(half, 12) {
        Option.Some(v) => io.println(v)
        Option.None => io.println("none")
    }
    return 0
}
`}, "2\n2\n2\nother\n3\ndrop\ndrop\ndrop\n")
}

// A closure call in a condition runs only when, and as often as, the condition is evaluated.
func TestClosureCallsInConditions(t *testing.T) {
	t.Parallel()
	runClosureProgram(t, map[string]string{"app/main.aster": `
import "std/io"
struct H { f: fn(i64) -> bool }
fn run(f: inout fn(i64) -> bool, g: fn(i64) -> i64, h: H) -> i64 {
    var i = 0 as i64
    while f(i) && h.f(i) { i += 1 }
    if i > 100 && f(1000) { return 0 }
    if i == 3 || f(2000) { i += g(1) }
    while g(i) < 8 {
        i += 1
        if i == 6 { continue }
    }
    let t = g(i) + g(g(i)) * 2
    match g(t) {
        0 => return 0
        _ => {}
    }
    return t
}
fn main() -> i32 {
    var calls = 0
    let r = run([calls] |x| {
        calls += 1
        if x >= 1000 { io.println("wrongly called") }
        return x < 5
    }, |x| x + 1, H { f: |x| x < 3 })
    io.println(r)
    io.println(calls)
    return 0
}
`}, "26\n4\n")
}
