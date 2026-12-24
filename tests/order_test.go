package tests

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"aster-lang/internal/driver"
)

// Operands and arguments that read a variable after an earlier one changed it (SPEC §4.5). Each line prints what left to
// right gives. C leaves the order open: gcc for x86-64 runs arguments from the last to the first.
const readAfterWriteProgram = `
import "std/io"
import "std/vec"

const TEN: i32 = 10

@copy
struct Pair { a: i32, b: i32 }
@copy
struct Wide { a: i64, b: i64, c: i64 }
struct Owner { n: i32, v: vec.Vec<i32> }
struct Slot<T> { n: i32, m: i32, x: T }
struct Rng { state: i32, max: i32 }
impl Rng {
    fn next(inout self) -> i32 { self.max += 1
        return self.state }
    fn pick(inout self) -> i32 { return self.next() * 100 + self.max }
    fn plus(self, a: i32, b: i32) -> i32 { return self.state * 10000 + a * 100 + b }
}
trait Step {
    fn step(inout self) -> i32
    fn at(self) -> i32
}
impl Step for i32 {
    fn step(inout self) -> i32 { self += 1
        return self }
    fn at(self) -> i32 { return self }
}

fn bump(inout n: i32) -> i32 { n += 1
    return n }
fn bump_only(inout n: i32) { n += 1 }
fn bump_size(inout n: usize) -> usize { n += 1
    return n }
fn widen(inout w: Wide) -> i64 { w.c = 7
    return 1 }
fn rename(inout s: str) -> i32 { s = "longer"
    return 1 }
fn grow(inout v: vec.Vec<i32>) -> i32 { for i in 0..100 { v.push(i) }
    return 1 }

fn add(a: i32, b: i32) -> i32 { return a * 100 + b }
fn after(u: unit, n: i32) -> i32 { return n }
fn third(a: i64, w: Wide) -> i64 { return a * 100 + w.c }
fn length(a: i32, s: str) -> i32 { return a * 100 + s.len() as i32 }
fn take(a: i32, sink v: vec.Vec<i32>) -> i32 { return a * 1000 + v.len() as i32 }
fn call(a: i32, sink f: fn() -> i32) -> i32 { return a * 100 + f() }
fn run(f: inout fn() -> i32) -> i32 { return f() }
fn run_only(f: inout fn()) { f() }
fn generic<T>(a: i32, x: T, b: i32) -> i32 { return a * 100 + b }
fn stepped<T: Step>(inout t: T) -> i32 { return t.step() * 100 + t.at() }
fn slot<T>(sink x: T) -> Slot<T> { var n = 1
    return Slot { n: bump(inout n), m: n, x: x } }

fn main() -> i32 {
    // Arguments.
    var n = 1
    io.println(add(bump(inout n), n))
    io.println(after(bump_only(inout n), n))
    io.println(generic(bump(inout n), "x", n))
    let r = Rng { state: 3, max: 0 }
    io.println(r.plus(bump(inout n), n))
    io.println(add(add(n, bump(inout n)), n))
    let f = add
    io.println(f(bump(inout n), n))
    var s = "abc"
    io.println(length(rename(inout s), s))
    var w = Wide { a: 1, b: 2, c: 3 }
    io.println(third(widen(inout w), w))

    // The Vec moves with the elements that the earlier argument gave it, which are no longer where they were.
    var v = vec.Vec<i32>.new()
    v.push(1)
    io.println(take(grow(inout v), sink v))
    var u = vec.Vec<i32>.new()
    u.push(1)
    let o = Owner { n: grow(inout u), v: u }
    io.println(o.v.len())

    // Closures.
    n = 1
    io.println(add(run([n] || { n += 1
        return n }), n))
    io.println(after(run_only([n] || { n += 1 }), n))
    io.println(add(n, add(run([n] || { n += 1
        return n }), n)))
    io.println(call(bump(inout n), [sink n] || n))

    // Binary operands.
    n = 1
    io.println(bump(inout n) * 100 + n)
    io.println(n * 10000 + bump(inout n) * 100 + n)
    var g = Rng { state: 3, max: 9 }
    io.println(g.pick())
    io.println(stepped(inout n))
    var t = "abc"
    io.println(rename(inout t) * 100 + t.len() as i32)

    // Struct fields and slice elements.
    n = 1
    let p = Pair { a: bump(inout n), b: n }
    io.println(add(p.a, p.b))
    let q = slot("x")
    io.println(add(q.n, q.m))
    let xs: Slice<i32> = [n, bump(inout n), n, bump(inout n), n]
    for x in xs { io.print(x) }
    io.println("")

    // Pointer operations.
    var i: usize = 0
    unsafe {
        let from = Ptr<i32>.alloc(4)
        let to = Ptr<i32>.alloc(4)
        for j in 0..4 { from.add(j as usize).write(j)
            to.add(j as usize).write(0) }
        to.copy_from(from.add(bump_size(inout i)), i + 1)
        io.println(to.read() * 100 + to.add(1).read() * 10 + to.add(2).read())
        from.free()
        to.free()
    }

    // The order of these cannot matter.
    var other = 5
    n = 1
    io.println(add(bump(inout n), other))
    io.println(add(bump(inout n), TEN))
    io.println(bump(inout n) * other)
    return 0
}
`

