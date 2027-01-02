package tests

import (
	"strings"
	"testing"
)

const linearErrorsPrelude = `
@linear
struct Tx { id: i32 }

impl Tx {
    fn commit(sink self) { let Tx { id: _ } = sink self }
    fn rollback(sink self) { let Tx { id: _ } = sink self }
    fn ping(self) -> bool { return self.id > 0 }
}

fn begin() -> Tx { return Tx { id: 1 } }
fn open() -> Result<Tx, str> { return Result.Ok(begin()) }
fn number() -> Result<i32, str> { return Result.Ok(1) }
fn find() -> Option<Tx> { return Option.None }
fn send(sink t: Tx) -> Option<Tx> { return Option.Some(t) }
fn use_up(sink t: Tx) { t.commit() }
fn look(t: Tx) {}
fn cond() -> bool { return true }

@linear
enum Job {
    Run(i32),
    Tell(Tx),
    Stop,
}
fn next() -> Job { return Job.Stop }

fn forget<T>(sink x: T) {}
fn keep<@linear T>(sink x: T) -> T { return x }
fn call(sink f: @linear sink fn()) { f() }
`

func TestLinearAccepted(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, src string }{
		{"a method that takes it", `fn f() { let t = begin()
    t.commit() }`},
		{"at once", `fn f() { begin().commit() }`},
		{"returned", `fn f() -> Tx { let t = begin()
    return t }`},
		{"passed on", `fn f() { let t = begin()
    use_up(sink t) }`},
		{"used before", `fn f() { let t = begin()
    look(t)
    if t.ping() { t.commit() } else { t.rollback() } }`},
		{"used up where it leaves", `fn f() { let t = begin()
    if cond() { t.rollback()
        return }
    t.commit() }`},
		{"a panic owes nothing", `fn f() { let t = begin()
    if cond() { panic("no") }
    t.commit() }`},
		{"in a loop", `fn f() { for i in 0..3 { let t = begin()
    if cond() { t.commit()
        continue }
    if cond() { t.commit()
        break }
    t.rollback() } }`},
		{"? before it is there", `fn f() -> Result<i32, str> { let n = number()?
    let t = open()?
    t.commit()
    return Result.Ok(n) }`},
		{"? on a variable", `fn f() -> Result<i32, str> { let r = open()
    let t = r?
    t.commit()
    return Result.Ok(1) }`},
		{"? always runs in a while condition", `fn f(sink r: Result<bool, Tx>, again: bool) -> Result<bool, Tx> {
    while r? {
        if again { continue }
        break
    }
    return Result.Ok(true) }`},
		{"? before the only break", `fn f(sink r: Result<bool, Tx>) -> Result<bool, Tx> {
    while true {
        let b = r?
        if b { break }
    }
    return Result.Ok(true) }`},
		{"a generic @copy type is move-only for a linear argument", `@copy struct Tag<@linear T> { id: i32 }
fn f(sink tag: Tag<Tx>) { let Tag { id: _ } = sink tag }
fn g(tag: Tag<i32>) -> Tag<i32> { return tag }`},
		{"None needs nothing", `fn f() { let o = send(begin())
    match sink o {
        Option.Some(t) => t.commit()
        Option.None => {}
    } }`},
		{"_ for what is left", `fn f() { match send(begin()) {
        Option.Some(t) => t.commit()
        _ => {}
    } }`},
		{"let else", `fn f() { let Option.Some(t) = find() else { return }
    t.commit() }`},
		{"assigned after it was used up", `fn f() { var t = begin()
    t.commit()
    t = begin()
    t.rollback() }`},
		{"held by another", `@linear struct Both { a: Tx, b: Tx }
fn f(sink b: Both) { let Both { a, b: other } = sink b
    a.commit()
    other.rollback() }`},
		{"in an array", `fn f() { let a: [Tx; 2] = [begin(), begin()]
    let [x, y] = sink a
    x.commit()
    y.commit() }`},
		{"no elements", `fn f() { let a: [Tx; 0] = [] }`},
		{"a linear enum", `fn f() { match next() {
        Job.Run(_) => {}
        Job.Tell(t) => t.commit()
        Job.Stop => {}
    } }`},
		{"let else with a linear enum", `fn f() { let Job.Tell(t) = next() else { panic("no") }
    t.commit() }`},
		{"generic", `fn f() { let t = keep(begin())
    t.commit()
    forget(1) }`},
		{"a closure that takes it", `fn f() { let t = begin()
    call([sink t] || t.commit()) }`},
		{"a closure that need not be called", `fn f() { call(|| {}) }`},
		{"a closure that borrows it", `fn g(c: fn() -> bool) {}
fn f() { let t = begin()
    g([t] || t.ping())
    t.commit() }`},
		{"swapped", `fn exchange<@linear T>(inout a: T, inout b: T) {}
fn f() { var a = begin()
    var b = begin()
    exchange(inout a, inout b)
    a.commit()
    b.commit() }`},
		{"a borrowed parameter", `fn f(t: Tx, inout u: Tx) { look(t)
    look(u) }`},
		{"taken apart, not linear", `struct P { x: i32, s: str }
fn f(sink p: P) -> i32 { let P { x, s: _ } = sink p
    return x }`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			mustPass(t, linearErrorsPrelude+tc.src)
		})
	}
}

