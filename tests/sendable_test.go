package tests

import (
	"path/filepath"
	"strings"
	"testing"

	"aster-lang/internal/driver"
)

// What may cross a thread is checked (D16, SPEC §6.3). Every program here that is rejected would otherwise let safe code
// race.

const sendableHead = `import "std/core"
import "std/io"
import "std/map"
import "std/sync"
import "std/thread"
import "std/vec"

// bump takes self, so it looks read-only, but it changes the number behind the Ptr.
struct Tally { cell: Ptr<i64> }
impl Tally {
    fn bump(self) { unsafe { self.cell.write(self.cell.read() + 1) } }
}
fn tally() -> Tally {
    unsafe {
        let p = Ptr<i64>.alloc(1)
        p.write(0)
        return Tally { cell: p }
    }
}
// Stands for task.join: both closures run at the same time.
fn both(f: @sendable fn(), g: @sendable fn()) { f()
    g() }
fn both_mut(f: @sendable inout fn(), g: @sendable inout fn()) { f()
    g() }
fn plain(n: i64) -> fn() -> i64 { return [sink n] || n }
`

func sendableMain(body string) string {
	return sendableHead + "fn main() -> i32 {\n" + body + "\n    return 0\n}\n"
}

func TestSendableRejections(t *testing.T) {
	t.Parallel()
	m := sendableMain
	const tallyWhy = `Tally is not Sendable: its part "cell" is a Ptr<i64>`
	const noSay = `whose type does not say @sendable`
	cases := []struct{ name, src, wantErr string }{
		// What threads share.
		{"a Ptr type in Shared", m(`let s = sync.Shared<Tally>.new(tally())`), `has no function "new" because ` + tallyWhy},
		{"in Mutex", m(`let s = sync.Mutex<Tally>.new(tally())`), tallyWhy},
		{"in a channel", m(`let s = sync.Receiver<Tally>.new(4)`), tallyWhy},
		{"a @copy type", sendableHead + `@copy struct Handle { p: Ptr<i64> }
fn main() -> i32 {
    unsafe { let s = sync.Shared<Handle>.new(Handle { p: Ptr<i64>.null() }) }
    return 0
}`, `Handle is not Sendable: its part "p" is a Ptr<i64>`},
		{"a closure in a struct", sendableHead + `struct Hook { f: fn() -> i64 }
fn main() -> i32 {
    let s = sync.Shared<Hook>.new(Hook { f: plain(1) })
    return 0
}`, `Hook is not Sendable: its part "f" is a callable ` + noSay},
		{"inside a Vec", m(`let s = sync.Shared<vec.Vec<Tally>>.new(vec.Vec<Tally>.new())`), `holds Tally, and Tally is not: its part "cell"`},
		{"inside an Option", m(`let s = sync.Shared<Option<Tally>>.new(Option.Some(tally()))`), `its part "Some.cell" is a Ptr<i64>`},
		{"inside a Map", m(`let s = sync.Shared<map.Map<i64, Tally>>.new(map.Map<i64, Tally>.new())`), `holds`},
		{"behind a type that holds itself", sendableHead + `struct Tree { kids: vec.Vec<Tree>, count: Tally }
fn f(sink t: Tree) { let s = sync.Shared<Tree>.new(t) }
fn main() -> i32 { return 0 }`, `Tree is not Sendable: its part "count.cell"`},
		{"recursive generic type with a late pointer field", sendableHead + `struct Node<T> { next: Option<sync.Shared<Node<T>>>, p: Ptr<T> }
fn main() -> i32 {
    let node = Node<i64> { next: Option.None, p: Ptr<i64>.null() }
    let s = sync.Shared<Node<i64>>.new(node)
    return 0
}`, `Node<i64> is not Sendable: its part "p" is a Ptr<i64>`},

		// What a closure takes to another thread.
		{"a captured Ptr type", m(`let x = tally()
    let t = thread.spawn([sink x] || { x.bump()
        return 0 })
    t.join()`), `this closure may run on another thread, so it cannot capture "x": ` + tallyWhy},
		{"a captured raw pointer", m(`let p = Ptr<i64>.null()
    let t = thread.spawn([p] || { unsafe { p.write(1) }
        return 0 })
    t.join()`), `it is a raw pointer`},
		{"a captured plain closure", m(`let f = plain(1)
    let t = thread.spawn([sink f] || f())
    t.join()`), noSay},
		{"a plain closure as the thread's function", m(`let f: sink fn() -> i64 = || 1
    let t = thread.spawn(f)`), `argument 1 to "spawn" has type sink fn() -> i64, expected @sendable sink fn() -> T`},
		{"the thread's result", m(`let t = thread.spawn(|| tally())`), `"spawn" may use its T on another thread: ` + tallyWhy},
		{"two closures that only read", m(`let x = tally()
    both([x] || x.bump(), [x] || x.bump())`), `cannot capture "x": ` + tallyWhy},
		{"a slice of Ptr types", m(`let v = vec.Vec<Tally>.new()
    both([v] || { for x in v.as_slice() { x.bump() } }, || {})`), `cannot capture "v"`},
		{"a field that is not Sendable", sendableHead + `struct Pair { n: i64, t: Tally }
fn main() -> i32 {
    let p = Pair { n: 1, t: tally() }
    both([p] || p.t.bump(), [p] || io.println(p.n))
    return 0
}`, `cannot capture "p.t": ` + tallyWhy},
		{"the other fields of what the closure takes", sendableHead + `struct Pair { n: i64, t: Tally }
fn main() -> i32 {
    let p = Pair { n: 1, t: tally() }
    let t = thread.spawn([sink p] || p.n)
    return 0
}`, `cannot capture "p": Pair is not Sendable: its part "t.cell" is a Ptr<i64>`},
		{"a borrowed variable that the closure does not use", m(`let x = tally()
    both([x] || {}, || {})`), `cannot capture "x": ` + tallyWhy},
		{"a capture of a closure inside the closure", m(`let x = tally()
    both([x] || core.split_at(inout [1, 2], 1, [x] |a, b| x.bump()), || {})`), `cannot capture "x": ` + tallyWhy},
		{"a callable that was lent", sendableHead + `fn run(f: fn()) { both([f] || f(), [f] || f()) }
fn main() -> i32 { return 0 }`, `cannot capture "f": fn() -> unit is not Sendable: it is a callable ` + noSay},

		{"a captured value that the closure does not use", m(`let x = tally()
    let t = thread.spawn([sink x] || 1)
    t.join()`), `cannot capture "x": ` + tallyWhy},
		// An inout fn may change what it captured, so only one thread at a time may run it.
		{"an inout fn used in two closures", sendableHead + `fn par(f: @sendable inout fn()) { both_mut([f] || f(), [f] || f()) }
fn main() -> i32 { return 0 }`, `two closure arguments capture "f" as inout and inout`},
		{"an inout fn passed twice", sendableHead + `fn par(f: @sendable inout fn()) { both_mut(inout f, inout f) }
fn main() -> i32 { return 0 }`, `cannot pass "f" as inout while it is already passed as inout`},
		{"passed and used", sendableHead + `fn par(f: @sendable inout fn()) { both_mut(inout f, [f] || f()) }
fn main() -> i32 { return 0 }`, `this closure captures "f" as inout while it is already passed as inout`},
		{"lent to a thread and kept here", sendableHead + `fn mix(f: @sendable inout fn(), g: inout fn()) {}
fn par(f: @sendable inout fn()) { mix(inout f, inout f) }
fn main() -> i32 { return 0 }`, `cannot pass "f" as inout while it is already passed as inout`},
		{"used two closures deep", sendableHead + `fn par(f: @sendable inout fn()) { both_mut([f] || both_mut([f] || f(), || {}), [f] || f()) }
fn main() -> i32 { return 0 }`, `two closure arguments capture "f" as inout and inout`},

		// Generic code.
		{"a type parameter with no bound", sendableHead + `fn share<T>(sink v: T) -> sync.Shared<T> { return sync.Shared<T>.new(v) }
fn main() -> i32 { return 0 }`, `T is not Sendable: it is the type parameter T, which has no Sendable bound`},
		{"a bound that is not met", sendableHead + `fn keep<T: Sendable>(sink v: T) {}
fn main() -> i32 {
    keep(tally())
    return 0
}`, `"keep" may use its T on another thread: ` + tallyWhy},
		{"a trait impl with an unmet Sendable bound", `trait Work { fn work(self) -> i64 }
struct Box<T> { value: T }
impl<T: Sendable> Work for Box<T> { fn work(self) -> i64 { return 1 } }
fn run<T: Work>(v: T) -> i64 { return v.work() }
fn main() -> i32 {
    let b = Box<Ptr<i64>> { value: Ptr<i64>.null() }
    let n = run(b)
    return 0
}`, `type Box<Ptr<i64>> does not implement trait "Work" required by "run"`},

		// An @sendable closure can stand in for a plain one, but not where a plain one could be put in its place.
		{"a plain closure put in an @sendable variable through inout", sendableHead + `fn set(inout f: fn() -> i64) { f = plain(2) }
fn main() -> i32 {
    var f: @sendable fn() -> i64 = || 1
    set(inout f)
    return 0
}`, `expected fn() -> i64`},
		{"the same through a generic function", m(`var f: @sendable fn() -> i64 = || 1
    var g = plain(2)
    core.swap(inout g, inout f)`), `argument 2 to "swap"`},
		{"a Vec of one for a Vec of the other", sendableHead + `fn add(inout v: vec.Vec<fn() -> i64>) { v.push(plain(1)) }
fn main() -> i32 {
    var v = vec.Vec<@sendable fn() -> i64>.new()
    add(inout v)
    return 0
}`, `argument 1 to "add"`},
		{"a plain closure where an @sendable one is returned", `fn f(sink g: fn() -> i32) -> @sendable fn() -> i32 { return g }
fn main() -> i32 { return 0 }`, `@sendable fn() -> i32`},

		// Own.
		{"a self method that writes through Own", sendableHead + `struct Count { n: core.Own<i64> }
impl Count { fn bump(self) { unsafe { self.n[0] += 1 } } }
fn main() -> i32 { return 0 }`, `cannot assign to immutable variable "self"`},
		{"a self method that calls Own.write", sendableHead + `struct Count { n: core.Own<i64> }
impl Count { fn bump(self) { unsafe { self.n.write(0, 1) } } }
fn main() -> i32 { return 0 }`, `self`},
		{"Own's elements outside unsafe", sendableHead + `fn f(o: core.Own<i64>) -> i64 { return o[0] }
fn main() -> i32 { return 0 }`, `requires an ` + "`unsafe { }`"},
		{"Own of a Ptr type", m(`let s = sync.Shared<core.Own<Tally>>.new(core.Own<Tally>.empty())`), `holds Tally`},

		// Types that stay on their thread.
		{"a Bound type", sendableHead + `struct Window { id: i64, home: thread.Bound }
fn main() -> i32 {
    let w = Window { id: 1, home: thread.Bound.new() }
    let t = thread.spawn([sink w] || w.id)
    t.join()
    return 0
}`, `cannot capture "w": Window is not Sendable: its part "home" is std/thread.Bound`},

		// Closures that C gets.
		{"an extern with a plain closure", `extern "C" fn run(f: fn())
fn main() -> i32 { return 0 }`, `extern "C" parameter "f": C may use it on another thread, so fn() -> unit must be @sendable`},
		{"an extern with a pointer to one", `extern "C" fn run(f: Ptr<fn()>)
fn main() -> i32 { return 0 }`, `must be @sendable`},
		{"an extern with one inside a struct", `struct Job { f: fn() }
extern "C" fn run(j: Ptr<Job>)
fn main() -> i32 { return 0 }`, `must be @sendable`},
		{"as_raw on a closure", `unsafe fn f(p: Ptr<sink fn() -> i32>) -> Ptr<unit> { return p.as_raw() }
fn main() -> i32 { return 0 }`, `Ptr<sink fn() -> i32>.as_raw(): C may use it on another thread`},
		{"as_raw on what may be a closure", `unsafe fn f<T>(p: Ptr<T>) -> Ptr<unit> { return p.as_raw() }
fn main() -> i32 { return 0 }`, `T needs a Sendable bound`},
		{"@same_thread without a reason", `@same_thread
extern "C" fn run(f: fn())
fn main() -> i32 { return 0 }`, `@same_thread needs a reason`},

		// Vouching.
		{"impl without unsafe", sendableHead + `impl Sendable for Tally {}
fn main() -> i32 { return 0 }`, "write `unsafe impl`"},
		{"no reason", sendableHead + `unsafe impl Sendable for Tally {}
fn main() -> i32 { return 0 }`, `needs a reason`},
		{"an empty reason", sendableHead + `@because("  ")
unsafe impl Sendable for Tally {}
fn main() -> i32 { return 0 }`, `needs a reason`},
		{"a vouch that is not needed", `struct Point { x: i32 }
@because("it is only a number")
unsafe impl Sendable for Point {}
fn main() -> i32 { return 0 }`, `Point is Sendable without this`},
		{"the same for a generic type", `struct Box<T> { v: T }
@because("it only holds a T")
unsafe impl<T: Sendable> Sendable for Box<T> {}
fn main() -> i32 { return 0 }`, `is Sendable without this`},
		{"two vouches", sendableHead + `@because("a")
unsafe impl Sendable for Tally {}
@because("b")
unsafe impl Sendable for Tally {}
fn main() -> i32 { return 0 }`, `duplicate impl of Sendable for Tally`},
		{"a vouch for another package's type", sendableHead + `@because("trust me")
unsafe impl Sendable for thread.Bound {}
fn main() -> i32 { return 0 }`, `coherence violation`},
		{"a vouch for a pointer", `@because("trust me")
unsafe impl Sendable for Ptr<unit> {}
fn main() -> i32 { return 0 }`, `impl target type "Ptr" not found`},
		{"a vouch for a built-in type", `@because("trust me")
unsafe impl Sendable for i32 {}
fn main() -> i32 { return 0 }`, `only for its own structs and enums`},
		{"a vouch with another bound", sendableHead + `struct Cell<T> { p: Ptr<T> }
@because("x")
unsafe impl<T: Eq> Sendable for Cell<T> {}
fn main() -> i32 { return 0 }`, `can only ask for Sendable type arguments`},
		{"unsafe impl of another trait", `struct P { x: i32 }
unsafe impl Drop for P { fn drop(inout self) {} }
fn main() -> i32 { return 0 }`, "only `unsafe impl Sendable`"},
		{"@because on something else", `@because("x")
fn f() {}
fn main() -> i32 { return 0 }`, `@because`},
		{"a trait of that name", `trait Sendable {}
fn main() -> i32 { return 0 }`, `duplicate trait "Sendable"`},
		{"@sendable on another type", `fn f(x: @sendable i32) {}
fn main() -> i32 { return 0 }`, `@sendable only applies to`},
		{"an unknown attribute on a struct", `@fast struct S { x: i32 }
fn main() -> i32 { return 0 }`, `unsupported attribute @fast on "S"`},
		{"an unknown attribute on a generic enum", `@derive(Eq) enum E<T> { A(T) }
fn main() -> i32 { return 0 }`, `unsupported attribute @derive on "E"`},
		{"an attribute on a trait", `@copy trait T { fn f(self) }
fn main() -> i32 { return 0 }`, `unsupported attribute @copy on "T"`},
		{"an unknown attribute on a type", `fn f(x: @fast fn()) {}
fn main() -> i32 { return 0 }`, `unknown attribute @fast on a type`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := writeProject(t, map[string]string{"neg.aster": tc.src})
			err := driver.CheckFile(filepath.Join(root, "neg.aster"), packageOptions(t))
			if err == nil {
				t.Fatalf("expected compile error containing %q, but it compiled", tc.wantErr)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("expected error containing %q, got:\n%s", tc.wantErr, err)
			}
		})
	}
}

