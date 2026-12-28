package ast

// AnyExpr reports whether pred holds for expression id or any expression evaluated as part of it. The body
// of a closure is not: it runs when the closure is called.
func (f *File) AnyExpr(id ExprID, pred func(ExprID, Expr) bool) bool {
	if id == NoExpr {
		return false
	}
	e := f.Exprs[id]
	if pred(id, e) {
		return true
	}
	switch e.Kind {
	case ExprUnary, ExprTry, ExprField, ExprCast:
		return f.AnyExpr(e.LHS, pred)
	case ExprBinary, ExprIndex, ExprRange, ExprArrayRepeat:
		return f.AnyExpr(e.LHS, pred) || f.AnyExpr(e.RHS, pred)
	case ExprCall:
		if f.AnyExpr(e.LHS, pred) {
			return true
		}
	case ExprStructLit:
		for _, fi := range e.Fields {
			if f.AnyExpr(fi.Expr, pred) {
				return true
			}
		}
		return false
	case ExprSliceLit:
	default:
		return false
	}
	for _, a := range e.Args {
		if f.AnyExpr(a, pred) {
			return true
		}
	}
	return false
}
