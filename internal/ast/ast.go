package ast

import (
	"aster-lang/internal/diag"
	"aster-lang/internal/lexer"
)

type DeclID int32
type StmtID int32
type ExprID int32
type TypeID int32

const (
	NoDecl DeclID = -1
	NoStmt StmtID = -1
	NoExpr ExprID = -1
	NoType TypeID = -1
)

type ImportDecl struct {
	Path  string
	Alias string
	Span  diag.Span
}

// File is a flat, arena-indexed AST for a single .aster source file.
type File struct {
	FileID  int
	Imports []ImportDecl
	Decls   []Decl
	Stmts   []Stmt
	Exprs   []Expr
	Types   []TypeExpr
	Top     []DeclID
}

func (f *File) AddDecl(d Decl) DeclID {
	id := DeclID(len(f.Decls))
	f.Decls = append(f.Decls, d)
	return id
}

func (f *File) AddStmt(s Stmt) StmtID {
	id := StmtID(len(f.Stmts))
	f.Stmts = append(f.Stmts, s)
	return id
}

func (f *File) AddExpr(e Expr) ExprID {
	id := ExprID(len(f.Exprs))
	f.Exprs = append(f.Exprs, e)
	return id
}

func (f *File) AddType(t TypeExpr) TypeID {
	id := TypeID(len(f.Types))
	f.Types = append(f.Types, t)
	return id
}

// --- Declarations ---

type DeclKind int

const (
	DeclFn DeclKind = iota
	DeclExternFn
	DeclStruct
	DeclEnum
	DeclTrait
	DeclImpl
	DeclConst
	DeclConstAssert
)

type TypeParam struct {
	Name   string
	Linear bool     // written `@linear T`: T may be a type whose values have to be consumed
	Bound  string   // optional flat trait bound (e.g. "Ord")
	More   []string // further bounds, `T: Eq + Hash`
	Span   diag.Span
}

// Bounds returns every trait the parameter is bounded by.
func (tp TypeParam) Bounds() []string {
	if tp.Bound == "" {
		return nil
	}
	return append([]string{tp.Bound}, tp.More...)
}

type ParamMode int

const (
	ModeLet ParamMode = iota // default: read-only borrow
	ModeInout
	ModeSink
)

func (m ParamMode) String() string {
	switch m {
	case ModeInout:
		return "inout"
	case ModeSink:
		return "sink"
	default:
		return "let"
	}
}

type Param struct {
	Mode   ParamMode
	IsSelf bool
	Name   string
	Type   TypeID // NoType when IsSelf == true
	Span   diag.Span
}

type Attr struct {
	Name string
	Args []string
	Text string // the text of @name("text")
	Span diag.Span
}

type FieldDecl struct {
	Pub     bool
	Name    string
	Type    TypeID
	Default ExprID // the value it has where a struct literal leaves it out, or NoExpr
	Span    diag.Span
}

type VariantDecl struct {
	Name    string
	Payload TypeID // NoType for unit variants
	Span    diag.Span
}

type Decl struct {
	Kind       DeclKind
	Pub        bool
	Unsafe     bool // `unsafe fn`: callable only from an unsafe context; its body is one
	Attrs      []Attr
	Span       diag.Span
	Name       string      // Fn name, Struct/Enum/Trait name, or TargetType for DeclImpl
	TraitName  string      // for DeclImpl: trait name (e.g. "Drop") or "" for inherent impl
	ABI        string      // for DeclExternFn (e.g. "C")
	TypeParams []TypeParam // generic DeclFn, DeclStruct, DeclEnum, DeclImpl
	TargetArgs []TypeID    // DeclImpl: type arguments of the target, as in `impl<T> Vec<T>`
	Borrow     bool        // DeclFn: a `borrow [i: I](self) -> T` accessor; Params are (self, i)
	Written    bool        // DeclFn: the compiler wrote it for an impl that asks for it, `impl core.Decode for T {}`
	Panics     bool        // DeclFn: its body calls `panic`, and not only in a closure
	Params     []Param
	ReturnType TypeID // NoType means unit
	Body       StmtID // BlockStmt for DeclFn; NoStmt for DeclExternFn / trait method sigs
	Fields     []FieldDecl
	Variants   []VariantDecl
	Methods    []DeclID // for DeclImpl and DeclTrait
	Type       TypeID   // DeclConst: annotation, or NoType
	Value      ExprID   // DeclConst initializer or DeclConstAssert condition
	Message    ExprID   // DeclConstAssert message, or NoExpr
}

