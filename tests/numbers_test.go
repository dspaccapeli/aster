package tests

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"aster-lang/internal/driver"
)

const limitsPackage = `
pub const SIZE: usize = 1 << 4
pub const NAME = "café"
pub const PI = 3.14159
pub const ALL: u64 = ^0
pub const LOW: i64 = -9223372036854775808
const HIDDEN = 3
`

// runWithLimits runs src as a package that can import "limits", plain and under the address sanitizer.
func runWithLimits(t *testing.T, src string) (int, string) {
	t.Helper()
	root := writeProject(t, map[string]string{
		"app/main.aster":      src,
		"limits/limits.aster": limitsPackage,
	})
	var code int
	var out string
	for _, san := range append([]string{""}, sanitizerModes()...) {
		if san == "thread" {
			continue
		}
		opts := packageOptions(t)
		opts.Sanitizer, opts.CacheDir = san, t.TempDir()
		opts.Output = filepath.Join(t.TempDir(), "out")
		rep, err := driver.BuildProject(root, "app", opts)
		if err != nil {
			t.Fatal(err)
		}
		c, o := runSanitized(t, rep.OutputBin)
		if san != "" && (c != code || o != out) {
			t.Fatalf("with sanitizer %s: exit %d, output %q; without: exit %d, output %q", san, c, o, code, out)
		}
		code, out = c, o
	}
	return code, out
}