// What stays possible: sharing through std/sync, conversions from @sendable closures, types that hold themselves, and
// types and callbacks that stay on one thread.
const sendableProgram = `import "std/core"
import "std/io"
import "std/sync"
import "std/thread"
import "std/vec"

// Looking something up changes the cache, under its lock: Sendable with no vouch.
struct Cache { history: sync.Mutex<vec.Vec<i64>> }
impl Cache {
    fn get(self, key: i64) -> i64 {
        self.history.lock([key] |h| h.push(key))
        return key * 2
    }
}

struct Tree { n: i64, kids: vec.Vec<Tree> }
fn sum(t: Tree) -> i64 {
    var s = t.n
    for k in t.kids { s += sum(k) }
    return s
}

struct Window { id: i64, title: vec.Vec<str>, home: thread.Bound }
impl Window { fn redraw(self) { io.println(self.title[0]) } }
struct Button { on_click: fn() }
impl Button { fn click(self) { self.on_click() } }

struct Pair { n: i64, raw: Ptr<i64> }
fn both(f: @sendable fn(), g: @sendable fn()) { f()
    g() }
fn both_mut(f: @sendable inout fn(), g: @sendable inout fn()) { f()
    g() }
fn relay(f: @sendable inout fn()) { both_mut(inout f, || {}) // one thread at a time
    both_mut([f] || { both_mut(inout f, || {})
        f() }, || {}) }
fn many(f: @sendable fn()) { both(f, f)                 // a fn only reads what it captured
    both([f] || f(), [f] || f())
    both_mut([f] || f(), f) }
fn twice(f: fn() -> i64) -> i64 { return f() + f() }
fn make(n: i64) -> @sendable fn() -> i64 { return [sink n] || n }
fn forget(n: i64) -> fn() -> i64 { return make(n) }
struct Holder { f: fn() -> i64 }
fn first<T>(sink f: fn() -> T) -> T { return f() }
fn share<T: Sendable>(sink v: T) -> sync.Shared<T> { return sync.Shared<T>.new(sink v) }
fn again<T>(s: sync.Shared<T>) -> sync.Shared<T> { return s.clone() }

// Counts with no Ptr and no vouch, through an exclusive pointer.
struct Count { cell: core.Own<i64> }
impl Count {
    fn new() -> Count {
        var c = Count { cell: core.Own<i64>.empty() }
        unsafe {
            c.cell.resize(1)
            c.cell.write(0, 0)
        }
        return c
    }
    fn bump(inout self) { unsafe { self.cell[0] += 1 } }
    fn get(self) -> i64 { unsafe { return self.cell[0] } }
}

fn main() -> i32 {
    let cache = share(Cache { history: sync.Mutex<vec.Vec<i64>>.new(vec.Vec<i64>.new()) })
    let a = cache.clone()
    let b = again(cache)
    let t1 = thread.spawn([sink a] || { for i in 0..5000 { a.read(|c| c.get(1)) }
        return 0 })
    let t2 = thread.spawn([sink b] || { for i in 0..5000 { b.read(|c| c.get(2)) }
        return 0 })
    t1.join()
    t2.join()
    io.println(cache.read(|c| c.history.lock(|h| h.len())))

    var kids = vec.Vec<Tree>.new()
    kids.push(Tree { n: 2, kids: vec.Vec<Tree>.new() })
    let tree = share(Tree { n: 1, kids: kids })
    let th = thread.spawn([sink tree] || tree.read(|t| sum(t)))
    io.println(th.join())

    var title = vec.Vec<str>.new()
    title.push("hello")
    let w = Window { id: 7, title: title, home: thread.Bound.new() }
    let button = Button { on_click: [sink w] || w.redraw() }
    let rx = sync.Receiver<str>.new(4)
    let tx = rx.sender()
    let worker = thread.spawn([sink tx] || { tx.send("click")
        return 0 })
    rx.each([button] |msg| button.click())
    worker.join()

    let p = Pair { n: 5, raw: Ptr<i64>.null() }
    both([p] || io.println(p.n), || {})                   // uses only p.n

    var runs: i64 = 0
    relay([runs] || { runs += 1 })
    let seen = sync.Atomic.new(0)
    let mark = seen.clone()
    many([sink mark] || { mark.add(1) })
    io.println(runs + seen.load() * 10)

    let f = make(3)
    let h = Holder { f: make(4) }
    var g: fn() -> i64 = make(5)
    g = make(6)
    h.f()
    io.println(twice(f) + g() + forget(7)() + first(make(8)))

    let count = sync.Mutex<Count>.new(Count.new())
    let other = count.clone()
    let t3 = thread.spawn([sink other] || { for i in 0..5000 { other.lock(|c| c.bump()) }
        return 0 })
    for i in 0..5000 { count.lock(|c| c.bump()) }
    t3.join()
    io.println(count.lock(|c| c.get()))
    return 0
}
`

