package tests

import (
	"strings"
	"testing"

	"aster-lang/internal/driver"
)

// The types and functions that the programs below share.
const letElsePrelude = `struct Res { n: i64 }

impl Drop for Res {
    fn drop(inout self) { say("drop ", self.n) }
}

struct Holder { slot: Option<Res>, n: i64 }

enum Color { Red, Green(i64), Named(str) }

fn make(n: i64) -> Option<Res> {
    if n == 0 { return Option.None }
    return Option.Some(Res { n: n })
}

fn keep(sink r: Res) { say("keep ", r.n) }
fn keep_all(sink o: Option<Res>) {}
fn show(r: Res) { say("show ", r.n) }
`

const letElseProgram = "import \"std/io\"\n" + letElsePrelude + `
fn say(what: str, n: i64) {
    io.print(what)
    io.println(n)
}

fn returns(n: i64) -> Result<i64, str> {
    let before = Res { n: 100 }
    let Option.Some(r) = make(n) else {
        io.println("no value")
        return Result.Err("none")
    }
    let after = Res { n: 101 }
    return Result.Ok(r.n)
}

fn falls_off_the_end(n: i64) {
    let Option.Some(first) = make(n) else { return }
    let Option.Some(second) = make(n + 1) else { return }
    show(first)
}

fn loops() {
    for i in 0..6 as i64 {
        let Option.Some(r) = make(i % 3) else { continue }
        if i == 2 { continue }
        let Color.Green(g) = pick(i) else {
            io.println("not green")
            break
        }
        io.println(g)
    }
    var i: i64 = 0
    while true {
        i += 1
        match i {
            3 => {
                let Option.Some(r) = make(0) else { break }
            },
            _ => {},
        }
    }
    io.println(i)
}

fn pick(i: i64) -> Color {
    if i == 1 { return Color.Green(7) }
    return Color.Red
}

fn panics(o: Option<i64>) -> Res {
    let outer = Res { n: 9 }
    let Option.Some(n) = o else { panic("no number") }
    return outer
}

fn endless(sink o: Option<Res>) {
    let outer = Res { n: 8 }
    let Option.Some(r) = sink o else {
        while true {}
    }
    keep(sink outer)
    keep(sink r)
}

fn borrows() {
    var h = Holder { slot: make(20), n: 1 }
    let Option.Some(r) = h.slot else { return }
    h.n += 1
    show(r)
    io.println(h.n)
}

fn copies() {
    var o = Option.Some(1)
    let Option.Some(n) = o else { return }
    o = Option.Some(2)
    io.println(n)
}

fn hides(x: Option<Res>) {
    let Option.Some(x) = x else { return }
    show(x)
}

fn first_or<T>(sink o: Option<T>, sink other: T) -> T {
    let Option.Some(v) = sink o else { return other }
    return v
}

fn without_payload(sink o: Option<Res>) {
    let Option.Some(_) = sink o else { return }
    io.println("some")
}

fn variants(c: Color) -> i64 {
    let Named(name) = c else {
        let Color.Red = c else { return 2 }
        return 1
    }
    return name.len() as i64
}

fn else_sees_outer(v: i64, o: Option<i64>) -> i64 {
    let Option.Some(v) = o else { return v }
    return v
}

fn in_a_block() -> i64 {
    {
        let Option.Some(r) = make(30) else { return 0 }
        show(r)
    }
    io.println("after the block")
    let twice: fn(Option<i64>) -> i64 = |o| {
        let Option.Some(n) = o else { return 0 }
        return n * 2
    }
    return twice(Option.Some(4)) + twice(Option.None)
}

fn last_in_an_arm(b: bool) {
    match b {
        true => let Option.Some(_) = make(40) else { return },
        false => {},
    }
    io.println("after the match")
}

fn main() {
    io.println(returns(0))
    io.println(returns(5))
    falls_off_the_end(3)
    loops()
    panics(Option.Some(1))
    endless(make(50))
    borrows()
    copies()
    hides(make(60))
    show(first_or(make(0), Res { n: 61 }))
    io.println(first_or(Option.Some("text"), "other"))
    without_payload(make(62))
    io.println(variants(Color.Red) * 100 + variants(Color.Green(1)) * 10 + variants(Color.Named("abc")))
    io.println(else_sees_outer(1, Option.None) * 10 + else_sees_outer(1, Option.Some(2)))
    io.println(in_a_block())
    last_in_an_arm(true)
}
`

