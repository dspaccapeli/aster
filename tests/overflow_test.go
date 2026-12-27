package tests

import (
	"errors"
	"fmt"
	"math/big"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"aster-lang/internal/driver"
)

var intTypes = []struct {
	name   string
	bits   uint
	signed bool
}{
	{"i8", 8, true}, {"i16", 16, true}, {"i32", 32, true}, {"i64", 64, true}, {"isize", 64, true},
	{"u8", 8, false}, {"u16", 16, false}, {"u32", 32, false}, {"u64", 64, false}, {"usize", 64, false},
}

func intLimits(bits uint, signed bool) (lo, hi *big.Int) {
	one := big.NewInt(1)
	if signed {
		hi = new(big.Int).Sub(new(big.Int).Lsh(one, bits-1), one)
		return new(big.Int).Not(hi), hi
	}
	return new(big.Int), new(big.Int).Sub(new(big.Int).Lsh(one, bits), one)
}

// The operators, a.checked_add(b) and a.wrapping_add(b), against Go's big integers, for pairs of values where something
// could go wrong. Where the result fits, an operator gives it; where it does not, TestOverflowPanics looks at it.
func TestArithmeticAtTheLimits(t *testing.T) {
	t.Parallel()
	ops := []struct {
		name, sign string
		apply      func(z, x, y *big.Int) *big.Int
	}{
		{"add", "+", (*big.Int).Add}, {"sub", "-", (*big.Int).Sub}, {"mul", "*", (*big.Int).Mul},
	}
	var fns, calls, want strings.Builder
	for _, ty := range intTypes {
		lo, hi := intLimits(ty.bits, ty.signed)
		fmt.Fprintf(&fns, "fn at_%[1]s(a: %[1]s, b: %[1]s) {\n", ty.name)
		for _, op := range ops {
			fmt.Fprintf(&fns, `    io.print(a.wrapping_%[1]s(b))
    match a.checked_%[1]s(b) {
        Option.Some(v) => {
            var c = a
            c %[2]s= b
            io.println(if_same(v == a %[2]s b && v == c && v == a.wrapping_%[1]s(b)))
        },
        Option.None => { io.println(" none") },
    }
`, op.name, op.sign)
		}
		fns.WriteString("}\n")

		half := new(big.Int).Rsh(hi, 1)
		root := new(big.Int).Sqrt(hi)
		values := []*big.Int{lo, new(big.Int).Add(lo, big.NewInt(1)), big.NewInt(0), big.NewInt(1), big.NewInt(2), root,
			new(big.Int).Add(root, big.NewInt(1)), half, new(big.Int).Add(half, big.NewInt(1)), hi}
		if ty.signed {
			values = append(values, big.NewInt(-1), big.NewInt(-2))
		}
		for _, a := range values {
			for _, b := range values {
				fmt.Fprintf(&calls, "    at_%s(%s, %s)\n", ty.name, a, b)
				for _, op := range ops {
					r := op.apply(new(big.Int), a, b)
					fits := " same"
					if r.Cmp(lo) < 0 || r.Cmp(hi) > 0 {
						fits = " none"
						r.Sub(r, lo)
						r.Mod(r, new(big.Int).Lsh(big.NewInt(1), ty.bits)) // Mod gives no negative numbers
						r.Add(r, lo)
					}
					fmt.Fprintf(&want, "%s%s\n", r, fits)
				}
			}
		}
	}
	src := "import \"std/io\"\nfn if_same(same: bool) -> str { if same { return \" same\" }\n return \" DIFFERENT\" }\n" +
		fns.String() + "fn main() -> i32 {\n" + calls.String() + "    return 0\n}\n"
	for _, san := range append([]string{""}, sanitizerModes()...) {
		code, out := runSanitized(t, sanitizedProgram(t, src, san))
		if code != 0 {
			t.Fatalf("exit %d with sanitizer %q:\n%.2000s", code, san, out)
		}
		got, wanted := strings.Split(out, "\n"), strings.Split(want.String(), "\n")
		if len(got) != len(wanted) {
			t.Fatalf("%d lines, want %d", len(got), len(wanted))
		}
		for i := range got {
			if got[i] != wanted[i] {
				t.Fatalf("line %d (sanitizer %q): got %q, want %q", i+1, san, got[i], wanted[i])
			}
		}
	}
}

