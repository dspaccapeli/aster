package driver_test

import (
	"strconv"
	"strings"
	"testing"

	"aster-lang/internal/driver"
)

// Every R prints its id when it is dropped.
const loopsPrelude = `
import "std/io"
import "std/vec"
import "std/map"
import "std/string"
struct R { id: i32 }
impl Drop for R { fn drop(inout self) { io.print_i32(self.id) } }
fn rs(n: i32) -> vec.Vec<R> { var v = vec.Vec<R>.new()
 for i in 0..n { v.push(R { id: i }) }
 return v }
fn nums(n: i32) -> vec.Vec<i32> { var v = vec.Vec<i32>.new()
 for i in 0..n { v.push(i) }
 return v }
fn text(s: str) -> str { var b = string.Builder.new()
 b.push(s)
 return b.to_str() }
fn dot() { io.print(".") }
fn total<T>(xs: Slice<T>, f: scoped fn(T) -> i32) -> i32 { var s = 0
 for x in xs { s += f(x) }
 return s }
fn first_over(v: vec.Vec<R>, n: i32) -> i32 { for r in v { if r.id > n { return r.id } }
 return -1 }
fn find_in_temp(n: i32) -> i32 { for r in rs(4) { if r.id == n { return r.id * 10 } }
 return -1 }
fn try_in_loop(o: Option<i32>) -> Option<i32> { for r in rs(2) { let x = o?
  io.print_i32(x) }
 return Option.Some(0) }
fn count(words: Slice<str>) -> map.Map<str, i32> { var counts = map.Map<str, i32>.new()
 for w in words { if !counts.contains(w) { counts.insert(w, 0) }
  counts[w] += 1 }
 return counts }
@derive(Eq, Hash)
struct Pt { x: i32, y: i32 }
@derive(Eq, Hash)
enum Key { Id(i64), Name(str), Nobody }
// Every value hashes the same, so every lookup goes through collisions.
@derive(Eq)
struct Bad { n: i32 }
impl Hash for Bad { fn hash(self) -> u64 { return 7 } }
// A pseudo-random number generator, so the test is the same on every run.
struct Rng { s: u64 }
impl Rng { fn next(inout self, n: i32) -> i32 { self.s = self.s * 6364136223846793005 + 1442695040888963407
 return ((self.s >> 33) % (n as u64)) as i32 } }
`

