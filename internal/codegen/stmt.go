package codegen

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"aster-lang/internal/ast"
	"aster-lang/internal/borrow"
	"aster-lang/internal/lexer"
	"aster-lang/internal/types"
)

func (e *Emitter) emitBlock(sid ast.StmtID) {
	e.sb.WriteString("{\n")
	e.indent++
	saved := maps.Clone(e.ptrParams) // a local declared in the block hides a parameter only until its end
	e.emitBlockContents(sid)
	e.ptrParams = saved
	e.indent--
	e.writeIndent()
	e.sb.WriteByte('}')
}

func (e *Emitter) emitBlockContents(sid ast.StmtID) {
	stmts := e.file.Stmts[sid].Stmts
	if n, ok := e.drops.BlockLength[sid]; ok {
		stmts = stmts[:n]
	}
	for _, child := range stmts {
		e.emitStmt(child)
	}
	e.emitDropOps(e.drops.BlockExits[sid])
}

// beforeShadow evaluates rhs into a temporary first when it mentions the variable that its let is about to declare: in C
// the new variable is in scope in its own initializer, so `let x = x + 1` would read the new, uninitialized x.
func (e *Emitter) beforeShadow(name, ct, rhs string) string {
	if !mentionsIdent(rhs, mangleLocal(name)) {
		return rhs
	}
	tmp := e.freshTmp("shadowed")
	e.line("%s %s = %s;", ct, tmp, rhs)
	return tmp
}

// mentionsIdent reports whether the C text s contains id as a whole identifier.
func mentionsIdent(s, id string) bool {
	isIdent := func(c byte) bool {
		return c == '_' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
	}
	for i := 0; ; {
		j := strings.Index(s[i:], id)
		if j < 0 {
			return false
		}
		j += i
		end := j + len(id)
		if (j == 0 || !isIdent(s[j-1])) && (end == len(s) || !isIdent(s[end])) {
			return true
		}
		i = j + 1
	}
}

