package tests

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"aster-lang/internal/driver"
)

// In generic code Ptr.take moves the value out of the slot (§3.6), into storage of its own: the slot can then be freed
// or overwritten while the value is still in use. The cases below do that to a value passed on as an argument (to a
// sink or a let parameter), kept in a let, assigned to an element or a variable, or used as a method's receiver, and
// check that the take runs in order with the other operands. A Buffer, whose bytes live on the heap, is the case that a
// use after free corrupts outright. Res prints when it is dropped, so the output shows that every value is dropped
// once, and when.
const genericTakeProgram = `import "std/io"
import "std/mem"
import "std/vec"

struct Res { name: str, }

impl Drop for Res {
    fn drop(inout self) {
        io.print("drop ")
        io.println(self.name)
    }
}

fn res(name: str) -> Res { return Res { name: name } }
fn name_of(r: Res) -> str { return r.name }
fn blen(b: mem.Buffer) -> i32 { return b.len() as i32 }

// The slot is freed, then overwritten, after the taken value was passed on.
fn use_after_free<T>(sink x: T, p: Ptr<T>, f: borrow fn(T) -> str) {
    unsafe { p.free() }
    io.println(f(x))
}
fn use_after_write<T>(sink x: T, p: Ptr<T>, sink y: T, f: borrow fn(T) -> str) {
    unsafe { p.write(sink y) }
    io.println(f(x))
}
fn take_arg_free<T>(p: Ptr<T>, f: borrow fn(T) -> str) {
    unsafe { use_after_free(p.take(), p, f) }
}
fn take_arg_write<T>(p: Ptr<T>, sink y: T, f: borrow fn(T) -> str) {
    unsafe { use_after_write(p.take(), p, sink y, f) }
}
fn take_arg_count<T>(p: Ptr<T>, f: borrow fn(T) -> i32) -> i32 {
    unsafe { return count_after_free(p.take(), p, f) }
}
fn count_after_free<T>(sink x: T, p: Ptr<T>, f: borrow fn(T) -> i32) -> i32 {
    unsafe { p.free() }
    return f(x)
}

// A let parameter, which borrows the value instead of taking it.
fn borrow_after_free<T>(x: T, p: Ptr<T>, f: borrow fn(T) -> str) {
    unsafe { p.free() }
    io.println(f(x))
}
fn take_arg_borrowed<T>(p: Ptr<T>, f: borrow fn(T) -> str) {
    unsafe { borrow_after_free(p.take(), p, f) }
}

// The target of an assignment frees the slot, after the value was taken out of it.
fn free_and_zero<T>(p: Ptr<T>) -> usize {
    unsafe { p.free() }
    return 0
}
fn assign_elem<T>(inout v: vec.Vec<T>, p: Ptr<T>) {
    unsafe { v[free_and_zero(p)] = p.take() }
}

// The argument of a method called on the taken value frees the slot.
struct Holder<T> { ptr: Ptr<T>, }
fn free_and_make<T>(p: Ptr<Holder<T>>, sink v: T) -> T {
    unsafe { p.free() }
    return v
}
fn write_through<T>(p: Ptr<Holder<T>>, sink v: T) {
    unsafe { p.take().ptr.write(free_and_make(p, sink v)) }
}

// An earlier argument rewrites the slot, so the value taken after it is the new one.
fn rewrite<T>(p: Ptr<T>, sink y: T) -> i32 {
    unsafe {
        let old = p.take()
        p.write(sink y)
    }
    return 0
}
fn second<T>(n: i32, sink x: T) -> T { return x }
fn take_after_rewrite<T>(p: Ptr<T>, sink y: T) -> T {
    unsafe { return second(rewrite(p, sink y), p.take()) }
}

// Consumers that copy the taken value out right away: a closure's result, a ?, a variable assigned to.
fn call<T>(f: borrow fn() -> T) -> T { return f() }
fn take_in_closure<T>(p: Ptr<T>) -> T {
    unsafe { return call(|| p.take()) }
}
fn take_try<T>(p: Ptr<Option<T>>) -> Option<T> {
    unsafe { return Option.Some(p.take()?) }
}
fn take_assign<T>(sink first: T, p: Ptr<T>, f: borrow fn(T) -> str) {
    var x = first
    unsafe { x = p.take() }
    unsafe { p.free() }
    io.println(f(x))
}

// The taken value is kept in a let while the slot is freed or overwritten.
fn take_let_free<T>(p: Ptr<T>, f: borrow fn(T) -> str) {
    unsafe {
        let x = p.take()
        p.free()
        io.println(f(x))
    }
}
fn take_let_write<T>(p: Ptr<T>, sink y: T, f: borrow fn(T) -> str) {
    unsafe {
        let x = p.take()
        p.write(sink y)
        io.println(f(x))
    }
}

fn main() -> i32 {
    unsafe {
        let a: Ptr<Res> = ptr_alloc(1)
        a.write(res("a"))
        take_arg_free(a, name_of)

        let b: Ptr<Res> = ptr_alloc(1)
        b.write(res("b-old"))
        take_arg_write(b, res("b-new"), name_of)
        io.println(name_of(b.take()))
        b.free()

        let c: Ptr<mem.Buffer> = ptr_alloc(1)
        c.write(mem.new_buffer(42))
        if take_arg_count(c, blen) != 42 { return 1 }

        let d: Ptr<Res> = ptr_alloc(1)
        d.write(res("d"))
        take_let_free(d, name_of)

        let e: Ptr<Res> = ptr_alloc(1)
        e.write(res("e-old"))
        take_let_write(e, res("e-new"), name_of)
        io.println(name_of(e.take()))
        e.free()

        let g: Ptr<Res> = ptr_alloc(1)
        g.write(res("g"))
        take_arg_borrowed(g, name_of)
        io.println("after g")

        var v = vec.Vec<Res>.new()
        v.push(res("h-old"))
        let h: Ptr<Res> = ptr_alloc(1)
        h.write(res("h-new"))
        assign_elem(inout v, h)
        io.println(v[0].name)

        let slot: Ptr<Res> = ptr_alloc(1)
        let hp: Ptr<Holder<Res>> = ptr_alloc(1)
        hp.write(Holder<Res> { ptr: slot })
        write_through(hp, res("i"))
        io.println(name_of(slot.take()))
        slot.free()

        let j: Ptr<Res> = ptr_alloc(1)
        j.write(res("j-old"))
        io.println(name_of(take_after_rewrite(j, res("j-new"))))
        j.free()

        let k: Ptr<Res> = ptr_alloc(1)
        k.write(res("k"))
        io.println(name_of(take_in_closure(k)))
        k.free()

        let l: Ptr<Option<Res>> = ptr_alloc(1)
        l.write(Option.Some(res("l")))
        match take_try(l) { Option.Some(r) => { io.println(r.name) }, Option.None => {} }
        l.free()

        let m: Ptr<Res> = ptr_alloc(1)
        m.write(res("m-new"))
        take_assign(res("m-old"), m, name_of)
    }
    return 0
}
`

