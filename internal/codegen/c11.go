package codegen

import (
	"fmt"
	"strings"

	"aster-lang/internal/ast"
	"aster-lang/internal/lexer"
	"aster-lang/internal/types"
)

type Emitter struct {
	pkgName string
	checked *types.CheckedFile
	file    *ast.File
	sb      strings.Builder
	indent  int
}

// EmitC11 generates a self-contained C11 translation unit for a checked file.
func EmitC11(pkgName string, checked *types.CheckedFile) string {
	e := &Emitter{
		pkgName: pkgName,
		checked: checked,
		file:    checked.File,
	}
	e.emitFile()
	return e.sb.String()
}

func (e *Emitter) writeIndent() {
	for i := 0; i < e.indent; i++ {
		e.sb.WriteString("    ")
	}
}

func (e *Emitter) line(format string, args ...any) {
	e.writeIndent()
	fmt.Fprintf(&e.sb, format, args...)
	e.sb.WriteByte('\n')
}

func (e *Emitter) cType(t *types.Type, isExtern bool) string {
	switch t.Kind {
	case types.KindVoid:
		return "void"
	case types.KindBool:
		return "bool"
	case types.KindI8:
		return "int8_t"
	case types.KindI16:
		return "int16_t"
	case types.KindI32:
		return "int32_t"
	case types.KindI64:
		return "int64_t"
	case types.KindIsize:
		return "ptrdiff_t"
	case types.KindU8:
		return "uint8_t"
	case types.KindU16:
		return "uint16_t"
	case types.KindU32:
		return "uint32_t"
	case types.KindU64:
		return "uint64_t"
	case types.KindUsize:
		return "size_t"
	case types.KindF32:
		return "float"
	case types.KindF64:
		return "double"
	case types.KindStr:
		if isExtern {
			return "const char*"
		}
		return "AsterStr"
	default:
		return "void"
	}
}

func (e *Emitter) emitFile() {
	e.line("#include \"runtime.h\"")
	e.sb.WriteByte('\n')

	// Emit extern declarations and forward prototypes.
	for _, did := range e.file.Top {
		d := e.file.Decls[did]
		sig := e.checked.Fns[d.Name]
		if d.Kind == ast.DeclExternFn {
			e.emitFnProto(sig, true)
			e.sb.WriteString(";\n")
		} else {
			e.emitFnProto(sig, false)
			e.sb.WriteString(";\n")
		}
	}
	e.sb.WriteByte('\n')

	// Emit function definitions.
	for _, did := range e.file.Top {
		d := e.file.Decls[did]
		if d.Kind != ast.DeclFn {
			continue
		}
		sig := e.checked.Fns[d.Name]
		e.emitFnProto(sig, false)
		e.sb.WriteString(" ")
		e.emitBlock(d.Body)
		e.sb.WriteString("\n\n")
	}

	// Emit C entry point if `main` exists.
	if mainSig, ok := e.checked.Fns["main"]; ok && !mainSig.IsExtern {
		mangled := MangleFn(e.pkgName, "main")
		e.line("int main(void) {")
		e.indent++
		if mainSig.Return == types.Void {
			e.line("%s();", mangled)
			e.line("return 0;")
		} else {
			e.line("return (int)%s();", mangled)
		}
		e.indent--
		e.line("}")
	}
}

func (e *Emitter) emitFnProto(sig *types.FnSig, isExtern bool) {
	if isExtern {
		e.sb.WriteString("extern ")
	}
	e.sb.WriteString(e.cType(sig.Return, isExtern))
	e.sb.WriteByte(' ')
	if isExtern {
		e.sb.WriteString(sig.Name)
	} else {
		e.sb.WriteString(MangleFn(e.pkgName, sig.Name))
	}
	e.sb.WriteByte('(')
	if len(sig.Params) == 0 {
		e.sb.WriteString("void")
	} else {
		for i, p := range sig.Params {
			if i > 0 {
				e.sb.WriteString(", ")
			}
			e.sb.WriteString(e.cType(p.Type, isExtern))
			if !isExtern {
				e.sb.WriteByte(' ')
				e.sb.WriteString(MangleLocal(p.Name))
			}
		}
	}
	e.sb.WriteByte(')')
}

func (e *Emitter) emitBlock(sid ast.StmtID) {
	s := e.file.Stmts[sid]
	e.sb.WriteString("{\n")
	e.indent++
	for _, child := range s.Stmts {
		e.emitStmt(child)
	}
	e.indent--
	e.writeIndent()
	e.sb.WriteByte('}')
}