// Every way to go past a limit stops the program at its line, in a dev build and in a release build. What the program did
// before that is done, and nothing after it.
func TestOverflowPanics(t *testing.T) {
	t.Parallel()
	cases := []struct{ body, before, want string }{
		{"let x = -id(-2147483647 - 1)", "", "subtraction"},
		{"let x = -(small(100) + 28)", "", "addition"},
		{"var x = id(2147483647)\n x += 1", "", "addition"},
		{"var p = P { n: 0 }\n p.n -= 1", "", "subtraction"},
		{"var s = vec.from([200 as u8])\n s[0] *= 2", "", "multiplication"},
		{"var v = vec.Vec<i32>.new()\n let x = v.len() - 1", "", "subtraction"},
		{"let x = id(-2147483648) / id(-1)", "", "division"},
		{"var x = id(-2147483648)\n x /= id(-1)", "", "division"},
		// The types that C computes as int.
		{"let x = (small(127) + small(1)) as i32", "", "addition"},
		{"let x = small(127) + 1 < 0", "", "addition"},
		// Order: C does not say which operand comes first.
		{"let x = say(1) + (id(2147483647) + 1)", "1", "addition"},
		{"let x = (id(2147483647) + 1) + say(1)", "", "addition"},
		{"let x = two(id(2147483647) + 1, say(1))", "", "addition"},
		{"let x = say(1) + say(2) * id(2147483647) + say(3)", "12", "multiplication"},
		{"let x = id(2147483647) + 1 > 0 && say(1) > 0", "", "addition"},
		{"let x = id(2147483647).wrapping_add(1) < 0 && say(1) + id(2147483647) > 0", "1", "addition"},
	}
	for _, ty := range intTypes {
		lo, hi := intLimits(ty.bits, ty.signed)
		for _, c := range []struct{ a, op, b, want string }{
			{hi.String(), "+", "1", "addition"}, {lo.String(), "-", "1", "subtraction"},
			{new(big.Int).Add(new(big.Int).Rsh(hi, 1), big.NewInt(1)).String(), "*", "2", "multiplication"},
		} {
			cases = append(cases, struct{ body, before, want string }{
				fmt.Sprintf("let a: %s = %s\n let x = a %s one_%s(%s)", ty.name, c.a, c.op, ty.name, c.b), "", c.want})
		}
	}

	var src strings.Builder
	src.WriteString("import \"std/io\"\nimport \"std/os\"\nimport \"std/text\"\nimport \"std/vec\"\n")
	line := 5
	lines := make([]int, len(cases))
	for i, tc := range cases {
		fmt.Fprintf(&src, "fn case%d() { %s\n io.print(\"after\") }\n", i, tc.body)
		lines[i] = line + strings.Count(tc.body, "\n") // it is the last statement that panics
		line = lines[i] + 2
	}
	src.WriteString(`struct P { n: u32 }
fn id(x: i32) -> i32 { return x }
fn small(x: i8) -> i8 { return x }
fn two(a: i32, b: i32) -> i32 { return a }
fn say(x: i32) -> i32 { io.print(x)
 return x }
`)
	for _, ty := range intTypes {
		fmt.Fprintf(&src, "fn one_%[1]s(x: %[1]s) -> %[1]s { return x }\n", ty.name)
	}
	src.WriteString("fn main() -> i32 {\n let n = text.parse_i64(os.args()[1]).unwrap()\n")
	for i := range cases {
		fmt.Fprintf(&src, " if n == %d { case%d() }\n", i, i)
	}
	src.WriteString(" return 0\n}\n")

	root := writeProject(t, map[string]string{"app/main.aster": src.String()})
	for _, release := range []bool{false, true} {
		opts := packageOptions(t)
		opts.Release = release
		opts.CacheDir, opts.Output = filepath.Join(root, "cache"), filepath.Join(root, "bin")
		if _, err := driver.BuildProject(root, "app", opts); err != nil {
			t.Fatal(err)
		}
		for i, tc := range cases {
			var stdout, stderr strings.Builder
			cmd := exec.Command(opts.Output, strconv.Itoa(i))
			cmd.Stdout, cmd.Stderr = &stdout, &stderr
			err := cmd.Run()
			var exit *exec.ExitError
			want := fmt.Sprintf("main.aster:%d: integer overflow in %s\n", lines[i], tc.want)
			if !errors.As(err, &exit) || stdout.String() != tc.before || !strings.HasSuffix(stderr.String(), want) {
				t.Errorf("release %v, %s:\ngot %v, output %q, stderr %q; want output %q and a panic ending in %q",
					release, tc.body, err, stdout.String(), stderr.String(), tc.before, want)
			}
		}
	}
}

func TestWrappingAndCheckedMistakes(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ stmt, want string }{
		{"a.wrapping_add()", "wrapping_add() expects 1 argument, got 0"},
		{"a.checked_mul(1, 2)", "checked_mul() expects 1 argument, got 2"},
		{"a.wrapping_sub(b)", `argument 1 to "wrapping_sub" has type u8, expected i32`},
		{"a.wrapping_add(4000000000)", "4000000000"},
		{"a.wrapping_div(1)", "wrapping_div"},
		{"f.wrapping_add(1.0)", "wrapping_add"},
	} {
		_, text, err := driver.CheckSource("neg.aster", []byte("fn main() -> i32 {\n let a = 1\n let b: u8 = 1\n let f = 1.5\n let c = "+tc.stmt+"\n return 0\n}"))
		if err == nil || !strings.Contains(text, tc.want) {
			t.Errorf("%s: want an error with %q, got:\n%s", tc.stmt, tc.want, text)
		}
	}
}