const genericTakeWant = `a
drop a
b-old
drop b-old
b-new
drop b-new
d
drop d
e-old
drop e-old
e-new
drop e-new
g
drop g
after g
drop h-old
h-new
i
drop i
drop j-old
j-new
drop j-new
k
drop k
l
drop l
drop m-old
m-new
drop m-new
drop h-new
`

func TestGenericTakeOwnsItsValue(t *testing.T) {
	for _, san := range append([]string{""}, sanitizerModes()...) {
		code, out := runSanitized(t, sanitizedProgram(t, genericTakeProgram, san))
		if code != 0 || hasSanitizerReport(out) || out != genericTakeWant {
			t.Fatalf("%q: exit %d, output:\n%s\nwant:\n%s", san, code, out, genericTakeWant)
		}
	}
}

const genericPtrCastsProgram = `struct Holder<T> { ptr: Ptr<T>, }

struct Box<T> { ptr: Ptr<T>, }

impl<T> Box<T> {
    fn roundtrip_holder(self, p: Ptr<Holder<T>>) -> Ptr<Holder<T>> { return p }
    fn roundtrip_pp(self, p: Ptr<Ptr<T>>) -> Ptr<Ptr<T>> { return p }
    fn swap_ptr(self, inout a: Ptr<T>, inout b: Ptr<T>) {
        let t = a
        a = b
        b = t
    }
}

fn id_holder<T>(p: Ptr<Holder<T>>) -> Ptr<Holder<T>> { return p }
fn id_pp<T>(p: Ptr<Ptr<T>>) -> Ptr<Ptr<T>> { return p }
fn swap_ptr<T>(inout a: Ptr<T>, inout b: Ptr<T>) {
    let t = a
    a = b
    b = t
}
fn swap_holder<T>(inout a: Ptr<Holder<T>>, inout b: Ptr<Holder<T>>) {
    let t = a
    a = b
    b = t
}

fn main() -> i32 {
    unsafe {
        var a: Ptr<i32> = ptr_alloc(1)
        var b: Ptr<i32> = ptr_alloc(1)
        a.write(10)
        b.write(20)

        swap_ptr(inout a, inout b)
        if a.read() != 20 || b.read() != 10 { return 1 }

        var h1: Ptr<Holder<i32>> = ptr_alloc(1)
        var h2: Ptr<Holder<i32>> = ptr_alloc(1)
        h1.write(Holder<i32> { ptr: a })
        h2.write(Holder<i32> { ptr: b })

        let h1_back: Ptr<Holder<i32>> = id_holder(h1)
        let hv1 = h1_back.take()
        if hv1.ptr.read() != 20 { return 2 }
        h1_back.write(sink hv1)

        swap_holder(inout h1, inout h2)

        let pp: Ptr<Ptr<i32>> = ptr_alloc(1)
        pp.write(a)
        let pp_back: Ptr<Ptr<i32>> = id_pp(pp)
        if pp_back.read().read() != 20 { return 4 }

        let bx = Box<i32> { ptr: a }
        let mh: Ptr<Holder<i32>> = bx.roundtrip_holder(h1)
        if mh.take().ptr.read() != 10 { return 5 }
        if h2.take().ptr.read() != 20 { return 3 }
        let mpp: Ptr<Ptr<i32>> = bx.roundtrip_pp(pp)
        if mpp.read().read() != 20 { return 6 }
        bx.swap_ptr(inout a, inout b)
        if a.read() != 10 || b.read() != 20 { return 7 }

        pp.free()
        h1.free()
        h2.free()
        a.free()
        b.free()
    }
    return 0
}
`

