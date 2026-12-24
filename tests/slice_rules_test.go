package tests

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"aster-lang/internal/driver"
)

const sliceRulesPrelude = `
extern "C" fn putchar(c: i32) -> i32
struct R { id: i32 }
impl Drop for R { fn drop(inout self) { unsafe { putchar(48 + self.id) } } }
struct B<T> { v: T }
fn mk(i: i32) -> R { return R { id: i } }
fn mark() { unsafe { putchar(46) } }
fn each(s: Slice<R>, f: inout fn(R)) { for i in 0..s.len() { f(s[i]) } }
fn peek(r: R) -> i32 { return r.id }
fn set(inout r: R, sink v: R) -> i32 {
    r = v
    return 0
}
fn both(a: Slice<R>, inout b: Slice<R>) {}
fn id<T>(sink x: T) -> T { return x }
fn next(inout i: usize) -> usize {
    i += 1
    return i - 1
}
`

// A slice is a borrowed view: anything that would let one outlive or alias its elements is an error.
func TestSliceRejections(t *testing.T) {
	const (
		borrowed = "a slice is a borrowed view"
		ints     = "let s: Slice<i32> = [1, 2]\n "
		owners   = "var s: Slice<R> = [mk(1)]\n "
	)
	body := func(b string) string { return "fn main() -> i32 {\n " + b + "\n return 0\n}" }
	cases := []struct{ name, src, want string }{
		{"returned", "fn f(s: Slice<i32>) -> Slice<i32> { return s }\n" + body(""), borrowed},
		{"returned by a closure", "fn f(g: fn() -> Slice<i32>) {}\n" + body(""), borrowed},
		{"returned by a kept closure", "fn f(sink g: fn() -> Slice<i32>) {}\n" + body(""), borrowed},
		{"returned by a method", "impl R { fn f(self) -> Slice<i32> { return [1] } }\n" + body(""), borrowed},
		{"returned by a trait method", "trait V { fn f(self) -> Slice<i32> }\n" + body(""), borrowed},
		{"in an Option", "fn f() -> Option<Slice<i32>> { return Option.None }\n" + body(""), borrowed},
		{"in a Result", "fn f(x: Result<i32, Slice<i32>>) {}\n" + body(""), borrowed},
		{"in an enum", "enum E { A(Slice<i32>) }\n" + body(""), borrowed},
		{"in a generic struct", body("let b = B<Slice<i32>> { v: [1] }"), borrowed},
		{"behind a Ptr", body("let p = Ptr<Slice<i32>>.null()"), borrowed},
		{"in a slice", body("let n = [[1], [2]]"), borrowed},
		{"as a type argument", body(ints + "let n = id(s)"), borrowed},
		{"copied", body(ints + "var t = s"), "cannot be copied into another variable"},
		{"reassigned", body("var s: Slice<i32> = [1]\n if true { s = [2, 3] }"), "cannot be reassigned"},
		{"part of a slice stored in a variable", body(ints + "let t = s[0..1]"), "cannot be copied into another variable"},
		{"element used twice", body("let r = mk(1)\n let s: Slice<R> = [r, r]"), `use of moved value "r"`},
		{"element used after", body("let r = mk(1)\n let s: Slice<R> = [r]\n let n = r.id"), `use of moved value "r"`},
		{"element out of a parameter", "fn f(r: R) { let s: Slice<R> = [r] }\n" + body(""), "cannot move out of borrowed"},
		{"read and changed in one call", body(owners + "both(s, inout s)"), "aliasing violation"},
		{"changed while visited", body(owners + "each(s, [s] |r| { s[0] = mk(2) })"), "aliasing violation"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, text, err := driver.CheckSource("neg.aster", []byte(sliceRulesPrelude+tc.src))
			if err == nil || !strings.Contains(text, tc.want) {
				t.Fatalf("want an error containing %q, got:\n%s", tc.want, text)
			}
		})
	}
}

// A slice passed to another thread would be shared with, and could outlive, the thread that owns it.
func TestSliceCannotBeSentToAThread(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "app")
	_ = os.MkdirAll(dir, 0755)
	src := `import "std/thread"
fn work(sink s: Slice<i32>) -> i32 { return s[0] }
fn main() -> i32 {
    let s: Slice<i32> = [1]
    return thread.spawn([sink s] || work(s)).join()
}`
	if err := os.WriteFile(filepath.Join(dir, "main.aster"), []byte(src), 0644); err != nil {
		t.Fatal(err)
	}
	rt, _ := filepath.Abs("../runtime")
	std, _ := filepath.Abs("../std")
	_, err := driver.BuildProject(root, "app", driver.Options{RuntimeDir: rt, StdDir: std, Output: filepath.Join(root, "bin")})
	if err == nil || !strings.Contains(err.Error(), `a closure cannot own the slice "s"`) {
		t.Fatalf("want an error for the capture, got: %v", err)
	}
}

