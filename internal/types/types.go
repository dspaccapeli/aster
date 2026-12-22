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
	KindFn
	KindTypeParam
	KindSelf
	KindClosure // borrow fn(...) -> R: non-escaping closure; only a function parameter type
	KindPtr     // Ptr<T>: unchecked typed pointer; its operations are unsafe
	KindOwnedFn // owned fn(...) -> R, or once fn(...) -> R with Once: a closure that owns its captures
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
	Imported       bool   // declared by another package and loaded from its .iface
	Name           string // name in the defining package (e.g. "Point"); composites use their parts' String()
	BaseName       string // unparameterized name for enums/structs (e.g. "Option", "Result")
	Fields         []FieldInfo
	Variants       []VariantInfo
	Elem           *Type // for KindSlice, KindPtr, Option<T> (Elem=T), Result<T,E> (Elem=T)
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
	FnParams       []ParamInfo       // for KindFn and KindClosure
	FnReturn       *Type             // for KindFn and KindClosure
	Once           bool              // for KindOwnedFn: a once fn, used up by its call
	Sendable       bool              // for a closure type: @sendable; for KindTypeParam: it has a Sendable bound
	Vouched        bool              // its package says `unsafe impl Sendable`
	VouchedIf      []*Type           // for an instance that is Vouched: the arguments that must be Sendable for it to hold
	NotSendable    string            // for an imported type: why it is not Sendable, or ""
	DropsParts     bool              // for an imported type: something it holds needs to be dropped
	Lacks          map[string]string // for a declared type: the structural traits it does not have, by trait key, and why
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
	return t.Kind == KindStr || t.Kind == KindOwnedFn || t.partsNeedDrop()
}

