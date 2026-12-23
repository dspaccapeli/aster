package tests

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"aster-lang/internal/driver"
)

// genericClosuresProgram exercises closures over generic element types: Slice<T> parameters,
// fn(T) parameters, closures written inside generic functions (which capture the function's type
// information), trait-bounded T, and move-only Drop elements. It returns 42 when every check holds.
const genericClosuresProgram = `
import "std/mem"

trait Ord {
    fn cmp(self, other: Self) -> i32
}

@copy
struct N { v: i32 }
impl Ord for N {
    fn cmp(self, other: N) -> i32 { return self.v - other.v }
}

struct Owner { id: i32 }
impl Drop for Owner {
    fn drop(inout self) {}
}

fn for_each<T>(xs: Slice<T>, f: inout fn(T)) {
    var i: usize = 0
    while i < xs.len() {
        f(xs[i])
        i += 1
    }
}

fn count_if<T>(xs: Slice<T>, pred: fn(T) -> bool) -> i32 {
    var n: i32 = 0
    for_each(xs, [pred, n] |x| { if pred(x) { n += 1 } })
    return n
}

fn index_of<T>(xs: Slice<T>, pred: fn(T) -> bool) -> i32 {
    var i: usize = 0
    while i < xs.len() {
        if pred(xs[i]) {
            return i as i32
        }
        i += 1
    }
    return -1
}

// the closure written inside the generic function uses the Ord witness of T
fn count_ge<T: Ord>(xs: Slice<T>, pivot: T) -> i32 {
    var n: i32 = 0
    for_each(xs, [pivot, n] |x| { if x.cmp(pivot) >= 0 { n += 1 } })
    return n
}

fn visit_owners(xs: Slice<Owner>, f: inout fn(Owner)) {
    var i: usize = 0
    while i < xs.len() {
        f(xs[i])
        i += 1
    }
}

fn main() -> i32 {
    let a: Slice<i32> = [1, 2, 3, 4, 5]
    var total: i32 = 0
    for_each(a, [total] |x| { total += x })                  // 15
    let big = count_if(a, |x| x > 2)                  // 3
    let at = index_of(a, |x| x == 4)                  // 3
    let ns: Slice<N> = [N { v: 1 }, N { v: 7 }, N { v: 9 }]
    let ge = count_ge(ns, N { v: 7 })                 // 2
    var ids: i32 = 0
    for_each(ns, [ids] |n| { ids += n.v })                  // 17
    let nb = count_if(ns, |n| n.v > 3)                // 2
    var oid: i32 = 0
    let owners: Slice<Owner> = [Owner { id: 3 }, Owner { id: 4 }]
    visit_owners(owners, [oid] |o| { oid += o.id })         // 7
    for_each(owners, [oid] |o| { oid += o.id })             // generic over a Drop element: +7
    if oid != 14 {
        return 2
    }
    if total == 15 && big == 3 && at == 3 && ge == 2 && ids == 17 && nb == 2 {
        return 42
    }
    return 1
}
`

func TestGenericClosuresRunAndDropCorrectly(t *testing.T) {
	for _, san := range append([]string{""}, sanitizerModes()...) {
		name := san
		if name == "" {
			name = "plain"
		}
		t.Run(name, func(t *testing.T) {
			bin := sanitizedProgram(t, genericClosuresProgram, san)
			code, out := runSanitized(t, bin)
			if code != 42 {
				t.Fatalf("exit code = %d, want 42\n%s", code, out)
			}
			if san != "" && hasSanitizerReport(out) {
				t.Fatalf("sanitizer report:\n%s", out)
			}
		})
	}
}

