package pkg

import (
	"math/big"
	"strconv"
)

// ConstValue is the value of a constant or literal. The field in use depends on its type.
type ConstValue struct {
	Int   *big.Int // integer types
	Float float64  // f32 and f64
	Bool  bool
	Str   string
}

// ConstIface is an exported constant. Importers use its value directly, so a changed value changes the
// interface and rebuilds them. Value is a Go literal: strconv.Quote keeps strings that are not valid UTF-8.
type ConstIface struct {
	Name  string `json:"name"`
	Type  string `json:"type"`
	Value string `json:"value"`
}

func EncodeConst(name, typ string, v *ConstValue) ConstIface {
	return ConstIface{Name: name, Type: typ, Value: v.encode(typ)}
}

// encode writes the value of a constant of type typ as a Go literal.
func (v *ConstValue) encode(typ string) string {
	var text string
	switch typ {
	case "bool":
		text = strconv.FormatBool(v.Bool)
	case "str":
		text = strconv.Quote(v.Str)
	case "f32", "f64":
		text = strconv.FormatFloat(v.Float, 'g', -1, 64)
	default:
		text = v.Int.String()
	}
	return text
}

// Decode returns the constant's value, or nil if it is malformed.
func (c ConstIface) Decode() *ConstValue {
	v := &ConstValue{}
	var err error
	ok := true
	switch c.Type {
	case "bool":
		v.Bool, err = strconv.ParseBool(c.Value)
	case "str":
		v.Str, err = strconv.Unquote(c.Value)
	case "f32", "f64":
		v.Float, err = strconv.ParseFloat(c.Value, 64)
	default:
		v.Int, ok = new(big.Int).SetString(c.Value, 10)
	}
	if err != nil || !ok {
		return nil
	}
	return v
}
