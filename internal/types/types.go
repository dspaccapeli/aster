package types

import (
	"fmt"
	"strings"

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
	KindRawPtr
	KindStruct
	KindEnum
	KindSlice
	KindFn
	KindTypeParam
	KindSelf
	KindClosure // Fn(...) -> R: non-escaping closure; only a function parameter type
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
	Kind           Kind
	PkgPath        string // defining package ("" for primitives)
	Pub            bool
	Name           string // canonical display/registry name (e.g. "Point", "Option<i32>")
	BaseName       string // unparameterized name for enums/structs (e.g. "Option", "Result")
	Fields         []FieldInfo
	Variants       []VariantInfo
	Elem           *Type // for KindSlice, Option<T> (Elem=T), Result<T,E> (Elem=T)
	ErrType        *Type // for Result<T,E> (ErrType=E)
	IsOption       bool
	IsResult       bool
	IsCopy         bool
	HasDrop        bool
	DropFn         *FnSig
	Methods        map[string]*FnSig
	TypeParamIndex int         // for KindTypeParam
	Bound          *TraitInfo  // for KindTypeParam (nil if unbounded)
	FnParams       []ParamInfo // for KindFn and KindClosure
	FnReturn       *Type       // for KindFn and KindClosure
}

// NeedsDrop reports whether values of this type require running Drop (directly or recursively).
func (t *Type) NeedsDrop() bool {
	if t == nil {
		return false
	}
	if t.Kind == KindTypeParam {
		return true // generic T may have Drop at runtime (checked dynamically via TypeInfo.drop)
	}
	if t.HasDrop {
		return true
	}
	switch t.Kind {
	case KindStruct:
		for _, f := range t.Fields {
			if f.Type.NeedsDrop() {
				return true
			}
		}
	case KindEnum:
		for _, v := range t.Variants {
			if v.Payload != nil && v.Payload.NeedsDrop() {
				return true
			}
		}
	}
	return false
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
	Invalid  = &Type{Kind: KindInvalid, Name: "<invalid>", IsCopy: true}
	Void     = &Type{Kind: KindVoid, Name: "void", IsCopy: true}
	Bool     = &Type{Kind: KindBool, Name: "bool", IsCopy: true}
	I8       = &Type{Kind: KindI8, Name: "i8", IsCopy: true}
	I16      = &Type{Kind: KindI16, Name: "i16", IsCopy: true}
	I32      = &Type{Kind: KindI32, Name: "i32", IsCopy: true}
	I64      = &Type{Kind: KindI64, Name: "i64", IsCopy: true}
	Isize    = &Type{Kind: KindIsize, Name: "isize", IsCopy: true}
	U8       = &Type{Kind: KindU8, Name: "u8", IsCopy: true}
	U16      = &Type{Kind: KindU16, Name: "u16", IsCopy: true}
	U32      = &Type{Kind: KindU32, Name: "u32", IsCopy: true}
	U64      = &Type{Kind: KindU64, Name: "u64", IsCopy: true}
	Usize    = &Type{Kind: KindUsize, Name: "usize", IsCopy: true}
	F32      = &Type{Kind: KindF32, Name: "f32", IsCopy: true}
	F64      = &Type{Kind: KindF64, Name: "f64", IsCopy: true}
	Str      = &Type{Kind: KindStr, Name: "str", IsCopy: true}
	RawPtr   = &Type{Kind: KindRawPtr, Name: "rawptr", IsCopy: true}
	SelfType = &Type{Kind: KindSelf, Name: "Self"}
)

var primitives = map[string]*Type{
	"void":   Void,
	"bool":   Bool,
	"i8":     I8,
	"i16":    I16,
	"i32":    I32,
	"i64":    I64,
	"isize":  Isize,
	"u8":     U8,
	"u16":    U16,
	"u32":    U32,
	"u64":    U64,
	"usize":  Usize,
	"f32":    F32,
	"f64":    F64,
	"str":    Str,
	"rawptr": RawPtr,
}

func LookupPrimitive(name string) *Type {
	return primitives[name]
}

type ParamInfo struct {
	Mode   ast.ParamMode
	IsSelf bool
	Name   string
	Type   *Type
	Span   diag.Span
}

type TraitInfo struct {
	PkgPath string
	Pub     bool
	Name    string
	Methods []*FnSig
	Span    diag.Span
}

func (tr *TraitInfo) MethodByName(name string) *FnSig {
	for _, m := range tr.Methods {
		if m.Name == name {
			return m
		}
	}
	return nil
}

type TraitImplKey struct {
	Trait  string
	Target string
}

type TraitImpl struct {
	PkgPath     string
	Trait       *TraitInfo
	Target      *Type
	Methods     map[string]*FnSig
	Synthesized bool // true for @derive(...) or primitive built-ins
	IsBuiltin   bool // true for primitive built-in Eq/Clone/Debug
	Imported    bool // true when loaded from an imported package's .iface
	Span        diag.Span
}