func (e *Emitter) emitStmt(sid ast.StmtID) {
	s := e.file.Stmts[sid]
	if s.Kind == ast.StmtConst || s.Kind == ast.StmtDecl {
		return
	}
	if s.Kind != ast.StmtBlock {
		e.emitLineDirective(s.Span)
	}
	switch s.Kind {
	case ast.StmtBlock:
		e.writeIndent()
		e.emitBlock(sid)
		e.sb.WriteByte('\n')

	case ast.StmtLet, ast.StmtVar:
		t := e.checked.StmtTypes[sid]
		rhs := e.renderConsumed(s.Expr) // copied into the let's own storage right away
		e.flushPreStmts()
		e.local(s.Name)
		if s.Name == "_" && t != nil && opaque(t) && t.NeedsDrop() {
			tmp := e.freshTmp("unused")
			e.line("%s", e.opaqueStorage(t, tmp))
			e.line("memcpy(%s, %s, %s->size);", tmp, rhs, e.typeInfoExpr(t))
			e.line("aster_drop_any(%s, %s);", e.typeInfoExpr(t), tmp)
		} else if s.Name == "_" && t != nil && !opaque(t) && t.NeedsDrop() {
			tmp := e.freshTmp("unused")
			e.line("%s %s = %s;", e.cType(t, false), tmp, rhs)
			e.line("%s", e.dropPlaceStmt(t, "&"+tmp))
		} else if s.Name == "_" {
			e.line("(void)(%s);", rhs)
		} else if opaque(t) {
			rhs = e.beforeShadow(s.Name, "void*", rhs)
			e.line("%s", e.opaqueStorage(t, mangleLocal(s.Name)))
			e.line("memcpy(%s, %s, %s->size);", mangleLocal(s.Name), rhs, e.typeInfoExpr(t))
		} else {
			rhs = e.beforeShadow(s.Name, e.cType(t, false), rhs)
			// A diverging block may omit the drop or the only use of this local.
			e.line("%s %s ASTER_UNUSED = %s;", e.cType(t, false), mangleLocal(s.Name), rhs)
		}
		e.emitDropOps(e.drops.TempDrops[sid])

	case ast.StmtUnpack:
		e.emitUnpack(sid, s)
		e.emitDropOps(e.drops.TempDrops[sid])

	case ast.StmtAssign:
		e.emitAssign(sid, s)
		e.emitDropOps(e.drops.TempDrops[sid])

	case ast.StmtReturn:
		earlyDrops := e.drops.EarlyExits[sid]
		if s.Expr == ast.NoExpr {
			e.emitDropOps(earlyDrops)
			e.line("return;")
		} else if vref, ok := e.returnsVariantInPlace(s.Expr, e.curFn.Return); ok {
			// Built where the caller wants it, not in a temporary that would then be copied there.
			e.renderOpaqueVariantAt(s.Expr, e.file.Exprs[s.Expr], vref, "out_ret")
			e.flushPreStmts()
			e.emitDropOps(earlyDrops)
			e.line("return;")
		} else if opaque(e.curFn.Return) {
			val := e.renderConsumed(s.Expr)
			e.flushPreStmts()
			e.line("memcpy(out_ret, %s, %s->size);", val, e.typeInfoExpr(e.curFn.Return))
			e.emitDropOps(earlyDrops)
			e.line("return;")
		} else if e.curFn.Return == types.Unit {
			val := e.renderEffect(s.Expr)
			e.flushPreStmts()
			e.line("(void)(%s);", val)
			e.emitDropOps(earlyDrops)
			e.line("return;")
		} else if e.lamRetOut {
			val := e.renderExpr(s.Expr)
			e.flushPreStmts()
			e.line("*(%s*)out_ret = %s;", e.cType(e.curFn.Return, false), val)
			e.emitDropOps(earlyDrops)
			e.line("return;")
		} else {
			val := e.renderExpr(s.Expr)
			if e.checked.PlaceReturns[sid] && opaque(e.curFn.PlaceType) {
				// val already points at the place.
			} else if e.checked.PlaceReturns[sid] {
				val = fmt.Sprintf("((%s)&(%s))", e.cType(e.curFn.Return, false), val)
			}
			e.flushPreStmts()
			if len(earlyDrops) > 0 {
				tmp := e.freshTmp("ret")
				e.line("%s %s = %s;", e.cType(e.curFn.Return, false), tmp, val)
				e.emitDropOps(earlyDrops)
				e.line("return %s;", tmp)
			} else {
				e.line("return %s;", val)
			}
		}

	case ast.StmtIf:
		e.emitIfStmt(sid)

	case ast.StmtWhile:
		defer e.pushLoop()()
		cond := e.renderExpr(s.Expr)
		if len(e.preStmts) > 0 {
			// The condition needs statements of its own (a `?`, for one), which must run every iteration.
			e.line("while (1) {")
			e.indent++
			e.line("if (!(%s)) break;", e.endExpr(sid, "bool", cond))
			e.writeIndent()
			e.emitBlock(s.Body)
			e.sb.WriteByte('\n')
			e.indent--
			e.line("}")
			break
		}
		e.writeIndent()
		fmt.Fprintf(e.sb, "while (%s) ", stripOuterParens(cond))
		e.emitBlock(s.Body)
		e.sb.WriteByte('\n')

	case ast.StmtFor:
		if acc, each := e.checked.ForEach[sid]; each {
			e.emitForEach(sid, s, acc)
			return
		}
		defer e.pushLoop()()
		rng := e.file.Exprs[s.Expr]
		t := e.checked.StmtTypes[sid]
		ct := e.cType(t, false)
		bounds := []ast.ExprID{rng.LHS, rng.RHS}
		ends := e.renderOrdered(bounds, func(i int) (string, string) { return e.renderExpr(bounds[i]), ct })
		e.flushPreStmts()
		// The bounds are evaluated before the loop variable exists: in C it is already in scope in the rest of its own
		// declaration, so `for i in 0..i` would read the new i.
		startStr, endStr := e.freshTmp("from"), e.freshTmp("to")
		e.line("%s %s = %s, %s = %s;", ct, startStr, ends[0], endStr, ends[1])
		e.emitDropOps(e.drops.TempDrops[sid])
		vName := mangleLocal(s.Name)
		defer e.local(s.Name)()
		e.writeIndent()
		fmt.Fprintf(e.sb, "for (%s %s = %s; %s < %s; %s++) ", ct, vName, startStr, vName, endStr, vName)
		e.emitBlock(s.Body)
		e.sb.WriteByte('\n')

	case ast.StmtBreak:
		e.emitDropOps(e.drops.EarlyExits[sid])
		if l := e.loops[len(e.loops)-1]; l.matchDepth > 0 {
			// A C `break` here would only leave the switch that the match became.
			if l.label == "" {
				l.label = e.freshTmp("break")
			}
			e.line("goto %s;", l.label)
		} else {
			e.line("break;")
		}

	case ast.StmtContinue:
		e.emitDropOps(e.drops.EarlyExits[sid])
		e.line("continue;")

	case ast.StmtMatch:
		if len(e.loops) > 0 {
			l := e.loops[len(e.loops)-1]
			l.matchDepth++
			defer func() { l.matchDepth-- }()
		}
		e.emitMatch(sid, s)
		e.emitDropOps(e.drops.TempDrops[sid])

	case ast.StmtExpr:
		exprStr := e.renderEffect(s.Expr)
		e.flushPreStmts()
		if e.isVoidCall(s.Expr) && strings.Contains(exprStr, "(") {
			e.line("%s;", exprStr)
		} else {
			e.line("(void)(%s);", exprStr)
		}
		e.emitDropOps(e.drops.TempDrops[sid])
	}
}

