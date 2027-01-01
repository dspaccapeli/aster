package types_test

import (
	"fmt"
	"math/big"
	"strings"
	"testing"

	"aster-lang/internal/diag"
	"aster-lang/internal/lexer"
	"aster-lang/internal/parser"
	"aster-lang/internal/types"
)

// Every operator and cast in a constant, for the limits of every integer type, against Go's big integers: the value if it
// fits, and otherwise the error, which names the value if that has 64 bits at most.
func TestConstantsAtTheLimits(t *testing.T) {
	one := big.NewInt(1)
	type intType struct {
		name   string
		bits   uint
		lo, hi *big.Int
	}
	var intTypes []intType
	for _, bits := range []uint{8, 16, 32, 64} {
		end := new(big.Int).Lsh(one, bits)
		half := new(big.Int).Rsh(end, 1)
		signed := intType{fmt.Sprintf("i%d", bits), bits, new(big.Int).Neg(half), new(big.Int).Sub(half, one)}
		unsigned := intType{fmt.Sprintf("u%d", bits), bits, new(big.Int), new(big.Int).Sub(end, one)}
		intTypes = append(intTypes, signed, unsigned)
		if bits == 64 {
			signed.name, unsigned.name = "isize", "usize"
			intTypes = append(intTypes, signed, unsigned)
		}
	}
	ops := []struct {
		sign  string
		apply func(z, x, y *big.Int) *big.Int
	}{
		{"+", (*big.Int).Add}, {"-", (*big.Int).Sub}, {"*", (*big.Int).Mul}, {"/", (*big.Int).Quo}, {"%", (*big.Int).Rem},
		{"&", (*big.Int).And}, {"|", (*big.Int).Or}, {"^", (*big.Int).Xor},
	}
	comparisons := []struct {
		sign string
		ok   func(order int) bool
	}{
		{"==", func(n int) bool { return n == 0 }}, {"!=", func(n int) bool { return n != 0 }},
		{"<", func(n int) bool { return n < 0 }}, {"<=", func(n int) bool { return n <= 0 }},
		{">", func(n int) bool { return n > 0 }}, {">=", func(n int) bool { return n >= 0 }},
	}

	var src strings.Builder
	want := make(map[string]string) // by constant: its value or error
	line := make(map[int]string)    // the constant on each line
	lines := 0
	define := func(name, typ, value, result string) {
		lines++
		fmt.Fprintf(&src, "const %s: %s = %s\n", name, typ, value)
		want[name], line[lines] = result, name
	}
	result := func(ty intType, v *big.Int) string {
		switch {
		case v.Cmp(ty.lo) >= 0 && v.Cmp(ty.hi) <= 0:
			return v.String()
		case v.BitLen() > 64:
			return "constant does not fit in " + ty.name
		}
		return fmt.Sprintf("constant %s does not fit in %s", v, ty.name)
	}
	count := 0
	compute := func(ty intType, value string, v *big.Int) {
		count++
		define(fmt.Sprintf("R%d", count), ty.name, value, result(ty, v))
	}

	for _, ty := range intTypes {
		values := []*big.Int{ty.lo, new(big.Int).Add(ty.lo, one), new(big.Int), one, big.NewInt(2), new(big.Int).Rsh(ty.hi, 1),
			new(big.Int).Sub(ty.hi, one), ty.hi}
		if ty.lo.Sign() < 0 {
			values = append(values, big.NewInt(-1), big.NewInt(-2))
		}
		names := make([]string, len(values))
		for i, v := range values {
			names[i] = fmt.Sprintf("V%d_%s", i, ty.name)
			define(names[i], ty.name, v.String(), v.String())
		}
		for i, x := range values {
			not := new(big.Int).Not(x)
			if ty.lo.Sign() == 0 {
				not.Sub(ty.hi, x)
			} else {
				compute(ty, "-"+names[i], new(big.Int).Neg(x))
			}
			compute(ty, "^"+names[i], not)
			for _, to := range intTypes {
				compute(to, names[i]+" as "+to.name, x)
			}
			for _, n := range []uint{0, 1, ty.bits - 1, ty.bits, 63, 64, 65, 1000} {
				shl := new(big.Int).Lsh(x, n)
				compute(ty, fmt.Sprintf("%s << %d", names[i], n), shl)
				compute(ty, fmt.Sprintf("%s >> %d", names[i], n), new(big.Int).Rsh(x, n))
			}
			for j, y := range values {
				for _, op := range ops {
					if y.Sign() != 0 || op.sign != "/" && op.sign != "%" {
						compute(ty, names[i]+" "+op.sign+" "+names[j], op.apply(new(big.Int), x, y))
					}
				}
				for _, c := range comparisons {
					count++
					define(fmt.Sprintf("R%d", count), "bool", names[i]+" "+c.sign+" "+names[j], fmt.Sprint(c.ok(x.Cmp(y))))
				}
			}
		}
		// The floats on both sides of the limits, where a cast has to be checked before it is made.
		for _, v := range []struct {
			text string
			v    *big.Int
		}{
			{"-0.5", new(big.Int)}, {"1.9", one}, {"-1.9", big.NewInt(-1)},
			{"9223372036854774784.0", big.NewInt(9223372036854774784)}, {"9223372036854775808.0", new(big.Int).Lsh(one, 63)},
			{"-9223372036854775808.0", new(big.Int).Neg(new(big.Int).Lsh(one, 63))},
			{"18446744073709549568.0", new(big.Int).SetUint64(18446744073709549568)}, {"18446744073709551616.0", new(big.Int).Lsh(one, 64)},
			{"-18446744073709551616.0", new(big.Int).Neg(new(big.Int).Lsh(one, 64))},
		} {
			compute(ty, v.text+" as "+ty.name, v.v)
		}
	}

	fs := diag.NewFileSet()
	f := fs.AddFile("limits.aster", []byte(src.String()))
	diags := &diag.Bag{}
	checked := types.Check(parser.Parse(f.ID, lexer.Scan(f, diags), diags), diags)
	got := make(map[string]string)
	for name, k := range checked.Consts {
		got[name] = types.FormatConst(k.Type, k.Value)
	}
	for _, d := range diags.Diags {
		n := strings.Count(src.String()[:d.Span.Start], "\n") + 1
		got[line[n]] += d.Msg
	}
	wrong := 0
	for n := 1; n <= lines; n++ {
		if name := line[n]; got[name] != want[name] {
			if wrong++; wrong <= 20 {
				t.Errorf("%s\n got %s\nwant %s", strings.Split(src.String(), "\n")[n-1], got[name], want[name])
			}
		}
	}
	if wrong > 20 {
		t.Errorf("%d constants are wrong in all", wrong)
	}
	t.Logf("%d constants", lines)
}
