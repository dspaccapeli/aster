package tests

import (
	"path/filepath"
	"strings"
	"testing"

	"aster-lang/internal/driver"
)

func checkSource(t *testing.T, src string) (any, string, error) {
	t.Helper()
	return driver.CheckSource("neg.aster", []byte(src))
}

// ptrProgram builds growable vectors out of Ptr<T> alone: one for i32, one for a move-only type
// with Drop (whose elements must each be dropped exactly once), and a generic swap that works on
// any element type through its type information. It returns 42 when every check holds.
const ptrProgram = `
import "std/io"

struct IntVec {
    ptr: Ptr<i32>,
    len: usize,
    cap: usize,
}

fn new_int_vec() -> IntVec {
    let p = Ptr<i32>.null()
    return IntVec { ptr: p, len: 0, cap: 0 }
}

impl IntVec {
    fn push(inout self, v: i32) {
        unsafe {
            if self.len == self.cap {
                var ncap: usize = self.cap * 2
                if ncap == 0 {
                    ncap = 4
                }
                if self.cap == 0 {
                    self.ptr = Ptr<i32>.alloc(ncap)
                } else {
                    self.ptr = self.ptr.realloc(ncap)
                }
                self.cap = ncap
            }
            self.ptr.add(self.len).write(v)
        }
        self.len += 1
    }

    fn get(self, i: usize) -> i32 {
        if i >= self.len {
            panic("IntVec index out of bounds")
        }
        unsafe { return self.ptr.add(i).read() }
    }
}

impl Drop for IntVec {
    fn drop(inout self) {
        unsafe { self.ptr.free() }
    }
}

// An owning vector of a Drop type.
struct Tag { id: i32 }
impl Drop for Tag {
    fn drop(inout self) {
        io.print(self.id)
    }
}

struct TagVec {
    ptr: Ptr<Tag>,
    len: usize,
}

fn new_tag_vec(n: usize) -> TagVec {
    unsafe {
        let p = Ptr<Tag>.alloc(n)
        return TagVec { ptr: p, len: 0 }
    }
}

impl TagVec {
    fn push(inout self, sink t: Tag) {
        unsafe { self.ptr.add(self.len).write(t) }
        self.len += 1
    }

    // Moves the last element out; the caller owns it.
    fn pop(inout self) -> Tag {
        self.len -= 1
        unsafe { return self.ptr.add(self.len).take() }
    }
}

impl Drop for TagVec {
    fn drop(inout self) {
        var i: usize = 0
        unsafe {
            while i < self.len {
                self.ptr.add(i).drop_in_place()
                i += 1
            }
            self.ptr.free()
        }
    }
}

// Works for every T, including move-only ones, because it only moves bits.
unsafe fn swap<T>(a: Ptr<T>, b: Ptr<T>) {
    let tmp = a.take()
    a.write(b.take())
    b.write(tmp)
}

unsafe fn zero_pair<T>(a: Ptr<T>, n: usize) -> bool {
    return a.add(n).is_null()
}

fn main() -> i32 {
    var v = new_int_vec()
    var i: i32 = 0
    while i < 20 {
        v.push(i * 2)
        i += 1
    }
    var sum: i32 = 0
    var j: usize = 0
    while j < v.len {
        sum += v.get(j)
        j += 1
    }
    // 2 * (0 + 1 + ... + 19) = 380
    if sum != 380 || v.cap != 32 {
        return 1
    }

    unsafe { swap(v.ptr, v.ptr.add(19)) }
    if v.get(0) != 38 || v.get(19) != 0 {
        return 2
    }

    var tags = new_tag_vec(4)
    tags.push(Tag { id: 1 })
    tags.push(Tag { id: 2 })
    tags.push(Tag { id: 3 })
    unsafe { swap(tags.ptr, tags.ptr.add(2)) }     // tags: 3 2 1
    let last = tags.pop()                           // takes the 1; 3 and 2 remain
    if last.id != 1 {
        return 3
    }
    io.println("")
    return 42
}
`