// The C emitted for generic Ptr parameters and return values converts pointers only where it says so, as gcc 14 and
// later require: concrete pointers passed to or returned from generic functions and instance wrappers are cast
// explicitly. Older compilers only warn, so the test makes the warning an error.
func TestGenericTakeEmitsTypeCorrectC(t *testing.T) {
	cfg := driver.ResolveCC("")
	real, err := exec.LookPath(cfg.Compiler)
	if err != nil || filepath.Base(real) == "tcc" {
		t.Skip("needs clang or gcc")
	}
	command := "exec '" + real + "' -Werror=incompatible-pointer-types"
	if cfg.Sysroot != "" {
		command += " -isysroot '" + cfg.Sysroot + "'"
	}
	cc := filepath.Join(t.TempDir(), filepath.Base(real)) // same name, so the driver passes it the same options
	if err := os.WriteFile(cc, []byte("#!/bin/sh\n"+command+" \"$@\"\n"), 0755); err != nil {
		t.Fatal(err)
	}
	rt, _ := filepath.Abs("../runtime")
	std, _ := filepath.Abs("../std")
	for _, tc := range []struct {
		name string
		src  string
		run  bool
	}{
		{"generic_take", genericTakeProgram, false},
		{"generic_ptr_casts", genericPtrCastsProgram, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			dir := filepath.Join(root, "app")
			if err := os.MkdirAll(dir, 0755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "main.aster"), []byte(tc.src), 0644); err != nil {
				t.Fatal(err)
			}
			out := filepath.Join(t.TempDir(), "app")
			if _, err := driver.BuildProject(root, "app", driver.Options{
				RuntimeDir: rt,
				StdDir:     std,
				CacheDir:   filepath.Join(t.TempDir(), "cache"),
				Output:     out,
				CC:         cc,
			}); err != nil {
				t.Fatalf("the emitted C converts pointers implicitly:\n%v", err)
			}
			if tc.run {
				if code, text := runSanitized(t, out); code != 0 {
					t.Fatalf("exit %d, output:\n%s", code, text)
				}
			}
		})
	}
}