const namedFnAndFieldCaptureProgram = `
struct R { id: i32 }
impl Drop for R {
    fn drop(inout self) {}
}
struct Pair { a: i32, b: i32 }

fn double(x: i32) -> i32 { return x * 2 }
fn bump(inout x: i32) { x += 5 }
fn eat(sink r: R) {}

fn apply(a: i32, f: fn(i32) -> i32) -> i32 { return f(a) }
fn twice(inout a: i32, f: fn(inout i32)) {
    f(inout a)
    f(inout a)
}
fn use_r(f: fn(sink R)) { f(R { id: 1 }) }
fn add_to(inout a: i32, f: fn(i32) -> i32) { a = f(a) }

fn main() -> i32 {
    var v: i32 = 1
    twice(inout v, bump)                 // 11
    use_r(eat)
    var p = Pair { a: 1, b: 10 }
    add_to(inout p.a, [p] |x| x + p.b)      // p.a = 11; the closure reads only p.b
    var q = Pair { a: 0, b: 0 }
    twice(inout q.a, [q] |x| { x += q.b + 1 }) // writes q.a through the argument, reads q.b: q.a = 2
    if apply(v, double) == 22 && p.a == 11 && q.a == 2 {
        return 42
    }
    return 1
}
`

func TestNamedFunctionsAndFieldCapturesRun(t *testing.T) {
	for _, san := range append([]string{""}, sanitizerModes()...) {
		name := san
		if name == "" {
			name = "plain"
		}
		t.Run(name, func(t *testing.T) {
			bin := sanitizedProgram(t, namedFnAndFieldCaptureProgram, san)
			code, out := runSanitized(t, bin)
			if code != 42 {
				t.Fatalf("exit code = %d, want 42\n%s", code, out)
			}
			if san != "" && hasSanitizerReport(out) {
				t.Fatalf("sanitizer report:\n%s", out)
			}
		})
	}
}

func TestNamedFunctionAndFieldCaptureRejections(t *testing.T) {
	cases := []struct{ name, src, wantErr string }{
		{"named function with the wrong signature", `fn f(x: i32) -> i32 { return x }
fn run(g: fn(i32)) {}
fn main() -> i32 { run(f)
    return 0 }`, `function "f" is fn(i32) -> i32, but fn(i32) -> unit is expected`},
		{"named function with the wrong mode", `fn f(inout x: i32) {}
fn run(g: fn(i32)) {}
fn main() -> i32 { run(f)
    return 0 }`, `function "f" is fn(inout i32) -> unit, but fn(i32) -> unit is expected`},
		{"closure uses the field the call passes inout", `struct P { a: i32, b: i32 }
fn add_to(inout a: i32, f: fn(i32) -> i32) { a = f(a) }
fn main() -> i32 {
    var p = P { a: 1, b: 2 }
    add_to(inout p.a, [p] |x| x + p.a)
    return 0
}`, `aliasing violation`},
		{"closure uses the whole struct while a field is passed inout", `struct P { a: i32, b: i32 }
fn read(p: P) -> i32 { return p.a }
fn add_to(inout a: i32, f: fn(i32) -> i32) { a = f(a) }
fn main() -> i32 {
    var p = P { a: 1, b: 2 }
    add_to(inout p.a, [p] |x| x + read(p))
    return 0
}`, `aliasing violation`},
		{"closure writes a field the call reads", `struct P { a: i32, b: i32 }
fn two(a: i32, f: inout fn()) {}
fn main() -> i32 {
    var p = P { a: 1, b: 2 }
    two(p.a, [p] || { p.a = 5 })
    return 0
}`, `aliasing violation`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, diagText, err := driver.CheckSource("neg.aster", []byte(tc.src))
			if err == nil {
				t.Fatalf("expected compile error containing %q, but it compiled", tc.wantErr)
			}
			if !strings.Contains(diagText, tc.wantErr) {
				t.Fatalf("expected error containing %q, got:\n%s", tc.wantErr, diagText)
			}
		})
	}
}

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

// A kept fn holds a T for every call, and returns to code that knows nothing of T.
fn shower<T: core.Display>(sink x: T) -> fn(i32) -> i32 {
    return [sink x] |n| {
        io.print(x)
        io.print(" ")
        io.println(n)
        return n + 1
    }
}

// A sink fn moves its T out, or drops it at the end.
fn pass<T>(sink x: T) -> T { return x }
fn consumer<T: core.Display>(sink x: T) -> sink fn() -> i32 {
    return [sink x] || {
        let y = pass(x)
        io.println(y)
        return 3
    }
}
fn holder<T>(sink x: T) -> sink fn() -> i32 {
    return [sink x] || 7
}

