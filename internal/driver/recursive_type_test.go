package driver_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"aster-lang/internal/driver"
)

// A type that contains itself by value has no finite size. These used to overflow the compiler's stack, or
// instantiate generics until it ran out of memory.
func TestTypesThatContainThemselvesAreRejected(t *testing.T) {
	cases := []struct{ name, src, want string }{
		{"directly", "struct N { v: i32, next: N }", "type N contains itself (through N.next)"},
		{"in an Option", "struct N { next: Option<N> }", "through N.next)"},
		{"in a Result", "struct N { next: Result<i32, N> }", "through N.next)"},
		{"in an enum", "enum L { Nil, Cons(L) }", "type L contains itself (through L.Cons)"},
		{"two types", "struct A { b: Option<B> }\nstruct B { a: A }", "through A.b and B.a)"},
		{"struct and enum", "enum L { Nil, Cons(C) }\nstruct C { v: i32, t: L }", "contains itself (through"},
		{"through a generic struct", "struct G<T> { v: T }\nstruct N { g: G<N> }", "through N.g and G<N>.v)"},
		{"a generic struct", "struct G<T> { v: Option<G<T>> }\nfn f(g: G<i32>) {}", "type G<i32> contains itself"},
		{"a generic struct first used in a body", "struct G<T> { v: Option<G<T>> }\nfn f() { let g: Option<G<i32>> = Option.None }", "type G<i32> contains itself"},
		{"ever larger instances", "struct G<T> { v: Ptr<G<Option<T>>> }\nfn f(g: G<i32>) {}", "larger instances of itself"},
		{"ever larger instances in a method", `struct G<T> { v: i32 }
impl<T> G<T> { fn f(self) { let g = G<Option<T>> { v: 1 } } }
fn f(g: G<i32>) {}`, "larger instances of itself"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, text, err := driver.CheckSource("neg.aster", []byte(tc.src+"\nfn main() -> i32 { return 0 }"))
			if err == nil || !strings.Contains(text, tc.want) {
				t.Fatalf("want an error containing %q, got:\n%s", tc.want, text)
			}
		})
	}
}

// The way to write a recursive type: hold the next value behind a Ptr, which its owner frees.
func TestRecursiveTypesBehindAPointer(t *testing.T) {
	const list = `
struct Node { value: i32, next: Ptr<Node> }
// Pointers may lead back to the type through other types, declared in any order.
pub struct Tree { pub left: Ptr<Option<Tree>>, pub both: Option<Ptr<Pair>> }
pub struct Pair { pub a: Tree, pub b: Tree }

pub struct List { head: Ptr<Node> }
impl Drop for List {
    fn drop(inout self) {
        unsafe {
            while !self.head.is_null() {
                let node = self.head.take()
                self.head.free()
                self.head = node.next
            }
        }
    }
}
impl List {
    pub fn push(inout self, v: i32) {
        unsafe {
            let p: Ptr<Node> = ptr_alloc(1)
            p.write(Node { value: v, next: self.head })
            self.head = p
        }
    }
    pub fn pop(inout self) -> Option<i32> {
        if self.head.is_null() { return Option.None }
        unsafe {
            let node = self.head.take()
            self.head.free()
            self.head = node.next
            return Option.Some(node.value)
        }
    }
}
pub fn empty() -> List { return List { head: ptr_null() } }
`
	const app = `import "list"
fn main() -> i32 {
    var l = list.empty()
    for i in 0..5 { l.push(i) }
    let t = list.Tree { left: ptr_null(), both: Option.None }
    match l.pop() {
        Option.Some(v) => { return v }     // the other four nodes are freed by Drop
        Option.None => { return 99 }
    }
}`
	root := t.TempDir()
	for name, src := range map[string]string{"list": list, "app": app} {
		_ = os.MkdirAll(filepath.Join(root, name), 0755)
		if err := os.WriteFile(filepath.Join(root, name, name+".aster"), []byte(src), 0644); err != nil {
			t.Fatal(err)
		}
	}
	for _, san := range append([]string{""}, sanitizerModes()...) {
		if code, out := runSanitized(t, sanitizedPackage(t, filepath.Join(root, "app"), san)); code != 4 {
			t.Fatalf("exit %d, want 4:\n%s", code, out)
		}
	}
}
