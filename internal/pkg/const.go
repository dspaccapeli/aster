package pkg

import (
	"math/big"
	"strconv"
)

// ConstField is one field of a struct constant.
type ConstField struct {
	Name  string
	Value *ConstValue
}

// ConstValue is the value of a constant or literal. The field in use depends on its type.
type ConstValue struct {
	Type   string   // interface type name, used when a field's type is private to the exporting package
	Int    *big.Int // integer types, 0 for unit, and an enum's variant by its place
	Float  float64  // f32 and f64
	Bool   bool
	Str    string
	Fields []ConstField // struct types, in struct field order

	Variant string      // enum types: the variant's name
	Payload *ConstValue // and its payload, or nil
}

// Field returns the constant value of the named field, or nil if absent.
func (v *ConstValue) Field(name string) *ConstValue {
	if v == nil {
		return nil
	}
	for _, f := range v.Fields {
		if f.Name == name {
			return f.Value
		}
	}
	return nil
}

// ConstIface is an exported constant. Importers use its value directly, so a changed value changes the
// interface and rebuilds them. Scalar values are Go literals (strconv.Quote keeps non-UTF-8 strings);
// struct values populate Fields in declaration order, and enum values Variant and Payload, with the variant's place as Value.
type ConstIface struct {
	Name   string       `json:"name"`
	Type   string       `json:"type"`
	Value  string       `json:"value,omitempty"`
	Fields []ConstIface `json:"fields,omitempty"`

	Variant string      `json:"variant,omitempty"`
	Payload *ConstIface `json:"payload,omitempty"`
}

func EncodeConst(name, typ string, v *ConstValue) ConstIface {
	return ConstIface{Name: name, Type: typ, Value: v.encode(typ)}
}

// encode writes the value of a scalar constant of type typ as a Go literal.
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
	v := &ConstValue{Type: c.Type}
	var err error
	ok := true
	switch c.Type {
	case "bool":
		v.Bool, err = strconv.ParseBool(c.Value)
	case "str":
		v.Str, err = strconv.Unquote(c.Value)
	case "f32", "f64":
		v.Float, err = strconv.ParseFloat(c.Value, 64)
	case "unit", "i8", "i16", "i32", "i64", "isize", "u8", "u16", "u32", "u64", "usize":
		v.Int, ok = new(big.Int).SetString(c.Value, 10)
	default:
		if c.Variant != "" {
			v.Variant = c.Variant
			if v.Int, ok = new(big.Int).SetString(c.Value, 10); !ok {
				return nil
			}
			if c.Payload != nil {
				if v.Payload = c.Payload.Decode(); v.Payload == nil {
					return nil
				}
			}
			return v
		}
		if c.Value != "" {
			return nil
		}
		fields := make([]ConstField, 0, len(c.Fields))
		for _, f := range c.Fields {
			fv := f.Decode()
			if fv == nil {
				return nil
			}
			fields = append(fields, ConstField{Name: f.Name, Value: fv})
		}
		v.Fields = fields
		return v
	}
	if err != nil || !ok {
		return nil
	}
	return v
}