// Parts whose layout depends on T, between parts that do not.
fn mixed<T: core.Display>(sink a: Option<T>, n: i64, sink b: T, s: str) -> sink fn() -> i64 {
    return [sink a, sink n, sink b, sink s] || {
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
    let f: fn(T) -> i32 = |v| {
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
fn nested<T: core.Display>(sink x: T) -> sink fn() -> i32 {
    return [sink x] || {
        let y = x
        let inner: fn() -> i32 = [sink y] || {
            io.println(y)
            return 5
        }
        return inner() + inner()
    }
}

// Here Option<T>'s descriptor and its Display table are built on the stack of a call that is over when the closure runs.
fn deep<T: core.Display>(sink x: T) -> fn(i32) -> i32 {
    return shower(Option.Some(Option.Some(x)))
}
fn start<T: Sendable>(sink f: @sendable sink fn() -> Option<T>) {
    let h = thread.spawn(f)                       // detached, so the thread drops the result
}
fn clobber(n: i32) -> i32 {
    if n == 0 { return 0 }
    return clobber(n - 1) + n
}

struct Cell<T> { v: T }
impl<T: core.Display> Cell<T> {
    fn into_printer(sink self) -> sink fn() {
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
    var fs: vec.Vec<sink fn() -> i32> = vec.Vec.new()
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
    fn put(inout self, sink v: T, sink f: sink fn(T, i64) -> i64) -> i64 { return f(v, 2) }
    fn lazy(self, sink f: sink fn() -> Option<T>) -> bool { match f() { Option.Some(x) => return true
      Option.None => return false } }
    fn each(self, f: fn(T) -> T) -> T { let a = f(self.v)
      return f(a) }
}
struct R { s: str }
fn mk<T>(sink x: T, sink y: T) -> i64 {
    var r = Reg<T> { v: x }
    return r.put(y, |v, n| n + 5)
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
	for _, san := range append([]string{""}, sanitizerModes()...) {
		code, out := runSanitized(t, sanitizedProgram(t, genericMethodClosures, san))
		if code != 0 || out != want {
			t.Fatalf("sanitizer %q: exit %d, output %q, want %q", san, code, out, want)
		}
	}
}

// A lent closure nested inside a generic sink fn capturing an opaque T must read T from the moved local, not the freed env.
const lentInsideGenericSink = `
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
fn run_lent(f: fn() -> str) -> str { return f() }
fn make_sink<T: Label>(sink x: T) -> sink fn() -> str {
    return [sink x] || {
        return run_lent([x] || x.label())
    }
}
fn main() -> i32 {
    let f = make_sink(Boxed { name: "ok" })
    io.println(f())
    return 0
}
`

func TestLentClosureInsideGenericSinkFn(t *testing.T) {
	const want = "drop ok\nok\n"
	for _, san := range append([]string{""}, sanitizerModes()...) {
		code, out := runSanitized(t, sanitizedProgram(t, lentInsideGenericSink, san))
		if code != 0 || out != want {
			t.Fatalf("sanitizer %q: exit %d, output %q, want %q", san, code, out, want)
		}
	}
}

// The dev backend is tcc. It is not installed everywhere, so this runs only when it is on PATH.
func TestClosureProgramsBuildWithTCC(t *testing.T) {
	tcc, err := exec.LookPath("tcc")
	if err != nil {
		t.Skip("tcc not installed")
	}
	rt, _ := filepath.Abs("../runtime")
	std, _ := filepath.Abs("../std")
	for name, src := range map[string]string{
		"closures":         closuresProgram,
		"generic closures": genericClosuresProgram,
		"named and fields": namedFnAndFieldCaptureProgram,
	} {
		t.Run(name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "app")
			_ = os.MkdirAll(dir, 0755)
			_ = os.WriteFile(filepath.Join(dir, "main.aster"), []byte(src), 0644)
			bin := filepath.Join(t.TempDir(), "bin")
			if _, err := driver.BuildProject(filepath.Dir(dir), "app", driver.Options{
				RuntimeDir: rt, StdDir: std, CacheDir: filepath.Join(t.TempDir(), "cache"), Output: bin, CC: tcc,
			}); err != nil {
				t.Fatalf("tcc build failed:\n%v", err)
			}
			if code := runBin(t, bin); code != 42 {
				t.Fatalf("exit code = %d, want 42", code)
			}
		})
	}
}
