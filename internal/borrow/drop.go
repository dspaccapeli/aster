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

// DropPlan records every deterministic Drop call to emit during C11 codegen.
type DropPlan struct {
	BlockExits   map[ast.StmtID][]DropOp // normal exit of a StmtBlock (reverse declaration order)
	EarlyExits   map[ast.StmtID][]DropOp // before StmtReturn, StmtBreak, StmtContinue
	TryDrops     map[ast.ExprID][]DropOp // before early return inside `?` operator
	AssignDrops  map[ast.StmtID]*DropOp  // drop old value of LHS before whole-var reassignment
	FnParamDrops map[ast.DeclID][]DropOp // sink params dropped on normal fallthrough of void fn
	LambdaDrops  map[ast.ExprID][]DropOp // a closure's own sink params and locals dropped on fallthrough
}

func NewDropPlan() *DropPlan {
	return &DropPlan{
		BlockExits:   make(map[ast.StmtID][]DropOp),
		EarlyExits:   make(map[ast.StmtID][]DropOp),
		TryDrops:     make(map[ast.ExprID][]DropOp),
		AssignDrops:  make(map[ast.StmtID]*DropOp),
		FnParamDrops: make(map[ast.DeclID][]DropOp),
		LambdaDrops:  make(map[ast.ExprID][]DropOp),
	}
}
