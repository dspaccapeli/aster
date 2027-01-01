package pkg

import (
	"fmt"
	"math"
	"math/big"
	"math/rand"
	"testing"
)

var constIntOps = []struct {
	name  string
	apply func(x, y ConstInt) (ConstInt, bool)
	big   func(z, x, y *big.Int) *big.Int
}{
	{"+", ConstInt.Add, (*big.Int).Add},
	{"-", ConstInt.Sub, (*big.Int).Sub},
	{"*", ConstInt.Mul, (*big.Int).Mul},
	{"/", func(x, y ConstInt) (ConstInt, bool) { return x.Quo(y), true }, (*big.Int).Quo},
	{"%", func(x, y ConstInt) (ConstInt, bool) { return x.Rem(y), true }, (*big.Int).Rem},
	{"&", ConstInt.And, (*big.Int).And},
	{"|", ConstInt.Or, (*big.Int).Or},
	{"^", ConstInt.Xor, (*big.Int).Xor},
}

// sameInt reports a result that is not want, or that is given although want takes more than 64 bits.
func sameInt(t *testing.T, what string, got ConstInt, ok bool, want *big.Int) {
	t.Helper()
	if fits := want.BitLen() <= 64; ok != fits {
		t.Fatalf("%s: ok is %v, want %s", what, ok, want)
	}
	if ok && got.String() != want.String() {
		t.Fatalf("%s = %s, want %s", what, got, want)
	}
	if back, parsed := ParseConstInt(got.String()); ok && (!parsed || back != got) {
		t.Fatalf("%s = %#v, but its text gives %#v", what, got, back)
	}
}

func compareWithBig(t *testing.T, x, y ConstInt) {
	t.Helper()
	bx, by := bigInt(t, x), bigInt(t, y)
	for _, op := range constIntOps {
		if (op.name == "/" || op.name == "%") && by.Sign() == 0 {
			continue
		}
		got, ok := op.apply(x, y)
		sameInt(t, fmt.Sprintf("%s %s %s", x, op.name, y), got, ok, op.big(new(big.Int), bx, by))
	}
	if got, want := x.Cmp(y), bx.Cmp(by); got != want || (x == y) != (want == 0) {
		t.Fatalf("%s compared with %s: %d, want %d", x, y, got, want)
	}
}

func compareOneWithBig(t *testing.T, x ConstInt) {
	t.Helper()
	bx := bigInt(t, x)
	sameInt(t, fmt.Sprintf("-(%s)", x), x.Neg(), true, new(big.Int).Neg(bx))
	not, ok := x.Not()
	sameInt(t, fmt.Sprintf("^(%s)", x), not, ok, new(big.Int).Not(bx))
	for n := uint(0); n <= 64; n++ {
		shifted, ok := x.Shl(n)
		sameInt(t, fmt.Sprintf("%s << %d", x, n), shifted, ok, new(big.Int).Lsh(bx, n))
		sameInt(t, fmt.Sprintf("%s >> %d", x, n), x.Shr(n), true, new(big.Int).Rsh(bx, n))
	}
	if x.Sign() != bx.Sign() {
		t.Fatalf("the sign of %s is %d", x, x.Sign())
	}
	if v, ok := x.Int64(); ok != bx.IsInt64() || ok && v != bx.Int64() {
		t.Fatalf("%s as an int64 is %d, %v", x, v, ok)
	}
	if want, _ := new(big.Float).SetInt(bx).Float64(); math.Float64bits(x.Float64()) != math.Float64bits(want) {
		t.Fatalf("%s as a float is %g, want %g", x, x.Float64(), want)
	}
	for _, width := range []uint{8, 16, 32, 64} {
		end := new(big.Int).Lsh(big.NewInt(1), width)
		if want := bx.Sign() >= 0 && bx.Cmp(end) < 0; x.Fits(width, false) != want {
			t.Fatalf("%s fits in u%d: want %v", x, width, want)
		} else if want {
			all := new(big.Int).Sub(end, big.NewInt(1))
			sameInt(t, fmt.Sprintf("^(%s as u%d)", x, width), x.NotUnsigned(width), true, all.Xor(all, bx))
		}
		half := new(big.Int).Rsh(end, 1)
		if want := bx.Cmp(half) < 0 && bx.Cmp(new(big.Int).Neg(half)) >= 0; x.Fits(width, true) != want {
			t.Fatalf("%s fits in i%d: want %v", x, width, want)
		}
	}
}

func bigInt(t *testing.T, x ConstInt) *big.Int {
	t.Helper()
	v, ok := new(big.Int).SetString(x.String(), 10)
	if !ok {
		t.Fatalf("%#v is written as %s", x, x)
	}
	return v
}

// Every value next to a power of 2, which has the limits of all integer types, with every other one.
func TestConstIntAtTheLimits(t *testing.T) {
	values := []ConstInt{{}}
	for n := 0; n <= 64; n++ {
		for d := uint64(0); d < 3; d++ {
			if abs := uint64(1)<<n + d - 1; abs != 0 {
				values = append(values, ConstInt{abs: abs}, ConstInt{neg: true, abs: abs})
			}
		}
	}
	for _, x := range values {
		compareOneWithBig(t, x)
		for _, y := range values {
			compareWithBig(t, x, y)
		}
	}
}

func TestConstIntRandomly(t *testing.T) {
	seed := rand.Int63()
	t.Logf("seed %d", seed)
	rng := rand.New(rand.NewSource(seed))
	random := func() ConstInt { // of any length, so that small numbers are as likely as large ones
		return signed(rng.Intn(2) == 0, rng.Uint64()>>rng.Intn(65))
	}
	for range 100_000 {
		x := random()
		compareWithBig(t, x, random())
		if rng.Intn(10) == 0 {
			compareOneWithBig(t, x)
		}
	}
}

func TestConstIntFromFloat(t *testing.T) {
	values := []float64{0, 0.5, 0.999, 1, 1.5, 1e-300, 1e300, math.MaxFloat64}
	for n := range 66 {
		v := math.Ldexp(1, n)
		values = append(values, math.Nextafter(v, 0), v, math.Nextafter(v, math.Inf(1)))
	}
	rng := rand.New(rand.NewSource(1))
	for range 10_000 {
		values = append(values, math.Ldexp(rng.Float64(), rng.Intn(70)))
	}
	for _, abs := range values {
		for _, v := range []float64{abs, -abs} {
			want, _ := new(big.Float).SetFloat64(v).Int(nil)
			got, ok := ConstIntFromFloat(v)
			sameInt(t, fmt.Sprintf("%g as an integer", v), got, ok, want)
		}
	}
	for _, v := range []float64{math.Inf(1), math.Inf(-1), math.NaN()} {
		if got, ok := ConstIntFromFloat(v); ok {
			t.Errorf("%g as an integer is %s", v, got)
		}
	}
}

func TestParseConstInt(t *testing.T) {
	for text, want := range map[string]string{
		"0": "0", "-0": "0", "007": "7", "-9223372036854775808": "-9223372036854775808",
		"18446744073709551615": "18446744073709551615", "-18446744073709551615": "-18446744073709551615",
	} {
		if got, ok := ParseConstInt(text); !ok || got.String() != want {
			t.Errorf("%q gives %s, %v", text, got, ok)
		}
	}
	for _, text := range []string{"", "-", "--1", "1_0", "0x1", "1.5", "18446744073709551616", "-18446744073709551616"} {
		if got, ok := ParseConstInt(text); ok {
			t.Errorf("%q gives %s, want an error", text, got)
		}
	}
}
