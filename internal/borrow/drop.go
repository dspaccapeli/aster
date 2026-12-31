package borrow

import (
	"aster-lang/internal/ast"
	"aster-lang/internal/types"
)

// DropOp represents a single deterministic Drop call on a local variable or sink parameter.
type DropOp struct {
	Name string
	Type *types.Type
}

// DropPlan records deterministic Drop calls and where to stop emitting a block.
type DropPlan struct {
	BlockExits   map[ast.StmtID][]DropOp   // normal exit of a StmtBlock (reverse declaration order)
	BlockLength  map[ast.StmtID]int        // number of reachable statements in a block with an unreachable tail
	EarlyExits   map[ast.StmtID][]DropOp   // before StmtReturn, StmtBreak, StmtContinue
	TryDrops     map[ast.ExprID][]DropOp   // before early return inside `?` operator
	AssignDrops  map[ast.StmtID]bool       // drop old value of LHS before whole-var reassignment
	FnParamDrops map[ast.DeclID][]DropOp   // sink params dropped on normal fallthrough of unit fn
	Temps        map[ast.ExprID]string     // expressions whose value is kept in a hidden variable of this name
	TempDrops    map[ast.StmtID][]DropOp   // temporaries dropped once the statement's expression (or match) is done
	OwningMatch  map[ast.StmtID]bool       // matches that own the matched value: each arm owns its payload
	ArmDrops     map[ast.StmtID][][]DropOp // per arm of an owning match, drops on falling out of the arm
	LazyDrops    map[ast.ExprID][]DropOp   // temporaries of the right side of && or ||
	CallDrops    map[ast.ExprID][]DropOp   // environments of the closures lent to a call, dropped once it has returned
	LambdaDrops  map[ast.ExprID][]DropOp   // a closure's own sink params and locals dropped on fallthrough
	Copies       map[ast.ExprID]bool       // str places read where a value is kept: the text is counted once more
}

func NewDropPlan() *DropPlan {
	return &DropPlan{
		BlockExits:   make(map[ast.StmtID][]DropOp),
		BlockLength:  make(map[ast.StmtID]int),
		EarlyExits:   make(map[ast.StmtID][]DropOp),
		TryDrops:     make(map[ast.ExprID][]DropOp),
		AssignDrops:  make(map[ast.StmtID]bool),
		FnParamDrops: make(map[ast.DeclID][]DropOp),
		Temps:        make(map[ast.ExprID]string),
		TempDrops:    make(map[ast.StmtID][]DropOp),
		OwningMatch:  make(map[ast.StmtID]bool),
		ArmDrops:     make(map[ast.StmtID][][]DropOp),
		LazyDrops:    make(map[ast.ExprID][]DropOp),
		CallDrops:    make(map[ast.ExprID][]DropOp),
		LambdaDrops:  make(map[ast.ExprID][]DropOp),
		Copies:       make(map[ast.ExprID]bool),
	}
}
