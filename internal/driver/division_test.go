package driver_test

import (
	"fmt"
	"strings"
	"testing"

	"aster-lang/internal/driver"
)

func TestDivisionByZeroPanics(t *testing.T) {
	const prelude = "fn zero() -> i32 { return 0 }\n"
	cases := []struct{ name, body, want string }{
		{"div", "let a = 1 / zero()", "main.aster:4: division by zero"},
		{"rem", "let a = 1 % zero()", "main.aster:4: remainder by zero"},
		{"compound", "var a = 1\n    a /= zero()", "main.aster:5: division by zero"},
		{"element", "var s: Slice<i32> = [1]\n    s[0] /= zero()", "main.aster:5: division by zero"},
		{"unsigned", "let z = zero() as usize\n    let a = z / z", "main.aster:5: division by zero"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			src := prelude + "\nfn main() -> i32 {\n    " + tc.body + "\n    return 0\n}" // the body starts on line 4
			code, out := runSanitized(t, sanitizedProgram(t, src, ""))
			if code == 0 || !strings.Contains(out, tc.want) {
				t.Fatalf("exit %d, want a panic containing %q:\n%s", code, tc.want, out)
			}
		})
	}
}

func TestLiteralZeroDivisorIsRejected(t *testing.T) {
	for _, stmt := range []string{"let b = a / 0", "let b = a % 0", "a /= 0"} {
		_, text, err := driver.CheckSource("neg.aster", []byte("fn main() -> i32 {\n var a = 1\n "+stmt+"\n return 0\n}"))
		if err == nil || !strings.Contains(text, "division by zero") {
			t.Errorf("%s: want a division by zero error, got:\n%s", stmt, text)
		}
	}
}

// MIN / -1 overflows. It wraps, like the rest of Aster's integer arithmetic, where C leaves it undefined
// (x86 raises a signal).
func TestSignedDivisionOverflowWraps(t *testing.T) {
	var fns, calls strings.Builder
	for i, ty := range []struct{ name, min string }{
		{"i8", "-128"}, {"i16", "-32768"}, {"i32", "-2147483647 - 1"}, {"i64", "(-9223372036854775807) as i64 - 1"}, {"isize", "(-9223372036854775807) as isize - 1"},
	} {
		fmt.Fprintf(&fns, `fn f%d(a: %s, b: %s, seven: %s, two: %s) -> bool {
    var c = a
    c /= b
    return a / b == a && a %% b == 0 && c == a && seven / two == 3 && seven %% two == 1 && (-seven) / two == -3 && (-seven) %% two == -1
}
`, i, ty.name, ty.name, ty.name, ty.name)
		fmt.Fprintf(&calls, "    if !f%d(%s, -1, 7, 2) { return %d }\n", i, ty.min, i+1)
	}
	src := fns.String() + "fn main() -> i32 {\n" + calls.String() + "    return 0\n}"
	for _, san := range append([]string{""}, sanitizerModes()...) {
		if code, out := runSanitized(t, sanitizedProgram(t, src, san)); code != 0 {
			t.Fatalf("exit %d:\n%s", code, out)
		}
	}
}

func TestCompoundDivisionEvaluatesItsTargetOnce(t *testing.T) {
	src := `
fn next(inout i: usize) -> usize {
    i += 1
    return i - 1
}
fn main() -> i32 {
    var i: usize = 0
    let two = 2
    var s: Slice<i32> = [40, 50]
    s[next(inout i)] /= two
    if s[0] == 20 && s[1] == 50 && i == 1 { return 0 }
    return 1
}`
	if code, out := runSanitized(t, sanitizedProgram(t, src, "")); code != 0 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
}

// C computes i8, i16, u8 and u16 arithmetic in int, which must not show.
func TestSmallIntegersWrapInsideExpressions(t *testing.T) {
	src := `
fn a(x: i8, y: i8) -> bool { return x + y < 0 && -(x + y) < 0 }
fn b(x: u8, y: u8) -> bool { return x - y > 200 && (x - y) as i32 == 255 }
fn c(x: i16, y: i16) -> bool { return x * y == 0 }
fn d(x: u16, y: u16) -> bool { return x + y == 0 }
fn main() -> i32 {
    if a(127, 1) && b(0, 1) && c(256, 256) && d(65535, 1) { return 0 }
    return 1
}`
	if code, out := runSanitized(t, sanitizedProgram(t, src, "")); code != 0 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
}
