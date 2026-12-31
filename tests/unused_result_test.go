package tests

import (
	"strings"
	"testing"

	"aster-lang/internal/driver"
)

const unusedResultPrelude = `struct Res { n: i64 }

impl Drop for Res {
    fn drop(inout self) { say("drop ", self.n) }
}

fn make(n: i64) -> Option<Res> {
    if n == 0 { return Option.None }
    return Option.Some(Res { n: n })
}

fn attempt(n: i64) -> Result<Res, str> {
    if n == 0 { return Result.Err("zero") }
    return Result.Ok(Res { n: n })
}

fn nested() -> Result<Option<i64>, str> { return Result.Ok(Option.None) }
fn number() -> i64 { return 1 }
fn run(f: fn()) { f() }
fn call<R>(f: fn() -> R) -> R { return f() }
`

const discardProgram = "import \"std/io\"\n" + unusedResultPrelude + `
fn say(what: str, n: i64) {
    io.print(what)
    io.println(n)
}

fn ignore<T>(sink x: T) {
    _ = x
    io.println("ignored")
}

fn passes_on(n: i64) -> Result<i64, str> {
    _ = attempt(n)?
    return Result.Ok(n)
}

fn main() {
    _ = attempt(1)
    say("after ", 1)
    _ = attempt(0)
    let r = Res { n: 2 }
    _ = r
    say("after ", 2)
    ignore(Res { n: 3 })
    ignore(4)
    match number() {
        1 => _ = make(5),
        _ => {},
    }
    run(|| { _ = make(6) })
    io.println(passes_on(7))
    io.println(passes_on(0))
    number()
    Res { n: 8 }
    _ = 9
    _ = number() == 1
}
`

func TestDiscard(t *testing.T) {
	t.Parallel()
	want := `drop 1
after 1
drop 2
after 2
drop 3
ignored
ignored
drop 5
drop 6
drop 7
Ok(7)
Err(zero)
drop 8
`
	if code, got := buildAndRun(t, discardProgram); code != 0 || got != want {
		t.Fatalf("exit code %d, got:\n%s\nwant:\n%s", code, got, want)
	}
}

func TestDiscardUnderSanitizers(t *testing.T) {
	t.Parallel()
	for _, san := range requireSanitizers(t) {
		if code, out := runSanitized(t, sanitizedProgram(t, discardProgram, san)); code != 0 || hasSanitizerReport(out) {
			t.Fatalf("%s: exit %d, output %q", san, code, out)
		}
	}
}

func TestUnusedResultErrors(t *testing.T) {
	t.Parallel()
	const unused = " is not used, so a failure would go unnoticed"
	const notName = "`_` is not a name, so it cannot be declared"
	for _, tc := range []struct {
		name, body, want string // an empty want is no error
	}{
		{"a Result", "attempt(1)", "this Result<Res, str>" + unused},
		{"an Option", "make(1)", "this Option<Res>" + unused},
		{"in parentheses", "(make(1))", "this Option<Res>" + unused},
		{"a variable", "let o = make(1)\no", "this Option<Res>" + unused},
		{"in an arm", "match true { true => make(1), false => {} }", "this Option<Res>" + unused},
		{"what ? gives", "nested()?", "this Option<i64>" + unused},
		{"a closure that returns nothing", "run(|| make(1))", "this Option<Res>" + unused},
		{"in the block of a closure", "run(|| { make(1) })", "this Option<Res>" + unused},
		{"what a closure gives", "call(|| make(1))", "this Option<Res>" + unused},

		{"another type", "number()", ""},
		{"what ? gives, of another type", "attempt(1)?", ""},
		{"a closure that returns it", "_ = call(|| make(1))", ""},
		{"a panic instead", "make(1).unwrap()", ""},
		{"todo", "todo()", ""},

		{"let _", "let _ = 1", notName},
		{"let _ with a type", "let _: i64 = 1", notName},
		{"var _", "var _ = 1", notName},
		{"const _", "const _ = 1", notName},
		{"a top-level const _", "return Result.Ok(2)\n}\nconst _ = 1\nfn g() -> Result<i64, str> {", notName},

		{"reading _", "_ = make(1)\n_ = _", `undefined`},
		{"changing _", "_ += 1", `undefined`},
		{"use after _ = x", "let r = Res { n: 1 }\n_ = r\n_ = r", `use of moved value "r"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := unusedResultPrelude + "fn say(what: str, n: i64) {}\nfn f() -> Result<i64, str> {\n" + tc.body + "\nreturn Result.Ok(1)\n}\nfn main() {}\n"
			_, got, _ := driver.CheckSource("main.aster", []byte(src))
			if tc.want == "" && got != "" || !strings.Contains(got, tc.want) {
				t.Errorf("got:\n%s\nwant: %s", got, tc.want)
			}
		})
	}
}