const sendableProgramOut = "10000\n3\nhello\n5\n63\n27\n10000\n"

func TestSendableProgram(t *testing.T) {
	t.Parallel()
	if code, out := buildAndRun(t, sendableProgram); code != 0 || out != sendableProgramOut {
		t.Fatalf("exit %d, got %q, want %q", code, out, sendableProgramOut)
	}
	for _, san := range requireSanitizers(t) {
		if code, out := runSanitized(t, sanitizedProgram(t, sendableProgram, san)); code != 0 || hasSanitizerReport(out) {
			t.Errorf("%s: exit %d\n%s", san, code, out)
		}
	}
}

// Whether a type is Sendable is part of its package's interface, and so is what a generic type's vouch asks for.
func TestSendableAcrossPackages(t *testing.T) {
	t.Parallel()
	files := map[string]string{
		"lib/lib.aster": `import "std/core"
struct Hidden { p: Ptr<i64> }
pub struct Raw { h: Hidden }
pub fn raw() -> Raw { unsafe { return Raw { h: Hidden { p: Ptr<i64>.null() } } } }
pub struct Job { f: fn() -> i64 }
pub fn job() -> Job { return Job { f: || 1 } }
pub struct Cell<T> { p: Ptr<T> }
@because("only inout self methods write through p")
unsafe impl<T: Sendable> Sendable for Cell<T> {}
pub fn cell<T>(like: T) -> Cell<T> { return Cell<T> { p: Ptr<T>.null() } }
pub struct Plain { pub n: i64, o: core.Own<i64> }
pub fn plain() -> Plain { return Plain { n: 4, o: core.Own<i64>.empty() } }
pub fn run(f: @sendable fn() -> i64) -> i64 { return f() }
pub fn make() -> @sendable fn() -> i64 { return || 5 }
pub fn keep<T: Eq + Sendable>(sink v: T) -> i64 { return 6 }
`,
		"app/main.aster": "",
	}
	head := "import \"lib\"\nimport \"std/io\"\nimport \"std/sync\"\nimport \"std/thread\"\nfn use(r: lib.Raw) {}\nfn main() -> i32 {\n"
	for _, tc := range []struct{ name, body, wantErr string }{
		{"a private part", `let s = sync.Shared<lib.Raw>.new(lib.raw())`, `lib.Raw is not Sendable: its part "h.p" is a Ptr<i64>`},
		{"a closure", `let s = sync.Shared<lib.Job>.new(lib.job())`, `lib.Job is not Sendable: its part "f"`},
		{"a vouch that asks for its argument", `let s = sync.Shared<lib.Cell<lib.Raw>>.new(lib.cell(lib.raw()))`, `holds lib.Raw, and lib.Raw is not`},
		{"an @sendable parameter", `let r = lib.raw()
    lib.run([r] || { let x = lib.run(|| 1)
        let q = sync.Atomic.new(0)
        use(r)
        return 1 })`, `cannot capture "r"`},
		{"a bound", `lib.keep(1)
    lib.keep(lib.raw())`, `lib.Raw`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files["app/main.aster"] = head + "    " + tc.body + "\n    return 0\n}\n"
			err := driver.CheckProject(writeProject(t, files), "app", packageOptions(t))
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("expected error containing %q, got: %v", tc.wantErr, err)
			}
		})
	}
	files["app/main.aster"] = head + `    let c = sync.Shared<lib.Cell<i32>>.new(lib.cell(1))
    let p = sync.Shared<lib.Plain>.new(lib.plain())
    let t = thread.spawn([sink p] || p.read(|x| x.n))
    io.println(t.join() + lib.run(lib.make()) + lib.keep(1))
    let f = lib.make()
    let t2 = thread.spawn([sink f] || f())
    io.println(t2.join())
    return 0
}
`
	if code, out := buildAndRunProject(t, writeProject(t, files), "app"); code != 0 || out != "15\n5\n" {
		t.Fatalf("exit %d, got %q", code, out)
	}
}

