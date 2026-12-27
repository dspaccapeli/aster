package tests

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"aster-lang/internal/driver"
)

// A release build makes a version of a generic function for each type (internal/codegen/pertype.go). The program says the
// same as in a dev build, which has one compiled body.

var perTypeFiles = map[string]string{
	"sorting/sorting.aster": `import "std/core"
import "std/vec"

trait Mark { fn mark(self) -> i64 }
struct Hidden { n: i64 }
impl Mark for Hidden { fn mark(self) -> i64 { return self.n * 3 } }

pub fn sort<T: core.Ord>(inout v: vec.Vec<T>) {
    let n = v.len()
    quick(inout v, 0, n)
}

// Private, and it calls itself.
fn quick<T: core.Ord>(inout v: vec.Vec<T>, lo: usize, hi: usize) {
    if hi - lo < 2 { return }
    v.swap(lo, lo + (hi - lo) / 2)
    var at = lo
    for i in lo + 1..hi {
        if v[i] < v[lo] {
            at += 1
            v.swap(at, i)
        }
    }
    v.swap(lo, at)
    quick(inout v, lo, at)
    quick(inout v, at + 1, hi)
}

// Callers cannot name the trait and the type that this one uses.
pub fn marks<T: Clone>(x: T, n: i64) -> i64 {
    var v = vec.Vec<T>.new()
    v.push(x.clone())
    return marked(Hidden { n: n }) + both(x, Hidden { n: 1 }) + v.len() as i64
}

fn marked<T: Mark>(x: T) -> i64 { return x.mark() }
fn both<A, B: Mark>(a: A, b: B) -> i64 { return b.mark() }

pub fn is_even<T: Clone>(x: T, n: i32) -> bool {
    if n == 0 { return true }
    return is_odd(x.clone(), n - 1)
}

pub fn is_odd<T: Clone>(x: T, n: i32) -> bool {
    if n == 0 { return false }
    return is_even(x.clone(), n - 1)
}

pub fn adder<T: Clone>(sink x: T, f: fn(T) -> i64) -> i64 {
    return twice([x, f] |k| f(x) + k + again(x, f))
}

fn twice(g: fn(i64) -> i64) -> i64 { return g(1) + g(2) }

fn again<T>(x: T, f: fn(T) -> i64) -> i64 { return f(x) }

pub fn keep<T: Clone>(sink x: T) -> sink fn() -> Option<vec.Vec<T>> {
    return [sink x] || one(sink x)
}

fn one<T>(sink x: T) -> Option<vec.Vec<T>> {
    var v = vec.Vec<T>.new()
    v.push(sink x)
    return Option.Some(v)
}
`,
	"app/main.aster": `import "sorting"
import "std/core"
import "std/io"
import "std/map"
import "std/vec"

// Text made while the program runs, so that a sanitizer sees whether it is given back.
fn show<A: core.Display, B: core.Display>(a: A, b: B) -> str {
    var s = core.Builder.new()
    s.push(a)
    s.push(" ")
    s.push(b)
    return s.into_str()
}

struct Person { name: str, age: i32 }
impl core.Ord for Person { fn cmp(self, other: Person) -> i32 { return self.age.cmp(other.age) } }

struct Tree<K, V> { left: vec.Vec<Tree<K, V>>, right: vec.Vec<Tree<K, V>>, key: K, value: V }

fn insert<K: core.Ord, V>(inout t: vec.Vec<Tree<K, V>>, sink k: K, sink v: V) {
    if t.len() == 0 {
        t.push(Tree<K, V> { left: vec.Vec<Tree<K, V>>.new(), right: vec.Vec<Tree<K, V>>.new(), key: k, value: v })
        return
    }
    if k < t[0].key { insert(inout t[0].left, sink k, sink v) } else { insert(inout t[0].right, sink k, sink v) }
}

fn each<K, V>(t: vec.Vec<Tree<K, V>>, f: fn(K, V)) {
    for x in t {
        each(x.left, f)
        f(x.key, x.value)
        each(x.right, f)
    }
}

struct Two<A, B> { a: vec.Vec<A>, b: vec.Vec<B> }

// These call themselves with ever larger types.
fn grow<T>(sink x: T, n: i32) -> i32 {
    if n == 0 { return 1 }
    var v = vec.Vec<T>.new()
    v.push(sink x)
    let l = grow(Two<T, T> { a: v, b: vec.Vec<T>.new() }, n - 1)
    let r = grow(Two<T, vec.Vec<T>> { a: vec.Vec<T>.new(), b: vec.Vec<vec.Vec<T>>.new() }, n - 1)
    return l + r + 1
}
fn deep<T>(sink x: T, n: i32) -> i32 {
    if n == 0 { return 0 }
    return 1 + deep(Option.Some(x), n - 1)
}

struct LONG<T> { x: T }

fn main() -> i32 {
    var ints = vec.Vec<i64>.new()
    var names = vec.Vec<str>.new()
    var people = vec.Vec<Person>.new()
    for i in 0..9 {
        ints.push(((i * 5) % 9) as i64)
        let name = show("n", (i * 7) % 9)
        names.push(name)
        people.push(Person { name: name, age: (i * 2) % 9 })
    }
    sorting.sort(inout ints)
    sorting.sort(inout names)
    sorting.sort(inout people)
    for i in 0..9 as usize { io.println(show(ints[i], show(names[i], people[i].name))) }

    io.println(sorting.marks("x", 4))
    io.println(sorting.is_even("a", 11))
    io.println(sorting.is_even(2.5, 10))
    io.println(sorting.adder(show(12, 345), |s| s.len() as i64))
    io.println(sorting.adder(7, |n| n as i64))
    let kept = sorting.keep(show("kept", 1))
    match kept() {
        Option.Some(v) => io.println(v[0]),
        Option.None => io.println("none"),
    }

    var tree = vec.Vec<Tree<str, i32>>.new()
    for i in 0..9 as usize { insert(inout tree, people[(i * 5) % 9].name, people[(i * 5) % 9].age) }
    each(tree, |k, v| { io.println(show(k, v)) })

    var m = map.Map<i64, vec.Vec<str>>.new()
    for i in 0..300 as i64 {
        var v = vec.Vec<str>.new()
        v.push(show("v", i))
        m.insert(i * i, sink v)
    }
    match m.get(299 * 299) {
        Option.Some(v) => io.println(v[0]),
        Option.None => io.println("none"),
    }

    io.println(grow(show("g", 1), 8))
    io.println(deep(show("d", 1), 60))
    io.println(grow(LONG<str> { x: show("l", 1) }, 4))
    return 0
}
`,
}