const readAfterWriteOutput = `202
3
404
30505
50606
707
106
107
1101
101
202
3
704
505
202
20303
310
404
106
202
202
23344
120
205
310
20
`

func TestReadAfterWriteInOneExpression(t *testing.T) {
	runClosureProgram(t, map[string]string{"app/main.aster": readAfterWriteProgram}, readAfterWriteOutput)
}

// Most C compilers happen to run operands from the first to the last and hide a missing order, so this reads the C: no
// statement may read a variable after a call that changes it.
func TestReadAfterWriteIsOrderedInC(t *testing.T) {
	root := writeProject(t, map[string]string{"app/main.aster": readAfterWriteProgram})
	opts := packageOptions(t)
	opts.CacheDir = filepath.Join(root, "cache")
	opts.Output = filepath.Join(root, "bin")
	if _, err := driver.BuildProject(root, "app", opts); err != nil {
		t.Fatal(err)
	}
	found, _ := filepath.Glob(filepath.Join(opts.CacheDir, "*", "app.c"))
	if len(found) != 1 {
		t.Fatalf("want one app.c in the cache, got %v", found)
	}
	src, err := os.ReadFile(found[0])
	if err != nil {
		t.Fatal(err)
	}
	c := string(src)

	// The first group is a variable changed through a pointer. The closures here all change n.
	change := regexp.MustCompile(`\w\(&\((v_\w+)\)\)|&_env\d+`)
	changes := 0
	for _, line := range strings.Split(c, "\n") {
		for _, m := range change.FindAllStringSubmatchIndex(line, -1) {
			name := "v_n"
			if m[2] >= 0 {
				name = line[m[2]:m[3]]
			}
			changes++
			if regexp.MustCompile(`\b` + name + `\b`).MatchString(line[m[1]:]) {
				t.Errorf("C does not say whether %s is read before or after it is changed:\n%s", name, strings.TrimSpace(line))
			}
		}
	}
	if changes < 20 {
		t.Errorf("found only %d changes in the C: did the names in it change?\n%s", changes, c)
	}

	for _, want := range []string{
		"_F_add(aster_app_F_bump(&(v_n)), v_other)",
		"_F_add(aster_app_F_bump(&(v_n)), 10)",
		"aster_mul_i32(aster_app_F_bump(&(v_n)), v_other, ",
	} {
		if !strings.Contains(c, want) {
			t.Errorf("an operand has a variable of its own although the order cannot matter: no %s in the C", want)
		}
	}
}
