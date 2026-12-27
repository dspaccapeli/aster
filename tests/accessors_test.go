package tests

import (
	"strconv"
	"strings"
	"testing"

	"aster-lang/internal/driver"
)

// Named accessors that give a place, `borrow leader(inout self) -> Player`. Every R prints its id when it is dropped.
const accessorsPrelude = containersPrelude + `
struct Player { name: str, points: i32, badge: R, tags: vec.Vec<str> }
struct Team { players: vec.Vec<Player>, captain: usize, title: str, best: Option<Player> }
impl Team {
 borrow leader(inout self) -> Player { return self.players[self.captain] }
 borrow first(self) -> Player { return self.players[0] }
 borrow at(inout self, i: usize) -> Player { return self.players[i] }
 borrow all(inout self) -> Slice<Player> { return self.players.as_slice() }
 borrow last(inout self) -> Player { return self.all()[self.all().len() - 1] }
 borrow score(inout self) -> i32 { return self.leader().points }
 borrow leader_name(inout self) -> str { return self.leader().name }
 borrow top(inout self) -> Option<Player> { return self.best }
 borrow find(inout self, f: fn(Player) -> bool) -> Player {
  for i in 0..self.players.len() { if f(self.players[i]) { return self.players[i] } }
  panic("nobody") }
 fn clear(inout self) -> i32 { self.players.truncate(0)
  return 0 }
}
@copy
struct Pair { a: i32, b: i32 }
impl Pair {
 borrow big(inout self) -> i32 { if self.a > self.b { return self.a }
  return self.b }
 borrow [i: i32](self) -> i32 { if i == 0 { return self.a }
  return self.b }
}
struct Cell<T> { v: T, n: i32 }
impl<T> Cell<T> {
 borrow value(inout self) -> T { return self.v }
 borrow count(inout self) -> i32 { return self.n }
}
struct Stack<T> { items: vec.Vec<T> }
impl<T> Stack<T> {
 borrow top(inout self) -> T { return self.items[self.items.len() - 1] }
}
struct Raw<T> { p: Ptr<T> }
impl<T> Raw<T> { unsafe borrow target(inout self) -> T { return self.p } }
enum Shape { Named(Player), Pile(vec.Vec<Player>), Held(Slot), Bare(i32) }
struct Slot { best: Option<Player>, shape: Shape2 }
enum Shape2 { Two(Player), None2 }
impl Shape {
 borrow player(inout self) -> Player { match self {
   Shape.Named(p) => return p
   Shape.Pile(ps) => return ps[ps.len() - 1]
   Shape.Held(s) => match s.shape {
     Shape2.Two(q) => return q
     Shape2.None2 => panic("empty") }
   Shape.Bare(_) => panic("bare") } }
 borrow name(inout self) -> str { return self.player().name }
 borrow [i: usize](self) -> Player { match self {
   Shape.Pile(ps) => return ps[i]
   _ => panic("no pile") } }
}
struct Op { f: inout fn() -> i32 }
impl Op { borrow run(inout self) -> inout fn() -> i32 { return self.f } }
fn replace<T>(inout c: Cell<T>, sink x: T) { c.value() = x }
fn put<T>(inout x: T, sink y: T) { x = y }
fn put_top<T>(inout s: Stack<T>, sink x: T) { put(inout s.top(), sink x) }
fn cell<T: Clone>(x: T) -> Cell<T> { return Cell<T> { v: x.clone(), n: 0 } }
fn same<T: Eq>(a: Cell<T>, b: Cell<T>) -> bool { return a.value() == b.value() }
fn player(name: str, id: i32) -> Player { return Player { name: text(name), points: id, badge: R { id: id }, tags: vec.Vec<str>.new() } }
fn team() -> Team { var t = Team { players: vec.Vec<Player>.new(), captain: 1, title: text("T"), best: Option<Player>.None }
 t.players.push(player("Ann", 1))
 t.players.push(player("Bo", 2))
 return t }
fn see(p: Player) { io.print(p.name)
 io.print(p.points) }
fn both(p: Player, q: Player) { see(p)
 see(q) }
fn add(inout p: Player, n: i32) { p.points += n }
fn inc(inout n: i32) -> i32 { n += 1
 return n }
fn swap_captain(inout t: Team) -> i32 { t.captain = 1 - t.captain
 return t.score() }
fn length(p: Player, n: i32) -> i32 { return p.points + n }
`

