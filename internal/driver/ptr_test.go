package driver_test

import (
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
    let p: Ptr<i32> = ptr_null()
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
                    self.ptr = ptr_alloc(ncap)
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
        io.print_i32(self.id)
    }
}

struct TagVec {
    ptr: Ptr<Tag>,
    len: usize,
}

fn new_tag_vec(n: usize) -> TagVec {
    unsafe {
        let p: Ptr<Tag> = ptr_alloc(n)
        return TagVec { ptr: p, len: 0 }
    }
}

impl TagVec {
    fn push(inout self, sink t: Tag) {
        unsafe { self.ptr.add(self.len).write(sink t) }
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
    a.write(sink b.take())
    b.write(sink tmp)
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
    let p: Ptr<i32> = ptr_null()
    let q = p.add(1)
    return 0
}`, `Ptr<i32>.add() is unsafe`},
		{"alloc needs unsafe", `fn main() -> i32 {
    let p: Ptr<i32> = ptr_alloc(4)
    return 0
}`, `ptr_alloc is unsafe`},
		{"constructor needs a known type", `fn main() -> i32 {
    let p = ptr_null()
    return 0
}`, `needs a known Ptr<T> type`},
		{"read is for copy types only", `struct R { id: i32 }
impl Drop for R {
    fn drop(inout self) {}
}
fn main() -> i32 {
    let p: Ptr<R> = ptr_null()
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
    let p: Ptr<R> = ptr_null()
    let r = R { id: 1 }
    unsafe { p.write(sink r) }
    unsafe { p.write(sink r) }
    return 0
}`, `use of moved value`},
		{"unknown pointer method", `fn main() -> i32 {
    let p: Ptr<i32> = ptr_null()
    unsafe { p.deref() }
    return 0
}`, `has no method "deref"`},
		{"pointer element type must match", `fn main() -> i32 {
    let p: Ptr<i32> = ptr_null()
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
            let n: Ptr<Node> = ptr_alloc(1)
            let o: Ptr<Later> = ptr_null()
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
    let h: Ptr<Node> = ptr_null()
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
