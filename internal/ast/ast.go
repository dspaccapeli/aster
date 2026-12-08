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

// File is a flat, arena-indexed AST for a single .aster source file.
type File struct {
	FileID int
	Decls  []Decl
	Stmts  []Stmt
	Exprs  []Expr
	Types  []TypeExpr
	Top    []DeclID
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
)

type Param struct {
	Name string
	Type TypeID
	Span diag.Span
}

type Decl struct {
	Kind       DeclKind
	Span       diag.Span
	Name       string
	ABI        string // for DeclExternFn (e.g. "C")
	Params     []Param
	ReturnType TypeID // NoType means void
	Body       StmtID // BlockStmt for DeclFn; NoStmt for DeclExternFn
}

// --- Statements ---

type StmtKind int

const (
	StmtBlock StmtKind = iota
	StmtLet
	StmtVar
	StmtAssign
	StmtReturn
	StmtIf
	StmtWhile
	StmtExpr
)

type Stmt struct {
	Kind     StmtKind
	Span     diag.Span
	Name     string     // Let, Var, Assign target
	Type     TypeID     // optional annotation on Let/Var
	Op       lexer.Kind // Assign op (=, +=, -=, *=, /=)
	Expr     ExprID     // Let/Var/Assign rhs, Return value (or NoExpr), If/While cond, ExprStmt
	Body     StmtID     // If then-branch, While body
	ElseBody StmtID     // If else-branch (Block or IfStmt, or NoStmt)
	Stmts    []StmtID   // StmtBlock children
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
)

type Expr struct {
	Kind    ExprKind
	Span    diag.Span
	Text    string     // IntLit digits, StrLit value, Ident name
	BoolVal bool       // BoolLit
	Op      lexer.Kind // Unary / Binary op
	LHS     ExprID     // Binary lhs, Call callee, Unary operand
	RHS     ExprID     // Binary rhs
	Args    []ExprID   // Call arguments
}

// --- Type Expressions ---

type TypeKind int

const (
	TypeNamed TypeKind = iota
)

type TypeExpr struct {
	Kind TypeKind
	Span diag.Span
	Name string
}