type TraitMethodRef struct {
	TypeParam *Type
	Trait     *TraitInfo
	Method    *FnSig
}

type FnSig struct {
	PkgPath    string
	Pub        bool
	Name       string
	OwnerType  *Type // non-nil for methods in impl blocks
	TraitName  string
	DeclID     ast.DeclID
	IsExtern   bool
	ABI        string
	TypeParams []*Type // non-empty for polymorphic generic functions
	Params     []ParamInfo
	Return     *Type
	Span       diag.Span
}

// VariantRef records a resolved enum variant constructor (unit or payload).
type VariantRef struct {
	Enum       *Type
	VariantIdx int
}

// CheckedFile carries resolved types and metadata for an ast.File.
type CheckedFile struct {
	PkgPath          string
	File             *ast.File
	Fns              map[string]*FnSig
	NamedTypes       map[string]*Type
	TypeOrder        []*Type // user + instantiated Slice/Option/Result types in C emission order
	Traits           map[string]*TraitInfo
	TraitOrder       []*TraitInfo
	TraitImpls       map[TraitImplKey]*TraitImpl
	TraitImplOrder   []*TraitImpl
	ExprTypes        []*Type // indexed by ast.ExprID
	StmtTypes        []*Type // indexed by ast.StmtID (Let/Var/For)
	VariantExprs     map[ast.ExprID]VariantRef
	BuiltinMethods   map[ast.ExprID]string // e.g. "len"
	MethodCalls      map[ast.ExprID]*FnSig // resolved concrete method call signatures
	PkgFnCalls       map[ast.ExprID]*FnSig // resolved cross-package function call signatures
	FnValExprs       map[ast.ExprID]*FnSig // ExprIdent referencing a function as a first-class fn pointer
	TraitMethodCalls map[ast.ExprID]TraitMethodRef
	GenericCalls     map[ast.ExprID][]*Type // concrete type args per generic function call
	DeclSigs         map[ast.DeclID]*FnSig  // DeclID -> FnSig (for both top-level fns and impl methods)
	ArmVariantIdx    map[ast.StmtID][]int   // per StmtMatch, resolved variant index per arm (-1 for non-variant)
	ClosureTypes     map[string]*Type       // interned Fn(...) -> R types by canonical name
	Lambdas          map[ast.ExprID]*LambdaInfo
	ClosureCalls     map[ast.ExprID]*Type // calls whose callee is a closure-typed local, to that closure type
	CaptureIdents    map[ast.ExprID]bool  // identifiers that name a variable captured by the innermost enclosing lambda
}

func (cf *CheckedFile) LookupTraitImpl(traitName string, target *Type) *TraitImpl {
	if target == nil {
		return nil
	}
	return cf.TraitImpls[TraitImplKey{Trait: traitName, Target: target.Name}]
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
		IsCopy:   true,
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
		IsCopy:   elem.IsCopy,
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
		IsCopy:   okType.IsCopy && errType.IsCopy,
		Variants: []VariantInfo{
			{Name: "Ok", Payload: okType},
			{Name: "Err", Payload: errType},
		},
	}
	cf.NamedTypes[name] = t
	cf.TypeOrder = append(cf.TypeOrder, t)
	return t
}

// Capture is a variable from an enclosing scope that a lambda body refers to. Closures are
// non-escaping and capture by reference: the environment holds a pointer to the variable.
type Capture struct {
	Name             string
	Type             *Type
	Written          bool // the body assigns to it, or passes it as inout
	FromOuterCapture bool // the variable is itself a capture of the enclosing lambda
}

// LambdaInfo is the checker's summary of one closure expression.
type LambdaInfo struct {
	Type     *Type // the Fn(...) -> R type the lambda was checked against
	Params   []ParamInfo
	Captures []*Capture // in order of first use
}

// InternClosure returns the canonical Fn(...) -> R type for the given signature.
func (cf *CheckedFile) InternClosure(params []ParamInfo, ret *Type) *Type {
	parts := make([]string, len(params))
	for i, p := range params {
		if p.Mode != ast.ModeLet {
			parts[i] = p.Mode.String() + " " + p.Type.Name
		} else {
			parts[i] = p.Type.Name
		}
	}
	name := "Fn(" + strings.Join(parts, ", ") + ") -> " + ret.Name
	if existing, ok := cf.ClosureTypes[name]; ok {
		return existing
	}
	ps := make([]ParamInfo, len(params))
	for i, p := range params {
		ps[i] = ParamInfo{Mode: p.Mode, Type: p.Type}
	}
	t := &Type{Kind: KindClosure, Name: name, IsCopy: true, FnParams: ps, FnReturn: ret}
	cf.ClosureTypes[name] = t
	return t
}