// partsNeedDrop reports whether something that a value of this type holds requires running Drop.
func (t *Type) partsNeedDrop() bool {
	if t.DropsParts {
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
}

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
	Methods     map[string]*FnSig
	Synthesized bool // the compiler writes its methods: it was inferred, or is a primitive type's
	IsBuiltin   bool // a primitive type's Eq, Hash or Clone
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
	TraitPkg   string // the package that declares the trait TraitName, or "" for a built-in one
	DeclID     ast.DeclID
	IsExtern   bool
	IsTest     bool  // marked with @test
	Unsafe     bool  // declared `unsafe fn`
	Borrow     bool  // a `borrow [i](self) -> T` accessor: returns Ptr<T> to the element
	View       bool  // a `borrow name(self) -> V` accessor: returns a view of self, valid for one statement
	PlaceType  *Type // for a borrow accessor: T, the type of the place `value[i]`
	ABI        string
	TypeParams []*Type // non-empty for generic functions, and for methods of a generic struct (its impl's parameters)
	// For a method of an instance of a generic struct: the generic method, compiled once, and the instance's arguments
	// for its type parameters.
	Generic  *FnSig
	TypeArgs []*Type
	Params   []ParamInfo
	Return   *Type
	Span     diag.Span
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

// CheckedFile carries resolved types and metadata for an ast.File.
type CheckedFile struct {
	PkgPath          string
	File             *ast.File
	Fns              map[string]*FnSig
	NamedTypes       map[string]*Type
	Templates        []*Template // generic structs declared here, in source order
	TypeOrder        []*Type     // user + instantiated Slice/Option/Result types in C emission order
	Traits           map[string]*TraitInfo
	TraitOrder       []*TraitInfo
	TraitImpls       map[TraitImplKey]*TraitImpl
	TraitImplOrder   []*TraitImpl
	implsOf          map[*Type][]*TraitImpl         // TraitImplOrder by target
	ExprTypes        []*Type                        // indexed by ast.ExprID
	StmtTypes        []*Type                        // indexed by ast.StmtID (Let/Var/For)
	Consts           map[string]*Constant           // constants declared here
	ConstExprs       map[ast.ExprID]*pkg.ConstValue // uses of constants, replaced by their value
	VariantExprs     map[ast.ExprID]VariantRef
	BuiltinMethods   map[ast.ExprID]string // e.g. "len"
	BorrowIndex      map[ast.ExprID]*FnSig // v[i] on a user type: the borrow accessor it calls
	PlaceReturns     map[ast.StmtID]bool   // `return self.f` in a borrow [i] accessor: the place, not a Ptr to it
	ForEach          map[ast.StmtID]*FnSig // `for x in v` over elements: v's as_slice accessor, or nil if v is a Slice
	MethodCalls      map[ast.ExprID]*FnSig // resolved concrete method call signatures
	PkgFnCalls       map[ast.ExprID]*FnSig // resolved cross-package function call signatures
	FnClosureExprs   map[ast.ExprID]*FnSig // ExprIdent naming a plain function passed where a borrow fn(...) -> R is expected
	OwnedAsScoped    map[ast.ExprID]bool   // an owned fn passed where a borrow fn is expected: borrowed for the call
	FnValExprs       map[ast.ExprID]*FnSig // ExprIdent referencing a function as a first-class fn pointer
	TraitMethodCalls map[ast.ExprID]TraitMethodRef
	GenericCalls     map[ast.ExprID][]*Type // concrete type args per generic function call
	DeclSigs         map[ast.DeclID]*FnSig  // DeclID -> FnSig (for both top-level fns and impl methods)
	ArmVariantIdx    map[ast.StmtID][]int   // per StmtMatch, resolved variant index per arm (-1 for non-variant)
	// FrozenScrutinee marks the StmtMatch whose scrutinee is a place no arm can change: a variable bound by let, a
	// parameter that is not inout, or a field of one. Generic code then reads its tag and payload where they are.
	FrozenScrutinee map[ast.StmtID]bool
	ClosureTypes    map[string]*Type     // interned borrow fn(...) -> R types by canonical name
	FnTypes         map[string]*Type     // interned fn(...) -> R types
	FnPtrCalls      map[ast.ExprID]*Type // calls through a fn value (local, parameter or field), to that fn type
	Lambdas         map[ast.ExprID]*LambdaInfo
	ClosureCalls    map[ast.ExprID]*Type // calls whose callee is a closure-typed local, to that closure type
	CaptureIdents   map[ast.ExprID]bool  // identifiers that name a variable captured by the innermost enclosing lambda

	instantiate func(inst *Type, args []*Type) *Type // the instance of inst's generic struct for args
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

// ContainsTypeParam reports whether t mentions a type parameter anywhere (T, Slice<T>, borrow fn(T) -> R).
func ContainsTypeParam(t *Type) bool {
	if t == nil {
		return false
	}
	switch t.Kind {
	case KindTypeParam:
		return true
	case KindSlice, KindPtr:
		return ContainsTypeParam(t.Elem)
	case KindEnum, KindStruct:
		for _, a := range t.InstArgs {
			if ContainsTypeParam(a) {
				return true
			}
		}
	case KindClosure, KindFn, KindOwnedFn:
		for _, p := range t.FnParams {
			if ContainsTypeParam(p.Type) {
				return true
			}
		}
		return ContainsTypeParam(t.FnReturn)
	}
	return false
}

// typeParamKey distinguishes interned types that mention different functions' type parameters, which
// all have the same display name ("T"). It is empty for types without type parameters.
func typeParamKey(ts ...*Type) string {
	var sb strings.Builder
	var walk func(t *Type)
	walk = func(t *Type) {
		if t == nil {
			return
		}
		switch t.Kind {
		case KindTypeParam:
			fmt.Fprintf(&sb, "@%p", t)
		case KindSlice, KindPtr:
			walk(t.Elem)
		case KindEnum, KindStruct:
			for _, a := range t.InstArgs {
				walk(a)
			}
		case KindClosure, KindFn, KindOwnedFn:
			for _, p := range t.FnParams {
				walk(p.Type)
			}
			walk(t.FnReturn)
		}
	}
	for _, t := range ts {
		walk(t)
	}
	return sb.String()
}

// Substitute replaces type parameters by their bindings (indexed by TypeParamIndex). A parameter
// with no binding is left alone.
// SubstituteSelf replaces every occurrence of SelfType inside t with target.
func (cf *CheckedFile) SubstituteSelf(t, target *Type) *Type {
	if t == nil || target == nil {
		return t
	}
	if t == SelfType {
		return target
	}
	switch t.Kind {
	case KindSlice:
		elem := cf.SubstituteSelf(t.Elem, target)
		if elem != t.Elem {
			return cf.InternSlice(elem)
		}
	case KindPtr:
		elem := cf.SubstituteSelf(t.Elem, target)
		if elem != t.Elem {
			return cf.InternPtr(elem)
		}
	case KindStruct, KindEnum:
		if t.InstArgs != nil && cf.instantiate != nil {
			changed := false
			args := make([]*Type, len(t.InstArgs))
			for i, a := range t.InstArgs {
				args[i] = cf.SubstituteSelf(a, target)
				if args[i] != a {
					changed = true
				}
			}
			if changed {
				return cf.instantiate(t, args)
			}
		}
	case KindClosure, KindFn, KindOwnedFn:
		changed := false
		ps := make([]ParamInfo, len(t.FnParams))
		for i, p := range t.FnParams {
			pt := cf.SubstituteSelf(p.Type, target)
			if pt != p.Type {
				changed = true
			}
			ps[i] = ParamInfo{Mode: p.Mode, Type: pt}
		}
		ret := cf.SubstituteSelf(t.FnReturn, target)
		if ret != t.FnReturn {
			changed = true
		}
		if !changed {
			return t
		}
		if t.Kind == KindFn {
			return cf.InternFn(ps, ret)
		}
		return cf.internLike(t, ps, ret)
	}
	return t
}

func (cf *CheckedFile) Substitute(t *Type, bindings []*Type) *Type {
	if t == nil || !ContainsTypeParam(t) {
		return t
	}
	switch t.Kind {
	case KindTypeParam:
		if t.TypeParamIndex < len(bindings) && bindings[t.TypeParamIndex] != nil {
			return bindings[t.TypeParamIndex]
		}
		return t
	case KindSlice:
		return cf.InternSlice(cf.Substitute(t.Elem, bindings))
	case KindPtr:
		return cf.InternPtr(cf.Substitute(t.Elem, bindings))
	case KindStruct, KindEnum:
		if t.InstArgs != nil && cf.instantiate != nil {
			args := make([]*Type, len(t.InstArgs))
			for i, a := range t.InstArgs {
				args[i] = cf.Substitute(a, bindings)
			}
			return cf.instantiate(t, args)
		}
	case KindClosure, KindFn, KindOwnedFn:
		ps := make([]ParamInfo, len(t.FnParams))
		for i, p := range t.FnParams {
			ps[i] = ParamInfo{Mode: p.Mode, Type: cf.Substitute(p.Type, bindings)}
		}
		if t.Kind == KindFn {
			return cf.InternFn(ps, cf.Substitute(t.FnReturn, bindings))
		}
		return cf.internLike(t, ps, cf.Substitute(t.FnReturn, bindings))
	}
	return t
}

// Capture is a variable from an enclosing scope that a lambda body refers to. Closures are
// non-escaping and capture by reference: the environment holds a pointer to the variable.
type Capture struct {
	Name             string
	Type             *Type
	Written          bool // the body assigns to it, or passes it as inout
	FromOuterCapture bool // the variable is itself a capture of the enclosing lambda
	Uses             []CaptureUse
}

// CaptureUse is one way the body touches a captured variable: the whole variable (no fields) or the
// part of it reached through a chain of field accesses. Exclusivity is checked per use, so
// `f(inout s.a, |x| s.b + x)` is fine while `f(inout s.a, |x| s.a + x)` is not.
type CaptureUse struct {
	Fields  []string
	Written bool
}

// LambdaInfo is the checker's summary of one closure expression.
type LambdaInfo struct {
	Type     *Type // the borrow fn(...) -> R type the lambda was checked against
	Params   []ParamInfo
	Captures []*Capture     // in order of first use
	Owned    bool           // an owned or once fn: its environment holds the values of List
	List     []OwnedCapture // an owned closure's capture list, in the order written
}

// OwnedCapture is an entry of an owned closure's capture list: the variable is moved (Sink) or copied into the
// closure's environment.
type OwnedCapture struct {
	Name string
	Type *Type
	Sink bool
}

// InternFn returns the canonical fn(...) -> R type, so that two mentions of one signature are the
// same type. The key uses the component types' identities: names alone would confuse equally named
// types from different packages.
func (cf *CheckedFile) InternFn(params []ParamInfo, ret *Type) *Type {
	var key strings.Builder
	parts := make([]string, len(params))
	ps := make([]ParamInfo, len(params))
	for i, p := range params {
		parts[i] = p.Type.String()
		if p.Mode != ast.ModeLet {
			parts[i] = p.Mode.String() + " " + p.Type.String()
		}
		ps[i] = ParamInfo{Mode: p.Mode, Type: p.Type}
		fmt.Fprintf(&key, "%d:%p,", p.Mode, p.Type)
	}
	fmt.Fprintf(&key, "->%p", ret)
	if existing, ok := cf.FnTypes[key.String()]; ok {
		return existing
	}
	if cf.FnTypes == nil {
		cf.FnTypes = make(map[string]*Type)
	}
	t := &Type{Kind: KindFn, Name: "fn(" + strings.Join(parts, ", ") + ") -> " + ret.String(), IsCopy: true, FnParams: ps, FnReturn: ret}
	cf.FnTypes[key.String()] = t
	cf.TypeOrder = append(cf.TypeOrder, t)
	return t
}

// internLike returns the closure type of t's kind with the given signature.
func (cf *CheckedFile) internLike(t *Type, params []ParamInfo, ret *Type) *Type {
	return cf.internClosureKind(params, ret, t.Kind, t.Once, t.Sendable)
}

// internClosureKind returns the canonical closure type of the given kind, with once and sendable as its type says.
func (cf *CheckedFile) internClosureKind(params []ParamInfo, ret *Type, kind Kind, once, sendable bool) *Type {
	parts := make([]string, len(params))
	for i, p := range params {
		if p.Mode != ast.ModeLet {
			parts[i] = p.Mode.String() + " " + p.Type.String()
		} else {
			parts[i] = p.Type.String()
		}
	}
	prefix := "borrow"
	if kind == KindOwnedFn {
		prefix = "owned"
		if once {
			prefix = "once"
		}
	}
	if sendable {
		prefix = "@sendable " + prefix
	}
	name := prefix + " fn(" + strings.Join(parts, ", ") + ") -> " + ret.String()
	key := name
	{
		var tys []*Type
		for _, p := range params {
			tys = append(tys, p.Type)
		}
		key += typeParamKey(append(tys, ret)...)
	}
	if existing, ok := cf.ClosureTypes[key]; ok {
		return existing
	}
	ps := make([]ParamInfo, len(params))
	for i, p := range params {
		ps[i] = ParamInfo{Mode: p.Mode, Type: p.Type}
	}
	t := &Type{Kind: kind, Name: name, IsCopy: kind == KindClosure, FnParams: ps, FnReturn: ret, Once: once, Sendable: sendable}
	cf.ClosureTypes[key] = t
	return t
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