// emitUnpack emits a let that takes a struct or an array apart: the whole value first, and then its parts out of that.
func (e *Emitter) emitUnpack(sid ast.StmtID, s ast.Stmt) {
	t := e.checked.StmtTypes[sid]
	val := e.renderConsumed(s.Expr)
	e.flushPreStmts()
	whole := e.freshTmp("whole")
	e.line("%s", e.keep(t, whole, val))
	if len(s.Unpack.Parts) == 0 {
		e.line("(void)%s;", whole)
	}
	var unused []func()
	for i, part := range s.Unpack.Parts {
		pt := e.checked.UnpackTypes[sid][i]
		if part.Name == "_" && !pt.NeedsDrop() {
			e.line("(void)%s;", whole)
			continue
		}
		var place string // the part, as fieldPlace gives one
		switch {
		case s.Unpack.Array && opaque(t):
			place = fmt.Sprintf("((uint8_t*)%s + %d * %s->size)", whole, i, e.typeInfoExpr(pt))
			if !opaque(pt) {
				place = fmt.Sprintf("(*(%s*)%s)", e.cType(pt, false), place)
			}
		case s.Unpack.Array:
			place = fmt.Sprintf("%s.data[%d]", whole, i)
		case opaque(t):
			place = e.fieldPlace(t, whole, part.Field)
		default:
			place = fmt.Sprintf("%s.%s", whole, mangleField(part.Field))
		}
		if part.Name == "_" {
			if opaque(pt) {
				unused = append(unused, func() { e.line("%s", e.dropPlaceStmt(pt, place)) })
			} else {
				unused = append(unused, func() { e.line("%s", e.dropPlaceStmt(pt, "&"+place)) })
			}
			continue
		}
		e.local(part.Name)
		e.line("%s", e.keep(pt, mangleLocal(part.Name), place))
		e.line("(void)%s;", mangleLocal(part.Name))
	}
	for _, drop := range unused { // a Drop can run any code, so the other parts are out by then
		drop()
	}
}

// keep declares name, of type t, holding val: a value, or a pointer to one that is opaque.
func (e *Emitter) keep(t *types.Type, name, val string) string {
	if opaque(t) {
		return fmt.Sprintf("%s memcpy(%s, %s, %s->size);", e.opaqueStorage(t, name), name, val, e.typeInfoExpr(t))
	}
	return fmt.Sprintf("%s %s = %s;", e.cType(t, false), name, val)
}

