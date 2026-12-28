package codegen

import (
	"fmt"
	"strings"

	"aster-lang/internal/ast"
	"aster-lang/internal/borrow"
	"aster-lang/internal/diag"
	"aster-lang/internal/types"
)

type Emitter struct {
	pkgName string
	fs      *diag.FileSet
	checked *types.CheckedFile
	drops   *borrow.DropPlan
	file    *ast.File
	fnState
	tmpID int
	// sourceName returns what panics call a file, if not its path.
	sourceName func(path string) string
	loops      []*loopCtx      // enclosing loops, innermost last
	lifted     strings.Builder // closure bodies lifted to static C functions (and their environment structs)
	lamID      int
	descs      *descriptors  // descriptors the function being emitted computes on entry
	tparams    []*types.Type // type parameters of the enclosing generic function (kept inside closure bodies)

	// Emitted on demand, and put in place once everything else is: descriptors of concrete types, and the wrappers that
	// call generic methods for concrete instances.
	tiDefs     strings.Builder
	tiDone     map[string]bool
	wrappers   map[string]bool
	wrapProtos strings.Builder
	wrapDefs   strings.Builder
	witDefs    strings.Builder     // witness tables of concrete types, emitted on first use
	unused     map[string]deferred // functions that nothing uses yet, by C name: each emits one (deferPrivate)
	used       []func()            // those to emit, since something uses them

	// For a package's header: the types and traits that it names, or else nil.
	named  map[*types.Type]bool
	traits []*types.TraitInfo

	// For a release build, which has a version of each generic function per type (pertype.go).
	perType      bool
	generics     map[string]*genericFn // those whose bodies are here, by C symbol
	genericOrder []*genericFn
	gen          *genericFn        // the one whose body is being emitted, closures in it included
	versions     map[string]string // names of versions, by the function and what it is given for its type parameters
	versionNames map[string]bool
	pending      []*version      // versions that are named but not emitted yet
	typesDone    int             // how much of TypeOrder is emitted
	lateTypes    strings.Builder // the types after that
	bodyProtos   strings.Builder // of the generic functions' bodies, for the header
	bodyDefs     strings.Builder // static inline bodies emitted in std/ headers
	inlineStd    bool
	inlined      map[ast.DeclID]bool
	privateSyms  []string // C symbols in pkg.c not visible in pkg.h
}

// fnState is the state of the function being emitted. A closure's body is emitted with one of its own.
type fnState struct {
	sb        *strings.Builder
	indent    int
	curFn     *types.FnSig
	ptrParams map[string]bool // params passed as pointer (inout or non-Copy let)
	preStmts  []string        // statements hoisted before the current statement
	inClosure bool            // this is a closure's body
	lamInvoke ast.ParamMode   // how the closure whose body this is is called
	lamRetOut bool            // this is a closure's body, which returns a value of a known type through out_ret
}

func newEmitter(pkgName string, fs *diag.FileSet, checked *types.CheckedFile, drops *borrow.DropPlan) *Emitter {
	return &Emitter{
		pkgName: pkgName, fs: fs, checked: checked, drops: drops, file: checked.File, fnState: fnState{sb: &strings.Builder{}},
		tiDone: map[string]bool{}, wrappers: map[string]bool{}, unused: map[string]deferred{},
		generics: map[string]*genericFn{}, versions: map[string]string{}, versionNames: map[string]bool{},
	}
}

// splice puts the on-demand definitions in place: descriptors and wrapper prototypes at mark, after the prototypes
// they use, and the wrappers' bodies at the end.
func (e *Emitter) splice(mark int) {
	e.emitUsed()
	for e.perType && (e.emitVersions() || e.emitLateTypes()) {
		e.emitUsed()
	}
	text := e.sb.String()
	e.sb.Reset()
	e.sb.WriteString(text[:mark])
	e.sb.WriteString(e.lateTypes.String())
	e.sb.WriteString(e.tiDefs.String())
	e.sb.WriteString(e.wrapProtos.String())
	e.sb.WriteByte('\n')
	e.sb.WriteString(e.witDefs.String())
	e.sb.WriteString(text[mark:])
	e.sb.WriteString(e.wrapDefs.String())
}