// Each value prints its id when dropped, so the output shows what is dropped and when.
func TestSliceElementsAreDroppedOnce(t *testing.T) {
	cases := []struct{ name, src, want string }{
		{"at the end of the block", `fn main() -> i32 {
    let a = mk(1)
    if true { let s: Slice<R> = [mk(2), mk(3)]
              mark() }
    mark()
    return 0
}`, ".23.1"},
		{"on every way out of a loop", `fn main() -> i32 {
    for i in 0..5 {
        let s: Slice<R> = [mk(i)]
        if i == 0 { continue }
        if i == 2 { break }
        mark()
    }
    return 0
}`, "0.12"},
		{"when replaced", `struct W { r: R }
fn fill<T>(inout s: Slice<T>, sink v: T) { s[1] = v }
fn main() -> i32 {
    var s: Slice<R> = [mk(1), mk(2)]
    s[0] = mk(3)                     // drops 1
    let n = set(inout s[0], mk(4)) // drops 3
    fill(inout s, mk(5))             // drops 2
    var w = W { r: mk(6) }
    w.r = mk(7)                      // drops 6
    mark()
    return 0
}`, "1326.745"},
		// A literal that no variable holds owns its elements until its statement ends.
		{"after a call", `struct Two { a: i32, b: i32 }
fn sum(s: Slice<R>) -> i32 {
    var n = 0
    for r in s { n += r.id }
    return n
}
fn count<T>(s: Slice<T>) -> i32 { return s.len() as i32 }
fn wrapped<T>(sink v: T) -> i32 { return count([v]) }
fn given(sink s: Slice<R>) -> i32 { return s.len() as i32 }
fn none() -> Option<R> { return Option.None }
fn early() -> Option<i32> { return Option.Some(sum([mk(1), none()?, mk(9)])) }
fn main() -> i32 {
    let a = sum([mk(1), mk(2)])           // drops 1 and 2
    mark()
    let b = wrapped(mk(3))                // drops 3
    mark()
    let r = mk(4)
    each([r, mk(5)], |x| { mark() })      // . for each, then drops 4 and 5
    let c = [mk(6), mk(7)][1].id          // drops 6 and 7
    mark()
    let d = sum([mk(1), mk(2), mk(3)][1..3])
    mark()
    let e = given([mk(4)]) + count([mk(5), mk(6)])
    mark()
    if early().is_some() { return 1 }     // drops 1
    mark()
    var i = 0
    while count([mk(8)]) == 1 && i < 2 { i += 1 } // drops 8 each time that it is evaluated
    mark()
    if a == 0 && sum([mk(9)]) == 9 { return 1 }  // never made
    for x in [mk(1), mk(2)] { mark() }
    if a + b + c + d + e != 19 { return 2 }
    return 0
}`, "12.3...4567.123.564.1.888...12"},
		{"when discarded", `fn main() -> i32 {
    let _ = mk(1)
    let _: Slice<R> = [mk(2)]
    mark()
    return 0
}`, "12."},
	}
	for _, tc := range cases {
		modes := append([]string{""}, sanitizerModes()...)
		for _, san := range modes {
			t.Run(tc.name+"/"+san, func(t *testing.T) {
				code, out := runSanitized(t, sanitizedProgram(t, sliceRulesPrelude+tc.src, san))
				if code != 0 || out != tc.want {
					t.Fatalf("exit %d, output %q, want %q", code, out, tc.want)
				}
			})
		}
	}
}

// The index used to be evaluated once for the bounds check and again for the access, so an index with a
// side effect could read past the end.
func TestIndexIsEvaluatedOnce(t *testing.T) {
	src := sliceRulesPrelude + `
fn main() -> i32 {
    var i: usize = 0
    var s: Slice<i32> = [10, 20]
    s[next(inout i)] += 1           // s[0]
    let a = s[next(inout i)]        // s[1]
    let b = [5, 6, 7, 8][next(inout i)]
    let c = "abcde"[next(inout i)] as i32
    if s[0] == 11 && a == 20 && b == 7 && c == 100 && i == 4 { return 0 }
    return 1
}`
	for _, san := range append([]string{""}, sanitizerModes()...) {
		if code, out := runSanitized(t, sanitizedProgram(t, src, san)); code != 0 {
			t.Fatalf("exit %d:\n%s", code, out)
		}
	}
}