func (e *Emitter) emitAssign(sid ast.StmtID, s ast.Stmt) {
	// The value is evaluated before the target, as the borrow checker assumes. A variable as the target runs nothing,
	// so the value is copied out right away.
	var rhs string
	if e.file.Exprs[s.Target].Kind == ast.ExprIdent {
		rhs = e.renderConsumed(s.Expr)
	} else {
		rhs = e.renderExpr(s.Expr)
	}
	lhs := e.renderExpr(s.Target)
	e.flushPreStmts()
	tgtT := e.checked.ExprTypes[s.Target]
	if kind := e.file.Exprs[s.Target].Kind; kind != ast.ExprIdent && s.Op == lexer.Assign && tgtT.NeedsDrop() {
		// A field or element is always initialized (there are no partial moves), so assigning to it
		// replaces and drops the old value.
		if opaque(tgtT) {
			place := e.freshTmp("place")
			e.line("void* %s = %s;", place, lhs)
			e.line("%s", e.dropPlaceStmt(tgtT, place))
			e.line("memcpy(%s, %s, %s->size);", place, rhs, e.typeInfoExpr(tgtT))
			return
		}
		tmp, place := e.freshTmp("rhs"), e.freshTmp("place")
		ct := e.cType(tgtT, false)
		e.line("%s %s = %s;", ct, tmp, rhs)
		e.line("%s* %s = &%s;", ct, place, lhs)
		e.line("%s", e.dropPlaceStmt(tgtT, place))
		e.line("*%s = %s;", place, tmp)
	} else if e.drops.AssignDrops[sid] {
		tmp := e.freshTmp("rhs")
		if opaque(tgtT) {
			sz := e.typeInfoExpr(tgtT) + "->size"
			e.line("%s", e.opaqueStorage(tgtT, tmp))
			e.line("memcpy(%s, %s, %s);", tmp, rhs, sz)
			e.line("%s", e.dropPlaceStmt(tgtT, lhs))
			e.line("memcpy(%s, %s, %s);", lhs, tmp, sz)
		} else {
			e.line("%s %s = %s;", e.cType(tgtT, false), tmp, rhs)
			e.line("%s", e.dropPlaceStmt(tgtT, "&"+lhs))
			e.line("%s = %s;", lhs, tmp)
		}
	} else if opaque(tgtT) {
		e.line("memcpy(%s, %s, %s->size);", lhs, rhs, e.typeInfoExpr(tgtT))
	} else if op := compoundOp[s.Op]; tgtT.IsInt() && checkedOp[op] != "" && e.file.Exprs[s.Target].Kind == ast.ExprIdent {
		e.line("%s = %s;", lhs, e.renderArith(op, tgtT, lhs, rhs, s.Expr))
	} else if simple := (!tgtT.IsInt() || checkedOp[op] == "") && s.Op != lexer.SlashEq && s.Op != lexer.PercentEq && s.Op != lexer.ShlEq && s.Op != lexer.ShrEq; simple && e.file.Exprs[s.Target].Kind == ast.ExprIdent {
		e.line("%s %s %s;", lhs, s.Op.String(), rhs)
	} else {
		// C does not order the two sides. Evaluate the value first, so a call in it cannot move what
		// the target's place points into.
		tmp := e.freshTmp("rhs")
		ct := e.cType(tgtT, false)
		e.line("%s %s = %s;", e.cType(e.checked.ExprTypes[s.Expr], false), tmp, rhs)
		if !simple {
			place := e.freshTmp("place")
			e.line("%s* %s = &%s;", ct, place, lhs)
			e.line("*%s = %s;", place, e.renderArith(compoundOp[s.Op], tgtT, "*"+place, tmp, s.Expr))
		} else {
			e.line("%s %s %s;", lhs, s.Op.String(), tmp)
		}
	}
}

// loopCtx is an enclosing loop: how many matches are open inside it, and the label after it that a
// `break` within one of them jumps to (empty until one needs it).
type loopCtx struct {
	matchDepth int
	label      string
}

// pushLoop enters a loop; the returned function leaves it and emits its break label if one was used.
func (e *Emitter) pushLoop() func() {
	l := &loopCtx{}
	e.loops = append(e.loops, l)
	return func() {
		e.loops = e.loops[:len(e.loops)-1]
		if l.label != "" {
			e.line("%s: ;", l.label)
		}
	}
}