var loopPrograms = []struct{ name, want, src string }{
	{"over a vector", "10", `let v = nums(5)
 var t = 0
 for x in v { t += x }
 io.print_i32(t)`},
	{"over a slice literal", "78", `for x in [7, 8] { io.print_i32(x) }`},
	{"over a temporary, dropped once after the loop", "<0<1<2210|", `for r in rs(3) { io.print("<")
 io.print_i32(r.id) }
 io.print("|")`},
	{"continue and break", "0||2102.", `for r in rs(3) { if r.id == 1 { continue }
 if r.id == 2 { io.print("|")
  break }
 io.print_i32(r.id)
 io.print("|") }
 io.print_i32(2)
 dot()`},
	{"return from inside", "2.3210", `let v = rs(4)
 io.print_i32(first_over(v, 1))
 dot()`},
	{"return from a loop over a temporary", "3210|20", `let n = find_in_temp(2)
 io.print("|")
 io.print_i32(n)`},
	{"? inside a loop over a temporary", "10|", `match try_in_loop(Option<i32>.None) { Option.Some(x) => {}, Option.None => { io.print("|") } }`},
	{"generic", "20", `let v = nums(5)
 io.print_i32(total(v.as_slice(), |x| { return x * 2 }))`},
	{"elements of text kept", "abb", `var names = vec.Vec<str>.new()
 names.push("a")
 names.push(text("bb"))
 var kept = vec.Vec<str>.new()
 for n in names { kept.push(n) }
 for n in kept { io.print(n) }`},
	{"nested loops over the same vector", "9", `let v = nums(3)
 var n = 0
 for a in v { for b in v { n += 1 } }
 io.print_i32(n)`},
	{"word count", "the2cat1dog1|2", `let counts = count(["the", "cat", "the", "dog"])
 for e in counts { io.print(e.key)
  io.print_i32(e.value) }
 io.print("|")
 io.print_i32(counts["the"])`},
	{"insert replaces", "2true9", `var m = map.Map<str, i32>.new()
 m.insert("a", 1)
 m.insert(text("b"), 2)
 m.insert("a", 9)
 io.print_usize(m.len())
 io.print_bool(m.contains("b"))
 io.print_i32(m["a"])`},
	{"get", "5none", `var m = map.Map<i32, i32>.new()
 m.insert(1, 5)
 match m.get(1) { Option.Some(x) => { io.print_i32(x) }, Option.None => {} }
 match m.get(2) { Option.Some(x) => {}, Option.None => { io.print("none") } }`},
	{"remove", "truefalsefalse1b", `var m = map.Map<str, str>.new()
 m.insert("a", text("x"))
 m.insert("b", "b")
 io.print_bool(m.remove("a"))
 io.print_bool(m.remove("a"))
 io.print_bool(m.contains("a"))
 io.print_usize(m.len())
 io.print(m["b"])`},
	{"values are dropped once", "1.7.2.|34", `var m = map.Map<i32, R>.new()
 m.insert(1, R { id: 1 })
 m.insert(2, R { id: 2 })
 m.insert(1, R { id: 7 })
 dot()
 m.remove(1)
 dot()
 m.clear()
 dot()
 m.insert(3, R { id: 3 })
 io.print("|")
 m.remove(3)
 m.insert(4, R { id: 4 })
 let n = 0`},
	{"keys of derived types", "12true", `var m = map.Map<Pt, i32>.new()
 m.insert(Pt { x: 1, y: 2 }, 1)
 m.insert(Pt { x: 2, y: 1 }, 2)
 io.print_i32(m[Pt { x: 1, y: 2 }])
 io.print_i32(m[Pt { x: 2, y: 1 }])
 var k = map.Map<Key, bool>.new()
 k.insert(Key.Name(text("a")), true)
 k.insert(Key.Id(3), false)
 k.insert(Key.Nobody, false)
 io.print_bool(k[Key.Name("a")] && !k[Key.Id(3)] && k.len() == 3)`},
	{"keys that all collide", "true", `var m = map.Map<Bad, i32>.new()
 for i in 0..200 { m.insert(Bad { n: i }, i) }
 for i in 0..200 { if i % 2 == 0 { m.remove(Bad { n: i }) } }
 var ok = m.len() == 100
 for i in 0..200 { ok = ok && m.contains(Bad { n: i }) == (i % 2 == 1) }
 for e in m { ok = ok && m[e.key] == e.key.n }
 io.print_bool(ok)`},
	{"against a simple list", "true", `var m = map.Map<i32, i32>.new()
 var keys = vec.Vec<i32>.new()
 var vals = vec.Vec<i32>.new()
 var rng = Rng { s: 42 }
 var ok = true
 for step in 0..20000 { let k = rng.next(300)
  let op = rng.next(3)
  var at: usize = keys.len()
  for i in 0..keys.len() { if keys[i] == k { at = i } }
  if op < 2 { m.insert(k, step)
   if at < keys.len() { vals[at] = step } else { keys.push(k)
    vals.push(step) }
  } else { ok = ok && m.remove(k) == (at < keys.len())
   if at < keys.len() { keys.swap(at, keys.len() - 1)
    vals.swap(at, vals.len() - 1)
    keys.pop()
    vals.pop() } }
  ok = ok && m.len() == keys.len() }
 for i in 0..keys.len() { ok = ok && m[keys[i]] == vals[i] }
 io.print_bool(ok)`},
	{"eq and clone", "truefalsetrue", `var a = map.Map<str, i32>.new()
 a.insert("x", 1)
 a.insert("y", 2)
 var b = map.Map<str, i32>.new()
 b.insert("y", 2)
 b.insert("x", 1)
 io.print_bool(a.eq(b))
 b["x"] = 5
 io.print_bool(a.eq(b))
 let c = a.clone()
 io.print_bool(c.eq(a))`},
	{"vector get", "1none", `let v = nums(2)
 match v.get(1) { Option.Some(x) => { io.print_i32(x) }, Option.None => {} }
 match v.get(2) { Option.Some(x) => {}, Option.None => { io.print("none") } }`},
	{"copies passed twice", "3a", `var m = map.Map<i32, i32>.new()
 let i = 3
 m.insert(i, i)
 io.print_i32(m[3])
 var n = map.Map<str, str>.new()
 let s = text("a")
 n.insert(s, s)
 io.print(n["a"])`},
}

func loopProgram(body string) string {
	return loopsPrelude + "fn main() -> i32 { " + body + "\n return 0 }\n"
}

func TestLoopsAndMaps(t *testing.T) {
	for _, tc := range loopPrograms {
		t.Run(tc.name, func(t *testing.T) {
			code, out, errOut := buildProjectAndRun(t, loopProgram(tc.src))
			if code != 0 || out != tc.want {
				t.Fatalf("got exit %d, output %q, stderr %q; want %q", code, out, errOut, tc.want)
			}
		})
	}
}