// Each case prints the value of an expression of type TYPE with io.println.
func TestNumbersAndConstants(t *testing.T) {
	t.Parallel()
	cases := []struct{ typ, expr, want string }{
		// Literals.
		{"i32", "0xFF + 0b101 + 0o17 + 1_000", "1275"},
		{"i64", "3000000000 as i64", "3000000000"},
		{"i64", "-9223372036854775808", "-9223372036854775808"},
		{"i32", "-2147483648", "-2147483648"},
		{"i32", "-128 as i8 as i32", "-128"},
		{"i64", "-1 as u32 as i64", "4294967295"},
		{"i64", "1 + 2 * wide(5)", "11"},
		{"i64", "big(big(0)) as i64", "3705032704"},
		// Bitwise operators, with Go's precedence.
		{"i32", "6 & 3 | 8 ^ 1", "11"},
		{"bool", "6 & 3 == 2", "true"},
		{"i32", "1 + 1 << 3", "9"},
		{"i32", "0xFF & ^0x0F", "240"},
		{"i32", "(^narrow(0x0F)) as i32", "240"},
		// Shifts never depend on what C leaves undefined.
		{"i32", "1 << id(31)", "-2147483648"},
		{"i32", "1 << id(32)", "0"},
		{"i32", "-17 >> id(2)", "-5"},
		{"i32", "-17 >> id(99)", "-1"},
		{"i64", "wide(1) << id(40)", "1099511627776"},
		{"i32", "narrow(0x80) as i32 >> 7", "1"},
		{"i32", "(narrow(0x80) << 1) as i32", "0"},
		// Floats.
		{"f64", "1.5 + 2 * 0.25", "2"},
		{"f64", "half(7)", "3.5"},
		{"f64", "0.1 + 0.2", "0.30000000000000004"},
		{"f64", "1_0.5e-1", "1.05"},
		{"f64", "100", "100"},
		{"f64", "1e21", "1e+21"},
		{"f64", "-1.5e-7", "-1.5e-07"},
		{"f64", "1.0 / id(0) as f64", "inf"},
		{"f32", "0.1", "0.1"},
		{"bool", "0.5 < half(2) && half(2) >= 1", "true"},
		// Float to integer clamps instead of being undefined.
		{"i32", "-1.9 as i32", "-1"},
		{"i32", "half(1e30) as i32", "2147483647"},
		{"i32", "half(-1e30) as i32", "-2147483648"},
		{"i32", "(half(0) / 0) as i32", "0"},
		{"i32", "half(-5) as u8 as i32", "0"},
		{"i64", "half(1e30) as i64", "9223372036854775807"},
		// Text.
		{"bool", `"abc" == "abc"`, "true"},
		{"bool", `"abc" == "ab"`, "false"},
		{"bool", `"abc" != "abd"`, "true"},
		{"bool", `"" == ""`, "true"},
		{"bool", `"café" == limits.NAME`, "true"},
		{"bool", `"éa??=" == "éa??="`, "true"},
		// Constants, here and from another package.
		{"i32", "SUM", "33"},
		{"i32", "SMALL as i32", "-128"},
		{"bool", "YES", "true"},
		{"f32", "THIRD", "0.33333334"},
		{"i64", "MASK as i64", "16777215"},
		{"usize", "limits.SIZE * 2", "32"},
		{"f64", "limits.PI", "3.14159"},
		{"i64", "limits.LOW", "-9223372036854775808"},
		{"bool", "limits.ALL == 0xFFFF_FFFF_FFFF_FFFF", "true"},
		{"f64", "second(limits.PI, limits.PI)", "3.14159"},
		{"i32", "second(SUM, SUM)", "33"},
		{"i32", "NAMES[1] as i32", "98"},
		{"i32", "apply(|x| x | BASE)", "17"},
		{"i32", "Box<i32> { v: 1 }.masked()", "1"},
	}
	var src strings.Builder
	src.WriteString(`import "std/io"
import "limits"
const SUM = BASE * 2 + 1
const BASE: i32 = 0x10
const SMALL: i8 = -128
const YES = SUM > BASE && "a" != "b" && !false
const THIRD: f32 = 1.0 / 3
const MASK: u32 = ^0 >> 8
const NAMES = "abc"
struct Box<T> { v: T }
impl<T> Box<T> { fn masked(self) -> i32 { return BASE >> 4 } }
fn id(x: i32) -> i32 { return x }
fn wide(x: i64) -> i64 { return x }
fn big(x: u32) -> u32 { return x.wrapping_add(4000000000) }
fn narrow(x: u8) -> u8 { return x }
fn half(x: f64) -> f64 { return x / 2 }
fn second<T>(x: T, sink y: T) -> T { return y }
fn apply(f: fn(i32) -> i32) -> i32 { return f(1) }
fn main() -> i32 {
`)
	for i, tc := range cases {
		fmt.Fprintf(&src, "    let v%d: %s = %s\n    io.println(v%d)\n", i, tc.typ, tc.expr, i)
	}
	src.WriteString("    return 0\n}\n")
	code, out := runWithLimits(t, src.String())
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	if code != 0 || len(lines) != len(cases) {
		t.Fatalf("exit %d, %d lines for %d cases:\n%s", code, len(lines), len(cases), out)
	}
	for i, tc := range cases {
		if lines[i] != tc.want {
			t.Errorf("%s: got %s, want %s", tc.expr, lines[i], tc.want)
		}
	}
}

func TestCompoundAssignment(t *testing.T) {
	t.Parallel()
	_, out := runWithLimits(t, `import "std/io"
import "std/vec"
fn next(inout n: i32) -> usize { n += 1
 return 0 }
fn main() -> i32 {
    var x: u8 = 0xF0
    x >>= 4
    x |= 1 << 7
    x ^= 0xFF
    io.println(x as i32)
    x <<= 1
    x &= 0xF0
    x %= 100
    io.println(x as i32)
    var f = 1.5
    f *= 4
    f /= 8
    f -= 0.25
    io.println(f)
    var calls = 0
    var s = vec.from([3])
    s[next(inout calls)] <<= 2
    io.println(s[0] + calls)
    let nested: Option<Option<i32>> = Option.Some(Option.Some(1))
    match 0 - 5 { -5 => { io.println("neg") }, 0x10 => {}, _ => {} }
    return 0
}`)
	if want := "112\n24\n0.5\n13\nneg\n"; out != want {
		t.Fatalf("got %q, want %q", out, want)
	}
}