const perTypeOutput = `0 n 0 n 0
1 n 1 n 8
2 n 2 n 7
3 n 3 n 6
4 n 4 n 5
5 n 5 n 4
6 n 6 n 3
7 n 7 n 2
8 n 8 n 1
16
false
true
27
31
kept 1
n 0 0
n 1 8
n 2 7
n 3 6
n 4 5
n 5 4
n 6 3
n 7 2
n 8 1
v 299
511
60
31
`

// perTypeProject has a type whose name is so long that a larger one made of it could not be named.
func perTypeProject(t *testing.T) string {
	files := make(map[string]string)
	for name, src := range perTypeFiles {
		files[name] = strings.ReplaceAll(src, "LONG", "Long"+strings.Repeat("er", 150))
	}
	return writeProject(t, files)
}

func TestVersionsPerType(t *testing.T) {
	t.Parallel()
	for _, release := range []bool{false, true} {
		for _, san := range append([]string{""}, sanitizerModes()...) {
			root := perTypeProject(t)
			opts := packageOptions(t)
			opts.Release, opts.Sanitizer = release, san
			opts.CacheDir = filepath.Join(root, "cache")
			opts.Output = filepath.Join(root, "bin")
			if _, err := driver.BuildProject(root, "app", opts); err != nil {
				t.Fatalf("release %v, sanitizer %q: %.3000s", release, san, err)
			}
			if code, out := runSanitized(t, opts.Output); code != 0 || out != perTypeOutput {
				t.Fatalf("release %v, sanitizer %q: exit %d, output:\n%s", release, san, code, out)
			}
		}
	}
}

