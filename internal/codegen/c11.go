package codegen

import (
	"fmt"
	"strings"

	"aster-lang/internal/ast"
	"aster-lang/internal/lexer"
	"aster-lang/internal/types"
)

type Emitter struct {
	pkgName  string
	checked  *types.CheckedFile
	file     *ast.File
	sb       strings.Builder
	indent   int
	tmpID    int
	curFn    *types.FnSig
	preStmts []string // statements hoisted before the current statement (e.g. `?` lowering)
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

func (e *Emitter) freshTmp(prefix string) string {
	id := e.tmpID
	e.tmpID++
	return fmt.Sprintf("_%s%d", prefix, id)
}

func (e *Emitter) writeIndentTo(b *strings.Builder) {
	for i := 0; i < e.indent; i++ {
		b.WriteString("    ")
	}
}

func (e *Emitter) writeIndent() {
	e.writeIndentTo(&e.sb)
}

func (e *Emitter) line(format string, args ...any) {
	e.writeIndent()
	fmt.Fprintf(&e.sb, format, args...)
	e.sb.WriteByte('\n')
}

func (e *Emitter) flushPreStmts() {
	for _, st := range e.preStmts {
		e.writeIndent()
		e.sb.WriteString(st)
		e.sb.WriteByte('\n')
	}
	e.preStmts = e.preStmts[:0]
}

func (e *Emitter) cType(t *types.Type, isExtern bool) string {
	if t == nil {
		return "void"
	}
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
	case types.KindStruct, types.KindEnum, types.KindSlice:
		return MangleType(e.pkgName, t.Name)
	default:
		return "void"
	}
}