func TestShiftByNegativePanics(t *testing.T) {
	t.Parallel()
	code, out := runWithLimits(t, "fn main() -> i32 {\n let n = 0 - 1\n return 1 << n }")
	if code == 0 || !strings.Contains(out, "main.aster:3: shift by a negative number") {
		t.Fatalf("exit %d, output %q", code, out)
	}
}

func TestChangedConstantRebuildsImporters(t *testing.T) {
	t.Parallel()
	root := writeProject(t, map[string]string{
		"app/main.aster": "import \"lib\"\nfn main() -> i32 { return lib.N }",
		"lib/lib.aster":  "pub const N = 1\n",
	})
	opts := packageOptions(t)
	opts.Output = filepath.Join(t.TempDir(), "out")
	for _, want := range []int{1, 2} {
		if want == 2 {
			if err := os.WriteFile(filepath.Join(root, "lib", "lib.aster"), []byte("pub const N = 2\n"), 0644); err != nil {
				t.Fatal(err)
			}
		}
		rep, err := driver.BuildProject(root, "app", opts)
		if err != nil {
			t.Fatal(err)
		}
		if code, _ := runSanitized(t, rep.OutputBin); code != want {
			t.Fatalf("exit %d, want %d", code, want)
		}
	}
}

func TestNumberAndConstantErrors(t *testing.T) {
	t.Parallel()
	const main = "\nfn main() -> i32 { return 0 }"
	stmt := func(s string) string { return "fn main() -> i32 { " + s + "\n return 0 }" }
	cases := []struct{ src, want string }{
		{stmt("let x: u8 = 300"), "300 does not fit in u8"},
		{stmt("let x: u8 = -1"), "-1 does not fit in u8"},
		{stmt("let x = 3000000000"), "does not fit in i32; say which type"},
		{stmt("let x: f32 = 1e39"), "1e39 does not fit in f32"},
		{stmt("let x = 0x1_0000_0000_0000_0000"), "does not fit in 64 bits"},
		{stmt("let x = 010"), "write 0o10 for octal"},
		{stmt("let x = 0xZZ"), "invalid number"},
		{stmt("let x = 12ab"), "invalid number"},
		{stmt("let x = 1e"), "exponent of a number needs digits"},
		{stmt("let x: i32 = 1.5"), "value of type f64"},
		{stmt("let x = 1.5 % 2"), "requires matching integer operands"},
		{stmt("let x = 1.5 & 2"), "requires matching integer operands"},
		{stmt("let x = 1 << 1.5"), "requires integer operands"},
		{stmt("let x = 1 << -1"), "shift by a negative number"},
		{stmt("let a = 5\n let x = a % 0x0"), "division by zero"},
		{stmt("match 1.5 { _ => {} }"), "match works on enums"},
		{stmt("match 3 { 1 => {}, 0x1 => {}, _ => {} }"), "duplicate pattern 1"},
		{stmt("let a = 1\nconst X = a"), "can only use literals"},
		{stmt("const X = 1\nX = 2"), `cannot change constant "X"`},
		{"struct P { x: fn() }\nfn f(a: P, b: P) -> bool { return a == b }" + main, "does not implement Eq"},

		{"const A = B\nconst B = A" + main, "defined in terms of itself"},
		{"const A: u8 = 255 + 1" + main, "constant 256 does not fit in u8"},
		{"const A = 1 << 31" + main, "constant 2147483648 does not fit in i32"},
		{"const Z = 0\nconst A = 1 / Z" + main, "division by zero"},
		{"const A = 1.0 / 0" + main, "division by zero"},
		{"const A = main()" + main, "can only use literals"},
		{"const A: str = 1" + main, "cannot initialize"},
		{"const A = 1\nconst A = 2" + main, "duplicate constant"},
		{"const main = 1" + main, "same name as a function"},
		{"const A = 1\n" + stmt("A = 2"), `cannot change constant "A"`},
		{"const A = 1\nfn f(inout x: i32) {}\n" + stmt("f(inout A)"), `cannot change constant "A"`},
		{"fn f() {}\n" + stmt("f = f"), `cannot change function "f"`},
	}
	for _, tc := range cases {
		_, text, err := driver.CheckSource("neg.aster", []byte(tc.src))
		if err == nil || !strings.Contains(text, tc.want) {
			t.Errorf("%s\nwant an error containing %q, got:\n%s", tc.src, tc.want, text)
		}
	}

	root := writeProject(t, map[string]string{
		"app/main.aster":      "import \"limits\"\nfn main() -> i32 { return limits.HIDDEN }",
		"limits/limits.aster": limitsPackage[:strings.Index(limitsPackage, "pub const NAME")] + "const HIDDEN = 3\n",
	})
	err := driver.CheckProject(root, "app", packageOptions(t))
	if err == nil || !strings.Contains(err.Error(), `exports no constant or plain function "HIDDEN"`) {
		t.Errorf("private constant: got %v", err)
	}
}

