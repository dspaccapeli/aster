package types

import (
	"fmt"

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
	KindStruct
	KindEnum
	KindSlice
)

type FieldInfo struct {
	Pub  bool
	Name string
	Type *Type
	Span diag.Span
}

type VariantInfo struct {
	Name    string
	Payload *Type // nil for unit variant
	Span    diag.Span
}

type Type struct {
	Kind     Kind
	Name     string // canonical display/registry name (e.g. "Point", "Option<i32>")
	BaseName string // unparameterized name for enums/structs (e.g. "Option", "Result")
	Fields   []FieldInfo
	Variants []VariantInfo
	Elem     *Type // for KindSlice, Option<T> (Elem=T), Result<T,E> (Elem=T)
	ErrType  *Type // for Result<T,E> (ErrType=E)
	IsOption bool
	IsResult bool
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

func (t *Type) IsNumeric() bool {
	return t != nil && (t.IsInt() || t.Kind == KindF32 || t.Kind == KindF64)
}

func (t *Type) FieldByName(name string) (*FieldInfo, int) {
	for i := range t.Fields {
		if t.Fields[i].Name == name {
			return &t.Fields[i], i
		}
	}
	return nil, -1
}

func (t *Type) VariantByName(name string) (*VariantInfo, int) {
	for i := range t.Variants {
		if t.Variants[i].Name == name {
			return &t.Variants[i], i
		}
	}
	return nil, -1
}

func (t *Type) HasPayloads() bool {
	for _, v := range t.Variants {
		if v.Payload != nil {
			return true
		}
	}
	return false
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

// VariantRef records a resolved enum variant constructor (unit or payload).
type VariantRef struct {
	Enum       *Type
	VariantIdx int
}

// CheckedFile carries resolved types and metadata for an ast.File.
type CheckedFile struct {
	File             *ast.File
	Fns              map[string]*FnSig
	NamedTypes       map[string]*Type
	TypeOrder        []*Type // user + instantiated Slice/Option/Result types in C emission order
	ExprTypes        []*Type // indexed by ast.ExprID
	StmtTypes        []*Type // indexed by ast.StmtID (Let/Var/For)
	VariantExprs     map[ast.ExprID]VariantRef
	BuiltinMethods   map[ast.ExprID]string // e.g. "len"
	ArmVariantIdx    map[ast.StmtID][]int  // per StmtMatch, resolved variant index per arm (-1 for non-variant)
}

func (cf *CheckedFile) InternSlice(elem *Type) *Type {
	name := fmt.Sprintf("Slice<%s>", elem.Name)
	if existing, ok := cf.NamedTypes[name]; ok {
		return existing
	}
	t := &Type{
		Kind:     KindSlice,
		Name:     name,
		BaseName: "Slice",
		Elem:     elem,
	}
	cf.NamedTypes[name] = t
	cf.TypeOrder = append(cf.TypeOrder, t)
	return t
}

func (cf *CheckedFile) InternOption(elem *Type) *Type {
	name := fmt.Sprintf("Option<%s>", elem.Name)
	if existing, ok := cf.NamedTypes[name]; ok {
		return existing
	}
	t := &Type{
		Kind:     KindEnum,
		Name:     name,
		BaseName: "Option",
		Elem:     elem,
		IsOption: true,
		Variants: []VariantInfo{
			{Name: "Some", Payload: elem},
			{Name: "None", Payload: nil},
		},
	}
	cf.NamedTypes[name] = t
	cf.TypeOrder = append(cf.TypeOrder, t)
	return t
}

func (cf *CheckedFile) InternResult(okType, errType *Type) *Type {
	name := fmt.Sprintf("Result<%s, %s>", okType.Name, errType.Name)
	if existing, ok := cf.NamedTypes[name]; ok {
		return existing
	}
	t := &Type{
		Kind:     KindEnum,
		Name:     name,
		BaseName: "Result",
		Elem:     okType,
		ErrType:  errType,
		IsResult: true,
		Variants: []VariantInfo{
			{Name: "Ok", Payload: okType},
			{Name: "Err", Payload: errType},
		},
	}
	cf.NamedTypes[name] = t
	cf.TypeOrder = append(cf.TypeOrder, t)
	return t
}