// aside returns the C that emit writes at the top level, whatever is being emitted now.
func (e *Emitter) aside(emit func()) string {
	saved, savedIndent := e.sb, e.indent
	e.sb, e.indent = &strings.Builder{}, 0
	emit()
	text := e.sb.String()
	e.sb, e.indent = saved, savedIndent
	return text
}

func (e *Emitter) pkgOf(p string) string {
	if p != "" {
		return p
	}
	return e.pkgName
}

func (e *Emitter) freshTmp(prefix string) string {
	id := e.tmpID
	e.tmpID++
	return fmt.Sprintf("_%s%d", prefix, id)
}

func (e *Emitter) writeIndent() {
	for i := 0; i < e.indent; i++ {
		e.sb.WriteString("    ")
	}
}

func (e *Emitter) line(format string, args ...any) {
	e.writeIndent()
	fmt.Fprintf(e.sb, format, args...)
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

// local declares name as a C local from here on: a parameter of the same name, passed as a pointer, is hidden.
// The returned function shows the parameter again.
func (e *Emitter) local(name string) func() {
	if !e.ptrParams[name] {
		return func() {}
	}
	delete(e.ptrParams, name)
	return func() { e.ptrParams[name] = true }
}

func (e *Emitter) emitLineDirective(sp diag.Span) {
	if e.fs == nil {
		return
	}
	pos := e.fs.Position(sp)
	if pos.Line <= 0 {
		return
	}
	fmt.Fprintf(e.sb, "#line %d %s\n", pos.Line, quoteCString(pos.File))
}

// markLines repeats the #line directive of a statement before every line of C that the statement became. The C compiler
// counts on from a directive, which would lead debuggers and stack traces to the lines below the statement. What comes after
// a function, up to the next directive, is in no file of Aster.
func markLines(c string) string {
	var sb strings.Builder
	again, first := "", false
	for line := range strings.Lines(c) {
		if strings.HasPrefix(line, "#line ") {
			n, file, _ := strings.Cut(strings.TrimPrefix(line, "#line "), " ")
			again, first = "", true
			if strings.HasSuffix(file, ".aster\"\n") {
				again = "#line " + n + "\n"
			}
		} else {
			if !first {
				sb.WriteString(again)
			}
			first = false
		}
		sb.WriteString(line)
		if line == "}\n" && again != "" {
			sb.WriteString("#line 1 \"<generated>\"\n")
			again = ""
		}
	}
	return sb.String()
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
			sb.WriteString(`\000`)
		case '?':
			sb.WriteString(`\?`) // "??=" and the like would be C trigraphs
		default:
			if ch < 32 || ch >= 127 {
				// Three octal digits end the escape; a hex one would swallow hex digits that follow.
				fmt.Fprintf(&sb, `\%03o`, ch)
			} else {
				sb.WriteByte(ch)
			}
		}
	}
	sb.WriteByte('"')
	return sb.String()
}

func (e *Emitter) dropCallStmt(op borrow.DropOp) string {
	if e.ptrParams[op.Name] || opaque(op.Type) {
		return e.dropPlaceStmt(op.Type, mangleLocal(op.Name))
	}
	return e.dropPlaceStmt(op.Type, "&"+mangleLocal(op.Name))
}

// dropPlaceStmt drops the value of type t that ptr points at. For the temporary of a slice literal that is
// every element.
func (e *Emitter) dropPlaceStmt(t *types.Type, ptr string) string {
	if opaque(t) {
		return fmt.Sprintf("aster_drop_any(%s, %s);", e.typeInfoExpr(t), ptr)
	}
	switch t.Kind {
	case types.KindSlice:
		i := e.freshTmp("i")
		elemPtr := fmt.Sprintf("&(%s)->ptr[%s]", ptr, i)
		if opaque(t.Elem) {
			elemPtr = fmt.Sprintf("((char*)(%s)->ptr + %s * %s->size)", ptr, i, e.typeInfoExpr(t.Elem))
		}
		return fmt.Sprintf("for (size_t %s = 0; %s < (%s)->len; %s++) { %s }", i, i, ptr, i,
			e.dropPlaceStmt(t.Elem, elemPtr))
	}
	return fmt.Sprintf("%s(%s);", e.dropFn(t), ptr)
}

// dropFn is the C function that drops a value of type t, given a pointer to it.
func (e *Emitter) dropFn(t *types.Type) string {
	if t.Kind == types.KindStr {
		return "aster_str_drop"
	}
	if t.Kind == types.KindFnOwned {
		return "aster_owned_fn_drop"
	}
	return mangleDropType(e.pkgOf(t.PkgPath), t)
}