func (e *Emitter) emitIfStmt(sid ast.StmtID) {
	s := e.file.Stmts[sid]
	cond := e.endExpr(sid, "bool", e.renderExpr(s.Expr))
	e.writeIndent()
	fmt.Fprintf(e.sb, "if (%s) ", stripOuterParens(cond))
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
	// A generic value that no arm can change (one in storage of its own, or a place rooted in a let or a parameter that
	// is not inout) is read where it is: its tag in place, and a payload of a type parameter as a pointer into it. Any
	// other is copied first, so that the arms see the value as it was when the match began. Its descriptor is computed
	// only where it is used, so a match that only reads the tag computes none.
	generic := opaque(scrutT)
	inPlace := generic && (e.checked.FrozenScrutinee[sid] || !e.isPlace(s.Expr))
	// Any other enum that no arm can change is read where it is as well: tmp points at it.
	member := "."
	if scrutT.Kind == types.KindEnum && !generic && e.checked.FrozenScrutinee[sid] && e.isPlace(s.Expr) && !e.drops.OwningMatch[sid] {
		member = "->"
	}
	if member == "->" {
		e.line("const %s* %s = &(%s);", e.cType(scrutT, false), tmp, scrutVal)
	} else if generic {
		if inPlace {
			e.line("uint8_t* %s = (uint8_t*)(%s);", tmp, scrutVal)
		} else {
			e.line("%s", e.opaqueStorage(scrutT, tmp))
			e.line("memcpy(%s, %s, %s->size);", tmp, scrutVal, e.typeInfoExpr(scrutT))
		}
	} else {
		e.line("%s %s = %s;", e.cType(scrutT, false), tmp, scrutVal)
	}

	patterns := e.checked.ArmPatterns[sid]
	if scrutT.Kind == types.KindStruct {
		e.line("switch (%s) {", e.findStruct(sid, s, tmp, scrutT, patterns))
	} else if generic {
		e.line("switch (*(uint32_t*)%s) {", tmp)
	} else if scrutT.Kind == types.KindEnum {
		e.line("switch (%s%stag) {", tmp, member)
	} else if scrutT == types.Str {
		e.line("switch (%s) {", e.findText(tmp, patterns))
	} else {
		e.line("switch (%s) {", tmp)
	}
	e.indent++

	hasDefault := false
	texts := 0 // the text or struct patterns so far, numbered by findText / findStruct
	for i, arm := range s.Arms {
		show := func() {}
		var labels []string
		for _, m := range patterns[i] {
			switch {
			case m.Variant >= 0:
				labels = append(labels, fmt.Sprintf("case %d:", m.Variant))
			case m.Value == nil:
				hasDefault = true
				labels = append(labels, "default:")
			case scrutT == types.Bool:
				labels = append(labels, fmt.Sprintf("case %t:", m.Value.Bool))
			case scrutT == types.Str || scrutT.Kind == types.KindStruct:
				labels = append(labels, fmt.Sprintf("case %d:", texts))
				texts++
			default:
				labels = append(labels, fmt.Sprintf("case %s:", e.renderInt(scrutT, m.Value.Int)))
			}
		}
		e.line("%s {", strings.Join(labels, " "))
		binding := arm.Binding()
		if binding != "" {
			v := scrutT.Variants[patterns[i][0].Variant]
			e.indent++
			if inPlace && opaque(v.Payload) {
				e.line("uint8_t* %s = %s + %s;", mangleLocal(binding), tmp, payloadOffset(e.typeInfoExpr(scrutT)))
			} else if generic {
				e.line("%s", e.copyOutOf(v.Payload, mangleLocal(binding), fmt.Sprintf("%s + %s", tmp, payloadOffset(e.typeInfoExpr(scrutT)))))
			} else if member == "->" && !v.Payload.IsCopy {
				e.line("const %s* %s = &%s->%s;", e.cType(v.Payload, false), mangleLocal(binding), tmp, mangleField(v.Name))
			} else {
				e.line("%s %s = %s%s%s;", e.cType(v.Payload, false), mangleLocal(binding), tmp, member, mangleField(v.Name))
			}
			e.line("(void)%s;", mangleLocal(binding))
			e.indent--
			show = e.local(binding)
			if member == "->" && !v.Payload.IsCopy {
				hidden := show
				e.ptrParams[binding] = true // the payload, like a parameter that is passed as a pointer
				show = func() {
					delete(e.ptrParams, binding)
					hidden()
				}
			}
		}
		e.indent++
		if e.drops.OwningMatch[sid] && binding == "" && !borrow.UnitArm(scrutT, patterns[i]) {
			// The arm owns the whole value, to drop it.
			if generic {
				e.line("void* %s = %s;", mangleLocal(borrow.MatchValueName(sid)), tmp)
			} else {
				e.line("%s %s = %s;", e.cType(scrutT, false), mangleLocal(borrow.MatchValueName(sid)), tmp)
			}
			e.line("(void)%s;", mangleLocal(borrow.MatchValueName(sid)))
		}
		e.emitStmt(arm.Body)
		if ad := e.drops.ArmDrops[sid]; i < len(ad) {
			e.emitDropOps(ad[i])
		}
		show()
		e.line("break;")
		e.indent--
		e.line("}")
	}
	if !hasDefault {
		// The checker made the arms exhaustive (§5.1), so no other value gets here. Saying so lets C see that a
		// match whose arms all return ends the function.
		e.line("default: __builtin_unreachable();")
	}

	e.indent--
	e.line("}")
}