func TestPtrVectorsRunAndDropCorrectly(t *testing.T) {
	for _, san := range append([]string{""}, sanitizerModes()...) {
		name := san
		if name == "" {
			name = "plain"
		}
		t.Run(name, func(t *testing.T) {
			bin := sanitizedProgram(t, ptrProgram, san)
			code, out := runSanitized(t, bin)
			if code != 42 {
				t.Fatalf("exit code = %d, want 42\n%s", code, out)
			}
			if san != "" && strings.Contains(out, "ERROR:") {
				t.Fatalf("sanitizer report:\n%s", out)
			}
			// `last` (1) is declared after `tags`, so it drops first; then the remaining elements of
			// `tags` (3, 2) drop in index order. Every Tag is dropped exactly once.
			if !strings.HasPrefix(out, "\n132") {
				t.Fatalf("unexpected drop output %q, want it to start with \"\\n132\"", out)
			}
		})
	}
}

func TestPtrRejections(t *testing.T) {
	cases := []struct{ name, src, wantErr string }{
		{"operations need unsafe", `fn main() -> i32 {
    let p = Ptr<i32>.null()
    let q = p.add(1)
    return 0
}`, `Ptr<i32>.add() is unsafe`},
		{"alloc needs unsafe", `fn main() -> i32 {
    let p = Ptr<i32>.alloc(4)
    return 0
}`, `Ptr<i32>.alloc() is unsafe`},
		{"constructor needs a known type", `fn main() -> i32 {
    let p = Ptr.null()
    return 0
}`, `write Ptr<Type>.null(...)`},
		{"alloc in a safe function on a generic element", `fn f<T>() -> Ptr<T> { return Ptr<T>.alloc(1) }
fn main() -> i32 { return 0 }`, `Ptr<T>.alloc() is unsafe`},
		{"alloc counts in usize", `fn main() -> i32 {
    let n: i64 = 4
    unsafe { let p = Ptr<i32>.alloc(n) }
    return 0
}`, `argument 1 to "alloc" has type i64, expected usize`},
		{"alloc without a count", `fn main() -> i32 {
    unsafe { let p = Ptr<i32>.alloc() }
    return 0
}`, `function "alloc" expects 1 argument(s), got 0`},
		{"null takes nothing", `fn main() -> i32 {
    let p = Ptr<i32>.null(0)
    return 0
}`, `function "null" expects 0 argument(s), got 1`},
		{"a constructor for another element type", `fn main() -> i32 {
    let p: Ptr<i32> = Ptr<i64>.null()
    return 0
}`, `Ptr<i64>`},
		{"a constructor called on a value", `fn main() -> i32 {
    let p = Ptr<i32>.null()
    unsafe { let q = p.alloc(1) }
    return 0
}`, `type Ptr<i32> has no method "alloc"`},
		{"an operation called on the type", `fn main() -> i32 {
    unsafe { let p = Ptr<i32>.add(1) }
    return 0
}`, `type Ptr<i32> has no function "add"`},
		{"two element types", `fn main() -> i32 {
    let p = Ptr<i32, i64>.null()
    return 0
}`, `Ptr expects 1 type argument, got 2`},
		{"a pointer to a slice", `fn main() -> i32 {
    let p = Ptr<Slice<i32>>.null()
    return 0
}`, `cannot be stored behind a Ptr`},

		// The spellings that these replaced.
		{"ptr_alloc", `fn main() -> i32 {
    unsafe { let p: Ptr<i32> = ptr_alloc(4) }
    return 0
}`, `it is now written Ptr<i32>.alloc(n)`},
		{"ptr_null with no known type", `fn main() -> i32 {
    let p = ptr_null()
    return 0
}`, `it is now written Ptr<T>.null()`},
		{"rawptr", `fn f(p: rawptr) {}
fn main() -> i32 { return 0 }`, `an untyped pointer is now written Ptr<unit>`},
		{"read is for copy types only", `struct R { id: i32 }
impl Drop for R {
    fn drop(inout self) {}
}
fn main() -> i32 {
    let p = Ptr<R>.null()
    unsafe { let r = p.read() }
    return 0
}`, `only allowed for @copy element types`},
		{"read is not allowed on a generic element", `unsafe fn f<T>(p: Ptr<T>) {
    let x = p.read()
}
fn main() -> i32 { return 0 }`, `only allowed for @copy element types`},
		{"write moves its argument", `struct R { id: i32 }
impl Drop for R {
    fn drop(inout self) {}
}
fn main() -> i32 {
    let p = Ptr<R>.null()
    let r = R { id: 1 }
    unsafe { p.write(r) }
    unsafe { p.write(r) }
    return 0
}`, `use of moved value`},
		{"unknown pointer method", `fn main() -> i32 {
    let p = Ptr<i32>.null()
    unsafe { p.deref() }
    return 0
}`, `has no method "deref"`},
		{"pointer element type must match", `fn main() -> i32 {
    let p = Ptr<i32>.null()
    unsafe { p.write(true) }
    return 0
}`, `has type bool, expected i32`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, diagText, err := checkSource(t, tc.src)
			if err == nil {
				t.Fatalf("expected compile error containing %q, but it compiled", tc.wantErr)
			}
			if !strings.Contains(diagText, tc.wantErr) {
				t.Fatalf("expected error containing %q, got:\n%s", tc.wantErr, diagText)
			}
		})
	}
}