var accessorPrograms = []struct{ name, want, src string }{
	{"the payload of an enum", "Bo2Zed2Zed9.2.4", `var s = Shape.Named(player("Bo", 2))
 see(s.player())
 s.name() = "Zed"
 see(s.player())
 add(inout s.player(), 7)
 see(s.player())
 io.print(".")
 s.player().badge = R { id: 4 }
 io.print(".")`},
	{"an element of an enum's payload", "Ann1Bo21Bob22.21", `var v = vec.Vec<Player>.new()
 v.push(player("Ann", 1))
 v.push(player("Bo", 2))
 var s = Shape.Pile(v)
 see(s[0])
 see(s.player())
 s[1].name = "Bob"
 s[1].points = 22
 io.print(s[0].points)
 see(s[1])
 io.print(".")`},
	{"the payload of an enum in a payload", "Cy5Di5.53", `var s = Shape.Held(Slot { best: Option.Some(player("Bo", 3)), shape: Shape2.Two(player("Cy", 5)) })
 see(s.player())
 s.player().name = "Di"
 see(s.player())
 io.print(".")`},
	{"read", "Bo22Ann1.21", `let t = team()
 see(t.leader())
 io.print(t.score())
 see(t.first())
 dot()`},
	{"change in part", "12.22.21", `var t = team()
 t.leader().points += 10
 io.print(t.leader().points)
 dot()
 t.score() += 10
 io.print(t.at(1).points)
 dot()`},
	{"assign drops the old value", "2.Cy7.71", `var t = team()
 t.leader() = player("Cy", 7)
 dot()
 see(t.leader())
 dot()`},
	{"assign a field through it", "2.7.71", `var t = team()
 t.leader().badge = R { id: 7 }
 dot()
 io.print(t.leader().badge.id)
 dot()`},
	{"pass as inout", "Bo7.4.21", `var t = team()
 add(inout t.leader(), 5)
 see(t.leader())
 dot()
 t.score() = 3
 io.print(inc(inout t.score()))
 dot()`},
	{"method that changes it", "2xy.21", `var t = team()
 t.leader().tags.push(text("x"))
 t.leader().tags.push(text("y"))
 io.print(t.leader().tags.len())
 for s in t.leader().tags { io.print(s) }
 dot()`},
	{"text is copied out and replaced", "BoDi.21", `var t = team()
 let old = t.leader_name()
 t.leader_name() = text("Di")
 io.print(old)
 io.print(t.leader().name)
 dot()`},
	{"twice in a call that reads", "Bo2Ann1.21", `let t = team()
 both(t.leader(), t.first())
 dot()`},
	{"through a view and its elements", "Bo29.21", `var t = team()
 see(t.last())
 t.last().points = 9
 io.print(t.players[1].points)
 dot()`},
	{"with an argument", "5.21", `var t = team()
 var i: usize = 0
 t.at(i).points = 4
 t.at(i).points += 1
 io.print(t.first().points)
 dot()`},
	{"with a closure that owns what it captured", "9.21", `var t = team()
 let key = text("Ann")
 t.find([sink key] |p| p.name == key).points = 9
 io.print(t.first().points)
 dot()`},
	{"on a temporary", "Bo221.", `see(team().leader())
 dot()`},
	{"a match borrows from it", "Cy7.7.21", `var t = team()
 t.top() = Option.Some(player("Cy", 7))
 match t.top() { Option.Some(p) => see(p), Option.None => {} }
 dot()
 t.top() = Option.None
 dot()`},
	{"read before a later operand changes it", "21.21", `var t = team()
 io.print(t.score() * 10 + swap_captain(inout t))
 dot()`},
	{"a struct that is copied", "5.12.12", `var p = Pair { a: 1, b: 2 }
 p.big() = 5
 io.print(p.b)
 dot()
 p.big() = 0
 p.big() += 11
 io.print(p.a)
 dot()
 let q = p
 io.print(q.big())`},
	{"an index into a struct that is copied", "7.8", `var p = Pair { a: 1, b: 2 }
 p[1] = 7
 io.print(p.b)
 dot()
 inc(inout p[1])
 io.print(p[1])`},
	{"generic", "1.x.2.true.223", `var c = Cell<R> { v: R { id: 1 }, n: 0 }
 replace(inout c, R { id: 2 })
 dot()
 var s = Cell<str> { v: text("w"), n: 0 }
 replace(inout s, text("x"))
 io.print(s.value())
 dot()
 c.count() += 2
 io.print(c.count())
 dot()
 let a = Cell<i64> { v: 4, n: 0 }
 let b = Cell<i64> { v: 4, n: 1 }
 io.print(same(a, b))
 dot()
 var d = Cell<R> { v: R { id: 3 }, n: 0 }
 core.swap(inout c.value(), inout d.value())
 io.print(d.value().id)`},
	{"generic through a container", "2.51.510", `var s = Stack<R> { items: rs(3) }
 put_top(inout s, R { id: 5 })
 dot()
 io.print(s.top().id)
 var n = Stack<i32> { items: nums(2) }
 io.print(n.top())
 dot()`},
	{"unsafe", "8", `var x: i64 = 1
 unsafe { var r = Raw<i64> { p: ptr_mut(inout x) }
  r.target() = 8 }
 io.print(x)`},
	{"a byte of a text given to generic code", "b", `let s = text("abc")
 let c = Cell<u8> { v: 98, n: 0 }
 if same(c, cell(s[1])) { io.print("b") }`},
	{"a callable in it", "12", `var n = 0
 var o = Op { f: [sink n] || { n += 1
  return n } }
 io.print(o.run()())
 io.print(o.run()())`},
	{"inside a closure", "22.21", `var t = team()
 let xs = nums(3)
 for x in xs { bump([t] || { t.leader().points += 10 }) if x == 1 { break } }
 io.print(t.score())
 dot()`},
}