func (e *Emitter) emitStmt(sid ast.StmtID) {
	s := e.file.Stmts[sid]
	switch s.Kind {
	case ast.StmtBlock:
		e.writeIndent()
		e.emitBlock(sid)
		e.sb.WriteByte('\n')

	case ast.StmtLet, ast.StmtVar:
		t := e.checked.StmtTypes[sid]
		e.writeIndent()
		fmt.Fprintf(&e.sb, "%s %s = ", e.cType(t, false), MangleLocal(s.Name))
		e.emitExpr(s.Expr)
		e.sb.WriteString(";\n")

	case ast.StmtAssign:
		e.writeIndent()
		fmt.Fprintf(&e.sb, "%s %s ", MangleLocal(s.Name), s.Op.String())
		e.emitExpr(s.Expr)
		e.sb.WriteString(";\n")

	case ast.StmtReturn:
		e.writeIndent()
		if s.Expr == ast.NoExpr {
			e.sb.WriteString("return;\n")
		} else {
			e.sb.WriteString("return ")
			e.emitExpr(s.Expr)
			e.sb.WriteString(";\n")
		}

	case ast.StmtIf:
		e.writeIndent()
		e.emitIf(sid)
		e.sb.WriteByte('\n')

	case ast.StmtWhile:
		e.writeIndent()
		e.sb.WriteString("while (")
		e.emitExpr(s.Expr)
		e.sb.WriteString(") ")
		e.emitBlock(s.Body)
		e.sb.WriteByte('\n')

	case ast.StmtExpr:
		e.writeIndent()
		e.emitExpr(s.Expr)
		e.sb.WriteString(";\n")
	}
}

func (e *Emitter) emitIf(sid ast.StmtID) {
	s := e.file.Stmts[sid]
	e.sb.WriteString("if (")
	e.emitExpr(s.Expr)
	e.sb.WriteString(") ")
	e.emitBlock(s.Body)
	if s.ElseBody != ast.NoStmt {
		e.sb.WriteString(" else ")
		es := e.file.Stmts[s.ElseBody]
		if es.Kind == ast.StmtIf {
			e.emitIf(s.ElseBody)
		} else {
			e.emitBlock(s.ElseBody)
		}
	}
}

func (e *Emitter) emitExpr(eid ast.ExprID) {
	ex := e.file.Exprs[eid]
	switch ex.Kind {
	case ast.ExprIntLit:
		e.sb.WriteString(ex.Text)

	case ast.ExprBoolLit:
		if ex.BoolVal {
			e.sb.WriteString("true")
		} else {
			e.sb.WriteString("false")
		}

	case ast.ExprStrLit:
		fmt.Fprintf(&e.sb, "aster_str_lit(%s, %d)", quoteCString(ex.Text), len(ex.Text))

	case ast.ExprIdent:
		e.sb.WriteString(MangleLocal(ex.Text))

	case ast.ExprUnary:
		e.sb.WriteByte('(')
		e.sb.WriteString(ex.Op.String())
		e.emitExpr(ex.LHS)
		e.sb.WriteByte(')')

	case ast.ExprBinary:
		e.sb.WriteByte('(')
		e.emitExpr(ex.LHS)
		fmt.Fprintf(&e.sb, " %s ", ex.Op.String())
		e.emitExpr(ex.RHS)
		e.sb.WriteByte(')')

	case ast.ExprCall:
		callee := e.file.Exprs[ex.LHS]
		sig := e.checked.Fns[callee.Text]
		if sig.IsExtern {
			e.sb.WriteString(sig.Name)
		} else {
			e.sb.WriteString(MangleFn(e.pkgName, sig.Name))
		}
		e.sb.WriteByte('(')
		for i, arg := range ex.Args {
			if i > 0 {
				e.sb.WriteString(", ")
			}
			// When passing Aster `str` to an `extern "C"` function, pass its C string pointer.
			if sig.IsExtern && i < len(sig.Params) && sig.Params[i].Type == types.Str {
				e.sb.WriteByte('(')
				e.emitExpr(arg)
				e.sb.WriteString(").ptr")
			} else {
				e.emitExpr(arg)
			}
		}
		e.sb.WriteByte(')')
	}
}

func quoteCString(s string) string {
	var sb strings.Builder
	sb.WriteByte('"')
	for i := 0; i < len(s); i++ {
		ch := s[i]
		switch ch {
		case '"':
			sb.WriteString(`\"`)
		case '\\':
			sb.WriteString(`\\`)
		case '\n':
			sb.WriteString(`\n`)
		case '\r':
			sb.WriteString(`\r`)
		case '\t':
			sb.WriteString(`\t`)
		case 0:
			sb.WriteString(`\0`)
		default:
			if ch < 32 || ch >= 127 {
				fmt.Fprintf(&sb, `\x%02x`, ch)
			} else {
				sb.WriteByte(ch)
			}
		}
	}
	sb.WriteByte('"')
	return sb.String()
}

// Keep unused import check happy if lexer is referenced via Op.String().
var _ = lexer.Plus