func (e *Emitter) emitDropOps(ops []borrow.DropOp) {
	for _, op := range ops {
		e.line("%s", e.dropCallStmt(op))
	}
}

// dropProtos declares the drop helpers of those of ts that only this package's C code has.
func (e *Emitter) dropProtos(ts []*types.Type) {
	for _, t := range ts {
		if t.NeedsDrop() && (!t.Pub || t.PkgPath != e.pkgName) && !types.ContainsTypeParam(t) && !types.ContainsSelf(t) {
			e.line("static ASTER_UNUSED void %s(%s* self);", mangleDropType(e.pkgName, t), e.cType(t, false))
		}
	}
}

func (e *Emitter) emitDropHelpers(ts []*types.Type, exportPub bool) {
	for _, t := range ts {
		if !t.NeedsDrop() || types.ContainsTypeParam(t) || types.ContainsSelf(t) {
			continue
		}
		linkage := "static ASTER_UNUSED "
		if exportPub && t.Pub && t.PkgPath == e.pkgName {
			linkage = ""
		}
		e.line("%svoid %s(%s* self) {", linkage, mangleDropType(e.pkgName, t), e.cType(t, false))
		e.indent++
		e.line("(void)self;")
		if t.HasDrop && t.DropFn != nil {
			e.line("%s(self);", e.fnCSymbol(t.DropFn))
		}
		switch t.Kind {
		case types.KindStruct:
			for i := len(t.Fields) - 1; i >= 0; i-- {
				f := t.Fields[i]
				if f.Type.NeedsDrop() {
					e.line("%s", e.dropPlaceStmt(f.Type, "&self->"+mangleField(f.Name)))
				}
			}
		case types.KindArray:
			if t.ArrayLen > 0 && t.Elem.NeedsDrop() {
				idx := e.freshTmp("i")
				e.line("for (size_t %s = %d; %s > 0; %s--) {", idx, t.ArrayLen, idx, idx)
				e.indent++
				e.line("%s", e.dropPlaceStmt(t.Elem, fmt.Sprintf("&self->data[%s - 1]", idx)))
				e.indent--
				e.line("}")
			}
		case types.KindEnum:
			if t.HasPayloads() {
				e.line("switch (self->tag) {")
				e.indent++
				for i, v := range t.Variants {
					if v.Payload != nil && v.Payload.NeedsDrop() {
						e.line("case %d: %s break;", i, e.dropPlaceStmt(v.Payload, "&self->"+mangleField(v.Name)))
					}
				}
				e.line("default: break;")
				e.indent--
				e.line("}")
			}
		}
		e.indent--
		e.line("}")
		e.sb.WriteByte('\n')
	}
}

// passByValue reports whether a plain parameter of type t is passed as a value rather than as a pointer to
// the caller's. A str is passed as a value, like a number: the caller keeps the text counted for the call.
func passByValue(t *types.Type) bool {
	return t.CopyOnUse()
}

// isRuntimeHeaderInline reports whether name is a core `static inline` helper already defined in
// runtime/runtime.h, so codegen must not emit a conflicting `extern` redeclaration for it.
func isRuntimeHeaderInline(name string) bool {
	switch name {
	case "aster_alloc", "aster_realloc", "aster_free", "aster_str_from_bytes":
		return true
	}
	return false
}

func (e *Emitter) paramIsPtr(p types.ParamInfo, isExtern bool) bool {
	if isExtern {
		return false
	}
	if opaque(p.Type) {
		return false // generic params are handled directly as void* / const void*
	}
	if p.Mode == ast.ModeInout {
		return true
	}
	return p.Mode == ast.ModeLet && p.Type != nil && (p.ByRef || !passByValue(p.Type))
}

func (e *Emitter) cParamType(p types.ParamInfo, isExtern bool) string {
	if opaque(p.Type) {
		if p.Mode == ast.ModeLet {
			return "const void*"
		}
		return "void*"
	}
	base := e.cType(p.Type, isExtern)
	if isExtern {
		return base
	}
	switch p.Mode {
	case ast.ModeInout:
		return base + "*"
	case ast.ModeLet:
		if e.paramIsPtr(p, false) {
			return "const " + base + "*"
		}
		return base
	default: // ModeSink
		return base
	}
}