// findText finds which of a match's text patterns, counted from 0, the text variable name holds, and gives the variable
// with its number, or -1. Text of another length is told apart without reading it.
func (e *Emitter) findText(name string, patterns [][]types.MatchedPattern) string {
	byLen := map[int][]string{}
	n := 0
	for _, arm := range patterns {
		for _, m := range arm {
			if m.Value != nil {
				size := len(m.Value.Str)
				byLen[size] = append(byLen[size], fmt.Sprintf("if (memcmp(aster_str_ptr(&%s), %s, %d) == 0) { %%[1]s = %d; }", name, strings.ReplaceAll(quoteCString(m.Value.Str), "%", "%%"), size, n))
				n++
			}
		}
	}
	found := e.freshTmp("found")
	e.line("int %s = -1;", found)
	e.line("switch (aster_str_len(&%s)) {", name)
	for _, size := range slices.Sorted(maps.Keys(byLen)) {
		e.line("case %d: %s break;", size, fmt.Sprintf(strings.Join(byLen[size], " else "), found))
	}
	e.line("}")
	return found
}

// findStruct finds which of a match's struct constant patterns, counted from 0, the struct variable name equals
// (using its Eq.eq method), and gives the variable with its number, or -1.
func (e *Emitter) findStruct(sid ast.StmtID, s ast.Stmt, name string, scrutT *types.Type, patterns [][]types.MatchedPattern) string {
	found := e.freshTmp("found")
	e.line("int %s = -1;", found)
	eqSig := e.checked.MatchEq[sid]
	ct := e.cType(scrutT, false)
	n := 0
	for _, arm := range patterns {
		for _, m := range arm {
			if m.Value == nil {
				continue
			}
			patTmp := e.freshTmp("pat")
			e.line("%s %s = %s;", ct, patTmp, e.renderConst(scrutT, m.Value))
			sig, fn, cargs := eqSig, "", []string(nil)
			if e.callsGeneric(eqSig) {
				sig = eqSig.Generic
				fn, cargs = e.genericFn(sig, eqSig.TypeArgs), e.hiddenArgs(sig.TypeParams, eqSig.TypeArgs)
			} else {
				fn = e.fnCSymbol(eqSig)
			}
			for i, arg := range []string{name, patTmp} {
				isPtr := i == 0 && opaque(scrutT) // name points at a generic value already
				if p := sigParam(sig, i); !isPtr && (opaque(p.Type) || e.paramIsPtr(p, false)) {
					arg = "&" + arg
				}
				cargs = append(cargs, arg)
			}
			call := fmt.Sprintf("%s(%s)", fn, strings.Join(append(cargs, e.callLine(eqSig, s.Expr)...), ", "))
			if n == 0 {
				e.line("if (%s) { %s = %d; }", call, found, n)
			} else {
				e.line("if (%s < 0 && %s) { %s = %d; }", found, call, found, n)
			}
			n++
		}
	}
	if n == 0 {
		e.line("(void)%s;", name)
	}
	return found
}