const accessorsHelpers = "fn bump(f: inout fn()) { f() }\n"

func accessorProgram(body string) string {
	return accessorsPrelude + accessorsHelpers + "fn main() -> i32 { " + body + "\n return 0 }\n"
}

func TestNamedPlaceAccessors(t *testing.T) {
	t.Parallel()
	for _, tc := range accessorPrograms {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			code, out, errOut := buildProjectAndRun(t, accessorProgram(tc.src))
			if code != 0 || out != tc.want {
				t.Fatalf("got exit %d, output %q, stderr %q; want %q", code, out, errOut, tc.want)
			}
		})
	}
}

func TestNamedPlaceAccessorsUnderSanitizers(t *testing.T) {
	t.Parallel()
	requireSanitizers(t)
	var fns, calls strings.Builder
	want := ""
	for i, tc := range accessorPrograms {
		name := "case" + strings.Repeat("x", i)
		fns.WriteString("fn " + name + "() { " + tc.src + "\n }\n")
		calls.WriteString(" " + name + "()\n")
		want += tc.want
	}
	src := accessorsPrelude + accessorsHelpers + fns.String() + "fn main() -> i32 {\n" + calls.String() + " return 0 }\n"
	code, out := runSanitized(t, sanitizedProgram(t, src, "address"))
	if code != 0 || out != want {
		t.Fatalf("exit %d, output %q, want %q", code, out, want)
	}
}