// cReturnType is the C return type of a function that returns t: one that returns unit returns nothing in C.
func (e *Emitter) cReturnType(t *types.Type, isExtern bool) string {
	if t == types.Unit {
		return "void"
	}
	return e.cType(t, isExtern)
}

// cFnType names the typedef for an extern "C" fn type (emitted by emitTypes), so that it can be used wherever a
// C type name can. The name is built from the C signature, so every package agrees on it.
func (e *Emitter) cFnType(t *types.Type) string {
	parts := []string{e.cReturnType(t.FnReturn, false)}
	for _, p := range t.FnParams {
		parts = append(parts, e.cParamType(p, false))
	}
	return "aster_fn_" + strings.NewReplacer("*", "p", " ", "_").Replace(strings.Join(parts, "__"))
}

func sigParam(sig *types.FnSig, i int) types.ParamInfo {
	p := sig.Params[i]
	if sig.View && p.IsSelf {
		// A named accessor never mutates self itself; `inout self` only permits callers to mutate what it gives.
		p.Mode = ast.ModeLet
	}
	p.ByRef = sig.Borrow && p.IsSelf
	return p
}

func targetSym(pkg string, t *types.Type) string {
	name := t.Name
	if types.HasLocalType(t) {
		name += types.LocalTypeKey(t)
	}
	if t.PkgPath != "" && t.PkgPath != pkg {
		return t.PkgPath + "_" + name
	}
	return name
}

func (e *Emitter) fnCSymbol(sig *types.FnSig) string {
	if sig.IsExtern && !isForeign(sig) {
		return sig.Name
	}
	if sig.Generic != nil {
		return e.instanceFn(sig)
	}
	return e.use(e.symbolOf(sig))
}

// symbolOf is the C symbol of sig, which is neither a method of an instance nor extern.
func (e *Emitter) symbolOf(sig *types.FnSig) string {
	pkg := e.pkgOf(sig.PkgPath)
	switch {
	case sig.OwnerType == nil:
		if sig.LocalID > 0 {
			return mangleLocalFn(pkg, sig.LocalID, sig.Name)
		}
		return mangleFn(pkg, sig.Name)
	case sig.OwnerType.InstArgs != nil: // compiled once, for every instance
		base := sig.OwnerType.BaseName
		if sig.OwnerType.OriginLocalID > 0 {
			base = fmt.Sprintf("LO%d_%s", sig.OwnerType.OriginLocalID, base)
		}
		return mangleMethod(pkg, base, traitSym(pkg, sig.TraitPkg, sig.TraitName), sig.Name, sig.OwnerType.OriginLocalID > 0)
	}
	return mangleMethod(pkg, targetSym(pkg, sig.OwnerType), traitSym(pkg, sig.TraitPkg, sig.TraitName), sig.Name, types.HasLocalType(sig.OwnerType))
}

func (e *Emitter) emitFnProto(sig *types.FnSig, isExtern bool) {
	if isExtern {
		e.sb.WriteString("extern ")
	}
	e.sb.WriteString(e.fnProtoString(sig, e.fnCSymbol(sig), isExtern))
}

// fnProtoString is the C prototype of sig under the given name.
func (e *Emitter) fnProtoString(sig *types.FnSig, name string, isExtern bool) string {
	ret, params, _ := e.fnParts(sig, isExtern)
	if len(params) == 0 {
		params = []string{"void"}
	}
	return fmt.Sprintf("%s %s(%s)", ret, name, strings.Join(params, ", "))
}

// fnParts gives the parts of sig's C prototype, and the names of its parameters unless it is extern.
func (e *Emitter) fnParts(sig *types.FnSig, isExtern bool) (ret string, params, names []string) {
	// Foreign C functions (`extern "C"` without `aster_` prefix) use the C ABI (e.g. `str` -> `const char*`);
	// Aster runtime/stdlib externs (`aster_*`) receive Aster-native C types (e.g. `AsterStr`, `inout` as pointer).
	cABI := isExtern && isForeign(sig)
	ret = e.cReturnType(sig.Return, cABI)
	add := func(ct, name string) {
		params, names = append(params, ct+" "+name), append(names, name)
	}
	for _, tp := range sig.TypeParams {
		for _, h := range e.hiddenParams(tp) {
			params, names = append(params, h.decl), append(names, h.name)
		}
	}
	if !isExtern && opaque(sig.Return) {
		ret = "void"
		add("void*", "out_ret")
	}
	for i := range sig.Params {
		p := sigParam(sig, i)
		if isExtern {
			params = append(params, e.cParamType(p, cABI))
		} else {
			add(e.cParamType(p, false), mangleLocal(p.Name))
		}
	}
	if sig.CallLine() {
		add("const char*", "_file")
		add("int", "_line")
	}
	return ret, params, names
}