// emitForEach emits `for x in v`: v's slice once, then x bound to each element in turn. x is a bitwise copy
// that is never dropped, as for a match binding; for an element of generic type it points at the element.
func (e *Emitter) emitForEach(sid ast.StmtID, s ast.Stmt, acc *types.FnSig) {
	if acc == nil && e.checked.ExprTypes[s.Expr].Kind == types.KindArray {
		e.emitForEachArray(sid, s, e.checked.ExprTypes[s.Expr])
		return
	}
	var sliceT *types.Type
	var val string
	if acc == nil {
		sliceT = e.checked.ExprTypes[s.Expr]
		val = e.renderExpr(s.Expr)
	} else if e.callsGeneric(acc) {
		sliceT = acc.Return
		val = e.genericCall(acc.Generic, acc.TypeArgs, []ast.ExprID{s.Expr}, e.callLine(acc, s.Expr)...)
	} else {
		sliceT = acc.Return
		args := append([]string{e.renderCallArg(s.Expr, acc.Params[0], false)}, e.callLine(acc, s.Expr)...)
		val = fmt.Sprintf("%s(%s)", e.fnCSymbol(acc), strings.Join(args, ", "))
	}
	elem := e.checked.StmtTypes[sid]
	e.flushPreStmts()
	e.line("{")
	e.indent++
	xs, i := e.freshTmp("each"), e.freshTmp("i")
	sliceCT := e.cType(sliceT, false)
	e.line("%s %s = %s;", sliceCT, xs, val)
	func() {
		defer e.pushLoop()()
		e.line("for (size_t %s = 0; %s < %s.len; %s++) {", i, i, xs, i)
		e.indent++
		defer e.local(s.Name)()
		if opaque(elem) {
			e.line("void* %s = (char*)%s.ptr + %s * %s->size;", mangleLocal(s.Name), xs, i, e.typeInfoExpr(elem))
		} else {
			e.line("%s %s = %s.ptr[%s];", e.cType(elem, false), mangleLocal(s.Name), xs, i)
		}
		e.line("(void)%s;", mangleLocal(s.Name))
		e.writeIndent()
		e.emitBlock(s.Body)
		e.sb.WriteByte('\n')
		e.indent--
		e.line("}")
	}()
	e.emitDropOps(e.drops.TempDrops[sid])
	e.indent--
	e.line("}")
}

func (e *Emitter) emitForEachArray(sid ast.StmtID, s ast.Stmt, arrT *types.Type) {
	val := e.renderExpr(s.Expr)
	elem := e.checked.StmtTypes[sid]
	e.flushPreStmts()
	e.line("{")
	e.indent++
	if arrT.ArrayLen == 0 {
		e.line("(void)(%s);", val)
		e.emitDropOps(e.drops.TempDrops[sid])
		e.indent--
		e.line("}")
		return
	}
	xs, i := e.freshTmp("each"), e.freshTmp("i")
	if opaque(arrT) {
		e.line("const void* %s = %s;", xs, val)
	} else if e.isPlace(s.Expr) {
		e.line("const %s* %s = &(%s);", e.cType(arrT, false), xs, val)
	} else {
		e.line("%s %s = %s;", e.cType(arrT, false), xs, val)
	}
	func() {
		defer e.pushLoop()()
		e.line("for (size_t %s = 0; %s < %dULL; %s++) {", i, i, arrT.ArrayLen, i)
		e.indent++
		defer e.local(s.Name)()
		if opaque(elem) {
			e.line("void* %s = (char*)%s + %s * %s->size;", mangleLocal(s.Name), xs, i, e.typeInfoExpr(elem))
		} else if opaque(arrT) {
			e.line("%s %s;", e.cType(elem, false), mangleLocal(s.Name))
			e.line("memcpy(&%s, (const char*)%s + %s * sizeof(%s), sizeof(%s));", mangleLocal(s.Name), xs, i, mangleLocal(s.Name), mangleLocal(s.Name))
		} else if e.isPlace(s.Expr) {
			e.line("%s %s = %s->data[%s];", e.cType(elem, false), mangleLocal(s.Name), xs, i)
		} else {
			e.line("%s %s = %s.data[%s];", e.cType(elem, false), mangleLocal(s.Name), xs, i)
		}
		e.line("(void)%s;", mangleLocal(s.Name))
		e.writeIndent()
		e.emitBlock(s.Body)
		e.sb.WriteByte('\n')
		e.indent--
		e.line("}")
	}()
	e.emitDropOps(e.drops.TempDrops[sid])
	e.indent--
	e.line("}")
}

// stripOuterParens removes matching outer parentheses around s so `if (a == b)` does not emit `if ((a == b))`.
func stripOuterParens(s string) string {
	for len(s) >= 2 && s[0] == '(' && s[len(s)-1] == ')' {
		depth := 0
		inStr := byte(0)
		escaped := false
		matched := true
		for i := 0; i < len(s); i++ {
			ch := s[i]
			if inStr != 0 {
				if escaped {
					escaped = false
				} else if ch == '\\' {
					escaped = true
				} else if ch == inStr {
					inStr = 0
				}
				continue
			}
			switch ch {
			case '"', '\'':
				inStr = ch
			case '(':
				depth++
			case ')':
				depth--
				if depth == 0 && i < len(s)-1 {
					matched = false
				}
			}
			if !matched {
				break
			}
		}
		if !matched || depth != 0 {
			break
		}
		s = s[1 : len(s)-1]
	}
	return s
}