func TestNamedPlaceAccessorErrors(t *testing.T) {
	t.Parallel()
	cases := []struct{ name, want, src, decls string }{
		{"a number that a match binds, which is a copy", "must return a field or element of self", "", "enum N { A(i32) }\nimpl N { borrow x(self) -> i32 { match self { N.A(n) => return n } } }"},
		{"the payload of another value", "must return a field or element of self", "", "impl R { borrow x(self, s: Shape) -> Player { match s { Shape.Named(p) => return p, _ => panic(\"\") } } }"},
		{"the payload of a new value", "must return a field or element of self", "", "fn mks() -> Shape { return Shape.Bare(1) }\nimpl R { borrow x(self) -> Player { match mks() { Shape.Named(p) => return p, _ => panic(\"\") } } }"},
		{"kept in a variable", "cannot move out of leader()", "let p = t.leader()", ""},
		{"given away", "cannot move out of leader()", "eat(t.leader())", "fn eat(sink p: Player) {}"},
		{"kept in a value", "cannot move out of leader()", "let o = Option.Some(t.leader())", ""},
		{"moved to another place", "cannot move out of first()", "t.leader() = t.first()", ""},
		{"taken out with ?", "cannot move out of top()", "let p = t.top()?", ""},
		{"a field moved out", "partial move out of struct field", "let b = t.leader().badge", ""},
		{"the payload of a match on it moved out", "it borrows from the value being matched",
			"match t.top() { Option.Some(p) => { let q = p }, Option.None => {} }", ""},
		{"changed inside a match on it", `cannot change "t" inside this match arm`,
			"match t.top() { Option.Some(p) => { t.clear() }, Option.None => {} }", ""},
		{"used with another part of the same value", "aliasing violation", "f(inout t.leader(), t.title)", "fn f(inout p: Player, s: str) {}"},
		{"used with another accessor's place", "aliasing violation", "f(inout t.leader(), t.first())", "fn f(inout p: Player, q: Player) {}"},
		{"a later argument that changes it", "an element of it is already in use in the same call", "length(t.leader(), t.clear())", ""},
		{"an argument of its own that changes it", "already in use in the same call", "t.at(t.clear() as usize).points = 1", ""},
		{"changed in a loop over a part of it", `cannot change "t" inside a loop over it`, "for s in t.leader().tags { t.clear() }", ""},
		{"written through self", `cannot mutate through read-only borrow accessor "first"`, "t.first().points = 1", ""},
		{"passed as inout through self", `cannot mutate through read-only borrow accessor "first"`, "add(inout t.first(), 1)", ""},
		{"written in a let", `cannot assign to immutable variable "k"`, "let k = team()\n k.leader().points = 1", ""},
		{"unsafe accessor in safe code", `call to unsafe function "target"`, "var r = Raw<i64> { p: Ptr<i64>.null() }\n r.target() = 1", ""},
		{"sink fn called in place", "cannot call the sink fn that go() gives", "", `struct S { f: sink fn() }
impl S { borrow go(inout self) -> sink fn() { return self.f } }
fn call(inout s: S) { s.go()() }`},
		{"returning a local", "must return a field or element of self", "", "impl R { borrow x(self) -> i32 { let n = 1\n return n } }"},
		{"returning a parameter", "must return a field or element of self", "", "impl R { borrow x(self, r: R) -> R { return r } }"},
		{"returning part of a new value", "must return a field or element of self", "", "impl R { borrow x(self) -> str { return team().title } }"},
		{"returning a part of a text", "must return a field or element of self", "", "struct N { s: str }\nimpl N { borrow x(self) -> str { return self.s[0..1] } }"},
		{"returning a byte of a text", "must return a field or element of self", "", "struct N { s: str }\nimpl N { borrow [i: usize](self) -> u8 { return self.s[i] } }"},
		{"returning another type", "this accessor gives a place of type i64, but this is i32", "", "impl R { borrow x(self) -> i64 { return self.id } }"},
		{"changing self", `cannot assign to immutable variable "self"`, "", "impl R { borrow x(inout self) -> i32 { self.id = 1\n return self.id } }"},
		{"writable through a read-only place", `but "first" only lets them read this`, "", "impl Team { borrow x(inout self) -> str { return self.first().name } }"},
		{"writable through a read-only view", `but "ro" only lets them read this`, "", `struct V { v: vec.Vec<i32> }
impl V { borrow ro(self) -> Slice<i32> { return self.v.as_slice() }
 borrow rw(inout self) -> Slice<i32> { return self.ro() } }`},
		{"without self", "must take `self` or `inout self` first", "", "impl R { borrow x(n: i32) -> i32 { return n } }"},
		{"looping over a place called as_slice", "cannot loop over W", "", `struct W { v: vec.Vec<i32> }
impl W { borrow as_slice(self) -> vec.Vec<i32> { return self.v } }
fn go(w: W) { for x in w { } }`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			src := accessorsPrelude + tc.decls + "\nfn go_on(inout t: Team) -> Option<i32> { " + tc.src + "\n return Option.None }\nfn main() -> i32 { return 0 }\n"
			root := writeProject(t, map[string]string{"app/main.aster": src})
			err := driver.CheckProject(root, "app", packageOptions(t))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want an error with %q", err, tc.want)
			}
		})
	}
}