// A struct may hold a Ptr to itself, or to a type declared after it.
func TestPtrSelfReferentialAndForwardTypes(t *testing.T) {
	src := `
struct Node {
    v: i32,
    next: Ptr<Node>,
    other: Ptr<Later>,
}
struct Later { n: i32 }

struct Stack { head: Ptr<Node> }

impl Stack {
    fn push(inout self, v: i32) {
        unsafe {
            let n = Ptr<Node>.alloc(1)
            let o = Ptr<Later>.null()
            n.write(Node { v: v, next: self.head, other: o })
            self.head = n
        }
    }

    fn pop(inout self) -> i32 {
        unsafe {
            let n = self.head
            let node = n.take()
            self.head = node.next
            n.free()
            return node.v
        }
    }

    fn is_empty(self) -> bool { return self.head.is_null() }
}

fn new_stack() -> Stack {
    let h = Ptr<Node>.null()
    return Stack { head: h }
}

fn main() -> i32 {
    var s = new_stack()
    s.push(10)
    s.push(20)
    s.push(12)
    var total: i32 = 0
    while !s.is_empty() {
        total += s.pop()
    }
    return total
}
`
	code, out := buildAndRun(t, src)
	if code != 42 {
		t.Fatalf("exit code = %d, want 42\n%s", code, out)
	}
}

// What an opaque pointer cannot do, whether or not a unit value, which takes a byte, would allow it.
func TestOpaquePtrHasNoElements(t *testing.T) {
	for _, op := range []string{"add(1)", "read()", "take()", "write(v)", "drop_in_place()", "free()", "realloc(2)", "copy_from(p, 1)", "as_slice(1)", "as_raw()", "type_info()"} {
		t.Run(op, func(t *testing.T) {
			name, _, _ := strings.Cut(op, "(")
			want := name + "() is not available on Ptr<unit>"
			_, diagText, err := checkSource(t, "fn f(p: Ptr<unit>, v: unit) { unsafe { p."+op+" } }\nfn main() -> i32 { return 0 }")
			if err == nil || !strings.Contains(diagText, want) {
				t.Fatalf("expected error containing %q, got:\n%s", want, diagText)
			}
		})
	}
	for _, tc := range []struct{ name, src, wantErr string }{
		{"alloc", "unsafe { let p = Ptr<unit>.alloc(8) }", "alloc() is not available on Ptr<unit>"},
		{"alloc where the type is known", "unsafe { let p: Ptr<unit> = Ptr.alloc(8) }", "alloc() is not available on Ptr<unit>"},
		{"as_str", "let p = Ptr<unit>.null()\n    unsafe { let s = p.as_str(1) }", "only a Ptr<u8> can be viewed as a str"},
		{"a typed pointer where an opaque one is expected", "let p: Ptr<unit> = Ptr<i32>.null()", "Ptr<i32>"},
		{"an opaque pointer where a typed one is expected", "let p: Ptr<i32> = Ptr<unit>.null()", "Ptr<unit>"},
		{"compared with a typed pointer", "let same = Ptr<unit>.null() == Ptr<i32>.null()", "matching operand types"},
		{"erased outside unsafe", "let p = Ptr<i32>.null().as_raw()", "Ptr<i32>.as_raw() is unsafe"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, diagText, err := checkSource(t, "fn main() -> i32 {\n    "+tc.src+"\n    return 0\n}\n")
			if err == nil || !strings.Contains(diagText, tc.wantErr) {
				t.Fatalf("expected error containing %q, got:\n%s", tc.wantErr, diagText)
			}
		})
	}
}

