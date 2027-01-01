package types

import (
	"fmt"
	"strings"

	"aster-lang/internal/ast"
	"aster-lang/internal/diag"
	"aster-lang/internal/pkg"
)

type Kind int

const (
	KindInvalid Kind = iota
	KindUnit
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
	KindArray // [T; N]: value-type fixed-size array with compile-time constant length ArrayLen
	KindCFn   // extern "C" fn(...) -> R: a bare C function pointer, copied and compared like any pointer
	KindTypeParam
	KindSelf
	KindPtr // Ptr<T>: unchecked typed pointer; its operations are unsafe

	// An Aster callable, fn(...) -> R, inout fn(...) -> R or sink fn(...) -> R, is one of two types with the same
	// spelling. Which one a signature means follows from where the type stands (see Checker.resolveParamType).
	KindFnLent  // a plain parameter `f: fn()` or `f: inout fn()`: lent for the call, so it can only be called or passed on
	KindFnOwned // everywhere else: a value that owns what it captured, moved and dropped like any other
)

type FieldInfo struct {
	Pub  bool
	Name string
	Type *Type
	// Default is the value it has where a struct literal leaves it out, or nil. For an instance of a generic struct, its
	// template has it (see fieldDefault).
	Default *pkg.ConstValue
	Span    diag.Span
}

// FieldDefault is a field that a struct literal leaves out, with the value that it gets.
type FieldDefault struct {
	Name  string
	Type  *Type
	Value *pkg.ConstValue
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
	Imported       bool   // declared by another package and loaded from its .iface
	Name           string // name in the defining package (e.g. "Point"); composites use their parts' String()
	BaseName       string // unparameterized name for enums/structs (e.g. "Option", "Result")
	Fields         []FieldInfo
	Variants       []VariantInfo
	Elem           *Type // for KindSlice, KindArray, KindPtr, Option<T> (Elem=T), Result<T,E> (Elem=T)
	ArrayLen       int64 // for KindArray: compile-time constant length N >= 0
	ErrType        *Type // for Result<T,E> (ErrType=E)
	IsOption       bool
	IsResult       bool
	IsCopy         bool
	HasDrop        bool // it has a Drop of its own, besides dropping what it holds
	DropFn         *FnSig
	Methods        map[string]*FnSig
	OriginPkg      string            // for an instance of a generic struct: the package that declares the template
	InstArgs       []*Type           // for an instance of a generic struct: its type arguments (BaseName is the template)
	Unmet          map[string]string // for an instance: the methods it lacks because of an impl's bounds, and why
	TypeParamIndex int               // for KindTypeParam
	Bounds         []*TraitInfo      // for KindTypeParam: the traits it is bounded by, `T: Eq + Hash`
	FnParams       []ParamInfo       // for the function kinds
	FnReturn       *Type             // for the function kinds
	returnHint     *enumHint         // for the type expected of a closure whose FnReturn is not known yet
	Invoke         ast.ParamMode     // for KindFnLent and KindFnOwned: how a call uses it, as a method's self mode does
	Sendable       bool              // for KindFnLent and KindFnOwned: @sendable; for KindTypeParam: it has a Sendable bound
	Vouched        bool              // its package says `unsafe impl Sendable`
	VouchedIf      []*Type           // for an instance that is Vouched: the arguments that must be Sendable for it to hold
	NotSendable    string            // for an imported type: why it is not Sendable, or ""
	DropsParts     bool              // for an imported type: something it holds needs to be dropped
	// Linear says that a value of this type must be used up: passed to something that takes it, never just dropped (see
	// linear.go). LinearDecl says that its declaration does, and not only what the type is applied to.
	Linear, LinearDecl bool
	Lacks              map[string]string // for a declared type: the structural traits it does not have, by trait key, and why
	LocalID            int               // non-zero for a function-local struct or enum
	OriginLocalID      int               // non-zero for an instance of a function-local generic struct or enum

	ConstEligible     bool // imported struct or enum is const-eligible, including its private fields
	ConstStructuralEq bool // imported struct or enum compares all that it holds with synthesized Eq
}