func TestLoopsAndMapsUnderSanitizers(t *testing.T) {
	requireSanitizers(t)
	var fns, calls strings.Builder
	want := ""
	for i, tc := range loopPrograms {
		name := "case" + strconv.Itoa(i)
		fns.WriteString("fn " + name + "() { " + tc.src + "\n }\n")
		calls.WriteString(" " + name + "()\n")
		want += tc.want
	}
	src := loopsPrelude + fns.String() + "fn main() -> i32 {\n" + calls.String() + " return 0 }\n"
	code, out := runSanitized(t, sanitizedProgram(t, src, "address"))
	if code != 0 || out != want {
		t.Fatalf("exit %d, output %q, want %q", code, out, want)
	}
}

func TestMissingKeyPanicsAtTheCaller(t *testing.T) {
	src := loopProgram("var m = map.Map<str, i32>.new()\n m.insert(\"a\", 1)\n /*HERE*/ io.print_i32(m[\"b\"])")
	before, _, _ := strings.Cut(src, "/*HERE*/")
	src = strings.Replace(src, "/*HERE*/", "", 1)
	want := "main.aster:" + strconv.Itoa(strings.Count(before, "\n")+1) + ": key not found"
	code, _, errOut := buildProjectAndRun(t, src)
	if code == 0 || !strings.Contains(errOut, want) {
		t.Fatalf("exit %d, stderr %q, want a panic with %q", code, errOut, want)
	}
}

func TestLoopAndMapErrors(t *testing.T) {
	cases := []struct{ name, want, src, decls string }{
		{"changing the container", `cannot change "v" inside a loop over it`, `var v = nums(2)
 for x in v { v.push(1) }`, ""},
		{"assigning the container", `cannot assign to "v" inside a loop over it`, `var v = nums(2)
 for x in v { v = nums(1) }`, ""},
		{"moving the container", `cannot move variable "v" defined outside loop`, `var v = nums(2)
 for x in v { eat(sink v) }`, "fn eat(sink v: vec.Vec<i32>) {}"},
		{"changing a field being looped over", `cannot change "b" inside a loop over it`, `var b = B { v: nums(2) }
 for x in b.v { b.v.push(1) }`, "struct B { v: vec.Vec<i32> }"},
		{"moving an element", `cannot move "r" out of the container`, `let v = rs(2)
 for r in v { let k = r }`, ""},
		{"assigning the element", `cannot assign to immutable variable "x"`, `let v = nums(2)
 for x in v { x = 1 }`, ""},
		{"looping over a number", "cannot loop over i32", `for x in 5 { }`, ""},
		{"looping over a struct without as_slice", "cannot loop over R", `let r = R { id: 1 }
 for x in r { }`, ""},
		{"accessor returning a local", "must return a field or element of self", ``, `struct A { n: i32 }
impl A { borrow [i: i32](self) -> i32 { let x = 1
 return x } }`},
		{"key without Hash", "does not implement Hash", `var m = map.Map<f64, i32>.new()
 m.insert(1.5, 1)`, ""},
		{"value without Clone for get", "does not implement Clone", `var m = map.Map<i32, R>.new()
 let o = m.get(1)`, ""},
		{"several bounds on a struct", "only a function or impl block can bound a type parameter by several traits", ``, `struct S<T: Eq + Hash> { x: T }`},
		{"derive Hash with a float", `field "x" of type f64 does not implement Hash`, ``, `@derive(Hash)
struct F { x: f64 }`},
		{"own trait called Hash", `duplicate trait "Hash"`, ``, `trait Hash { fn hash(self) -> u64 }`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := writeProject(t, map[string]string{"app/main.aster": loopProgram(tc.src) + tc.decls + "\n"})
			err := driver.CheckProject(root, "app", packageOptions(t))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want an error with %q", err, tc.want)
			}
		})
	}
}

// A parameter passed by pointer in C stays reachable around a local, loop variable or match binding of the
// same name, and is hidden inside it.
func TestLocalsMayReuseParameterNames(t *testing.T) {
	code, out, errOut := buildProjectAndRun(t, `import "std/io"
struct R { id: i32 }
fn f(r: R) -> i32 { var t = r.id
 if true { let r = 3
  t += r }
 for r in 0..2 { t += r }
 for r in [5] { t += r }
 match Option<i32>.Some(1) { Option.Some(r) => { t += r }, Option.None => { t += r.id } }
 t += r.id
 let r = 7
 return t + r }
fn main() -> i32 { io.print_i32(f(R { id: 100 }))
 return 0 }
`)
	if code != 0 || out != "217" {
		t.Fatalf("exit %d, output %q, stderr %q", code, out, errOut)
	}
}
