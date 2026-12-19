package tests

import "testing"

// In generic code Ptr.take moves the value out of the slot (§3.6), into storage of its own: the slot can then be freed
// or overwritten while the value is still in use. Each case below does that to a value passed on as an argument or kept
// in a let; a Buffer, whose bytes live on the heap, is the case that a use after free corrupts outright. Res prints
// when it is dropped, so the output shows that every value is dropped once, and when.
const genericTakeProgram = `import "std/io"
import "std/mem"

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
`

func TestGenericTakeOwnsItsValue(t *testing.T) {
	for _, san := range append([]string{""}, sanitizerModes()...) {
		code, out := runSanitized(t, sanitizedProgram(t, genericTakeProgram, san))
		if code != 0 || hasSanitizerReport(out) || out != genericTakeWant {
			t.Fatalf("%q: exit %d, output:\n%s\nwant:\n%s", san, code, out, genericTakeWant)
		}
	}
}