// CopyOnUse reports whether reading a value of this type copies it without moving ownership:
// `@copy` types copy their bits, and `str` retains its reference count.
func (t *Type) CopyOnUse() bool {
	return t != nil && (t.IsCopy || t.Kind == KindStr)
}

// NonEscaping reports whether values of this type are borrowed views that cannot escape the
// call or statement they belong to (slices and lent callables).
func (t *Type) NonEscaping() bool {
	return t != nil && (t.Kind == KindSlice || t.Kind == KindFnLent)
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
	return t.Kind == KindStr || t.Kind == KindFnOwned || t.partsNeedDrop()
}

// partsNeedDrop reports whether something that a value of this type holds requires running Drop.
func (t *Type) partsNeedDrop() bool {
	if t.DropsParts {
		return true
	}
	if t.Kind == KindArray {
		return t.ArrayLen > 0 && t.Elem.NeedsDrop()
	}
	found := false
	t.forEachMember(func(_, _ string, _ diag.Span, typ **Type) bool {
		if (*typ).NeedsDrop() {
			found = true
			return false
		}
		return true
	})
	return found
}

// String is the type's name as seen from the package being checked. Imported types are qualified by
// their package path, so two types have the same String only if they are the same type (apart from
// type parameters, see typeParamKey). Interning, trait impl lookup and .iface files rely on that.
func (t *Type) String() string {
	if t == nil {
		return "<nil>"
	}
	if t.Imported {
		return t.PkgPath + "." + t.Name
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
	Unit     = &Type{Kind: KindUnit, Name: "unit", IsCopy: true}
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
	Str      = &Type{Kind: KindStr, Name: "str"} // counted: copying it adds to the count, see runtime.h
	SelfType = &Type{Kind: KindSelf, Name: "Self"}
)

var primitives = map[string]*Type{
	"unit":  Unit,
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
	Mode   ast.ParamMode
	IsSelf bool
	Name   string
	Type   *Type
	Span   diag.Span
	// ByRef passes the caller's own value even where a copy would do. Only package codegen sets it, for the self of an
	// accessor that gives a place in it.
	ByRef bool
}

// SourceName is the name of the parameter for a call and a reader, also in a method that the compiler wrote.
func (p ParamInfo) SourceName() string { return strings.TrimPrefix(p.Name, WrittenName) }

type TraitInfo struct {
	PkgPath string
	Pub     bool
	Name    string
	Methods []*FnSig
	Span    diag.Span
}

// Key identifies the trait across packages: its name qualified by the declaring package. Built-in
// traits (Eq, Hash, Clone) belong to no package and keep their bare name.
func (tr *TraitInfo) Key() string {
	if tr.PkgPath == "" {
		return tr.Name
	}
	return tr.PkgPath + "." + tr.Name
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
	Trait  string // TraitInfo.Key
	Target string // Type.String
}

type TraitImpl struct {
	PkgPath     string
	Trait       *TraitInfo
	Target      *Type
	methods     map[string]*FnSig
	fill        func() map[string]*FnSig // gives methods on first use, or nil if they are there from the start
	Synthesized bool                     // the compiler writes its methods: it was inferred, or is a primitive type's
	IsBuiltin   bool                     // a primitive type's Eq, Hash or Clone
	Imported    bool                     // true when loaded from an imported package's .iface
	Span        diag.Span
}

// Methods are the impl's methods by name. For an instance of a generic type they are made on first use, since their
// signatures may mention larger instances, which have methods in turn: Option<T>.decode returns a Result<Option<T>, E>,
// whose ok returns an Option<Option<T>>, and so on.
func (cf *CheckedFile) Methods(impl *TraitImpl) map[string]*FnSig {
	if impl.methods == nil && impl.fill != nil {
		impl.methods = impl.fill()
		cf.undo = append(cf.undo, func() { impl.methods = nil })
	}
	return impl.methods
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
	TraitPkg   string // the package that declares the trait TraitName, or "" for a built-in one
	DeclID     ast.DeclID
	IsExtern   bool
	IsTest     bool  // marked with @test
	Unsafe     bool  // declared `unsafe fn`
	Borrow     bool  // an accessor that gives a place, `borrow [i](self) -> T` or `borrow name(self) -> T`: returns a Ptr<T> to it
	View       bool  // a named accessor, `borrow name(self) -> V`: what it gives is a part of self, valid for one statement
	PlaceType  *Type // if Borrow: T, the type of the place
	Panics     bool  // calls `panic` itself, and Aster calls it: the message names the line of the call as well (see CallLine)
	ABI        string
	TypeParams []*Type // non-empty for generic functions, and for methods of a generic struct (its impl's parameters)
	// For a method of an instance of a generic struct: the generic method, compiled once, and the instance's arguments
	// for its type parameters.
	Generic     *FnSig
	TypeArgs    []*Type
	Params      []ParamInfo
	Return      *Type
	InferReturn bool // true for a closure whose return type is inferred from its body
	LocalID     int  // non-zero for a function-local fn declaration
	Span        diag.Span
}

// CallLine reports whether a call of the function in C passes the file and line that it is at, for the messages of panics.
func (s *FnSig) CallLine() bool {
	return s.Borrow || s.Panics
}

// PlaceCall returns the accessor through which the call eid, `v.name(...)`, gives a place in v, or nil if eid is anything
// else. Such a call is a place as `v[i]` is, not a new value.
func (cf *CheckedFile) PlaceCall(eid ast.ExprID) *FnSig {
	if sig := cf.MethodCalls[eid]; sig != nil && sig.Borrow {
		return sig
	}
	return nil
}

// IsRuntimeSymbol reports whether a C symbol uses the reserved Aster-native ABI.
func IsRuntimeSymbol(name string) bool {
	return strings.HasPrefix(name, "aster_")
}

// VariantRef records a resolved enum variant constructor (unit or payload).
type VariantRef struct {
	Enum       *Type
	VariantIdx int
}

// MatchedPattern is what a pattern of a match matches: a variant, a value, or anything (`_`).
type MatchedPattern struct {
	Variant int             // index of the enum's variant, or -1
	Value   *pkg.ConstValue // a number, a bool or a text; nil for a variant and `_`
}

// Todo is a call of the built-in todo: code that is still to be written.
type Todo struct {
	Span diag.Span
	Type *Type // of the value that goes there, or Unit for a statement
}

// Missing says what is still to be written.
func (t Todo) Missing() string {
	if t.Type == Unit {
		return "this code is still to be written"
	}
	return fmt.Sprintf("a value of type %s goes here", t.Type)
}

// CheckedFile carries resolved types and metadata for an ast.File.
type CheckedFile struct {
	Todos            []Todo // the calls of todo, which a release build rejects
	PkgPath          string
	File             *ast.File
	Fns              map[string]*FnSig
	NamedTypes       map[string]*Type
	Templates        []*Template    // generic structs declared here, in source order
	ArrayImpls       []*GenericImpl // one generic structural/Encode impl per (trait, array length), in order of first use
	TypeOrder        []*Type        // user and instantiated generic/slice types in C emission order
	Traits           map[string]*TraitInfo
	TraitOrder       []*TraitInfo
	TraitImpls       map[TraitImplKey]*TraitImpl
	TraitImplOrder   []*TraitImpl
	implsOf          map[*Type][]*TraitImpl         // TraitImplOrder by target
	ReadArray        *FnSig                         // core.read_array, if the Decode of an array calls it
	PushSyntax       *FnSig                         // core.push_syntax, which the Display that the compiler writes calls
	undo             []func()                       // forget the signatures made on first use, for Try
	ExprTypes        []*Type                        // indexed by ast.ExprID
	StmtTypes        []*Type                        // indexed by ast.StmtID (Let/Var/For)
	Consts           map[string]*Constant           // constants declared here
	ConstExprs       map[ast.ExprID]*pkg.ConstValue // uses of constants, replaced by their value
	Defaulted        map[ast.ExprID][]FieldDefault  // struct literals that leave out fields with a default
	VariantExprs     map[ast.ExprID]VariantRef
	BuiltinMethods   map[ast.ExprID]string // e.g. "len"
	BorrowIndex      map[ast.ExprID]*FnSig // v[i] on a user type: the borrow accessor it calls
	PlaceReturns     map[ast.StmtID]bool   // `return self.f` in an accessor that gives a place: the place, not a Ptr to it
	ForEach          map[ast.StmtID]*FnSig // `for x in v` over elements: v's as_slice accessor, or nil if v is a Slice
	MethodCalls      map[ast.ExprID]*FnSig // resolved concrete method call signatures
	PkgFnCalls       map[ast.ExprID]*FnSig // resolved cross-package or local function call signatures
	NamedCallables   map[ast.ExprID]*FnSig // a named function used as an Aster callable
	CFnPointers      map[ast.ExprID]*FnSig // a named function used as an extern "C" fn pointer
	Lent             map[ast.ExprID]bool   // an owned callable passed for a parameter that is lent one
	TraitMethodCalls map[ast.ExprID]TraitMethodRef
	GenericCalls     map[ast.ExprID][]*Type            // concrete type args per generic function call
	DeclSigs         map[ast.DeclID]*FnSig             // DeclID -> FnSig (top-level fns, impl methods, and local fns)
	LocalFns         []ast.DeclID                      // function-local fn declarations in encounter order
	LocalTypes       map[ast.DeclID]*Type              // function-local struct/enum DeclID -> *Type
	ArmPatterns      map[ast.StmtID][][]MatchedPattern // per StmtMatch, what each pattern of each arm matches
	UnpackTypes      map[ast.StmtID][]*Type            // per StmtUnpack, the types of its parts
	MatchEq          map[ast.StmtID]*FnSig             // per StmtMatch on a struct, its Eq.eq method
	// FrozenScrutinee marks the StmtMatch whose scrutinee is a place no arm can change: a variable bound by let, a
	// parameter that is not inout, or a field of one. Generic code then reads its tag and payload where they are.
	FrozenScrutinee map[ast.StmtID]bool
	FnTypes         map[string]*Type     // interned function types (see InternFn)
	CFnCalls        map[ast.ExprID]*Type // calls through an extern "C" fn pointer, to its type
	Lambdas         map[ast.ExprID]*LambdaInfo
	CallableCalls   map[ast.ExprID]*Type    // calls of an Aster callable (a variable, field or any expression), to its type
	CaptureIdents   map[ast.ExprID]*Capture // identifiers that name a capture of the innermost enclosing closure

	// UndefinedNames lists unresolved names (identifiers, functions, types, structs, traits,
	// trait bounds, and impl targets) reported during checking, in encounter order without duplicates.
	UndefinedNames []string

	imported map[string]*importedPkg // the packages that can be named in the source, by alias

	arrayLens map[ast.TypeID]int64 // the lengths of the array types written in File

	// ImportedGenerics are the generic functions of other packages by C symbol, in a release build.
	ImportedGenerics map[string]*ImportedGeneric

	instantiate func(inst *Type, args []*Type) *Type // the instance of inst's generic struct for args

	// Try calls f, which substitutes types, once checking is done. If one of them cannot exist, since it or what it
	// holds is too large, Try takes back the types that f added and reports false.
	Try func(f func()) bool
}

func (cf *CheckedFile) addImpl(key TraitImplKey, impl *TraitImpl) {
	cf.TraitImpls[key] = impl
	cf.TraitImplOrder = append(cf.TraitImplOrder, impl)
	cf.implsOf[impl.Target] = append(cf.implsOf[impl.Target], impl)
}

// LookupTraitImpl finds target's impl of the trait with the given Key.
func (cf *CheckedFile) LookupTraitImpl(traitKey string, target *Type) *TraitImpl {
	if target == nil {
		return nil
	}
	return cf.TraitImpls[TraitImplKey{Trait: traitKey, Target: target.String() + typeParamKey(target)}]
}

// implKey identifies the impl of trait tr for t. Types that mention different type parameters named alike, such as the
// Vec<T> of two generic functions, are told apart.
func implKey(tr *TraitInfo, t *Type) TraitImplKey {
	return TraitImplKey{Trait: tr.Key(), Target: t.String() + typeParamKey(t)}
}

func (cf *CheckedFile) InternSlice(elem *Type) *Type {
	name := fmt.Sprintf("Slice<%s>", elem)
	key := name + typeParamKey(elem)
	if existing, ok := cf.NamedTypes[key]; ok {
		return existing
	}
	t := &Type{
		Kind:     KindSlice,
		Name:     name,
		BaseName: "Slice",
		Elem:     elem,
		IsCopy:   true,
	}
	cf.NamedTypes[key] = t
	if !ContainsTypeParam(t) {
		cf.TypeOrder = append(cf.TypeOrder, t)
	}
	return t
}

// InternArray returns the canonical [elem; length] fixed-size array type.
func (cf *CheckedFile) InternArray(elem *Type, length int64) *Type {
	name := fmt.Sprintf("[%s; %d]", elem, length)
	key := name + typeParamKey(elem)
	if existing, ok := cf.NamedTypes[key]; ok {
		return existing
	}
	t := &Type{
		Kind:     KindArray,
		Name:     name,
		BaseName: "Array",
		Elem:     elem,
		ArrayLen: length,
		IsCopy:   elem.IsCopy,
		Linear:   elem.Linear && length > 0,
	}
	cf.NamedTypes[key] = t
	if !ContainsTypeParam(t) {
		cf.TypeOrder = append(cf.TypeOrder, t)
	}
	return t
}

// InternPtr returns the canonical Ptr<elem> type. Pointers are plain copyable values.
func (cf *CheckedFile) InternPtr(elem *Type) *Type {
	name := fmt.Sprintf("Ptr<%s>", elem)
	key := name + typeParamKey(elem)
	if existing, ok := cf.NamedTypes[key]; ok {
		return existing
	}
	t := &Type{Kind: KindPtr, Name: name, BaseName: "Ptr", Elem: elem, IsCopy: true}
	cf.NamedTypes[key] = t
	return t
}

// ContainsTypeParam reports whether t mentions a type parameter anywhere (T, Slice<T>, fn(T) -> R).
func ContainsTypeParam(t *Type) bool {
	return anyType(t, func(x *Type) bool { return x.Kind == KindTypeParam })
}

// ContainsSelf reports whether t mentions SelfType anywhere (Self, Option<Self>, Slice<Self>, ...).
func ContainsSelf(t *Type) bool {
	return anyType(t, func(x *Type) bool { return x.Kind == KindSelf })
}

// HasLocalType reports whether t is or mentions a function-local struct or enum.
func HasLocalType(t *Type) bool {
	return anyType(t, func(x *Type) bool { return x.LocalID > 0 || x.OriginLocalID > 0 })
}

// LocalTypeKey returns a deterministic suffix distinguishing types that contain function-local
// structs or enums (empty when t contains no local types).
func LocalTypeKey(t *Type) string {
	var sb strings.Builder
	position := 0
	walkType(t, func(x *Type) {
		if x.LocalID > 0 {
			fmt.Fprintf(&sb, "_L%d_%d", position, x.LocalID)
		} else if x.OriginLocalID > 0 {
			fmt.Fprintf(&sb, "_LO%d_%d", position, x.OriginLocalID)
		}
		position++
	})
	return sb.String()
}

// HasSelf reports whether the signature has a `self` receiver as its first parameter.
func (s *FnSig) HasSelf() bool {
	return s != nil && len(s.Params) > 0 && s.Params[0].IsSelf
}

// typeParamKey distinguishes interned types that mention different functions' type parameters, which
// all have the same display name ("T"), or different function-local types with the same name.
// It is empty for types without type parameters or local types.
func typeParamKey(ts ...*Type) string {
	var sb strings.Builder
	position := 0
	for _, t := range ts {
		walkType(t, func(x *Type) {
			if x.Kind == KindTypeParam {
				fmt.Fprintf(&sb, "@%d:%p", position, x)
			}
			if x.LocalID > 0 {
				fmt.Fprintf(&sb, "#L%d:%d", position, x.LocalID)
			} else if x.OriginLocalID > 0 {
				fmt.Fprintf(&sb, "#LO%d:%d", position, x.OriginLocalID)
			}
			position++
		})
	}
	return sb.String()
}

// mapType transforms t bottom-up by applying fn at each node, re-interning compound types only when a child changes.
func (cf *CheckedFile) mapType(t *Type, fn func(*Type) *Type) *Type {
	if t == nil {
		return nil
	}
	if mapped := fn(t); mapped != t {
		return mapped
	}
	switch t.Kind {
	case KindSlice:
		elem := cf.mapType(t.Elem, fn)
		if elem != t.Elem {
			return cf.InternSlice(elem)
		}
	case KindArray:
		elem := cf.mapType(t.Elem, fn)
		if elem != t.Elem {
			return cf.InternArray(elem, t.ArrayLen)
		}
	case KindPtr:
		elem := cf.mapType(t.Elem, fn)
		if elem != t.Elem {
			return cf.InternPtr(elem)
		}
	case KindStruct, KindEnum:
		if t.InstArgs != nil && cf.instantiate != nil {
			changed := false
			args := make([]*Type, len(t.InstArgs))
			for i, a := range t.InstArgs {
				args[i] = cf.mapType(a, fn)
				if args[i] != a {
					changed = true
				}
			}
			if changed {
				return cf.instantiate(t, args)
			}
		}
	case KindFnLent, KindFnOwned, KindCFn:
		changed := false
		ps := make([]ParamInfo, len(t.FnParams))
		for i, p := range t.FnParams {
			pt := cf.mapType(p.Type, fn)
			if pt != p.Type {
				changed = true
			}
			ps[i] = ParamInfo{Mode: p.Mode, Type: pt}
		}
		ret := cf.mapType(t.FnReturn, fn)
		if ret != t.FnReturn {
			changed = true
		}
		if !changed {
			return t
		}
		return cf.internLike(t, ps, ret)
	}
	return t
}

// SubstituteSelf replaces every occurrence of SelfType inside t with target.
func (cf *CheckedFile) SubstituteSelf(t, target *Type) *Type {
	if t == nil || target == nil {
		return t
	}
	return cf.mapType(t, func(x *Type) *Type {
		if x == SelfType {
			return target
		}
		return x
	})
}

// Substitute replaces type parameters by their bindings (indexed by TypeParamIndex). A parameter
// with no binding is left alone.
func (cf *CheckedFile) Substitute(t *Type, bindings []*Type) *Type {
	if t == nil || !ContainsTypeParam(t) {
		return t
	}
	return cf.mapType(t, func(x *Type) *Type {
		if x.Kind == KindTypeParam && x.TypeParamIndex < len(bindings) && bindings[x.TypeParamIndex] != nil {
			return bindings[x.TypeParamIndex]
		}
		return x
	})
}

// Capture is an entry of a closure's capture list. `x` borrows the variable for the enclosing call: the environment
// holds a pointer to it. `sink x` takes it as a sink parameter would: the environment holds a value of its own.
type Capture struct {
	Name      string
	Type      *Type
	Sink      bool
	Written   bool         // the body changes it: it assigns to it, passes it as inout, or calls it as an inout fn
	WrittenAt diag.Span    // the first such place
	Outer     *Capture     // the enclosing closure's capture through which the variable is reached, or nil
	Uses      []CaptureUse // for a borrowed capture
	Span      diag.Span
}

// CaptureUse is one way the body touches a borrowed capture: the whole variable (no fields) or the
// part of it reached through a chain of field accesses. Exclusivity is checked per use, so
// `f(inout s.a, [s] |x| s.b + x)` is fine while `f(inout s.a, [s] |x| s.a + x)` is not.
type CaptureUse struct {
	Fields  []string
	Written bool
}

// LambdaInfo is the checker's summary of one closure expression.
type LambdaInfo struct {
	Type     *Type // the callable type the closure was checked against, lent or owned
	Params   []ParamInfo
	Captures []*Capture // the capture list, in the order written
}

// Calling is what the type of an Aster callable says besides its signature.
type Calling struct {
	Invoke   ast.ParamMode // how a call uses it, as a method's self mode does
	Sendable bool          // @sendable: another thread may use what it captured
	Linear   bool          // @linear: it has to be called or passed on
}

// Calling gives how a callable of type t is called.
func (t *Type) Calling() Calling {
	return Calling{Invoke: t.Invoke, Sendable: t.Sendable, Linear: t.Linear}
}

// InternFn returns the canonical function type of the given kind, so that two mentions of one type are the same Type.
// Its name is what .iface files hold and is told apart by how each parameter is taken (see paramString), but a lent
// and an owned callable have the same one: the place that a type stands in says which it is.
func (cf *CheckedFile) InternFn(kind Kind, call Calling, params []ParamInfo, ret *Type) *Type {
	t := newFnType(kind, call, params, ret)
	mentioned := []*Type{ret}
	for _, p := range params {
		mentioned = append(mentioned, p.Type)
	}
	key := t.Name + typeParamKey(mentioned...)
	if kind == KindFnLent {
		key = "lent " + key
	}
	if existing, ok := cf.FnTypes[key]; ok {
		return existing
	}
	cf.FnTypes[key] = t
	if kind == KindCFn {
		cf.TypeOrder = append(cf.TypeOrder, t) // its C typedef comes before what uses it
	}
	return t
}

func newFnType(kind Kind, call Calling, params []ParamInfo, ret *Type) *Type {
	parts := make([]string, len(params))
	ps := make([]ParamInfo, len(params))
	for i, p := range params {
		parts[i] = paramString(p.Mode, p.Type)
		ps[i] = ParamInfo{Mode: p.Mode, Type: p.Type}
	}
	prefix := ""
	if kind == KindCFn {
		prefix = `extern "C" `
	}
	if call.Sendable {
		prefix = "@sendable "
	}
	if call.Linear {
		prefix += "@linear "
	}
	if call.Invoke != ast.ModeLet {
		prefix += call.Invoke.String() + " "
	}
	retName := "_"
	if ret != nil {
		retName = ret.String()
	}
	name := prefix + "fn(" + strings.Join(parts, ", ") + ") -> " + retName
	return &Type{Kind: kind, Name: name, IsCopy: kind != KindFnOwned, FnParams: ps, FnReturn: ret, Invoke: call.Invoke, Sendable: call.Sendable, Linear: call.Linear}
}

// internLike returns the function type that differs from t only in its signature.
func (cf *CheckedFile) internLike(t *Type, params []ParamInfo, ret *Type) *Type {
	return cf.InternFn(t.Kind, t.Calling(), params, ret)
}

// isCallable reports whether t is an Aster callable, lent or owned.
func (t *Type) isCallable() bool { return t.Kind == KindFnLent || t.Kind == KindFnOwned }

// asParam returns the type that a parameter has if its mode and type are written like this. It is the one place that
// decides whether a callable is lent or owned: `f: fn()` and `f: inout fn()` are lent one for the call. `sink f`,
// `inout f` and every type that is not a parameter's own mean a value with an owner, and so does `f: sink fn()`, since
// only its owner can call a sink fn: that parameter borrows the value.
func (cf *CheckedFile) asParam(mode ast.ParamMode, t *Type) *Type {
	if t.Kind == KindFnOwned && mode == ast.ModeLet && t.Invoke != ast.ModeSink {
		return cf.InternFn(KindFnLent, t.Calling(), t.FnParams, t.FnReturn)
	}
	return t
}

// paramString writes a parameter of a function type as source would, with a callable in parentheses where a leading
// inout or sink could be read as the mode of the parameter.
//
// One type has no spelling in source: fn(T) for T = fn(), whose plain parameter borrows an owned callable, while that of
// the written fn(fn()) is lent one. They must stay apart, also in name, because of T = inout fn(): several can borrow
// one at the same time, so none may call it, but whoever is lent one has it alone and may.
func paramString(mode ast.ParamMode, t *Type) string {
	if !t.isCallable() {
		return modedType(mode, t)
	}
	switch {
	case mode != ast.ModeLet:
		return mode.String() + " (" + t.String() + ")"
	case t.Kind == KindFnOwned && t.Invoke != ast.ModeSink:
		return "borrowed (" + t.String() + ")"
	case t.Invoke != ast.ModeLet:
		return "(" + t.String() + ")"
	}
	return t.String()
}

// HasBound reports whether type parameter t is bounded by trait tr.
func (t *Type) HasBound(tr *TraitInfo) bool {
	for _, b := range t.Bounds {
		if b == tr {
			return true
		}
	}
	return false
}

// modedType renders a parameter's type as it is written: `inout T` or `sink T`, or just `T` for the
// default read-only borrow, which has no keyword.
func modedType(m ast.ParamMode, t *Type) string {
	if m == ast.ModeLet {
		return t.String()
	}
	return m.String() + " " + t.String()
}
