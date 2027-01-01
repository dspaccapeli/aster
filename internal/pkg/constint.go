package pkg

import (
	"math"
	"math/bits"
	"strconv"
	"strings"
)

// ConstInt is the value of an integer constant: a sign and 64 bits, which covers i64 and u64 alike. The zero value is 0,
// and equal numbers are equal with ==, because 0 is never negative.
//
// An operation whose result is further from 0 than 64 bits reach returns false. No integer type holds such a result.
type ConstInt struct {
	neg bool
	abs uint64
}

func NewConstInt(v int64) ConstInt {
	if v < 0 {
		return ConstInt{neg: true, abs: -uint64(v)}
	}
	return ConstInt{abs: uint64(v)}
}

// signed gives abs the sign that neg says.
func signed(neg bool, abs uint64) ConstInt {
	return ConstInt{neg: neg && abs != 0, abs: abs}
}

// ParseConstInt reads decimal digits with an optional minus sign.
func ParseConstInt(text string) (ConstInt, bool) {
	digits, neg := strings.CutPrefix(text, "-")
	abs, err := strconv.ParseUint(digits, 10, 64)
	return signed(neg, abs), err == nil
}

func (x ConstInt) String() string {
	text := strconv.FormatUint(x.abs, 10)
	if x.neg {
		return "-" + text
	}
	return text
}

// Sign is -1, 0 or 1.
func (x ConstInt) Sign() int {
	return x.Cmp(ConstInt{})
}

// Cmp is -1 if x < y, 0 if they are equal and 1 if x > y.
func (x ConstInt) Cmp(y ConstInt) int {
	switch {
	case x == y:
		return 0
	case x.neg != y.neg && x.neg, x.neg == y.neg && (x.abs < y.abs) != x.neg:
		return -1
	}
	return 1
}

// Fits reports whether an integer type of that many bits can hold x.
func (x ConstInt) Fits(width uint, signed bool) bool {
	switch {
	case !signed:
		return !x.neg && x.abs>>width == 0
	case x.neg:
		return x.abs <= 1<<(width-1)
	}
	return x.abs < 1<<(width-1)
}

// Int64 returns x as an int64, if it is one.
func (x ConstInt) Int64() (int64, bool) {
	if !x.Fits(64, true) {
		return 0, false
	}
	return int64(x.low()), true
}

// Float64 returns the float nearest to x.
func (x ConstInt) Float64() float64 {
	if x.neg {
		return -float64(x.abs)
	}
	return float64(x.abs)
}

// ConstIntFromFloat drops the fraction of f.
func ConstIntFromFloat(f float64) (ConstInt, bool) {
	abs := math.Abs(f)
	if !(abs < 1<<64) { // also a NaN
		return ConstInt{}, false
	}
	return signed(f < 0, uint64(abs)), true
}

func (x ConstInt) Neg() ConstInt {
	return signed(!x.neg, x.abs)
}

func (x ConstInt) Add(y ConstInt) (ConstInt, bool) {
	if x.neg == y.neg {
		sum, carry := bits.Add64(x.abs, y.abs, 0)
		return signed(x.neg, sum), carry == 0
	}
	if x.abs < y.abs {
		x, y = y, x
	}
	return signed(x.neg, x.abs-y.abs), true
}

func (x ConstInt) Sub(y ConstInt) (ConstInt, bool) {
	return x.Add(y.Neg())
}

func (x ConstInt) Mul(y ConstInt) (ConstInt, bool) {
	hi, lo := bits.Mul64(x.abs, y.abs)
	return signed(x.neg != y.neg, lo), hi == 0
}

// Quo rounds toward 0. y must not be 0.
func (x ConstInt) Quo(y ConstInt) ConstInt {
	return signed(x.neg != y.neg, x.abs/y.abs)
}

// Rem has the sign of x. y must not be 0.
func (x ConstInt) Rem(y ConstInt) ConstInt {
	return signed(x.neg, x.abs%y.abs)
}

// low returns the lowest 64 bits of x in two's complement. With the sign for all bits above, they are all of x.
func (x ConstInt) low() uint64 {
	if x.neg {
		return -x.abs
	}
	return x.abs
}

// fromLow is the opposite of low. Only -2^64 does not fit.
func fromLow(neg bool, low uint64) (ConstInt, bool) {
	if neg {
		return signed(true, -low), low != 0
	}
	return ConstInt{abs: low}, true
}

func (x ConstInt) And(y ConstInt) (ConstInt, bool) {
	return fromLow(x.neg && y.neg, x.low()&y.low())
}

func (x ConstInt) Or(y ConstInt) (ConstInt, bool) {
	return fromLow(x.neg || y.neg, x.low()|y.low())
}

func (x ConstInt) Xor(y ConstInt) (ConstInt, bool) {
	return fromLow(x.neg != y.neg, x.low()^y.low())
}

// Not flips every bit of a signed number, which gives -x - 1.
func (x ConstInt) Not() (ConstInt, bool) {
	return fromLow(!x.neg, ^x.low())
}

// NotUnsigned flips every bit of a number of an unsigned type of that many bits.
func (x ConstInt) NotUnsigned(width uint) ConstInt {
	return ConstInt{abs: x.abs ^ math.MaxUint64>>(64-width)}
}

// Shl multiplies x by 2^n.
func (x ConstInt) Shl(n uint) (ConstInt, bool) {
	abs := x.abs << n
	return signed(x.neg, abs), abs>>n == x.abs
}

// Shr divides x by 2^n and rounds down, so that a negative number ends at -1.
func (x ConstInt) Shr(n uint) ConstInt {
	if x.neg {
		return ConstInt{neg: true, abs: (x.abs-1)>>n + 1}
	}
	return ConstInt{abs: x.abs >> n}
}