func (e *Emitter) canInlineBodyInStdHeader(text string, liftedBefore int) bool {
	if !e.inlineStd {
		return false
	}
	if e.lifted.Len() != liftedBefore || strings.Count(text, "\n") > 60 {
		return false
	}
	// Versions, instance wrappers and C function pointer thunks are declared only in pkg.c.
	if strings.Contains(text, "aster_V_") || strings.Contains(text, "aster_IW_") || strings.Contains(text, "aster_CP_") {
		return false
	}
	pkgPrefix := "aster_" + SanitizePkgName(e.pkgName) + "_"
	if strings.Contains(text, pkgPrefix+"drop_") || strings.Contains(text, pkgPrefix+"TI_") || strings.Contains(text, pkgPrefix+"W_") {
		return false
	}
	for _, sym := range e.privateSyms {
		if strings.Contains(text, sym) {
			return false
		}
	}
	return true
}

// stripLineDirectives removes /* #line ... */ marker lines so static inline helpers in std/ headers do not embed
// toolchain paths into header hashes.
func stripLineDirectives(s string) string {
	var b strings.Builder
	for len(s) > 0 {
		nl := strings.IndexByte(s, '\n')
		var line string
		if nl < 0 {
			line, s = s, ""
		} else {
			line, s = s[:nl+1], s[nl+1:]
		}
		if strings.HasPrefix(strings.TrimSpace(line), "#line ") {
			continue
		}
		b.WriteString(line)
	}
	return b.String()
}

func (e *Emitter) emitFnDef(did ast.DeclID, d ast.Decl) {
	sig := e.checked.DeclSigs[did]
	if sig == nil || d.Body == ast.NoStmt {
		return
	}
	e.emitLineDirective(d.Span)
	e.curFn = sig
	e.tparams = sig.TypeParams
	e.ptrParams = make(map[string]bool)
	for i := range sig.Params {
		p := sigParam(sig, i)
		if e.paramIsPtr(p, false) {
			e.ptrParams[p.Name] = true
		}
	}
	_, _, names := e.fnParts(sig, false)
	body := func() {
		e.indent++
		for _, name := range names {
			e.line("(void)%s;", name)
		}
		e.withDescriptors(func() {
			// The body is a block of its own, so a local may reuse a parameter's name, as in Aster.
			e.writeIndent()
			e.emitBlock(d.Body)
			e.sb.WriteByte('\n')
			e.emitDropOps(e.drops.FnParamDrops[did])
		})
		e.indent--
	}
	if len(sig.TypeParams) > 0 {
		e.genericDef(sig, "", body)
	} else if e.inlineStd && d.Pub && !sig.CanBeCFunctionPointer() {
		liftedBefore := e.lifted.Len()
		text := e.aside(body)
		if e.canInlineBodyInStdHeader(text, liftedBefore) {
			if e.inlined == nil {
				e.inlined = map[ast.DeclID]bool{}
			}
			e.inlined[did] = true
			e.bodyDefs.WriteString("static inline ")
			saved := e.sb
			e.sb = &e.bodyDefs
			e.emitFnProto(sig, false)
			e.sb = saved
			e.bodyDefs.WriteString(" {\n")
			e.bodyDefs.WriteString(stripLineDirectives(text))
			e.bodyDefs.WriteString("}\n\n")
		} else {
			e.emitFnProto(sig, false)
			e.sb.WriteString(" {\n")
			e.sb.WriteString(text)
			e.line("}")
			e.sb.WriteByte('\n')
		}
	} else {
		e.emitFnProto(sig, false)
		e.sb.WriteString(" {\n")
		body()
		e.line("}")
		e.sb.WriteByte('\n')
	}
	e.curFn = nil
	e.tparams = nil
	e.ptrParams = nil
}