// ptrStaticFiles makes pointers with Ptr<T>.alloc and Ptr<T>.null in concrete and generic code of two packages: to
// types of either package, to types built from a type parameter, and with T = unit, whose values generic code stores
// like any others. Every Tag is dropped once.
var ptrStaticFiles = map[string]string{
	"lib/lib.aster": `import "std/io"

pub struct Tag { pub id: i32 }
impl Drop for Tag {
    fn drop(inout self) {
        io.print("-")
        io.print(self.id)
    }
}

// A value kept in memory of its own, which its Drop frees.
pub struct Cell<T> { p: Ptr<T>, spare: Ptr<Option<T>> }
impl<T> Cell<T> {
    pub fn new(sink v: T) -> Cell<T> {
        unsafe {
            let p = Ptr<T>.alloc(1)
            p.write(v)
            return Cell<T> { p: p, spare: Ptr.null() }
        }
    }
    // Moves the value through a slot of another type.
    pub fn cycle(inout self) {
        unsafe {
            if self.spare.is_null() { self.spare = Ptr.alloc(1) }
            self.spare.write(Option.Some(self.p.take()))
            match self.spare.take() {
                Option.Some(v) => self.p.write(v)
                Option.None => panic("lost")
            }
        }
    }
    pub fn swap(inout self, sink v: T) -> T {
        unsafe {
            let old = self.p.take()
            self.p.write(v)
            return old
        }
    }
}
impl<T> Drop for Cell<T> {
    fn drop(inout self) {
        unsafe {
            self.p.drop_in_place()
            self.p.free()
            self.spare.free()
        }
    }
}

pub fn nothing<T>(like: T) -> Ptr<T> { return Ptr<T>.null() }
pub unsafe fn room<T>(like: T, n: usize) -> Ptr<T> { return Ptr.alloc(n) }
`,
	"app/main.aster": `import "lib"
import "std/io"

struct Pair { a: i64, b: u8 }
struct Slots { tags: Ptr<lib.Tag>, next: Ptr<Slots> }

fn is_null(p: Ptr<Pair>) -> bool { return p.is_null() }
fn none() -> Ptr<Pair> { return Ptr.null() }

fn main() -> i32 {
    unsafe {
        let pairs = Ptr<Pair>.alloc(3)
        for i in 0..3 { pairs.add(i as usize).write(Pair { a: i as i64, b: 7 }) }
        let last = pairs.add(2).take()
        io.println(last.a + (last.b as i64))
        pairs.free()

        let slots = Slots { tags: Ptr<lib.Tag>.alloc(2), next: Ptr.null() }
        slots.tags.write(lib.Tag { id: 1 })
        slots.tags.add(1).write(lib.Tag { id: 2 })
        slots.tags.add(1).drop_in_place()
        slots.tags.drop_in_place()
        slots.tags.free()
        io.println(slots.next.is_null())

        let table = Ptr<Ptr<i32>>.alloc(1)
        table.write(Ptr<i32>.null())
        io.println(table.read().is_null())
        table.free()

        let more = lib.room(last.a, 2)
        more.add(1).write(9)
        io.println(more.add(1).read())
        more.free()
    }
    io.println(is_null(Ptr.null()) && none().is_null() && lib.nothing("x").is_null())
    io.println(none() == Ptr<Pair>.null())

    var c = lib.Cell<lib.Tag>.new(lib.Tag { id: 3 })
    c.cycle()
    c.swap(lib.Tag { id: 4 })
    io.println("")
    var s = lib.Cell<str>.new("text")
    s.cycle()
    io.println(s.swap(""))
    var v = lib.Cell<unit>.new(io.print("void "))
    v.cycle()
    let old = v.swap(io.println("again"))
    return 0
}
`,
}