// --- Statements ---

type StmtKind int

const (
	StmtBlock StmtKind = iota
	StmtLet
	StmtUnpack // let Point { x, y: _ } = p, or let [a, b] = pair
	StmtVar
	StmtConst
	StmtAssign
	StmtReturn
	StmtIf
	StmtWhile
	StmtFor
	StmtBreak
	StmtContinue
	StmtMatch
	StmtExpr
	StmtDecl
)

type PatternKind int

const (
	PatWildcard PatternKind = iota
	PatInt
	PatBool
	PatStr
	PatVariant // a variant, or a constant if the matched value is not an enum
)

type Pattern struct {
	Kind      PatternKind
	Span      diag.Span
	Qualifier []string // what stands before Name: an enum, a package and an enum, or the package of a constant
	Name      string   // name (PatVariant), digits with optional '-' (PatInt), or text (PatStr)
	BoolVal   bool     // PatBool
	Binding   string   // optional payload binding variable name
}

type MatchArm struct {
	Patterns []Pattern // at least one; `A | B` runs the arm for either, and then binds nothing
	Body     StmtID    // single statement or StmtBlock
	Span     diag.Span
}

// Binding is the name an arm gives to the payload it matched, or "".
func (a MatchArm) Binding() string {
	if len(a.Patterns) == 1 && a.Patterns[0].Kind == PatVariant && a.Patterns[0].Binding != "_" {
		return a.Patterns[0].Binding
	}
	return ""
}

// Unpack is what stands before the `=` of a let that takes a struct or an array apart.
type Unpack struct {
	Array     bool     // [a, b]
	Qualifier []string // the package of the struct, if it is written
	Name      string   // the struct
	Parts     []UnpackPart
	Span      diag.Span
}

// UnpackPart is a field of the struct or an element of the array, and the variable that gets it.
type UnpackPart struct {
	Field string // "" in an array
	Name  string // "_" drops it; the field's own name if none is written
	Span  diag.Span
}

// NameSpan covers the variable that gets the part.
func (p UnpackPart) NameSpan() diag.Span {
	return diag.Span{File: p.Span.File, Start: p.Span.End - len(p.Name), End: p.Span.End}
}

// Short reports whether the part is written as one name, `x`, which is the field and the variable.
func (p UnpackPart) Short() bool { return p.Field != "" && p.Span == p.NameSpan() }

type Stmt struct {
	Kind     StmtKind
	Span     diag.Span
	Name     string     // Let, Var, Const, For loop variable; "_" for a Let written `_ = x`, which declares nothing
	Type     TypeID     // optional annotation on Let/Var/Const
	Target   ExprID     // Assign LHS place (Ident, Field, Index)
	Op       lexer.Kind // Assign op (=, +=, <<=, ...)
	Expr     ExprID     // Let/Unpack/Var/Const/Assign rhs, Return value, If/While/Match scrutinee, For range, ExprStmt
	Body     StmtID     // If then-branch, While/For body
	ElseBody StmtID     // If else-branch (Block or IfStmt, or NoStmt)
	Stmts    []StmtID   // StmtBlock children
	Unsafe   bool       // StmtBlock written `unsafe { ... }`
	Sink     bool       // StmtMatch written `match sink x`: the match takes x and each arm owns what it matched; StmtUnpack: `= sink x`
	Unpack   *Unpack    // StmtUnpack
	LetElse  bool       // StmtMatch written `let P = x else { ... }`, see LetElseRest
	Arms     []MatchArm // StmtMatch arms
	Decl     DeclID     // StmtDecl: function-local fn, struct, enum, or compile-time assertion
}

// A `let P = x else { ... }` is the match `match x { P => { rest }, _ => { ... } }`, where rest is what follows it in its
// block. So it is the last of the block's Stmts, and its two arms, in this order, have the spans of rest and of the else
// block. Unlike in a match that is written as one, P binds in the scope of the block around it.

// LetElseRest gives the statements that follow s, a StmtMatch with LetElse, in its block.
func (f *File) LetElseRest(s Stmt) []StmtID {
	return f.Stmts[s.Arms[0].Body].Stmts
}

// BlockStmts gives the statements of a block as they are written, with those after a `let ... else` next to it.
func (f *File) BlockStmts(s Stmt) []StmtID {
	stmts := s.Stmts
	for len(stmts) > 0 {
		last := f.Stmts[stmts[len(stmts)-1]]
		if !last.LetElse {
			break
		}
		rest := f.LetElseRest(last)
		if len(rest) == 0 {
			break
		}
		stmts = append(stmts[:len(stmts):len(stmts)], rest...)
	}
	return stmts
}

