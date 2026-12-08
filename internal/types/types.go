package types

import (
	"aster-lang/internal/ast"
	"aster-lang/internal/diag"
)

type Kind int

const (
	KindInvalid Kind = iota
	KindVoid
	KindBool
	KindI8
	KindI16
	KindI32
	KindI64
	KindIsize
	KindU8
	KindU16
	KindU32
	KindU64
	KindUsize
	KindF32
	KindF64
	KindStr
)

type Type struct {
	Kind Kind
	Name string
}

func (t *Type) String() string {
	if t == nil {
		return "<nil>"
	}
	return t.Name
}

func (t *Type) IsInt() bool {
	if t == nil {
		return false
	}
	switch t.Kind {
	case KindI8, KindI16, KindI32, KindI64, KindIsize,
		KindU8, KindU16, KindU32, KindU64, KindUsize:
		return true
	default:
		return false
	}
}

var (
	Invalid = &Type{Kind: KindInvalid, Name: "<invalid>"}
	Void    = &Type{Kind: KindVoid, Name: "void"}
	Bool    = &Type{Kind: KindBool, Name: "bool"}
	I8      = &Type{Kind: KindI8, Name: "i8"}
	I16     = &Type{Kind: KindI16, Name: "i16"}
	I32     = &Type{Kind: KindI32, Name: "i32"}
	I64     = &Type{Kind: KindI64, Name: "i64"}
	Isize   = &Type{Kind: KindIsize, Name: "isize"}
	U8      = &Type{Kind: KindU8, Name: "u8"}
	U16     = &Type{Kind: KindU16, Name: "u16"}
	U32     = &Type{Kind: KindU32, Name: "u32"}
	U64     = &Type{Kind: KindU64, Name: "u64"}
	Usize   = &Type{Kind: KindUsize, Name: "usize"}
	F32     = &Type{Kind: KindF32, Name: "f32"}
	F64     = &Type{Kind: KindF64, Name: "f64"}
	Str     = &Type{Kind: KindStr, Name: "str"}
)

var primitives = map[string]*Type{
	"void":  Void,
	"bool":  Bool,
	"i8":    I8,
	"i16":   I16,
	"i32":   I32,
	"i64":   I64,
	"isize": Isize,
	"u8":    U8,
	"u16":   U16,
	"u32":   U32,
	"u64":   U64,
	"usize": Usize,
	"f32":   F32,
	"f64":   F64,
	"str":   Str,
}

func LookupPrimitive(name string) *Type {
	return primitives[name]
}

type ParamInfo struct {
	Name string
	Type *Type
	Span diag.Span
}

type FnSig struct {
	Name     string
	IsExtern bool
	ABI      string
	Params   []ParamInfo
	Return   *Type
	Span     diag.Span
}

// CheckedFile carries resolved types for every expression and binding in an ast.File.
type CheckedFile struct {
	File      *ast.File
	Fns       map[string]*FnSig
	ExprTypes []*Type // indexed by ast.ExprID
	StmtTypes []*Type // indexed by ast.StmtID (for Let/Var)
}
