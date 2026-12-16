package driver_test

import (
	"strings"
	"testing"

	"aster-lang/internal/driver"
)

// forkJoinProgram sorts in parallel with thread.join over halves from core.split_at, changes a Vec through its view,
// and fills results from two threads through captured variables.
const forkJoinProgram = `
import "std/core"
import "std/io"
import "std/thread"
import "std/vec"

fn insertion(inout s: Slice<i64>) {
    for i in 1..s.len() {
        var j = i
        while j > 0 && s[j - 1] > s[j] {
            let t = s[j]
            s[j] = s[j - 1]
            s[j - 1] = t
            j -= 1
        }
    }
}

// Moves the elements smaller than the last one before it, and returns where that one ends up.
fn partition(inout s: Slice<i64>) -> usize {
    let n = s.len()
    let pivot = s[n - 1]
    var k: usize = 0
    for i in 0..n - 1 {
        if s[i] < pivot {
            let t = s[i]
            s[i] = s[k]
            s[k] = t
            k += 1
        }
    }
    s[n - 1] = s[k]
    s[k] = pivot
    return k
}

fn psort(inout s: Slice<i64>) {
    if s.len() <= 16 {
        insertion(inout s)
        return
    }
    let mid = partition(inout s)
    core.split_at(inout s, mid, |lo, rest| {
        core.split_at(inout rest, 1, |pivot, hi| {
            thread.join(|| psort(inout lo), || psort(inout hi))
        })
    })
}

fn sum(s: Slice<i64>) -> i64 {
    var t: i64 = 0
    for x in s { t += x }
    return t
}

fn main() -> i32 {
    var v = vec.Vec<i64>.new()
    var x: i64 = 12345
    for i in 0..20000 {
        x = (x * 1103515245 + 12345) % 2147483648
        v.push(x % 1000)
    }
    let before = sum(v.as_slice())
    psort(inout v.as_slice())
    for i in 1..v.len() {
        if v[i - 1] > v[i] {
            io.println("unsorted")
            return 1
        }
    }
    if sum(v.as_slice()) != before {
        return 2
    }

    // Each closure writes its own variable; both read v.
    var lo: i64 = 0
    var hi: i64 = 0
    thread.join(|| { lo = v[0] }, || { hi = v[v.len() - 1] })
    io.println(lo)
    io.println(hi)

    // Halves of text, changed at once.
    var w = vec.Vec<str>.new()
    w.push("a")
    w.push("b")
    w.push("c")
    core.split_at(inout w.as_slice(), 1, |a, b| {
        thread.join(|| { a[0] = "left" }, || { b[1] = "right" })
    })
    io.println(w[0])
    io.println(w[2])

    // Joins nested deeper than there are CPUs still finish, running the rest on the joining thread.
    var count = 0
    var c2 = 0
    deep(inout count, inout c2, 12)
    io.println(count + c2)
    return 0
}

fn deep(inout a: i32, inout b: i32, n: i32) {
    if n == 0 {
        a += 1
        return
    }
    var x = 0
    var y = 0
    var z = 0
    var w = 0
    thread.join(|| deep(inout x, inout y, n - 1), || deep(inout z, inout w, n - 1))
    a += x + z
    b += y + w
}
`

const forkJoinWant = "0\n999\nleft\nright\n4096\n"

func TestForkJoin(t *testing.T) {
	code, out := buildAndRunProject(t, writeProject(t, map[string]string{"app/main.aster": forkJoinProgram}), "app")
	if code != 0 || out != forkJoinWant {
		t.Fatalf("exit %d, output %q, want %q", code, out, forkJoinWant)
	}
}

func TestForkJoinUnderSanitizers(t *testing.T) {
	for _, san := range requireSanitizers(t) {
		code, out := runSanitized(t, sanitizedProgram(t, forkJoinProgram, san))
		if code != 0 || out != forkJoinWant {
			t.Fatalf("%s: exit %d, output %q", san, code, out)
		}
	}
}

func TestForkJoinErrors(t *testing.T) {
	const pre = `import "std/core"
import "std/thread"
import "std/vec"
fn bump(inout s: Slice<i32>) { s[0] += 1 }
fn mk() -> vec.Vec<i32> {
    var v = vec.Vec<i32>.new()
    v.push(1)
    return v
}
`
	cases := []struct{ name, src, want string }{
		{"both closures change one variable", `fn main() -> i32 {
    var n = 0
    thread.join(|| { n += 1 }, || { n += 2 })
    return n
}`, `two closure arguments capture "n" as inout and inout`},
		{"one changes what the other reads", `fn main() -> i32 {
    var n = 0
    var m = 0
    thread.join(|| { n += 1 }, || { m = n })
    return m
}`, `two closure arguments capture "n"`},
		{"one half given to both", `fn main() -> i32 {
    var v = mk()
    core.split_at(inout v.as_slice(), 0, |a, b| {
        thread.join(|| bump(inout a), || bump(inout a))
    })
    return 0
}`, `two closure arguments capture "a" as inout and inout`},
		{"a view of a let changed", `fn main() -> i32 {
    let v = mk()
    bump(inout v.as_slice())
    return 0
}`, `cannot assign to immutable variable "v"`},
		{"a view passed with its source", `fn both(inout s: Slice<i32>, v: vec.Vec<i32>) {}
fn main() -> i32 {
    var v = mk()
    both(inout v.as_slice(), v)
    return 0
}`, `aliasing violation: cannot pass "v" as let while it is already passed as inout`},
		{"a slice's pointer in safe code", `fn first(s: Slice<i32>) -> Ptr<i32> { return s.as_ptr() }
fn main() -> i32 { return 0 }`, "as_ptr() is unsafe"},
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

func TestSplitAtPastTheEndPanics(t *testing.T) {
	root := writeProject(t, map[string]string{"app/main.aster": `
import "std/core"
fn main() -> i32 {
    var s: Slice<i32> = [1, 2]
    core.split_at(inout s, 3, |a, b| {})
    return 0
}
`})
	opts := packageOptions(t)
	opts.Output = root + "/bin"
	if _, err := driver.BuildProject(root, "app", opts); err != nil {
		t.Fatal(err)
	}
	code, out := runSanitized(t, opts.Output)
	if code == 0 || !strings.Contains(out, "split_at: mid is past the end") {
		t.Fatalf("exit %d, output %q", code, out)
	}
}