func (e *Emitter) emitFile() {
	e.line("#include \"runtime.h\"")
	e.sb.WriteByte('\n')

	// Emit struct, enum, and slice typedefs in dependency order.
	e.emitTypes()

	// Emit extern declarations and forward prototypes.
	for _, did := range e.file.Top {
		d := e.file.Decls[did]
		if d.Kind != ast.DeclFn && d.Kind != ast.DeclExternFn {
			continue
		}
		sig := e.checked.Fns[d.Name]
		e.emitFnProto(sig, d.Kind == ast.DeclExternFn)
		e.sb.WriteString(";\n")
	}
	e.sb.WriteByte('\n')

	// Emit function definitions.
	for _, did := range e.file.Top {
		d := e.file.Decls[did]
		if d.Kind != ast.DeclFn {
			continue
		}
		sig := e.checked.Fns[d.Name]
		e.curFn = sig
		e.emitFnProto(sig, false)
		e.sb.WriteString(" ")
		e.emitBlock(d.Body)
		e.sb.WriteString("\n\n")
		e.curFn = nil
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

func (e *Emitter) emitTypes() {
	visited := make(map[*types.Type]bool)
	var emitOne func(t *types.Type)
	emitOne = func(t *types.Type) {
		if t == nil || visited[t] {
			return
		}
		if t.Kind != types.KindStruct && t.Kind != types.KindEnum && t.Kind != types.KindSlice {
			return
		}
		visited[t] = true
		switch t.Kind {
		case types.KindSlice:
			emitOne(t.Elem)
			e.line("typedef struct { %s* ptr; size_t len; } %s;", e.cType(t.Elem, false), e.cType(t, false))
		case types.KindStruct:
			for _, f := range t.Fields {
				emitOne(f.Type)
			}
			e.line("typedef struct {")
			e.indent++
			if len(t.Fields) == 0 {
				e.line("uint8_t _empty;")
			}
			for _, f := range t.Fields {
				e.line("%s %s;", e.cType(f.Type, false), MangleField(f.Name))
			}
			e.indent--
			e.line("} %s;", e.cType(t, false))
		case types.KindEnum:
			for _, v := range t.Variants {
				if v.Payload != nil {
					emitOne(v.Payload)
				}
			}
			e.line("typedef struct {")
			e.indent++
			e.line("uint32_t tag;")
			if t.HasPayloads() {
				e.line("union {")
				e.indent++
				for _, v := range t.Variants {
					if v.Payload != nil && v.Payload != types.Void {
						e.line("%s %s;", e.cType(v.Payload, false), MangleField(v.Name))
					}
				}
				e.indent--
				e.line("};")
			}
			e.indent--
			e.line("} %s;", e.cType(t, false))
		}
		e.sb.WriteByte('\n')
	}

	for _, t := range e.checked.TypeOrder {
		emitOne(t)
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
		rhs := e.renderExpr(s.Expr)
		e.flushPreStmts()
		e.line("%s %s = %s;", e.cType(t, false), MangleLocal(s.Name), rhs)

	case ast.StmtAssign:
		lhs := e.renderExpr(s.Target)
		rhs := e.renderExpr(s.Expr)
		e.flushPreStmts()
		e.line("%s %s %s;", lhs, s.Op.String(), rhs)

	case ast.StmtReturn:
		if s.Expr == ast.NoExpr {
			e.line("return;")
		} else {
			val := e.renderExpr(s.Expr)
			e.flushPreStmts()
			e.line("return %s;", val)
		}

	case ast.StmtIf:
		e.emitIfStmt(sid)

	case ast.StmtWhile:
		cond := e.renderExpr(s.Expr)
		e.flushPreStmts()
		e.writeIndent()
		fmt.Fprintf(&e.sb, "while (%s) ", cond)
		e.emitBlock(s.Body)
		e.sb.WriteByte('\n')

	case ast.StmtFor:
		rng := e.file.Exprs[s.Expr]
		t := e.checked.StmtTypes[sid]
		startStr := e.renderExpr(rng.LHS)
		endStr := e.renderExpr(rng.RHS)
		e.flushPreStmts()
		endTmp := e.freshTmp("end")
		ct := e.cType(t, false)
		vName := MangleLocal(s.Name)
		e.writeIndent()
		fmt.Fprintf(&e.sb, "for (%s %s = %s, %s = %s; %s < %s; %s++) ", ct, vName, startStr, endTmp, endStr, vName, endTmp, vName)
		e.emitBlock(s.Body)
		e.sb.WriteByte('\n')

	case ast.StmtBreak:
		e.line("break;")

	case ast.StmtContinue:
		e.line("continue;")

	case ast.StmtMatch:
		e.emitMatch(sid, s)

	case ast.StmtExpr:
		exprStr := e.renderExpr(s.Expr)
		e.flushPreStmts()
		e.line("%s;", exprStr)
	}
}

func (e *Emitter) emitIfStmt(sid ast.StmtID) {
	s := e.file.Stmts[sid]
	cond := e.renderExpr(s.Expr)
	e.flushPreStmts()
	e.writeIndent()
	fmt.Fprintf(&e.sb, "if (%s) ", cond)
	e.emitBlock(s.Body)
	if s.ElseBody != ast.NoStmt {
		es := e.file.Stmts[s.ElseBody]
		if es.Kind == ast.StmtIf {
			e.sb.WriteString(" else {\n")
			e.indent++
			e.emitIfStmt(s.ElseBody)
			e.indent--
			e.writeIndent()
			e.sb.WriteString("}\n")
			return
		}
		e.sb.WriteString(" else ")
		e.emitBlock(s.ElseBody)
	}
	e.sb.WriteByte('\n')
}

func (e *Emitter) emitMatch(sid ast.StmtID, s ast.Stmt) {
	scrutT := e.checked.ExprTypes[s.Expr]
	scrutVal := e.renderExpr(s.Expr)
	e.flushPreStmts()

	tmp := e.freshTmp("m")
	e.line("%s %s = %s;", e.cType(scrutT, false), tmp, scrutVal)

	if scrutT.Kind == types.KindEnum {
		e.line("switch (%s.tag) {", tmp)
	} else {
		e.line("switch (%s) {", tmp)
	}
	e.indent++

	armIndices := e.checked.ArmVariantIdx[sid]
	for i, arm := range s.Arms {
		pat := arm.Pattern
		switch pat.Kind {
		case ast.PatWildcard:
			e.line("default: {")
		case ast.PatInt:
			e.line("case %s: {", pat.Name)
		case ast.PatBool:
			if pat.BoolVal {
				e.line("case true: {")
			} else {
				e.line("case false: {")
			}
		case ast.PatVariant:
			vIdx := armIndices[i]
			e.line("case %d: {", vIdx)
			if pat.Binding != "" && pat.Binding != "_" {
				v := scrutT.Variants[vIdx]
				e.indent++
				e.line("%s %s = %s.%s;", e.cType(v.Payload, false), MangleLocal(pat.Binding), tmp, MangleField(v.Name))
				e.indent--
			}
		}
		e.indent++
		e.emitStmt(arm.Body)
		e.line("break;")
		e.indent--
		e.line("}")
	}

	e.indent--
	e.line("}")
}

func (e *Emitter) renderExpr(eid ast.ExprID) string {
	ex := e.file.Exprs[eid]

	// Enum unit or payload variant constructor.
	if vref, ok := e.checked.VariantExprs[eid]; ok {
		v := vref.Enum.Variants[vref.VariantIdx]
		ct := e.cType(vref.Enum, false)
		if ex.Kind == ast.ExprField || v.Payload == nil || v.Payload == types.Void {
			return fmt.Sprintf("((%s){ .tag = %d })", ct, vref.VariantIdx)
		}
		payloadStr := e.renderExpr(ex.Args[0])
		return fmt.Sprintf("((%s){ .tag = %d, .%s = %s })", ct, vref.VariantIdx, MangleField(v.Name), payloadStr)
	}

	switch ex.Kind {
	case ast.ExprIntLit:
		return ex.Text

	case ast.ExprBoolLit:
		if ex.BoolVal {
			return "true"
		}
		return "false"

	case ast.ExprStrLit:
		return fmt.Sprintf("aster_str_lit(%s, %d)", quoteCString(ex.Text), len(ex.Text))

	case ast.ExprIdent:
		return MangleLocal(ex.Text)

	case ast.ExprStructLit:
		st := e.checked.ExprTypes[eid]
		var parts []string
		for _, fi := range ex.Fields {
			parts = append(parts, fmt.Sprintf(".%s = %s", MangleField(fi.Name), e.renderExpr(fi.Expr)))
		}
		if len(parts) == 0 {
			return fmt.Sprintf("((%s){ 0 })", e.cType(st, false))
		}
		return fmt.Sprintf("((%s){ %s })", e.cType(st, false), strings.Join(parts, ", "))

	case ast.ExprSliceLit:
		slT := e.checked.ExprTypes[eid]
		ct := e.cType(slT, false)
		if len(ex.Args) == 0 {
			return fmt.Sprintf("((%s){ .ptr = NULL, .len = 0 })", ct)
		}
		elemCT := e.cType(slT.Elem, false)
		var elems []string
		for _, a := range ex.Args {
			elems = append(elems, e.renderExpr(a))
		}
		return fmt.Sprintf("((%s){ .ptr = (%s[]){ %s }, .len = %d })", ct, elemCT, strings.Join(elems, ", "), len(elems))

	case ast.ExprField:
		return fmt.Sprintf("(%s).%s", e.renderExpr(ex.LHS), MangleField(ex.Text))

	case ast.ExprIndex:
		recvT := e.checked.ExprTypes[ex.LHS]
		recvStr := e.renderExpr(ex.LHS)
		idxStr := e.renderExpr(ex.RHS)
		if recvT == types.Str {
			return fmt.Sprintf("((uint8_t)*(aster_bounds_check((size_t)(%s), (%s).len, __FILE__, __LINE__), &(%s).ptr[(size_t)(%s)]))", idxStr, recvStr, recvStr, idxStr)
		}
		return fmt.Sprintf("(*(aster_bounds_check((size_t)(%s), (%s).len, __FILE__, __LINE__), &(%s).ptr[(size_t)(%s)]))", idxStr, recvStr, recvStr, idxStr)

	case ast.ExprTry:
		opT := e.checked.ExprTypes[ex.LHS]
		inner := e.renderExpr(ex.LHS)
		tmp := e.freshTmp("try")
		e.preStmts = append(e.preStmts, fmt.Sprintf("%s %s = %s;", e.cType(opT, false), tmp, inner))
		retCT := e.cType(e.curFn.Return, false)
		if opT.IsOption {
			e.preStmts = append(e.preStmts, fmt.Sprintf("if (%s.tag == 1) { return (%s){ .tag = 1 }; }", tmp, retCT))
			return fmt.Sprintf("%s.%s", tmp, MangleField("Some"))
		}
		// Result<T, E>
		e.preStmts = append(e.preStmts, fmt.Sprintf("if (%s.tag == 1) { return (%s){ .tag = 1, .%s = %s.%s }; }", tmp, retCT, MangleField("Err"), tmp, MangleField("Err")))
		return fmt.Sprintf("%s.%s", tmp, MangleField("Ok"))

	case ast.ExprCast:
		dstT := e.checked.ExprTypes[eid]
		return fmt.Sprintf("((%s)(%s))", e.cType(dstT, false), e.renderExpr(ex.LHS))

	case ast.ExprUnary:
		return fmt.Sprintf("(%s%s)", ex.Op.String(), e.renderExpr(ex.LHS))

	case ast.ExprBinary:
		return fmt.Sprintf("(%s %s %s)", e.renderExpr(ex.LHS), ex.Op.String(), e.renderExpr(ex.RHS))

	case ast.ExprCall:
		callee := e.file.Exprs[ex.LHS]
		if callee.Kind == ast.ExprIdent && callee.Text == "panic" {
			argStr := e.renderExpr(ex.Args[0])
			return fmt.Sprintf("aster_panic((%s).ptr, __FILE__, __LINE__)", argStr)
		}
		if method, ok := e.checked.BuiltinMethods[eid]; ok && method == "len" {
			return fmt.Sprintf("(%s).len", e.renderExpr(callee.LHS))
		}
		sig := e.checked.Fns[callee.Text]
		fnName := MangleFn(e.pkgName, sig.Name)
		if sig.IsExtern {
			fnName = sig.Name
		}
		var args []string
		for i, arg := range ex.Args {
			aStr := e.renderExpr(arg)
			if sig.IsExtern && i < len(sig.Params) && sig.Params[i].Type == types.Str {
				aStr = fmt.Sprintf("(%s).ptr", aStr)
			}
			args = append(args, aStr)
		}
		return fmt.Sprintf("%s(%s)", fnName, strings.Join(args, ", "))
	}
	return "0"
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

var _ = lexer.Plus