// C may keep a closure on the calling thread, as qsort does. The function that hands it over says so.
func TestSameThreadClosureForC(t *testing.T) {
	t.Parallel()
	files := map[string]string{
		"app/main.aster": `import "std/io"
@same_thread("apply_twice calls f before it returns, and starts no thread")
extern "C" fn apply_twice(f: inout fn())

extern "C" fn keep_handler(f: Ptr<unit>)

fn noop() {}

@same_thread("the event loop calls handlers on the thread that runs it")
fn on_event(sink f: fn()) {
    unsafe {
        let p = Ptr<fn()>.alloc(1)
        p.write(sink f)
        keep_handler(p.as_raw())
        p.drop_in_place()
        p.free()
    }
}
fn main() -> i32 {
    var n = 0
    unsafe { apply_twice([n] || { n += 1 }); apply_twice(noop) }
    on_event(|| {})
    io.println(n)
    return 0
}
`,
		"app/c.h": `#include "runtime.h"
void apply_twice(AsterClosure f);
void keep_handler(void* f);
`,
		"app/c.c": `#include "c.h"
void apply_twice(AsterClosure f) {
    void (*run)(void*, void*) = (void (*)(void*, void*))f.fn;
    AsterUnit result = 1;
    run(f.env, NULL);
    run(f.env, &result);
    if (result != 0) abort();
}
void keep_handler(void* f) { (void)f; }
`,
	}
	if code, out := buildAndRunProject(t, writeProject(t, files), "app"); code != 0 || out != "2\n" {
		t.Fatalf("exit %d, got %q", code, out)
	}
}
