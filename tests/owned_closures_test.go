package tests

import (
	"path/filepath"
	"strings"
	"testing"

	"aster-lang/internal/driver"
)

// Closures that own their captures (slice 09): created, stored, returned, moved, called and dropped. Each Res prints
// when it is dropped, so the output shows that every capture is dropped exactly once, by whoever owns it last.
const ownedClosuresProgram = `import "std/io"
import "std/core"
import "std/thread"
import "std/vec"

struct Res { name: str, }

impl Drop for Res {
    fn drop(inout self) {
        io.print("drop ")
        io.println(self.name)
    }
}

fn num(n: i64) -> str {
    var b = core.Builder.new()
    b.push(n)
    return b.to_str()
}

fn keep(sink r: Res) -> i32 {
    io.print("keep ")
    io.println(r.name)
    return 1
}

fn adder(n: i32) -> owned fn(i32) -> i32 {
    return [n] |x| x + n
}

fn double(x: i32) -> i32 {
    return x * 2
}

struct Button {
    label: str,
    on_click: owned fn(i32) -> i32,
}

fn twice(f: borrow fn(i32) -> i32, x: i32) -> i32 {
    return f(f(x))
}

fn run(sink f: once fn() -> i32) -> i32 {
    return f()
}

fn pick(first: bool, sink a: Res, sink b: Res) -> i32 {
    let f: once fn() -> i32 = [sink a, sink b, first] || {
        if first {
            return keep(sink a)
        }
        return keep(sink b) + 1
    }
    return f()
}

fn main() -> i32 {
    let add5 = adder(5)
    let a = add5(1) + twice(add5, 0)
    let r = Res { name: num(1) }
    let b = run([sink r] || keep(sink r))
    let unused = Res { name: num(2) }
    let never: once fn() -> i32 = [sink unused] || keep(sink unused)
    let tag = num(3)
    let btn = Button { label: "ok", on_click: [tag] |x| {
        io.println(tag)
        return x * 2
    } }
    let c = btn.on_click(21)
    var fs: vec.Vec<owned fn(i32) -> i32> = vec.Vec.new()
    fs.push(adder(1))
    fs.push(double)
    let d = fs[1](10)
    let e = pick(false, Res { name: num(4) }, Res { name: num(5) })
    let held = Res { name: num(6) }
    let h = thread.spawn([sink held] || keep(sink held))
    let f = h.join()
    io.println("end")
    return a + b + c + d + e + f
}
`

const ownedClosuresOutput = `keep 1
drop 1
3
keep 5
drop 5
drop 4
keep 6
drop 6
end
drop 2
`

func TestOwnedClosures(t *testing.T) {
	code, out, errOut := buildProjectAndRun(t, ownedClosuresProgram)
	// 16 + 1 + 42 + 20 + 2 + 1
	if code != 82 || out != ownedClosuresOutput {
		t.Fatalf("exit %d, output %q, stderr %q", code, out, errOut)
	}
}

func TestOwnedClosuresUnderSanitizers(t *testing.T) {
	for _, san := range requireSanitizers(t) {
		code, out := runSanitized(t, sanitizedProgram(t, ownedClosuresProgram, san))
		if code != 82 || !strings.HasPrefix(out, "keep 1\n") {
			t.Fatalf("%s: exit %d, output %q", san, code, out)
		}
	}
}