// Each source has as many errors as are listed, so that none is reported twice.
func TestLinearRejected(t *testing.T) {
	t.Parallel()
	const how = "Tx is @linear; call commit() or rollback(), or pass it on"
	for _, tc := range []struct {
		name, src string
		want      []string
	}{
		{"forgotten", `fn f() { let t = begin() 
    look(t) }`, []string{`"t" is not used up at the end of its scope: ` + how}},
		{"a parameter", `fn f(sink t: Tx) { look(t) }`, []string{`"t" is not used up at the end of the function: ` + how}},
		{"in an inner block", `fn f() { if cond() { let t = begin()
    look(t) } }`, []string{`"t" is not used up at the end of its scope`}},
		{"never named", `fn f() { begin() }`, []string{`this Tx would be dropped at the end of the statement: ` + how}},
		{"only looked at", `fn f() -> bool { return begin().ping() }`, []string{`this Tx would be dropped at the end of the statement`}},
		{"an argument that is borrowed", `fn f() { look(begin()) }`, []string{`this Tx would be dropped at the end of the statement`}},
		{"to _", `fn f() { _ = begin() }`, []string{"`_ =` would drop the Tx: " + how}},
		{"what comes back", `fn f() { send(begin()) }`, []string{"this Option<Tx> would be dropped at the end of the statement: Option<Tx> can hold Tx, and Tx is @linear; use `match sink`, or pass it on"}},
		{"an early return", `fn f() { let t = begin()
    if cond() { return }
    t.commit() }`, []string{`"t" is not used up when this returns: Tx is @linear; before that, call commit() or rollback(), or pass it on`}},
		{"break", `fn f() { while cond() { let t = begin()
    if cond() { break }
    t.commit() } }`, []string{`"t" is not used up when this leaves the loop`}},
		{"continue", `fn f() { while cond() { let t = begin()
    if cond() { continue }
    t.commit() } }`, []string{`"t" is not used up when this goes on with the next round`}},
		{"?", `fn f() -> Result<i32, str> { let t = begin()
    let n = number()?
    t.commit()
    return Result.Ok(n) }`, []string{"\"t\" is not used up if this `?` returns"}},
		{"? within a call", `fn two(sink t: Tx, n: i32) { t.commit() }
fn f() -> Result<i32, str> { two(begin(), number()?)
    return Result.Ok(1) }`, []string{"this Tx is not used up if the `?` after it returns"}},
		{"on one path", `fn f() { let t = begin()
    if cond() { t.commit() } }`, []string{`"t"`}},
		{"in one arm", `fn f(o: Option<i32>) { let t = begin()
    match o {
        Option.Some(_) => t.commit()
        Option.None => {}
    } }`, []string{`"t"`}},
		{"an arm that binds nothing", `fn f() { match find() {
        Option.Some(_) => {}
        Option.None => {}
    } }`, []string{"what this arm matches would be dropped: Option<Tx> can hold Tx"}},
		{"_ for everything", `fn f() { match find() {
        _ => {}
    } }`, []string{"what this arm matches would be dropped"}},
		{"what an arm binds", `fn f() { match find() {
        Option.Some(t) => look(t)
        Option.None => {}
    } }`, []string{`"t" is not used up at the end of its scope`}},
		{"let else", `fn f() { let Option.None = find() else { return } }`, []string{"what this arm matches would be dropped"}},
		{"_ in a match on a linear enum", `fn f() { match next() {
        Job.Tell(t) => t.commit()
        _ => {}
    } }`, []string{"`_` would drop the Job without saying what it is"}},
		{"a payload of a linear enum", `fn f() { match next() {
        Job.Run(_) => {}
        Job.Tell(_) => {}
        Job.Stop => {}
    } }`, []string{"what this arm matches would be dropped"}},
		{"assigned over", `fn f() { var t = begin()
    t = begin()
    t.commit() }`, []string{"this assignment would drop the Tx that is here"}},
		{"a field assigned over", `@linear struct H { t: Tx }
fn f(inout h: H) { h.t = begin() }`, []string{"this assignment would drop the Tx that is here"}},
		{"an element assigned over", `fn f(inout s: Slice<Tx>) { s[0] = begin() }`, []string{"this assignment would drop the Tx that is here"}},
		{"through inout", `fn f(inout t: Tx) { t = begin() }`, []string{"this assignment would drop the Tx that is here"}},
		{"elements of a slice literal", `fn g(s: Slice<Tx>) {}
fn f() { g([begin(), begin()]) }`, []string{"this Slice<Tx> would be dropped at the end of the statement"}},
		{"an array", `fn f() { let a: [Tx; 2] = [begin(), begin()] 
    look(a[0]) }`, []string{"\"a\" is not used up at the end of its scope: [Tx; 2] can hold Tx, and Tx is @linear; take it apart with `let [...] = sink`, or pass it on"}},
		{"part of an array", `fn f() { let a: [Tx; 2] = [begin(), begin()]
    let [x, _] = sink a
    x.commit() }`, []string{"this would drop the Tx"}},
		{"in a generic function", `fn f<@linear T>(sink x: T) {}`, []string{`"x" is not used up at the end of the function: T can be @linear; pass it on`}},
		{"with a trait", `trait Closer { fn close(sink self) }
fn f<@linear T: Closer>(sink x: T) {}`, []string{`T can be @linear; call close(), or pass it on`}},
		{"for a plain parameter", `fn f() { forget(begin()) }`, []string{`Tx is @linear, but "forget" may drop its T; call commit() or rollback(), or pass it on`}},
		{"in a plain generic type", `struct Box<T> { v: T }
fn f(b: Box<Tx>) {}`, []string{"Tx is @linear, but generic struct \"Box\" may drop its T: only a parameter written `@linear T` takes such a type"}},
		{"a borrowed linear instance cannot be copied", `@copy struct Tag<@linear T> { id: i32 }
fn f(tag: Tag<Tx>) -> Tag<Tx> { return tag }`, []string{`cannot move out of borrowed parameter "tag"`}},
		{"a short-circuited && can skip ?", `fn f(sink r: Result<bool, Tx>, flag: bool) -> Result<bool, Tx> {
    return Result.Ok(flag && r?) }`, []string{`"r" is not used up when this returns`}},
		{"a short-circuited || can skip ?", `fn f(sink r: Result<bool, Tx>, flag: bool) -> Result<bool, Tx> {
    return Result.Ok(flag || r?) }`, []string{`"r" is not used up when this returns`}},
		{"a break can skip ?", `fn f(sink r: Result<bool, Tx>, stop: bool) -> Result<bool, Tx> {
    while true {
        if stop { break }
        let b = r?
        if b { break }
    }
    return Result.Ok(true) }`, []string{`"r" is not used up when this returns`}},
		{"a method that drops", `fn f() { let t = find().unwrap_or(begin())
    t.commit() }`, []string{"Tx is @linear, and it may drop its T"}},
		{"a holder that is not linear", `struct H { n: i32, t: Tx }`, []string{`type "H" must be @linear too, because of its field "t": Tx is @linear, and what H holds is dropped with it`}},
		{"an enum that is not linear", `enum H { A(Tx), B }`, []string{`type "H" must be @linear too, because of its variant "A"`}},
		{"a generic holder that is not linear", `struct H<T> { v: T, t: Tx }`, []string{`type "H" must be @linear too`}},
		{"a local holder", `fn f() { struct H { t: Tx }
    let n = 1
    _ = n }`, []string{`type "H" must be @linear too`}},
		{"@copy", `@linear @copy struct A { n: i32 }`, []string{`type "A" cannot be both @copy and @linear`}},
		{"Drop", `@linear struct A { n: i32 }
impl Drop for A { fn drop(inout self) {} }`, []string{`type "A" cannot be @linear because it implements Drop`}},
		{"arguments", `@linear(x) struct A { n: i32 }`, []string{"@linear takes no arguments"}},
		{"a closure that may never be called", `fn g(sink c: sink fn()) {}
fn f() { let t = begin()
    g([sink t] || t.commit()) }`, []string{"a closure of type sink fn() -> unit may never be called, and would then drop \"t\""}},
		{"a closure that does not use it up", `fn f() { let t = begin()
    call([sink t] || look(t)) }`, []string{`"t" is not used up`}},
		{"a callable that is not called", `fn f(sink c: @linear sink fn()) {}`, []string{`"c" is not used up at the end of the function: @linear sink fn() -> unit is @linear; call it or pass it on`}},
		{"a linear callable for a plain one", `fn g(sink c: sink fn()) {}
fn f(sink c: @linear sink fn()) { g(sink c) }`, []string{"has type @linear sink fn() -> unit, expected sink fn() -> unit"}},
		{"only sink fn", `fn f(c: @linear fn()) {}`, []string{"only a sink fn can be @linear"}},
		{"only callable types", `fn f(c: @linear i32) {}`, []string{"@linear only applies to sink fn types here"}},
		{"another attribute of a parameter", `fn f<@copy T>(x: T) {}`, []string{"unknown attribute @copy on a type parameter"}},
		{"a field left out", `struct P { x: i32, y: i32 }
fn f(p: P) { let P { x } = make()
    _ = x }
fn make() -> P { return P { x: 1, y: 2 } }`, []string{`this does not say what becomes of "y" of P`}},
		{"no such field", `struct P { x: i32 }
fn f(sink p: P) { let P { x: _, z: _ } = sink p }`, []string{`struct P has no field "z"`}},
		{"a field twice", `struct P { x: i32 }
fn f(sink p: P) { let P { x: _, x: _ } = sink p }`, []string{`field "x" is named twice`}},
		{"another struct", `struct P { x: i32 }
fn f(sink p: P) { let R { x: _ } = sink p }`, []string{`"R" does not name the struct that this takes apart, which is P`}},
		{"without sink", `struct P { x: str }
fn f(sink p: P) { let P { x: _ } = p }`, []string{"this takes \"p\", which cannot be used after it: write `= sink p`"}},
		{"sink of a value", `fn f() { let Tx { id: _ } = sink begin() }`, []string{"sink takes a variable here"}},
		{"what is borrowed", `struct P { x: str }
fn f(p: P) { let P { x: _ } = sink p }`, []string{`"p"`}},
		{"used after it was taken apart", `fn f(sink t: Tx) -> bool { let Tx { id: _ } = sink t
    return t.ping() }`, []string{`"t"`}},
		{"the length of an array", `fn f() { let b: [i32; 2] = [1, 2]
    let [x] = b
    _ = x }`, []string{"[i32; 2] has 2 element(s), but 1 are named here"}},
		{"what implements Drop", `struct P { x: i32 }
impl Drop for P { fn drop(inout self) {} }
fn f(sink p: P) { let P { x: _ } = sink p }`, []string{"unsafe"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			errs, _ := checkSource(t, "test.aster", linearErrorsPrelude+tc.src)
			if n := strings.Count(errs, " error: "); n != len(tc.want) {
				t.Errorf("%d errors, want %d", n, len(tc.want))
			}
			for _, want := range tc.want {
				if !strings.Contains(errs, want) {
					t.Errorf("want %q", want)
				}
			}
			if t.Failed() {
				t.Log(errs)
			}
		})
	}
}