const ptrStaticWant = "9\n-2-1true\ntrue\n9\ntrue\ntrue\n-3\ntext\nvoid again\n-4"

// opaquePtrProgram keeps C's memory behind Ptr<unit>: null and equality, a typed pointer that becomes opaque, in a
// container and in generic code, and a typed pointer that C gives back for it.
const opaquePtrProgram = `import "std/io"
import "std/mem"
import "std/vec"

extern "C" fn memcpy(dst: Ptr<i64>, src: Ptr<unit>, n: usize) -> Ptr<unit>

struct Held<T> { v: T }
fn hold<T>(sink v: T) -> Held<T> { return Held<T> { v: v } }

fn main() -> i32 {
    let none = Ptr<unit>.null()
    io.println(none.is_null() && none == Ptr<unit>.null())
    unsafe {
        let from = Ptr<i64>.alloc(1)
        let to = Ptr<i64>.alloc(1)
        from.write(42)
        let raw = from.as_raw()
        io.println(raw == from.as_raw() && raw != to.as_raw() && raw != none)
        io.println(memcpy(to, raw, 8) == to.as_raw())
        io.println(to.read())

        var all = vec.Vec<Ptr<unit>>.new()
        all.push(raw)
        all.push(hold(to.as_raw()).v)
        all.push(mem.alloc(16))
        for p in all { mem.free(p) }
    }
    return 0
}
`

const opaquePtrWant = "true\ntrue\ntrue\n42\n"

func TestPtrStaticsAndOpaquePtr(t *testing.T) {
	programs := []struct {
		name  string
		files map[string]string
		want  string
	}{
		{"statics", ptrStaticFiles, ptrStaticWant},
		{"opaque", map[string]string{"app/main.aster": opaquePtrProgram}, opaquePtrWant},
	}
	for _, p := range programs {
		root := writeProject(t, p.files)
		for _, san := range append([]string{""}, sanitizerModes()...) {
			t.Run(p.name+"/"+san, func(t *testing.T) {
				code, out := runSanitized(t, sanitizedPackage(t, filepath.Join(root, "app"), san))
				if code != 0 || out != p.want {
					t.Fatalf("exit %d, output %q, want %q", code, out, p.want)
				}
			})
		}
	}
}

// A size in bytes that does not fit is a panic at the line of the alloc or realloc, whether the element's size is known
// when compiling or only when running.
func TestPtrAllocOverflowPanics(t *testing.T) {
	for _, tc := range []struct{ name, src string }{
		{"concrete", "let p = Ptr<i64>.alloc(n)"},
		{"realloc", "let p = Ptr<i64>.null().realloc(n)"},
		{"generic", "let p = room(1 as i64, n)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := "unsafe fn room<T>(like: T, n: usize) -> Ptr<T> { return Ptr<T>.alloc(n) }\nfn main() -> i32 {\n    let n: usize = 0x2000_0000_0000_0001\n    unsafe { " + tc.src + " }\n    return 0\n}\n"
			line := "4"
			if tc.name == "generic" {
				line = "1"
			}
			code, out := buildAndRun(t, src)
			if want := ":" + line + ": allocation too large"; code == 0 || !strings.Contains(out, want) {
				t.Fatalf("exit %d, output %q, want a panic with %q", code, out, want)
			}
		})
	}
}

func TestOldVoidTypeSpelling(t *testing.T) {
	for _, src := range []string{"fn f() -> void {}", "fn f(p: Ptr<void>) {}", "fn f(x: Option<void>) {}"} {
		_, diagText, err := checkSource(t, src+"\nfn main() -> i32 { return 0 }")
		if err == nil || !strings.Contains(diagText, "the unit type is now written unit") {
			t.Errorf("%s: want the rename diagnostic, got %q", src, diagText)
		}
	}
}