func TestOwnedClosureErrors(t *testing.T) {
	const pre = "struct R { s: str }\nfn mk() -> R { return R { s: \"r\" } }\nfn take(sink r: R) -> i32 { return 1 }\nfn peek(r: R) -> i32 { return 1 }\n"
	cases := []struct{ name, src, want string }{
		{"a capture missing from the list", `fn main() -> i32 { let r = mk()
 let f: owned fn() -> i32 = [] || peek(r)
 return 0 }`, `the closure uses "r": add it to its capture list`},
		{"no list for a closure that captures", `fn main() -> i32 { let r = mk()
 let f: owned fn() -> i32 = || peek(r)
 return 0 }`, "must say how it captures"},
		{"moving without sink", `fn main() -> i32 { let r = mk()
 let f: once fn() -> i32 = [r] || take(sink r)
 return 0 }`, "write `sink r` to move it into the closure"},
		{"using a variable moved into a closure", `fn main() -> i32 { let r = mk()
 let f: once fn() -> i32 = [sink r] || take(sink r)
 return peek(r) }`, `use of moved value "r"`},
		{"calling a once fn twice", `fn main() -> i32 { let r = mk()
 let f: once fn() -> i32 = [sink r] || take(sink r)
 return f() + f() }`, `use of moved value "f"`},
		{"an owned fn moving its capture out", `fn main() -> i32 { let r = mk()
 let f: owned fn() -> i32 = [sink r] || take(sink r)
 return 0 }`, "make the closure a once fn"},
		{"an owned fn changing its capture", `fn main() -> i32 { var n = 0
 let f: owned fn() -> i32 = [n] || { n += 1
 return n }
 return 0 }`, "an owned fn cannot change what it captured"},
		{"a once fn as a borrow fn", `fn call(f: borrow fn() -> i32) -> i32 { return f() }
fn main() -> i32 { let f: once fn() -> i32 = || 1
 return call(f) }`, "may be called more than once"},
		{"copying a closure", `fn main() -> i32 { let f: owned fn() -> i32 = || 1
 let g = f
 return f() }`, `use of moved value "f"`},
		{"capturing a borrowed parameter by sink", `fn g(r: R) -> owned fn() -> i32 { return [sink r] || peek(r) }
fn main() -> i32 { return 0 }`, `cannot move out of borrowed parameter "r"`},
		{"a capture list with no known type", `fn main() -> i32 { let r = mk()
 let f = [sink r] || take(sink r)
 return 0 }`, "needs a known owned fn or once fn type"},
		{"capturing a slice", `fn main() -> i32 { let s: Slice<i32> = [1]
 let f: owned fn() -> i32 = [s] || s[0]
 return 0 }`, `cannot capture the slice "s"`},
		{"returning an owned fn that mentions a type parameter", `fn g<T>(sink f: owned fn() -> T) -> owned fn() -> T { return f }
fn main() -> i32 { return 0 }`, "owned fn() -> T cannot be used here yet"},
		{"storing one in a field", `struct Lazy<T> { f: once fn() -> T }
fn main() -> i32 { return 0 }`, "once fn() -> T cannot be used here yet"},
		{"a parameter holding one", `fn g<T>(f: Option<owned fn(T)>) -> i32 { return 1 }
fn main() -> i32 { return 0 }`, "cannot be used here yet"},
		{"passing one where the type parameters differ", `fn inner<A, B>(sink a: A, sink f: once fn(sink A) -> B) -> B { return f(sink a) }
fn outer<T>(sink x: T, sink f: once fn(sink T) -> i64) -> i64 { return inner(sink x, sink f) }
fn main() -> i32 { return 0 }`, "their type parameters are in different places"},
		{"forwarding a borrow fn where the type parameters differ", `fn inner<A, B>(a: A, f: borrow fn(A) -> B) -> B { return f(a) }
fn outer<T>(x: T, f: borrow fn(T) -> i64) -> i64 { return inner(x, f) }
fn main() -> i32 { return 0 }`, "their type parameters are in different places"},
		{"a variable to a generic method", `struct B<T> { v: T }
impl<T> B<T> { fn on(self, sink f: once fn(T) -> T) -> T { return f(self.v) } }
fn main() -> i32 { let b = B<i64> { v: 1 }
 let f: once fn(i64) -> i64 = |x| x
 b.on(sink f)
 return 0 }`, "write a closure expression instead"},
		{"a named function to a generic method", `struct B<T> { v: T }
impl<T> B<T> { fn on(self, f: owned fn(T) -> i64) -> i64 { return f(self.v) } }
fn inc(x: i64) -> i64 { return x + 1 }
fn main() -> i32 { let b = B<i64> { v: 1 }
 b.on(inc)
 return 0 }`, "write a closure expression instead"},
		{"a trait method with one that mentions Self", `trait Mk { fn mk(self) -> owned fn() -> Self }
fn main() -> i32 { return 0 }`, "cannot take or return an owned fn or once fn type that mentions Self"},
		{"a method returning one", `struct B<T> { v: T }
impl<T> B<T> { fn f(sink self) -> once fn() -> T { return || panic("no") } }
fn main() -> i32 { return 0 }`, "once fn() -> T cannot be used here yet"},
		{"calling a once fn held in a field", `struct S { f: once fn() -> i32 }
fn main() -> i32 { let s = S { f: || 1 }
 return s.f() }`, "partial move"},
		{"a closure moving a variable another argument uses", `fn both(r: R, sink f: once fn() -> i32) -> i32 { return f() }
fn main() -> i32 { let r = mk()
 return both(r, [sink r] || take(sink r)) }`, `cannot pass "r" as sink while it is already passed as let`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := writeProject(t, map[string]string{"app/main.aster": pre + tc.src + "\n"})
			err := driver.CheckProject(root, "app", packageOptions(t))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want an error with %q", err, tc.want)
			}
		})
	}
}

// Owned closure types cross packages: in a pub function's result and a pub struct's field.
func TestOwnedClosuresAcrossPackages(t *testing.T) {
	root := writeProject(t, map[string]string{
		"lib/lib.aster": `pub struct Counter { pub step: i32, pub next: owned fn(i32) -> i32 }
pub fn adder(n: i32) -> owned fn(i32) -> i32 { return [n] |x| x + n }
pub fn counter(step: i32) -> Counter { return Counter { step: step, next: adder(step) } }
pub fn later(s: str) -> once fn() -> str { return [s] || s }
`,
		"app/main.aster": `import "lib"
fn main() -> i32 {
    let c = lib.counter(3)
    let f = lib.adder(4)
    let g = lib.later("abc")
    let s = g()
    return c.next(10) + f(1) + s.len() as i32
}
`,
	})
	out := filepath.Join(root, "bin")
	opts := packageOptions(t)
	opts.Output = out
	if _, err := driver.BuildProject(root, "app", opts); err != nil {
		t.Fatal(err)
	}
	if code := runBin(t, out); code != 21 {
		t.Fatalf("exit %d, want 21", code)
	}
}
