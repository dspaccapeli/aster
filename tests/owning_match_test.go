package tests

import (
	"path/filepath"
	"strings"
	"testing"

	"aster-lang/internal/driver"
)

// A match owns what it matches when given a variable with `match sink x` or a value nothing else owns: each arm
// owns its payload, may move it, and drops it otherwise. Also a generic enum with a Drop of its own.
const owningMatchProgram = `import "std/io"
import "std/core"
import "std/vec"

struct Res { name: str, }

impl Drop for Res {
    fn drop(inout self) {
        io.print("drop ")
        io.println(self.name)
    }
}

enum Slot<T> { Empty, Full(T), }

impl<T> Drop for Slot<T> {
    fn drop(inout self) {
        match self {
            Slot.Empty => { io.println("slot empty") },
            Slot.Full(v) => { io.println("slot full") },
        }
    }
}

fn num(n: i64) -> str {
    var b = core.Builder.new()
    b.push(n)
    return b.to_str()
}

fn make(n: i64) -> Option<Res> {
    if n == 0 {
        return Option.None
    }
    return Option.Some(Res { name: num(n) })
}

fn keep(sink r: Res) {
    io.print("keep ")
    io.println(r.name)
}

fn unwrap_or<T>(sink o: Option<T>, sink d: T) -> T {
    match sink o {
        Option.Some(v) => { return v },
        Option.None => { return d },
    }
}

fn early(n: i64) -> i32 {
    match make(n) {
        Option.Some(r) => { return 7 },
        Option.None => {},
    }
    return 0
}

fn hold<T>(sink s: Slot<T>) -> i32 {
    return 1
}

fn fill<T>(sink x: T) -> Slot<T> {
    return Slot.Full(x)
}

fn main() -> i32 {
    let a = make(1)
    match sink a {
        Option.Some(r) => keep(sink r),
        Option.None => {},
    }
    match make(2) {
        Option.Some(r) => { io.println(r.name) },
        _ => {},
    }
    let c = make(3)
    match sink c {
        _ => { io.println("ignored") },
    }
    var v: vec.Vec<Res> = vec.Vec.new()
    match make(4) {
        Option.Some(r) => v.push(sink r),
        Option.None => {},
    }
    let n = early(6)
    let d = unwrap_or(make(0), Res { name: "default" })
    let e = unwrap_or(make(5), Res { name: "unused" })
    let s: Slot<str> = Slot.Empty
    let h = hold(fill(num(8))) + hold(sink s)
    io.println("end")
    return v.len() as i32 + n + h
}
`

const owningMatchOutput = `keep 1
drop 1
2
drop 2
ignored
drop 3
drop 6
drop unused
slot full
slot empty
end
drop 5
drop default
drop 4
`

func TestOwningMatch(t *testing.T) {
	t.Parallel()
	code, out, errOut := buildProjectAndRun(t, owningMatchProgram)
	if code != 10 || out != owningMatchOutput {
		t.Fatalf("exit %d, output %q, stderr %q", code, out, errOut)
	}
}

func TestOwningMatchUnderSanitizers(t *testing.T) {
	t.Parallel()
	for _, san := range requireSanitizers(t) {
		code, out := runSanitized(t, sanitizedProgram(t, owningMatchProgram, san))
		if code != 10 || !strings.HasPrefix(out, "keep 1\n") {
			t.Fatalf("%s: exit %d, output %q", san, code, out)
		}
	}
}

func TestOwningMatchErrors(t *testing.T) {
	t.Parallel()
	const res = "struct R { s: str }\nfn make() -> Option<R> { return Option.None }\nfn take(sink r: R) {}\n"
	cases := []struct{ name, src, want string }{
		{"use after match sink", `fn main() -> i32 { let o = make()
 match sink o { Option.Some(r) => take(sink r), Option.None => {} }
 match o { _ => {} }
 return 0 }`, `use of moved value "o"`},
		{"match sink of a field", `struct W { o: Option<R> }
fn main() -> i32 { let w = W { o: make() }
 match sink w.o { _ => {} }
 return 0 }`, "match sink takes a variable"},
		{"match sink of a borrowed parameter", `fn f(o: Option<R>) { match sink o { _ => {} } }
fn main() -> i32 { return 0 }`, `cannot move out of borrowed parameter "o"`},
		{"a borrowing match cannot move", `fn main() -> i32 { let o = make()
 match o { Option.Some(r) => take(sink r), Option.None => {} }
 return 0 }`, "write `match sink` to give that value to the match"},
		{"match sink of a variable from outside the loop", `fn main() -> i32 { let o = make()
 while true { match sink o { _ => {} } }
 return 0 }`, `cannot move variable "o" defined outside loop`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := writeProject(t, map[string]string{"app/main.aster": res + tc.src + "\n"})
			err := driver.CheckProject(root, "app", packageOptions(t))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want an error with %q", err, tc.want)
			}
		})
	}
}

// A pub generic enum with Drop, used by another package, concretely and from its generic code.
func TestGenericEnumDropAcrossPackages(t *testing.T) {
	t.Parallel()
	root := writeProject(t, map[string]string{
		"lib/lib.aster": `import "std/io"
pub enum Slot<T> { Empty, Full(T), }
impl<T> Drop for Slot<T> {
    fn drop(inout self) { io.println("slot") }
}
pub fn fill<T>(sink x: T) -> Slot<T> { return Slot.Full(x) }
`,
		"app/main.aster": `import "lib"
fn hold<T>(sink s: lib.Slot<T>) -> i32 { return 1 }
fn main() -> i32 {
    let a: lib.Slot<i32> = lib.Slot.Full(1)
    return hold(lib.fill("x")) + hold(sink a) + 1
}
`,
	})
	out := filepath.Join(root, "bin")
	opts := packageOptions(t)
	opts.Output = out
	if _, err := driver.BuildProject(root, "app", opts); err != nil {
		t.Fatal(err)
	}
	if code := runBin(t, out); code != 3 {
		t.Fatalf("exit %d, want 3", code)
	}
}