// packageC builds the project in root, whose program is app, and returns the C of one of its packages.
func packageC(t *testing.T, root, name string, release bool) string {
	t.Helper()
	opts := packageOptions(t)
	opts.Release = release
	opts.CacheDir = filepath.Join(root, "cache")
	opts.Output = filepath.Join(root, "bin")
	if _, err := driver.BuildProject(root, "app", opts); err != nil {
		t.Fatalf("%.3000s", err)
	}
	paths, err := filepath.Glob(filepath.Join(opts.CacheDir, "*", name+".c"))
	if err != nil || len(paths) != 1 {
		t.Fatalf("%s.c: %v, %v", name, paths, err)
	}
	data, err := os.ReadFile(paths[0])
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// The versions are there, and call each other: nothing else would show if release code went back to the shared body.
func TestVersionsCallVersions(t *testing.T) {
	t.Parallel()
	cSource := func(release bool) string { return packageC(t, perTypeProject(t), "app", release) }

	if dev := cSource(false); strings.Contains(dev, "aster_V_") || strings.Contains(dev, "_body(") {
		t.Error("a dev build has versions per type")
	}

	c := cSource(true)
	table := func(name string) string {
		m := regexp.MustCompile(`static const AsterFn ` + name + `_fns\[\] = \{ (.*) \};`).FindStringSubmatch(c)
		if m == nil {
			t.Fatalf("no table for %s", name)
		}
		return m[1]
	}
	// sort's private helper, which the app sees only in the interface of sorting, calls itself and Vec's methods.
	for _, ty := range []string{"i64", "str", "Person"} {
		if fns := table("aster_V_sorting_F_sort__" + ty); !strings.Contains(fns, "(AsterFn)aster_V_sorting_F_quick__"+ty) {
			t.Errorf("sort for %s calls %s", ty, fns)
		}
		fns := table("aster_V_sorting_F_quick__" + ty)
		for _, want := range []string{"aster_V_sorting_F_quick__" + ty, "aster_V_std_svec_M_Vec_swap__" + ty} {
			if !strings.Contains(fns, "(AsterFn)"+want) {
				t.Errorf("quick for %s does not call %s, only %s", ty, want, fns)
			}
		}
		if strings.Contains(fns, ")aster_std") || strings.Contains(fns, ")aster_sorting") {
			t.Errorf("quick for %s calls shared code: %s", ty, fns)
		}
	}
	// A Map has a Vec<u64> whatever its types are, and its versions call the app's versions of Vec's methods for u64, not
	// some in std/map's code, which the C compiler could not inline.
	find := regexp.MustCompile(`static const AsterFn aster_V_std_smap_M_Map_find_with_hash__i64\w*_fns\[\] = \{ (.*) \};`).FindStringSubmatch(c)
	if find == nil || !strings.Contains(find[1], "(AsterFn)aster_V_std_svec_M_Vec_as_ptr__u64") {
		t.Errorf("Map.find_with_hash calls %q", find)
	}
	// The app cannot make the version for a type that is private to sorting, so sorting's own code calls that.
	if fns := table("aster_V_sorting_F_marks__str"); strings.Contains(fns, "marked") {
		t.Errorf("marks is given its call with a private type: %s", fns)
	}
	// What cannot have a version calls the shared body.
	if fns := table("aster_V_sorting_F_marks__str"); !strings.Contains(fns, "(AsterFn)aster_sorting_F_both") {
		t.Errorf("marks calls %s", fns)
	}
	if n := strings.Count(c, "_SIG(aster_V_app_F_deep__") / 2; n < 2 || n > 6 {
		t.Errorf("%d versions of a function that calls itself with ever larger types", n)
	}
}

// Generic code keeps small values in a buffer of a fixed size, and larger ones in one of their own size. These are values
// on both sides of the limit (ASTER_SMALL in runtime.h), which have to come through every kind of temporary unharmed.
func TestStorageForValuesOfEverySize(t *testing.T) {
	t.Parallel()
	var types, calls strings.Builder
	want := ""
	for _, words := range []int{1, 2, 7, 8, 9, 40} { // of 8 bytes: 8 are ASTER_SMALL
		name := fmt.Sprintf("W%d", words)
		var fields, inits, sum []string
		total := 0
		for i := range words {
			fields = append(fields, fmt.Sprintf("f%d: i64", i))
			inits = append(inits, fmt.Sprintf("f%d: n * %d", i, i+1))
			sum = append(sum, fmt.Sprintf("self.f%d", i))
			total += i + 1
		}
		fmt.Fprintf(&types, "struct %s { %s }\nfn make_%s(n: i64) -> %s { return %s { %s } }\nimpl Sum for %s { fn sum(self) -> i64 { return %s } }\n",
			name, strings.Join(fields, ", "), name, name, name, strings.Join(inits, ", "), name, strings.Join(sum, " + "))
		fmt.Fprintf(&calls, "    run(make_%s(1), make_%s(10), make_%s(100))\n", name, name, name)
		want += fmt.Sprintf("%d %d %d\n", 100*total, total, 10*total)
	}
	fmt.Fprintf(&calls, "    run(Text { s: text(1) }, Text { s: text(22) }, Text { s: text(333) })\n")
	want += "28 26 27\n"
	src := `import "std/core"
import "std/io"
import "std/vec"

trait Sum { fn sum(self) -> i64 }
struct Text { s: str }
impl Sum for Text { fn sum(self) -> i64 { return self.s.len() as i64 } }
fn text(n: i64) -> str {
    var b = core.Builder.new()
    b.push("made while it is running ")
    b.push(n)
    return b.to_str()
}
` + types.String() + `
fn pass<T>(sink x: T) -> T { return x }
fn maybe<T>(sink x: T, yes: bool) -> Option<T> {
    if yes { return Option.Some(x) }
    return Option.None
}
fn second<T>(sink x: T, sink y: T, sink z: T) -> T {
    let last = pass(sink z)
    let last_small = pass(sink y) // names like those of last's buffers
    let last_large = pass(sink x)
    var v = vec.Vec<T>.new()
    v.push(sink last_large)
    v.push(sink last)
    v.push(sink last_small)
    v.swap(0, 2)
    match v.pop() {
        Option.Some(item) => { return item },
        Option.None => { panic("empty") },
    }
}
fn call<T>(f: fn() -> T) -> T { return f() }
fn run<T: Sum + Clone>(sink a: T, sink b: T, sink c: T) {
    var v = vec.Vec<T>.new()
    v.push(second(a.clone(), b.clone(), c.clone())) // a
    v.push(sink b)
    v.push(sink a)
    match maybe(sink c, true) {
        Option.Some(x) => { v.push(pass(sink x)) },
        Option.None => {},
    }
    v.swap(0, 3) // c b a a
    v.swap(1, 2) // c a b a
    io.print(v[0].sum())
    io.print(" ")
    io.print(v[1].sum())
    io.print(" ")
    io.println(call([v] || v[2].clone()).sum())
}

fn main() -> i32 {
` + calls.String() + `    return 0
}
`
	for _, release := range []bool{false, true} {
		for _, san := range append([]string{""}, sanitizerModes()...) {
			root := writeProject(t, map[string]string{"app/main.aster": src})
			opts := packageOptions(t)
			opts.Release, opts.Sanitizer = release, san
			opts.CacheDir = filepath.Join(root, "cache")
			opts.Output = filepath.Join(root, "bin")
			if _, err := driver.BuildProject(root, "app", opts); err != nil {
				t.Fatalf("release %v, sanitizer %q: %.3000s", release, san, err)
			}
			if code, out := runSanitized(t, opts.Output); code != 0 || out != want {
				t.Fatalf("release %v, sanitizer %q: exit %d, output:\n%s\nwant:\n%s", release, san, code, out, want)
			}
		}
	}
}

// What generic code calls with types of its own, in ways that a version made in another package must not mix up or miss.
var ownTypesFiles = map[string]string{
	"shelf/shelf.aster": `import "std/core"
import "std/vec"

pub struct Item { name: str, n: i64 }
fn first() -> Item { return Item { name: "a name too long to be kept in place", n: 41 } }
fn none() -> vec.Vec<Item> { return vec.Vec<Item>.new() }

fn boxed<X>(sink x: X) -> vec.Vec<X> {
    var v = vec.Vec<X>.new()
    v.push(sink x)
    return v
}
fn second<A, B>(sink a: A, sink b: B) -> B { return b }

// The type parameters of these hide the struct Item, values of which they still get from first and none.
pub fn direct<Item>(sink x: Item) -> i64 {
    var own = none()
    own.push(first())
    var given = vec.Vec<Item>.new()
    given.push(sink x)
    return own[0].n + given.len() as i64
}
pub fn through<Item>(sink x: Item) -> i64 {
    let own = boxed(boxed(first()))
    let given = boxed(boxed(sink x))
    return own[0][0].n + given[0].len() as i64
}
pub fn mixed<Item>(sink x: Item) -> i64 { return second(sink x, first()).n + 1 }

// A private generic type, whose clone, eq and hash the compiler writes.
struct Pair<X> { x: X, y: X }

pub fn pairs<T: Clone + Eq + Hash>(sink x: T) -> i64 {
    let a = Pair<i64> { x: 1, y: 2 }
    let b = Pair<T> { x: x.clone(), y: x }
    var n: i64 = 0
    if a == a.clone() && a.hash() == a.clone().hash() { n += 1 }
    if b == b.clone() && b.hash() == b.clone().hash() { n += 10 }
    return n
}

// A private generic type that keeps values of another one.
struct Slot<X> { cost: i64, item: X }
struct Queue<X> { slots: vec.Vec<Slot<X>> }
impl<X> Queue<X> {
    fn add(inout self, cost: i64, sink x: X) {
        self.slots.push(Slot<X> { cost: cost, item: x })
        let last = self.slots.len() - 1
        if self.slots[last].cost < self.slots[0].cost { self.slots.swap(0, last) }
    }
}

pub fn cheapest<T>(sink x: T) -> i64 {
    var q = Queue<usize> { slots: vec.Vec.new() }
    for i in 0..5 as usize { q.add((i * 3 % 5) as i64 + 7, i) }
    return q.slots[0].cost
}
`,
	"app/main.aster": `import "shelf"
import "std/io"

fn main() -> i32 {
    io.println(shelf.direct(5 as u8))
    io.println(shelf.direct("text"))
    io.println(shelf.through(5 as u8))
    io.println(shelf.through("text"))
    io.println(shelf.mixed(5 as u8))
    io.println(shelf.mixed("text"))
    io.println(shelf.pairs(5 as u8))
    io.println(shelf.pairs("text"))
    io.println(shelf.cheapest("text"))
    return 0
}
`,
}

func TestGenericCodeWithTypesOfItsOwn(t *testing.T) {
	t.Parallel()
	want := "42\n42\n42\n42\n42\n42\n11\n11\n7\n"
	for _, release := range []bool{false, true} {
		for _, san := range append([]string{""}, sanitizerModes()...) {
			root := writeProject(t, ownTypesFiles)
			opts := packageOptions(t)
			opts.Release, opts.Sanitizer = release, san
			opts.CacheDir = filepath.Join(root, "cache")
			opts.Output = filepath.Join(root, "bin")
			if _, err := driver.BuildProject(root, "app", opts); err != nil {
				t.Fatalf("release %v, sanitizer %q: %.3000s", release, san, err)
			}
			if code, out := runSanitized(t, opts.Output); code != 0 || out != want {
				t.Fatalf("release %v, sanitizer %q: exit %d, output:\n%s\nwant:\n%s", release, san, code, out, want)
			}
		}
	}
}

// Only shelf can name the type that its Queue keeps in a Vec, so a version of Queue's methods made by the app would call
// Vec's shared code.
func TestVersionsStayWherePrivateTypesAre(t *testing.T) {
	t.Parallel()
	root := writeProject(t, ownTypesFiles)
	if c := packageC(t, root, "app", true); strings.Contains(c, "Queue") {
		t.Error("the app has code for shelf's Queue<usize>")
	}
	c := packageC(t, root, "shelf", true)
	m := regexp.MustCompile(`static const AsterFn aster_V_shelf_M_Queue_add__usize_fns\[\] = \{ (.*) \};`).FindStringSubmatch(c)
	if m == nil || strings.Contains(m[1], ")aster_std") {
		t.Errorf("shelf's Queue<usize>.add calls %q", m)
	}
}