func TestLetElse(t *testing.T) {
	t.Parallel()
	want := `no value
drop 100
Err(none)
drop 101
drop 5
drop 100
Ok(5)
show 3
drop 4
drop 3
7
drop 1
drop 2
not green
drop 1
3
drop 9
keep 8
drop 8
keep 50
drop 50
show 20
2
drop 20
1
show 60
drop 60
show 61
drop 61
text
some
drop 62
123
12
show 30
drop 30
after the block
8
drop 40
after the match
`
	if code, got := buildAndRun(t, letElseProgram); code != 0 || got != want {
		t.Fatalf("exit code %d, got:\n%s\nwant:\n%s", code, got, want)
	}
}

func TestLetElseUnderSanitizers(t *testing.T) {
	t.Parallel()
	for _, san := range requireSanitizers(t) {
		if code, out := runSanitized(t, sanitizedProgram(t, letElseProgram, san)); code != 0 || hasSanitizerReport(out) {
			t.Fatalf("%s: exit %d, output %q", san, code, out)
		}
	}
}

func TestLetElseErrors(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, body, want string
	}{
		{"else can end", `let Option.Some(r) = make(1) else { say("x", 1) }`, "the else block of a let can reach its end"},
		{"else ends in one branch only", `let Option.Some(r) = make(1) else { if true { return } }`, "the else block of a let can reach its end"},
		{"else loop can end", `let Option.Some(r) = make(1) else { while true { break } }`, "the else block of a let can reach its end"},
		{"break outside a loop", `let Option.Some(r) = make(1) else { break }`, "break outside of loop"},
		{"no else", `let Option.Some(r) = make(1)`, "the value may not match this pattern: add `else { ... }`"},
		{"no enum", `let Color.Red = 3 else { return }`, "let ... else works on enums, not i32"},
		{"other enum", `let Color.Red = make(1) else { return }`, `pattern enum "Color" does not match`},
		{"no such variant", `let Option.Som(r) = make(1) else { return }`, `has no variant "Som"`},
		{"the name in the else block", `let Option.Some(r) = make(1) else { show(r) return }`, `undefined`},
		{"the same name twice", `let r = 1 let Option.Some(r) = make(1) else { return }`, `redefinition of variable "r"`},
		{"the same name later", `let Option.Some(r) = make(1) else { return } let r = 1`, `redefinition of variable "r"`},
		{"the name after the block", `{ let Option.Some(r) = make(1) else { return } } show(r)`, `undefined`},
		{"an error in the value hides none after it", `let Option.Some(r) = nothing() else { return } let n: i64 = true`, "cannot initialize"},
		{"assigning the payload", `let Option.Some(n) = Option.Some(1) else { return } n = 2`, "cannot assign to immutable variable"},
		{"moving what is borrowed", `let o = make(1) let Option.Some(r) = o else { return } keep(sink r)`, "write `= sink` and that variable in the let"},
		{"changing what is borrowed", `var o = make(1) let Option.Some(r) = o else { return } o = make(2) show(r)`, `cannot assign to "o" here: "r" refers to its contents until the end of this block`},
		{"use after sink", `let o = make(1) let Option.Some(r) = sink o else { return } keep_all(sink o)`, `use of moved value "o"`},
		{"use in else after sink", `let o = make(1) let Option.Some(r) = sink o else { keep_all(sink o) return }`, `use of moved value "o"`},
		{"sink of a value", `let Option.Some(r) = sink make(1) else { return }`, "sink takes a variable here"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, got, _ := driver.CheckSource("main.aster", []byte(letElsePrelude+"fn say(what: str, n: i64) {}\nfn main() {\n"+strings.ReplaceAll(tc.body, " let ", "\nlet ")+"\n}\n"))
			if !strings.Contains(got, tc.want) {
				t.Errorf("got:\n%s\nwant: %s", got, tc.want)
			}
		})
	}
}

// Without a value to go on with, a panic names its own line as anywhere else.
func TestLetElsePanics(t *testing.T) {
	t.Parallel()
	src := "fn main() {\n    let o: Option<i64> = Option.None\n    let Option.Some(_) = o else {\n        panic(\"no number\")\n    }\n}\n"
	if code, got := buildAndRun(t, src); code == 0 || !strings.Contains(got, "test.aster:4: no number") {
		t.Fatalf("exit code %d, got:\n%s", code, got)
	}
}
