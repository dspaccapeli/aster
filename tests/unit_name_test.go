package tests

import (
	"strings"
	"testing"

	"aster-lang/internal/driver"
)

const unitNameProgram = `import "std/io"
import "std/sync"
import "std/vec"

struct Both { u: unit, n: i32 }
trait FromUnitType { fn from_unit_type() -> i32 }
impl FromUnitType for unit { fn from_unit_type() -> i32 { return 6 } }

fn check(n: i32) -> Result<unit, str> {
    if n < 0 { return Result.Err("negative") }
    return Result.Ok(unit)
}

fn twice(n: i32) -> Result<unit, str> {
    check(n)?
    return check(n - 1)
}

fn nothing() { return unit }
fn same<T>(sink x: T) -> T { return x }
fn call<R>(f: fn() -> R) -> R { return f() }
fn takes(u: unit, n: i32) -> i32 { return n }
fn shadowed(unit: i32) -> i32 { return unit * 2 }

fn say(n: i32) -> i32 {
    io.println(n)
    return n
}

fn main() {
    for n in [-1, 0, 1] {
        match twice(n) {
            Result.Ok(_) => io.println("ok")
            Result.Err(e) => io.println(e)
        }
    }
    nothing()
    var u = unit
    u = same(unit)
    u = call(|| unit)
    let b = Both { u: unit, n: say(1) }
    io.println(takes(unit, say(2)) + takes(u, b.n) + takes(b.u, 0))
    let o = Option.Some(unit)
    io.println(o.is_some())
    io.println(o.map(|x| 3).unwrap())

    var xs = vec.Vec<unit>.new()
    xs.push(unit)
    xs.push(u)
    io.println(xs.len())

    let rx = sync.Receiver<unit>.new(1)
    let tx = rx.sender()
    _ = tx.send(unit)
    io.println(rx.recv().is_some())
    io.println(shadowed(4))
    io.println(unit.clone())
    io.println(unit.hash() == u.hash())
    io.println(unit.from_unit_type())
    let unit = 5
    io.println(unit.wrapping_add(1))
}
`

func TestUnitName(t *testing.T) {
	t.Parallel()
	want := "negative\nnegative\nok\n1\n2\n3\ntrue\n3\n2\ntrue\n8\nunit\ntrue\n6\n6\n"
	if code, got := buildAndRun(t, unitNameProgram); code != 0 || got != want {
		t.Fatalf("exit code %d, got:\n%s\nwant:\n%s", code, got, want)
	}
}

func TestUnitNameUnderSanitizers(t *testing.T) {
	t.Parallel()
	for _, san := range requireSanitizers(t) {
		if code, out := runSanitized(t, sanitizedProgram(t, unitNameProgram, san)); code != 0 || hasSanitizerReport(out) {
			t.Fatalf("%s: exit %d, output %q", san, code, out)
		}
	}
}

func TestUnitNameErrors(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, src, want string }{
		{"where a number is needed", "fn main() { let x: i32 = unit }", "cannot initialize \"x\" of type i32 with value of type unit"},
		{"in a condition", "fn f() -> Result<unit, str> { return Result.Ok(unit) }\nfn main() { if f().unwrap() {} }", "if condition must be bool, got unit"},
		{"assigned", "fn main() { unit = unit }", `cannot change constant "unit"`},
		{"passed as inout", "fn f(inout u: unit) {}\nfn main() { f(inout unit) }", `cannot change constant "unit"`},
		{"a match without it", "fn main() { match unit {} }", "non-exhaustive match on unit"},
		{"matched twice", "fn main() { match unit { unit => {}\n unit => {} } }", "duplicate pattern unit"},
		{"a pattern for a number", "fn main() { match 3 { unit => {}\n _ => {} } }", "constant unit is of type unit and cannot match i32"},
		{"a pattern where a variable hides it", "fn main() { let unit = 3\n match unit { unit => {}\n _ => {} } }", `"unit" is not a constant`},
		{"another type", "fn main() { let x = i32 }", `undefined identifier "i32"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, got, _ := driver.CheckSource("main.aster", []byte(tc.src+"\n"))
			if !strings.Contains(got, tc.want) {
				t.Errorf("got:\n%s\nwant: %s", got, tc.want)
			}
		})
	}
}