// A place that is not there is reported where the accessor is used, also when it goes through other accessors.
func TestMissingPlacePanicsAtTheCaller(t *testing.T) {
	t.Parallel()
	src := accessorProgram("var t = team()\n t.clear()\n /*HERE*/ t.score() = 1")
	before, _, _ := strings.Cut(src, "/*HERE*/")
	src = strings.Replace(src, "/*HERE*/", "", 1)
	want := "main.aster:" + strconv.Itoa(strings.Count(before, "\n")+1) + ": index out of bounds"
	code, _, errOut := buildProjectAndRun(t, src)
	if code == 0 || !strings.Contains(errOut, want) {
		t.Fatalf("exit %d, stderr %q, want a panic with %q", code, errOut, want)
	}
}

func TestNamedPlaceAccessorsAcrossPackages(t *testing.T) {
	t.Parallel()
	files := map[string]string{
		"lib/lib.aster": `import "std/vec"
pub struct Row { pub n: i32, pub s: str }
pub struct Table { rows: vec.Vec<Row> }
impl Table {
 pub fn new() -> Table { var v = vec.Vec<Row>.new()
  v.push(Row { n: 1, s: "a" })
  return Table { rows: v } }
 pub borrow head(inout self) -> Row { return self.rows[0] }
 pub borrow peek(self) -> Row { return self.rows[0] }
}
pub struct Slot<T> { v: T }
impl<T> Slot<T> {
 pub fn new(sink v: T) -> Slot<T> { return Slot<T> { v: v } }
 pub borrow value(inout self) -> T { return self.v }
 borrow hidden(inout self) -> T { return self.v }
}
`,
		"app/main.aster": `import "lib"
import "std/io"
fn main() -> i32 { var t = lib.Table.new()
 t.head().n += 4
 t.head().s = "b"
 io.print(t.peek().n)
 io.print(t.peek().s)
 var s = lib.Slot<lib.Row>.new(lib.Row { n: 7, s: "c" })
 s.value().n += 1
 io.print(s.value().n)
 return 0 }
`,
	}
	code, out := buildAndRunProject(t, writeProject(t, files), "app")
	if code != 0 || out != "5b8" {
		t.Fatalf("exit %d, output %q", code, out)
	}
	for use, want := range map[string]string{
		"t.peek().n = 1":                           `cannot mutate through read-only borrow accessor "peek"`,
		"let r = t.head()":                         "cannot move out of head()",
		"s.hidden().n = 1":                         `"hidden" of lib.Slot is private`,
		"let r = s.value()":                        "cannot move out of value()",
		"let k = lib.Table.new()\n k.head().n = 1": `cannot assign to immutable variable "k"`,
	} {
		bad := map[string]string{"lib/lib.aster": files["lib/lib.aster"], "app/main.aster": strings.Replace(files["app/main.aster"], " return 0 }", " "+use+"\n return 0 }", 1)}
		err := driver.CheckProject(writeProject(t, bad), "app", packageOptions(t))
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: got %v, want an error with %q", use, err, want)
		}
	}
}