// WrittenEnd is where the text of s ends. For a `let ... else` that is the end of the else block, though its Span goes on
// to the end of the block around it.
func (s Stmt) WrittenEnd() int {
	if s.LetElse {
		return s.Arms[1].Span.End
	}
	return s.Span.End
}

// --- Expressions ---

type ExprKind int

const (
	ExprIntLit ExprKind = iota
	ExprBoolLit
	ExprStrLit
	ExprIdent
	ExprUnary
	ExprBinary
	ExprCall
	ExprField
	ExprIndex
	ExprTry
	ExprCast
	ExprRange
	ExprStructLit
	ExprSliceLit
	ExprArrayRepeat // [val; N]
	ExprLambda      // [captures] |params| expr  or  [captures] |params| { block }
	ExprFloatLit
)

type FieldInit struct {
	Name string
	Expr ExprID
	Span diag.Span
}

// ArgName is the name that a call writes before an argument, as in `copy(from: a)`, or Name "" if it writes none.
type ArgName struct {
	Name string
	Span diag.Span
}

// LambdaCapture is one entry of a closure's capture list: `v` borrows v for the enclosing call, and `sink v` gives the
// closure a v of its own, as a sink parameter would take it.
type LambdaCapture struct {
	Name string
	Sink bool
	Span diag.Span
}

// LambdaParam is one parameter of a closure expression. Type is NoType when omitted; the type
// (and the parameter mode) then comes from the callable type expected where the closure is written.
type LambdaParam struct {
	Name string
	Type TypeID
	Span diag.Span
}

type Expr struct {
	Kind     ExprKind
	Span     diag.Span
	Pkg      string          // optional package qualifier for ExprStructLit (e.g. "math")
	Text     string          // IntLit or FloatLit digits, StrLit value, Ident name, Field name, StructLit type name
	BoolVal  bool            // BoolLit
	Op       lexer.Kind      // Unary / Binary op
	LHS      ExprID          // Binary lhs, Call callee, Unary/Try/Cast operand, Field/Index receiver, Range start
	RHS      ExprID          // Binary rhs, Index expr, Range end
	Args     []ExprID        // Call arguments, SliceLit elements
	ArgModes []ParamMode     // Call argument modes as written: ModeInout, ModeSink, or ModeLet for none
	ArgNames []ArgName       // Call argument names, one for each of Args; nil if the call writes none
	TypeArgs []TypeID        // optional explicit generic args e.g. Option<i32>.Some(1)
	CastType TypeID          // ExprCast target type
	Fields   []FieldInit     // ExprStructLit field initializers
	LParams  []LambdaParam   // ExprLambda parameters
	Body     StmtID          // ExprLambda block body; valid only when IsBlock
	IsBlock  bool            // ExprLambda: body is a block (Body) rather than an expression (RHS)
	Captures []LambdaCapture // ExprLambda: its capture list, `[a, sink b] |x| ...`; empty if it captures nothing
}

// ArgName returns the name that call e writes before argument i, or one that is "".
func (e Expr) ArgName(i int) ArgName {
	if i < len(e.ArgNames) {
		return e.ArgNames[i]
	}
	return ArgName{}
}

// --- Type Expressions ---

type TypeKind int

const (
	TypeNamed TypeKind = iota
	TypeFn             // fn(...) -> R, inout fn(...) -> R or sink fn(...) -> R: an Aster callable; Invoke says how a call uses it
	TypeCFn            // extern "C" fn(...) -> R: a bare C function pointer
	TypeArray          // [T; N]: fixed-size array with element type Args[0] and constant length LenExpr
)

type TypeExpr struct {
	Kind       TypeKind
	Span       diag.Span
	Pkg        string // optional package qualifier (e.g. "math" in math.Vec2)
	Name       string
	Args       []TypeID
	LenExpr    ExprID      // for TypeArray: compile-time constant length expression N
	LenSpan    diag.Span   // for TypeArray: all between the `;` and the `]`
	Invoke     ParamMode   // for TypeFn: how a call uses the callable, as a method's self mode does
	Sendable   bool        // for TypeFn: written @sendable
	Linear     bool        // for TypeFn: written @linear
	ParamModes []ParamMode // for TypeFn and TypeCFn, one for each of Args
	ReturnType TypeID      // for TypeFn and TypeCFn (NoType = unit)
}