// Floats print as the shortest decimal that reads back as the same number, which is what Go's strconv finds.
func TestFloatTextAgreesWithGo(t *testing.T) {
	t.Parallel()
	src := `import "std/io"

fn main() -> i32 {
    var x: u64 = 88172645463325252
    for i in 0..3000 {
        x = x.wrapping_mul(6364136223846793005).wrapping_add(1442695040888963407)
        var v = (x >> 11) as f64 / 9007199254740992.0
        for j in 0..i % 30 { v = v / 1e11 }
        io.println(v)
        io.println(1.0 / v)
        io.println(v as f32)
        io.println((x % 1000000) as f64 / -100.0)
        io.println((x % 1000000) as f32 / 100.0)
        io.println((x >> (i % 64)) as f64)
        io.println((x >> (i % 64)) as f32)
    }
    io.println(-0.0)
    return 0
}
`
	text := func(v float64, bits int) string {
		if math.IsInf(v, 0) {
			return "inf"
		}
		exp := 0
		if v != 0 {
			_, e, _ := strings.Cut(strconv.FormatFloat(v, 'e', -1, bits), "e")
			exp, _ = strconv.Atoi(e)
		}
		if exp < -5 || exp >= 21 {
			return strconv.FormatFloat(v, 'e', -1, bits)
		}
		if v == math.Trunc(v) {
			return strconv.FormatFloat(v, 'f', 0, bits) // all the digits, where Go's shortest has zeros
		}
		return strconv.FormatFloat(v, 'f', -1, bits)
	}
	var want strings.Builder
	x := uint64(88172645463325252)
	for i := range 3000 {
		x = x*6364136223846793005 + 1442695040888963407
		v := float64(x>>11) / 9007199254740992
		for range i % 30 {
			v = v / 1e11
		}
		n := x % 1000000
		for _, f := range []float64{v, 1 / v} {
			want.WriteString(text(f, 64) + "\n")
		}
		want.WriteString(text(float64(float32(v)), 32) + "\n")
		want.WriteString(text(float64(n)/-100, 64) + "\n")
		want.WriteString(text(float64(float32(n)/100), 32) + "\n")
		want.WriteString(text(float64(x>>(i%64)), 64) + "\n")
		want.WriteString(text(float64(float32(x>>(i%64))), 32) + "\n")
	}
	want.WriteString("-0\n")
	code, out := runSanitized(t, sanitizedProgram(t, src, "undefined"))
	got, lines := strings.Split(out, "\n"), strings.Split(want.String(), "\n")
	if code != 0 || len(got) != len(lines) {
		t.Fatalf("exit %d with %d lines, want %d", code, len(got), len(lines))
	}
	for i := range lines {
		if got[i] != lines[i] {
			t.Fatalf("line %d: got %s, want %s", i, got[i], lines[i])
		}
	}
}
