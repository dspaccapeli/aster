package codegen

import (
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"aster-lang/internal/ast"
	"aster-lang/internal/borrow"
	"aster-lang/internal/diag"
	"aster-lang/internal/lexer"
	"aster-lang/internal/pkg"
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
	// The Ptr.read or Ptr.take being rendered is consumed on the spot, so it needs no storage of its own (renderConsumed).
	consumedNow bool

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

// EmitC11 generates a self-contained C11 translation unit for a checked single file.
func EmitC11(pkgName string, fs *diag.FileSet, checked *types.CheckedFile, drops *borrow.DropPlan) string {
	if drops == nil {
		drops = borrow.NewDropPlan()
	}
	e := newEmitter(pkgName, fs, checked, drops)
	e.emitFile()
	e.emitCCalls(nil, nil)
	return markLines(e.sb.String())
}

// EmitPackage generates a separate C11 header (pkg.h) and implementation (pkg.c) for a package, and notes in iface, the
// package's interface, which packages the header mentions. If perType, the package makes a version of the generic
// functions it calls per type, and lists its own in iface so that others can. If tracer is not "", it is the compiler's
// program, which the main function has panics start to print a stack trace.
func EmitPackage(p *pkg.Package, iface *pkg.Interface, perType bool, tracer string, fs *diag.FileSet, checked *types.CheckedFile, drops *borrow.DropPlan, isMainPkg bool) (string, string) {
	return emitPackage(p, iface, perType, tracer, fs, checked, drops, isMainPkg, false)
}

// EmitTestPackage generates a package header and implementation with a test-runner main() that
// dispatches every @test function via --list, --run <name>, or sequentially when invoked with no args.
func EmitTestPackage(p *pkg.Package, iface *pkg.Interface, perType bool, tracer string, fs *diag.FileSet, checked *types.CheckedFile, drops *borrow.DropPlan) (string, string) {
	return emitPackage(p, iface, perType, tracer, fs, checked, drops, false, true)
}

func emitPackage(p *pkg.Package, iface *pkg.Interface, perType bool, tracer string, fs *diag.FileSet, checked *types.CheckedFile, drops *borrow.DropPlan, isMainPkg, isTestPkg bool) (string, string) {
	if drops == nil {
		drops = borrow.NewDropPlan()
	}
	pkgName := p.ImportPath
	// 1. Header (pkg.h)
	h := newEmitter(pkgName, fs, checked, drops)
	h.sourceName = p.SourceName
	h.perType = perType
	h.named = make(map[*types.Type]bool)
	h.registerGenerics()
	h.emitWitnessDecls(true)

	// Exported prototypes & witness externs.
	for _, did := range h.file.Top {
		d := h.file.Decls[did]
		switch d.Kind {
		case ast.DeclExternFn:
			if d.Pub && !isRuntimeHeaderInline(d.Name) {
				h.emitFnProto(h.checked.DeclSigs[did], true)
				h.sb.WriteString(";\n")
			}
		case ast.DeclFn:
			if d.Pub {
				h.emitFnProto(h.checked.DeclSigs[did], false)
				h.sb.WriteString(";\n")
			}
		case ast.DeclImpl:
			for _, mid := range d.Methods {
				md := h.file.Decls[mid]
				if md.Pub || d.TraitName != "" {
					h.emitFnProto(h.checked.DeclSigs[mid], false)
					h.sb.WriteString(";\n")
				}
			}
		}
	}
	h.emitTemplateDrops(true, false)
	h.emitInferredGeneric(true)
	for _, t := range h.checked.TypeOrder {
		if t.Pub && t.PkgPath == pkgName && t.NeedsDrop() {
			h.line("void %s(%s* self);", MangleDrop(pkgName, t.Name), h.cType(t, false))
		}
		if t.Pub && t.PkgPath == pkgName && (t.Kind == types.KindStruct || t.Kind == types.KindEnum) {
			h.line("extern const AsterTypeInfo %s;", MangleTypeInfo(pkgName, t.Name))
		}
	}
	h.eachSynthesized(func(impl *types.TraitImpl, sig *types.FnSig) {
		if !private(impl) {
			h.emitFnProto(sig, false)
			h.sb.WriteString(";\n")
		}
	})
	h.genericDecls()
	inHeader, inSource := h.splitTypes()

	// 2. Implementation (pkg.c)
	c := newEmitter(pkgName, fs, checked, drops)
	c.sourceName = p.SourceName
	c.perType, c.typesDone = perType, len(checked.TypeOrder)
	c.registerGenerics()
	c.line("#include %q", SanitizePkgName(pkgName)+".h")
	for _, dep := range p.Imports {
		c.line("#include %q", SanitizePkgName(dep)+".h")
	}
	c.sb.WriteByte('\n')
	c.emitTypesOf(inSource, maps.Clone(h.named))
	for _, did := range c.file.Top {
		d := c.file.Decls[did]
		switch d.Kind {
		case ast.DeclExternFn:
			if !isRuntimeHeaderInline(d.Name) {
				c.emitFnProto(c.checked.DeclSigs[did], true)
				c.sb.WriteString(";\n")
			}
		case ast.DeclFn:
			if !d.Pub {
				c.emitFnProto(c.checked.DeclSigs[did], false)
				c.sb.WriteString(";\n")
			}
		case ast.DeclImpl:
			for _, mid := range d.Methods {
				md := c.file.Decls[mid]
				if !md.Pub && d.TraitName == "" {
					c.emitFnProto(c.checked.DeclSigs[mid], false)
					c.sb.WriteString(";\n")
				}
			}
		}
	}
	c.dropProtos(c.checked.TypeOrder)
	c.emitTemplateDrops(false, true)
	c.sb.WriteByte('\n')
	mark := c.sb.Len()
	c.deferPrivate()
	c.emitDropHelpers(c.checked.TypeOrder, true)
	c.emitSynthesizedImpls()
	c.emitExportedTIs()
	c.emitTemplateDrops(false, false)
	c.emitInferredGeneric(false)

	// Emit function bodies into a temporary buffer first so any fn-ptr thunks appear before them.
	bodyBuf := &strings.Builder{}
	savedSB := c.sb
	c.sb = bodyBuf
	for _, did := range c.file.Top {
		d := c.file.Decls[did]
		switch d.Kind {
		case ast.DeclFn:
			c.emitFnDef(did, d)
		case ast.DeclImpl:
			for _, mid := range d.Methods {
				c.emitFnDef(mid, c.file.Decls[mid])
			}
		}
	}
	bodyStr := c.sb.String()
	c.sb = savedSB
	if c.lifted.Len() > 0 {
		c.sb.WriteString(c.lifted.String())
		c.sb.WriteByte('\n')
	}
	c.sb.WriteString(bodyStr)
	c.splice(mark)
	if isTestPkg {
		var tests []*types.FnSig
		for _, did := range c.file.Top {
			if sig := c.checked.DeclSigs[did]; sig != nil && sig.IsTest {
				tests = append(tests, sig)
			}
		}
		c.line("uint64_t aster_hash_seed;")
		c.line("int aster_argc;")
		c.line("char** aster_argv;")
		c.line("int main(int argc, char** argv) {")
		c.indent++
		c.line("aster_argc = argc;")
		c.line("aster_argv = argv;")
		c.line("aster_hash_init();")
		c.traceWith(tracer, p.SourceRoot)
		c.line("if (argc == 2 && strcmp(argv[1], \"--list\") == 0) {")
		c.indent++
		for _, t := range tests {
			c.line("puts(%q);", t.Name)
		}
		c.line("return 0;")
		c.indent--
		c.line("}")
		c.line("if (argc == 3 && strcmp(argv[1], \"--run\") == 0) {")
		c.indent++
		for _, t := range tests {
			c.line("if (strcmp(argv[2], %q) == 0) { %s(); return 0; }", t.Name, MangleFn(pkgName, t.Name))
		}
		c.line("fprintf(stderr, \"unknown test: %%s\\n\", argv[2]);")
		c.line("return 2;")
		c.indent--
		c.line("}")
		for _, t := range tests {
			c.line("%s();", MangleFn(pkgName, t.Name))
		}
		c.line("return 0;")
		c.indent--
		c.line("}")
	} else if isMainPkg {
		if mainSig, ok := c.checked.Fns["main"]; ok && !mainSig.IsExtern {
			mangled := MangleFn(pkgName, "main")
			c.line("uint64_t aster_hash_seed;")
			c.line("int aster_argc;")
			c.line("char** aster_argv;")
			c.line("int main(int argc, char** argv) {")
			c.indent++
			c.line("aster_argc = argc;")
			c.line("aster_argv = argv;")
			c.line("aster_hash_init();")
			c.traceWith(tracer, p.SourceRoot)
			if mainSig.Return == types.Unit {
				c.line("%s();", mangled)
				c.line("return 0;")
			} else {
				c.line("return (int)%s();", mangled)
			}
			c.indent--
			c.line("}")
		}
	}
	c.emitCCalls(p.Link, p.HFiles)
	if perType {
		c.listGenerics(iface)
	}

	// The header includes those of the packages it names something of and no others, so that iface.Mentions says which
	// headers a package that includes this one reads.
	for t := range h.named {
		types.MentionType(iface, t)
	}
	for _, tr := range h.traits {
		iface.Mention(tr.PkgPath)
	}
	decls := h.sb.String()
	h.sb.Reset()
	guard := "ASTER_PKG_" + strings.ToUpper(SanitizePkgName(pkgName)) + "_H"
	h.line("#ifndef %s", guard)
	h.line("#define %s", guard)
	h.line("#include \"runtime.h\"")
	for _, path := range iface.Mentions {
		h.line("#include %q", SanitizePkgName(path)+".h")
	}
	h.sb.WriteByte('\n')
	h.emitTypesOf(inHeader, make(map[*types.Type]bool))
	h.sb.WriteString(decls)
	h.sb.WriteString(c.bodyProtos.String())
	h.line("#endif // %s", guard)
	return h.sb.String(), markLines(c.sb.String())
}

func (e *Emitter) traceWith(tracer, root string) {
	if root, err := filepath.Abs(root); err == nil && tracer != "" {
		e.line("aster_trace_with(%s, %s);", quoteCString(tracer), quoteCString(root))
	}
}

// splitTypes divides the package's types into those that its header has to define, for the pub types and for the
// declarations written so far, and the rest, which only the package itself uses. A change of the latter leaves the header
// as it is. It leaves the header's types in e.named, with everything they hold.
func (e *Emitter) splitTypes() (inHeader, inSource []*types.Type) {
	start := slices.Collect(maps.Keys(e.named))
	clear(e.named)
	var add func(t *types.Type)
	add = func(t *types.Type) {
		if t == nil || e.named[t] {
			return
		}
		e.named[t] = true
		if t.PkgPath != "" && t.PkgPath != e.pkgName {
			return // its own package's header defines it
		}
		for _, f := range t.Fields {
			add(f.Type)
		}
		for _, v := range t.Variants {
			add(v.Payload)
		}
		add(t.Elem)
		for _, p := range t.FnParams {
			add(p.Type)
		}
		add(t.FnReturn)
	}
	for _, t := range start {
		add(t)
	}
	for _, t := range e.checked.TypeOrder {
		if t.Pub && t.PkgPath == e.pkgName {
			add(t)
		}
	}
	for _, t := range e.checked.TypeOrder {
		if e.named[t] {
			inHeader = append(inHeader, t)
		} else {
			inSource = append(inSource, t)
		}
	}
	return inHeader, inSource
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

func (e *Emitter) dropCallStmt(op borrow.DropOp) string {
	if e.ptrParams[op.Name] || opaque(op.Type) {
		return e.dropPlaceStmt(op.Type, MangleLocal(op.Name))
	}
	return e.dropPlaceStmt(op.Type, "&"+MangleLocal(op.Name))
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
	return MangleDrop(e.pkgOf(t.PkgPath), t.Name)
}

func (e *Emitter) emitDropOps(ops []borrow.DropOp) {
	for _, op := range ops {
		e.line("%s", e.dropCallStmt(op))
	}
}

// passByValue reports whether a plain parameter of type t is passed as a value rather than as a pointer to
// the caller's. A str is passed as a value, like a number: the caller keeps the text counted for the call.
func passByValue(t *types.Type) bool {
	return t.IsCopy || t.Kind == types.KindStr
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

func (e *Emitter) cType(t *types.Type, isExtern bool) string {
	if t == nil {
		return "void"
	}
	if e.named != nil {
		e.named[t] = true
	}
	switch t.Kind {
	case types.KindUnit:
		return "AsterUnit" // a value like any other; as a function's return type see cReturnType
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
	case types.KindCFn:
		return e.cFnType(t)
	case types.KindFnLent:
		return "AsterClosure"
	case types.KindFnOwned:
		return "AsterOwnedClosure"
	case types.KindSlice:
		return MangleSliceType(e.cType(t.Elem, false))
	case types.KindPtr:
		if t.Elem.Kind == types.KindUnit {
			return "void*" // an opaque pointer, not one to an AsterUnit
		}
		return e.cType(t.Elem, false) + "*"
	case types.KindStruct, types.KindEnum:
		if opaque(t) && !fixed(t) {
			return "void" // generic code knows it only through its descriptor
		}
		if t.InstArgs != nil {
			// An instance of a generic struct is named by its arguments alone, so every package that
			// instantiates Vec<i32> agrees on one C type.
			argsC := make([]string, len(t.InstArgs))
			for i, a := range t.InstArgs {
				argsC[i] = e.cType(a, false)
			}
			return MangleBuiltinGeneric("Inst_"+SanitizePkgName(t.OriginPkg)+"_"+t.BaseName, argsC...)
		}
		return MangleType(e.pkgOf(t.PkgPath), t.Name)
	default:
		return "void"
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
	if t.PkgPath != "" && t.PkgPath != pkg {
		return t.PkgPath + "_" + t.Name
	}
	return t.Name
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
		return MangleFn(pkg, sig.Name)
	case sig.OwnerType.InstArgs != nil: // compiled once, for every instance
		return MangleMethod(pkg, sig.OwnerType.BaseName, traitSym(pkg, sig.TraitPkg, sig.TraitName), sig.Name)
	}
	return MangleMethod(pkg, targetSym(pkg, sig.OwnerType), traitSym(pkg, sig.TraitPkg, sig.TraitName), sig.Name)
}

func (e *Emitter) emitFile() {
	e.line("#include \"runtime.h\"")
	e.sb.WriteByte('\n')

	// 1. Emit struct, enum, and slice typedefs in dependency order.
	e.emitTypes()

	// 1b. Emit trait witness struct typedefs.
	e.emitWitnessDecls(false)

	// 2. Emit extern declarations and forward prototypes (functions + methods + synthesized + drop helpers).
	for _, did := range e.file.Top {
		d := e.file.Decls[did]
		switch d.Kind {
		case ast.DeclFn, ast.DeclExternFn:
			sig := e.checked.DeclSigs[did]
			if d.Kind == ast.DeclExternFn && isRuntimeHeaderInline(d.Name) {
				continue // already defined as static inline in runtime.h
			}
			e.emitFnProto(sig, d.Kind == ast.DeclExternFn)
			e.sb.WriteString(";\n")
		case ast.DeclImpl:
			for _, mid := range d.Methods {
				sig := e.checked.DeclSigs[mid]
				e.emitFnProto(sig, false)
				e.sb.WriteString(";\n")
			}
		}
	}
	e.eachSynthesized(func(impl *types.TraitImpl, sig *types.FnSig) {
		if !private(impl) {
			e.emitFnProto(sig, false)
			e.sb.WriteString(";\n")
		}
	})
	for _, t := range e.checked.TypeOrder {
		if t.NeedsDrop() && !types.ContainsTypeParam(t) {
			e.line("static void %s(%s* self);", MangleDrop(e.pkgName, t.Name), e.cType(t, false))
		}
	}
	e.emitTemplateDrops(true, false)
	e.emitTemplateDrops(false, true)
	e.emitInferredGeneric(true)
	e.sb.WriteByte('\n')
	mark := e.sb.Len()

	// 3. Emit drop helper definitions and synthesized impls.
	e.deferPrivate()
	e.emitDropHelpers(e.checked.TypeOrder, false)
	e.emitSynthesizedImpls()
	e.emitTemplateDrops(false, false)
	e.emitInferredGeneric(false)

	// 4. Emit function and method definitions. Lifted closure bodies must precede the functions that
	// create them, so the definitions go to a buffer first.
	savedSB := e.sb
	bodyBuf := &strings.Builder{}
	e.sb = bodyBuf
	for _, did := range e.file.Top {
		d := e.file.Decls[did]
		switch d.Kind {
		case ast.DeclFn:
			e.emitFnDef(did, d)
		case ast.DeclImpl:
			for _, mid := range d.Methods {
				e.emitFnDef(mid, e.file.Decls[mid])
			}
		}
	}
	e.sb = savedSB
	e.sb.WriteString(e.lifted.String())
	e.sb.WriteString(bodyBuf.String())
	e.splice(mark)

	// 5. Emit C entry point if `main` exists.
	if mainSig, ok := e.checked.Fns["main"]; ok && !mainSig.IsExtern {
		mangled := MangleFn(e.pkgName, "main")
		e.line("uint64_t aster_hash_seed;")
		e.line("int aster_argc;")
		e.line("char** aster_argv;")
		e.line("int main(int argc, char** argv) {")
		e.indent++
		e.line("aster_argc = argc;")
		e.line("aster_argv = argv;")
		e.line("aster_hash_init();")
		if mainSig.Return == types.Unit {
			e.line("%s();", mangled)
			e.line("return 0;")
		} else {
			e.line("return (int)%s();", mangled)
		}
		e.indent--
		e.line("}")
	}
}

// dropProtos declares the drop helpers of those of ts that only this package's C code has.
func (e *Emitter) dropProtos(ts []*types.Type) {
	for _, t := range ts {
		if t.NeedsDrop() && !(t.Pub && t.PkgPath == e.pkgName) && !types.ContainsTypeParam(t) {
			e.line("static void %s(%s* self);", MangleDrop(e.pkgName, t.Name), e.cType(t, false))
		}
	}
}

func (e *Emitter) emitDropHelpers(ts []*types.Type, exportPub bool) {
	for _, t := range ts {
		if !t.NeedsDrop() || types.ContainsTypeParam(t) {
			continue
		}
		linkage := "static "
		if exportPub && t.Pub && t.PkgPath == e.pkgName {
			linkage = ""
		}
		e.line("%svoid %s(%s* self) {", linkage, MangleDrop(e.pkgName, t.Name), e.cType(t, false))
		e.indent++
		if t.HasDrop && t.DropFn != nil {
			e.line("%s(self);", e.fnCSymbol(t.DropFn))
		}
		switch t.Kind {
		case types.KindStruct:
			for i := len(t.Fields) - 1; i >= 0; i-- {
				f := t.Fields[i]
				if f.Type.NeedsDrop() {
					e.line("%s", e.dropPlaceStmt(f.Type, "&self->"+MangleField(f.Name)))
				}
			}
		case types.KindEnum:
			if t.HasPayloads() {
				e.line("switch (self->tag) {")
				e.indent++
				for i, v := range t.Variants {
					if v.Payload != nil && v.Payload.NeedsDrop() {
						e.line("case %d: %s break;", i, e.dropPlaceStmt(v.Payload, "&self->"+MangleField(v.Name)))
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
	body := func() {
		e.indent++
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

func (e *Emitter) emitTypes() {
	e.emitTypesOf(e.checked.TypeOrder, make(map[*types.Type]bool))
}

// emitTypesOf emits the C types of ts and of what they hold, except those in visited.
func (e *Emitter) emitTypesOf(ts []*types.Type, visited map[*types.Type]bool) {
	var emitOne func(t *types.Type)
	emitOne = func(t *types.Type) {
		if t != nil && t.Kind == types.KindPtr {
			// Structs and enums are already forward-declared, which is all a pointer to one needs. Defining
			// the element here could come too early: it may contain the type being defined.
			if k := t.Elem.Kind; k == types.KindSlice || k == types.KindCFn || k == types.KindPtr {
				emitOne(t.Elem)
			}
			return
		}
		if t != nil && t.Kind == types.KindCFn && !visited[t] {
			visited[t] = true
			// Slices and nested fn types need their typedefs first; structs and enums are already
			// forward-declared, which is all a function pointer type needs.
			var params []string
			for _, p := range t.FnParams {
				if p.Type.Kind == types.KindSlice || p.Type.Kind == types.KindCFn || p.Type.Kind == types.KindPtr {
					emitOne(p.Type)
				}
				params = append(params, e.cParamType(p, false))
			}
			if t.FnReturn.Kind == types.KindSlice || t.FnReturn.Kind == types.KindCFn || t.FnReturn.Kind == types.KindPtr {
				emitOne(t.FnReturn)
			}
			if len(params) == 0 {
				params = []string{"void"}
			}
			name := e.cFnType(t)
			e.line("#ifndef %s_DEFINED", name)
			e.line("#define %s_DEFINED", name)
			e.line("typedef %s (*%s)(%s);", e.cReturnType(t.FnReturn, false), name, strings.Join(params, ", "))
			e.line("#endif")
			e.sb.WriteByte('\n')
			return
		}
		if t == nil || visited[t] || types.ContainsTypeParam(t) && !fixed(t) {
			return
		}
		if t.Kind != types.KindStruct && t.Kind != types.KindEnum && t.Kind != types.KindSlice {
			return
		}
		if (t.Kind == types.KindStruct || t.Kind == types.KindEnum) && t.PkgPath != "" && t.PkgPath != e.pkgName {
			return
		}
		visited[t] = true
		switch t.Kind {
		case types.KindSlice:
			emitOne(t.Elem)
			// Slice typedefs are package-independent and guarded, so each package header can emit them.
			name := e.cType(t, false)
			e.line("#ifndef %s_DEFINED", name)
			e.line("#define %s_DEFINED", name)
			e.line("typedef struct { %s* ptr; size_t len; } %s;", e.cType(t.Elem, false), name)
			e.line("#endif")
		case types.KindStruct:
			for _, f := range t.Fields {
				emitOne(f.Type)
			}
			if t.InstArgs != nil {
				e.line("#ifndef %s_DEFINED", e.cType(t, false))
				e.line("#define %s_DEFINED", e.cType(t, false))
			}
			e.line("struct %s {", e.cType(t, false))
			e.indent++
			if len(t.Fields) == 0 {
				e.line("uint8_t _empty;")
			}
			for _, f := range t.Fields {
				e.line("%s %s;", e.cType(f.Type, false), MangleField(f.Name))
			}
			e.indent--
			e.line("};")
			if t.InstArgs != nil {
				e.line("#endif")
			}
		case types.KindEnum:
			for _, v := range t.Variants {
				if v.Payload != nil {
					emitOne(v.Payload)
				}
			}
			guarded := t.InstArgs != nil
			if guarded {
				e.line("#ifndef %s_DEFINED", e.cType(t, false))
				e.line("#define %s_DEFINED", e.cType(t, false))
			}
			e.line("struct %s {", e.cType(t, false))
			e.indent++
			e.line("uint32_t tag;")
			if t.HasPayloads() {
				e.line("union {")
				e.indent++
				for _, v := range t.Variants {
					if v.Payload != nil {
						e.line("%s %s;", e.cType(v.Payload, false), MangleField(v.Name))
					}
				}
				e.indent--
				e.line("};")
			}
			e.indent--
			e.line("};")
			if guarded {
				e.line("#endif")
			}
		}
		e.sb.WriteByte('\n')
	}

	// Forward-declare every struct and enum first, so a type can hold a Ptr to itself or to a type
	// declared after it.
	for _, t := range ts {
		if (t.Kind == types.KindStruct || t.Kind == types.KindEnum) && (!types.ContainsTypeParam(t) || fixed(t)) &&
			(t.PkgPath == "" || t.PkgPath == e.pkgName) {
			e.line("typedef struct %s %s;", e.cType(t, false), e.cType(t, false))
		}
	}
	for _, t := range ts {
		emitOne(t)
	}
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
			add(e.cParamType(p, false), MangleLocal(p.Name))
		}
	}
	if sig.CallLine() {
		add("const char*", "_file")
		add("int", "_line")
	}
	return ret, params, names
}

func (e *Emitter) emitBlock(sid ast.StmtID) {
	s := e.file.Stmts[sid]
	e.sb.WriteString("{\n")
	e.indent++
	saved := maps.Clone(e.ptrParams) // a local declared in the block hides a parameter only until its end
	for _, child := range s.Stmts {
		e.emitStmt(child)
	}
	e.emitDropOps(e.drops.BlockExits[sid])
	e.ptrParams = saved
	e.indent--
	e.writeIndent()
	e.sb.WriteByte('}')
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

// beforeShadow evaluates rhs into a temporary first when it mentions the variable that its let is about to declare: in C
// the new variable is in scope in its own initializer, so `let x = x + 1` would read the new, uninitialized x.
func (e *Emitter) beforeShadow(name, ct, rhs string) string {
	if !mentionsIdent(rhs, MangleLocal(name)) {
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
			e.line("%s", e.opaqueStorage(t, MangleLocal(s.Name)))
			e.line("memcpy(%s, %s, %s->size);", MangleLocal(s.Name), rhs, e.typeInfoExpr(t))
		} else {
			rhs = e.beforeShadow(s.Name, e.cType(t, false), rhs)
			e.line("%s %s = %s;", e.cType(t, false), MangleLocal(s.Name), rhs)
		}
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
		fmt.Fprintf(e.sb, "while (%s) ", cond)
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
		startStr, endStr := ends[0], ends[1]
		e.flushPreStmts()
		// The bounds are evaluated before the loop variable exists: in C it is already in scope in the rest of its own
		// declaration, so `for i in 0..i` would read the new i.
		startStr, endStr = e.freshTmp("from"), e.freshTmp("to")
		e.line("%s %s = %s, %s = %s;", ct, startStr, ends[0], endStr, ends[1])
		e.emitDropOps(e.drops.TempDrops[sid])
		vName := MangleLocal(s.Name)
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
		e.line("%s;", exprStr)
		e.emitDropOps(e.drops.TempDrops[sid])
	}
}

// narrow casts an arithmetic result back to a type smaller than int. C computes those in int, so without
// the cast `a + b` would not wrap until it was stored.
func (e *Emitter) narrow(t *types.Type, expr string) string {
	switch t {
	case types.I8, types.I16, types.U8, types.U16:
		return fmt.Sprintf("((%s)%s)", e.cType(t, false), expr)
	}
	return expr
}

// panicLoc renders the file and line arguments of a runtime check for expression eid. The file is given by its name (see
// pkg.Package.SourceName), while #line directives have its path, for debuggers and the C compiler's errors. The line is given
// outright because a statement can become several C lines, which would make __LINE__ drift. An accessor that
// gives a place is the body of `v[i]` or `v.name()`, so it blames the place that says so, which its callers pass along.
func (e *Emitter) panicLoc(eid ast.ExprID) string {
	if e.curFn != nil && e.curFn.Borrow {
		return "_file, _line"
	}
	return e.lineOf(eid)
}

// callLine is what a call at eid of sig passes after its arguments: the line it is at, if sig's panics name it.
func (e *Emitter) callLine(sig *types.FnSig, eid ast.ExprID) []string {
	if sig == nil || !sig.CallLine() {
		return nil
	}
	return []string{e.panicLoc(eid)}
}

// noCallLine is what a call that is not at a line of Aster passes instead, such as that of a function used as a value.
func noCallLine(sig *types.FnSig) []string {
	if !sig.CallLine() {
		return nil
	}
	return []string{"NULL, 0"}
}

// lineOf renders the file and line that expression eid is at, as panicLoc says.
func (e *Emitter) lineOf(eid ast.ExprID) string {
	if e.fs != nil {
		if pos := e.fs.Position(e.file.Exprs[eid].Span); pos.Line > 0 {
			name := pos.File
			if e.sourceName != nil {
				name = e.sourceName(name)
			}
			return fmt.Sprintf("%s, %d", quoteCString(name), pos.Line)
		}
	}
	return "__FILE__, __LINE__"
}

// renderDivision renders a / b or a % b through a checked helper, unless the divisor is a literal (the
// type checker has rejected a literal zero).
func (e *Emitter) renderDivision(op lexer.Kind, t *types.Type, a, b string, divisor ast.ExprID) string {
	if e.file.Exprs[divisor].Kind == ast.ExprIntLit { // cannot be -1
		return fmt.Sprintf("(%s %s %s)", a, op.String(), b)
	}
	name := "div"
	if op == lexer.Percent {
		name = "rem"
	}
	return fmt.Sprintf("aster_%s_%s(%s, %s, %s)", name, t.Name, a, b, e.panicLoc(divisor))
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
	fmt.Fprintf(e.sb, "if (%s) ", cond)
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
		e.line("%s* %s = &(%s);", e.cType(scrutT, false), tmp, scrutVal)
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
	if generic {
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
	texts := 0 // the text patterns so far, which findText numbers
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
			case scrutT == types.Str:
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
				e.line("uint8_t* %s = %s + %s;", MangleLocal(binding), tmp, payloadOffset(e.typeInfoExpr(scrutT)))
			} else if generic {
				e.line("%s", e.copyOutOf(v.Payload, MangleLocal(binding), fmt.Sprintf("%s + %s", tmp, payloadOffset(e.typeInfoExpr(scrutT)))))
			} else if member == "->" && !v.Payload.IsCopy {
				e.line("%s* %s = &%s->%s;", e.cType(v.Payload, false), MangleLocal(binding), tmp, MangleField(v.Name))
			} else {
				e.line("%s %s = %s%s%s;", e.cType(v.Payload, false), MangleLocal(binding), tmp, member, MangleField(v.Name))
			}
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
				e.line("void* %s = %s;", MangleLocal(borrow.MatchValueName(sid)), tmp)
			} else {
				e.line("%s %s = %s;", e.cType(scrutT, false), MangleLocal(borrow.MatchValueName(sid)), tmp)
			}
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

// renderGenericValueArg renders an argument for a parameter of type T: a pointer to the value. That of a @copy value
// points at a copy, as other functions get one, since the call or a later argument may change where it came from.
func (e *Emitter) renderGenericValueArg(arg ast.ExprID, p types.ParamInfo) string {
	aStr := e.renderExpr(arg)
	at := e.checked.ExprTypes[arg]
	if opaque(at) {
		return aStr // a T value is already a pointer to its storage
	}
	if p.Mode == ast.ModeInout || (p.Mode == ast.ModeLet && !at.IsCopy && e.isPlace(arg)) {
		return fmt.Sprintf("&(%s)", aStr)
	}
	garg := e.freshTmp("garg")
	e.preStmts = append(e.preStmts, fmt.Sprintf("%s %s = %s;", e.cType(at, false), garg, aStr))
	return "&" + garg
}

// renderGenericSliceArg passes a slice to a generic Slice parameter p. Every slice is a {pointer, length} pair, so a
// slice of another element type is passed as one with the parameter's (erased) element type.
func (e *Emitter) renderGenericSliceArg(arg ast.ExprID, p types.ParamInfo) string {
	at := e.checked.ExprTypes[arg]
	want := e.cType(p.Type, false)
	if e.cType(at, false) == want {
		return e.renderCallArg(arg, p, false)
	}
	aStr := e.renderExpr(arg)
	if p.Mode == ast.ModeInout {
		if !e.isPlace(arg) {
			// A view such as `inout v.as_slice()`: its elements are the caller's, the slice itself a temporary.
			tmp := e.freshTmp("gsl")
			e.preStmts = append(e.preStmts, fmt.Sprintf("%s %s = %s;", e.cType(at, false), tmp, aStr))
			aStr = tmp
		}
		return fmt.Sprintf("((%s*)&(%s))", want, aStr)
	}
	tmp := e.freshTmp("gsl")
	e.preStmts = append(e.preStmts, fmt.Sprintf("%s %s = %s;", e.cType(at, false), tmp, aStr))
	return fmt.Sprintf("((%s){ .ptr = %s.ptr, .len = %s.len })", want, tmp, tmp)
}

func (e *Emitter) renderCallArg(arg ast.ExprID, param types.ParamInfo, isExtern bool) string {
	aStr := e.renderExpr(arg)
	if isExtern && param.Type == types.Str {
		return fmt.Sprintf("aster_str_ptr(%s)", e.addressOf(arg, param.Type, aStr))
	}
	if e.paramIsPtr(param, isExtern) {
		return e.addressOf(arg, param.Type, aStr)
	}
	return aStr
}

// addressOf points to the value of eid, of type t, which is rendered as c. One that is not in a place is put in a
// variable of its own, before the statement.
func (e *Emitter) addressOf(eid ast.ExprID, t *types.Type, c string) string {
	if e.isPlace(eid) {
		return fmt.Sprintf("&(%s)", c)
	}
	tmp := e.freshTmp("arg")
	e.preStmts = append(e.preStmts, fmt.Sprintf("%s %s = %s;", e.cType(t, false), tmp, c))
	return "&" + tmp
}

// renderEffect renders eid where its value is not used, so that a void call can stay the C call it is.
func (e *Emitter) renderEffect(eid ast.ExprID) string {
	if e.isVoidCall(eid) {
		return e.renderValue(eid)
	}
	return e.renderExpr(eid)
}

// isVoidCall reports whether eid is a call that returns nothing, which has no value in C.
func (e *Emitter) isVoidCall(eid ast.ExprID) bool {
	return e.file.Exprs[eid].Kind == ast.ExprCall && e.checked.ExprTypes[eid] == types.Unit && e.checked.PlaceCall(eid) == nil
}

func (e *Emitter) renderExpr(eid ast.ExprID) string {
	val := e.renderValue(eid)
	if e.isVoidCall(eid) {
		return fmt.Sprintf("((void)(%s), (AsterUnit)0)", val)
	}
	if e.drops.Copies[eid] {
		val = fmt.Sprintf("aster_str_retain(%s)", val)
	}
	lent := e.checked.Lent[eid]
	if name, ok := e.drops.Temps[eid]; ok {
		// The value needs an owner until its statement is done: keep it in a hidden variable.
		ct := e.valCType(e.checked.ExprTypes[eid])
		if info := e.checked.Lambdas[eid]; info != nil && info.Type.Kind == types.KindFnLent {
			ct, lent = "AsterOwnedClosure", true // a lent closure that owns some of its captures (see renderLambda)
		}
		e.preStmts = append(e.preStmts, fmt.Sprintf("%s %s = %s;", ct, MangleLocal(name), val))
		val = MangleLocal(name)
	}
	if lent {
		// Lent for the call: evaluate once before reading both .fn and .env.
		if e.file.Exprs[eid].Kind != ast.ExprIdent && e.drops.Temps[eid] == "" {
			tmp := e.freshTmp("ow")
			e.preStmts = append(e.preStmts, fmt.Sprintf("AsterOwnedClosure %s = %s;", tmp, val))
			val = tmp
		}
		val = fmt.Sprintf("((AsterClosure){ (%s).fn, (%s).env })", val, val)
	}
	return val
}

func (e *Emitter) renderValue(eid ast.ExprID) string {
	ex := e.file.Exprs[eid]
	if v := e.checked.ConstExprs[eid]; v != nil {
		return e.renderConst(e.checked.ExprTypes[eid], v)
	}

	// Enum unit or payload variant constructor.
	if vref, ok := e.checked.VariantExprs[eid]; ok && opaque(e.checked.ExprTypes[eid]) {
		return e.renderOpaqueVariantAt(eid, ex, vref, "")
	}
	if vref, ok := e.checked.VariantExprs[eid]; ok {
		v := vref.Enum.Variants[vref.VariantIdx]
		ct := e.cType(vref.Enum, false)
		if ex.Kind == ast.ExprField || v.Payload == nil {
			return fmt.Sprintf("((%s){ .tag = %d })", ct, vref.VariantIdx)
		}
		payloadStr := e.renderExpr(ex.Args[0])
		return fmt.Sprintf("((%s){ .tag = %d, .%s = %s })", ct, vref.VariantIdx, MangleField(v.Name), payloadStr)
	}

	switch ex.Kind {
	case ast.ExprIntLit, ast.ExprFloatLit:
		return e.renderNumber(eid, false)

	case ast.ExprBoolLit:
		if ex.BoolVal {
			return "true"
		}
		return "false"

	case ast.ExprStrLit:
		return fmt.Sprintf("aster_str_lit(%s, %d)", quoteCString(ex.Text), len(ex.Text))

	case ast.ExprIdent:
		if cp := e.checked.CaptureIdents[eid]; cp != nil {
			return e.capturedPlace(cp)
		}
		if fnSig, ok := e.checked.NamedCallables[eid]; ok {
			return e.renderNamedFn(fnSig, e.checked.ExprTypes[eid])
		}
		if fnSig, ok := e.checked.CFnPointers[eid]; ok {
			return e.cFnPointer(fnSig)
		}
		if e.ptrParams[ex.Text] {
			return fmt.Sprintf("(*%s)", MangleLocal(ex.Text))
		}
		return MangleLocal(ex.Text)

	case ast.ExprStructLit:
		st := e.checked.ExprTypes[eid]
		if opaque(st) {
			return e.renderOpaqueStructLit(eid, ex)
		}
		var parts []string
		ids := make([]ast.ExprID, len(ex.Fields))
		for i, fi := range ex.Fields {
			ids[i] = fi.Expr
		}
		vals := e.renderOrdered(ids, func(i int) (string, string) {
			return e.renderExpr(ids[i]), e.valCType(e.checked.ExprTypes[ids[i]])
		})
		for i, fi := range ex.Fields {
			if ft := e.checked.ExprTypes[fi.Expr]; opaque(ft) {
				vals[i] = fmt.Sprintf("*(%s*)%s", e.cType(ft, false), vals[i]) // a fixed struct, as in Map<K, V>
			}
			parts = append(parts, fmt.Sprintf(".%s = %s", MangleField(fi.Name), vals[i]))
		}
		for _, d := range e.checked.Defaulted[eid] {
			parts = append(parts, fmt.Sprintf(".%s = %s", MangleField(d.Name), e.renderConst(d.Type, d.Value)))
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
		if opaque(slT.Elem) {
			ti := e.typeInfoExpr(slT.Elem)
			elems := e.renderOrdered(ex.Args, func(i int) (string, string) { return e.renderExpr(ex.Args[i]), "void*" })
			buf := e.freshTmp("sbuf")
			e.preStmts = append(e.preStmts, fmt.Sprintf("_Alignas(max_align_t) uint8_t %s[%d * %s->size];", buf, len(elems), ti))
			for i, el := range elems {
				e.preStmts = append(e.preStmts, fmt.Sprintf("memcpy(%s + %d * %s->size, %s, %s->size);", buf, i, ti, el, ti))
			}
			return fmt.Sprintf("((%s){ .ptr = %s, .len = %d })", ct, buf, len(elems))
		}
		elemCT := e.cType(slT.Elem, false)
		elems := e.renderOrdered(ex.Args, func(i int) (string, string) { return e.renderExpr(ex.Args[i]), elemCT })
		return fmt.Sprintf("((%s){ .ptr = (%s[]){ %s }, .len = %d })", ct, elemCT, strings.Join(elems, ", "), len(elems))

	case ast.ExprField:
		if fnSig, ok := e.checked.NamedCallables[eid]; ok {
			return e.renderNamedFn(fnSig, e.checked.ExprTypes[eid]) // pkg.name used as a value
		}
		if fnSig, ok := e.checked.CFnPointers[eid]; ok {
			return e.cFnPointer(fnSig)
		}
		if bt := e.checked.ExprTypes[ex.LHS]; opaque(bt) {
			return e.fieldPlace(bt, e.renderExpr(ex.LHS), ex.Text)
		}
		return fmt.Sprintf("(%s).%s", e.renderExpr(ex.LHS), MangleField(ex.Text))

	case ast.ExprIndex:
		if sig := e.checked.BorrowIndex[eid]; sig != nil {
			return e.renderPlace(eid, sig, []ast.ExprID{ex.LHS, ex.RHS})
		}
		recvT := e.checked.ExprTypes[ex.LHS]
		if recvT == types.Str && e.file.Exprs[ex.RHS].Kind == ast.ExprRange {
			rng := e.file.Exprs[ex.RHS]
			ids := []ast.ExprID{ex.LHS, rng.LHS, rng.RHS}
			args := e.renderOrdered(ids, func(i int) (string, string) {
				if i == 0 {
					return e.renderExpr(ex.LHS), "AsterStr"
				}
				return e.renderExpr(ids[i]), e.cType(e.checked.ExprTypes[ids[i]], false)
			})
			return fmt.Sprintf("aster_str_slice(%s, (size_t)(%s), (size_t)(%s), %s)", args[0], args[1], args[2], e.panicLoc(eid))
		}
		if recvT.Kind == types.KindSlice && e.file.Exprs[ex.RHS].Kind == ast.ExprRange {
			rng := e.file.Exprs[ex.RHS]
			ids := []ast.ExprID{ex.LHS, rng.LHS, rng.RHS}
			sliceCT := e.cType(recvT, false)
			args := e.renderOrdered(ids, func(i int) (string, string) {
				if i == 0 {
					return e.renderExpr(ex.LHS), sliceCT
				}
				return e.renderExpr(ids[i]), e.cType(e.checked.ExprTypes[ids[i]], false)
			})
			slTmp := e.freshTmp("sl")
			loTmp := e.freshTmp("lo")
			hiTmp := e.freshTmp("hi")
			lenTmp := e.freshTmp("len")
			e.preStmts = append(e.preStmts,
				fmt.Sprintf("%s %s = %s;", sliceCT, slTmp, args[0]),
				fmt.Sprintf("size_t %s = (size_t)(%s);", loTmp, args[1]),
				fmt.Sprintf("size_t %s = (size_t)(%s);", hiTmp, args[2]),
				fmt.Sprintf("size_t %s = aster_slice_range_check(%s, %s, %s.len, %s);", lenTmp, loTmp, hiTmp, slTmp, e.panicLoc(eid)),
			)
			ptrExpr := fmt.Sprintf("(%s == 0 ? %s.ptr : %s.ptr + %s)", loTmp, slTmp, slTmp, loTmp)
			if opaque(recvT.Elem) {
				ptrExpr = fmt.Sprintf("(%s == 0 ? %s.ptr : (void*)((char*)%s.ptr + %s * %s->size))", loTmp, slTmp, slTmp, loTmp, e.typeInfoExpr(recvT.Elem))
			}
			return fmt.Sprintf("((%s){ .ptr = %s, .len = %s })", sliceCT, ptrExpr, lenTmp)
		}
		recvStr := e.renderExpr(ex.LHS)
		if recvT == types.Str {
			// The text can be in the str itself, so this reads it where it is.
			ptr := e.addressOf(ex.LHS, recvT, recvStr)
			if e.file.Exprs[ex.LHS].Kind != ast.ExprIdent {
				tmp := e.freshTmp("recv")
				e.preStmts = append(e.preStmts, fmt.Sprintf("const AsterStr* %s = %s;", tmp, ptr))
				ptr = tmp
			}
			return fmt.Sprintf("aster_str_at(%s, (size_t)(%s), %s)", ptr, e.renderExpr(ex.RHS), e.panicLoc(eid))
		}
		if e.file.Exprs[ex.LHS].Kind != ast.ExprIdent {
			// recvStr is used twice below, so evaluate anything but a variable once, here.
			tmp := e.freshTmp("recv")
			e.preStmts = append(e.preStmts, fmt.Sprintf("%s %s = %s;", e.cType(recvT, false), tmp, recvStr))
			recvStr = tmp
		}
		checked := fmt.Sprintf("aster_bounds_check((size_t)(%s), (%s).len, %s)", e.renderExpr(ex.RHS), recvStr, e.panicLoc(eid))
		if recvT.Kind == types.KindSlice && opaque(recvT.Elem) {
			// Element of a generic slice: a pointer to the element, like every other T value.
			return fmt.Sprintf("((void*)((char*)(%s).ptr + %s * %s->size))",
				recvStr, checked, e.typeInfoExpr(recvT.Elem))
		}
		return fmt.Sprintf("((%s).ptr[%s])", recvStr, checked)

	case ast.ExprTry:
		opT := e.checked.ExprTypes[ex.LHS]
		if opaque(opT) || opaque(e.curFn.Return) {
			return e.renderOpaqueTry(eid, ex)
		}
		inner := e.renderExpr(ex.LHS)
		tmp := e.freshTmp("try")
		e.preStmts = append(e.preStmts, fmt.Sprintf("%s %s = %s;", e.cType(opT, false), tmp, inner))
		retCT := e.cType(e.curFn.Return, false)
		var dropBuf strings.Builder
		for _, op := range e.drops.TryDrops[eid] {
			dropBuf.WriteString(e.dropCallStmt(op))
			dropBuf.WriteByte(' ')
		}
		if opT.IsOption {
			if e.lamRetOut {
				e.preStmts = append(e.preStmts, fmt.Sprintf("if (%s.tag == 1) { %s%s _r = { .tag = 1 }; memcpy(out_ret, &_r, sizeof(_r)); return; }", tmp, dropBuf.String(), retCT))
			} else {
				e.preStmts = append(e.preStmts, fmt.Sprintf("if (%s.tag == 1) { %sreturn (%s){ .tag = 1 }; }", tmp, dropBuf.String(), retCT))
			}
			return fmt.Sprintf("%s.%s", tmp, MangleField("Some"))
		}
		if e.lamRetOut {
			e.preStmts = append(e.preStmts, fmt.Sprintf("if (%s.tag == 1) { %s%s _r = { .tag = 1, .%s = %s.%s }; memcpy(out_ret, &_r, sizeof(_r)); return; }", tmp, dropBuf.String(), retCT, MangleField("Err"), tmp, MangleField("Err")))
		} else {
			e.preStmts = append(e.preStmts, fmt.Sprintf("if (%s.tag == 1) { %sreturn (%s){ .tag = 1, .%s = %s.%s }; }", tmp, dropBuf.String(), retCT, MangleField("Err"), tmp, MangleField("Err")))
		}
		return fmt.Sprintf("%s.%s", tmp, MangleField("Ok"))

	case ast.ExprCast:
		dstT := e.checked.ExprTypes[eid]
		if srcT := e.checked.ExprTypes[ex.LHS]; srcT.Kind == types.KindEnum {
			if opaque(srcT) {
				return fmt.Sprintf("((%s)*(const uint32_t*)(%s))", e.cType(dstT, false), e.renderExpr(ex.LHS))
			}
			return fmt.Sprintf("((%s)(%s).tag)", e.cType(dstT, false), e.renderExpr(ex.LHS))
		}
		if dstT.IsInt() && e.checked.ExprTypes[ex.LHS].IsFloat() {
			return fmt.Sprintf("aster_f2i_%s(%s)", dstT.Name, e.renderExpr(ex.LHS))
		}
		return fmt.Sprintf("((%s)(%s))", e.cType(dstT, false), e.renderExpr(ex.LHS))

	case ast.ExprUnary:
		op := ex.Op.String()
		switch {
		case ex.Op == lexer.Minus && e.file.Exprs[ex.LHS].Kind == ast.ExprIntLit:
			return e.renderNumber(ex.LHS, true)
		case ex.Op == lexer.Caret:
			op = "~"
		case ex.Op == lexer.Minus && e.checked.ExprTypes[eid].IsInt():
			return e.renderArith(lexer.Minus, e.checked.ExprTypes[eid], "0", e.renderExpr(ex.LHS), ex.LHS)
		}
		return e.narrow(e.checked.ExprTypes[eid], fmt.Sprintf("(%s%s)", op, e.renderExpr(ex.LHS)))

	case ast.ExprBinary:
		if tmRef, ok := e.checked.TraitMethodCalls[eid]; ok {
			wName := witnessName(tmRef.TypeParam, tmRef.Trait)
			ids := []ast.ExprID{ex.LHS, ex.RHS}
			args := append([]string{wName}, e.renderOrdered(ids, func(i int) (string, string) {
				return e.renderExpr(ids[i]), "void*"
			})...)
			call := fmt.Sprintf("%s->m_%s(%s)", wName, tmRef.Method.Name, strings.Join(args, ", "))
			return comparison(ex.Op, call)
		}
		if mSig, ok := e.checked.MethodCalls[eid]; ok {
			ids := []ast.ExprID{ex.LHS, ex.RHS}
			var call string
			if e.callsGeneric(mSig) {
				call = e.genericCall(mSig.Generic, mSig.TypeArgs, ids)
			} else {
				args := e.renderOrdered(ids, func(i int) (string, string) {
					p := sigParam(mSig, i)
					return e.renderCallArg(ids[i], p, false), e.cParamType(p, false)
				})
				call = fmt.Sprintf("%s(%s)", e.fnCSymbol(mSig), strings.Join(args, ", "))
			}
			return comparison(ex.Op, call)
		}
		op := ex.Op.String()
		if op != "&&" && op != "||" {
			ids := []ast.ExprID{ex.LHS, ex.RHS}
			parts := e.renderOrdered(ids, func(i int) (string, string) {
				return e.renderExpr(ids[i]), e.cType(e.checked.ExprTypes[ids[i]], false)
			})
			return e.renderArith(ex.Op, e.checked.ExprTypes[eid], parts[0], parts[1], ex.RHS)
		}
		lhs := e.renderExpr(ex.LHS)
		mark := len(e.preStmts)
		rhs := e.renderExpr(ex.RHS)
		if len(e.preStmts) > mark {
			// The right side needs statements of its own; run them only if the left side does not decide.
			rhsStmts := append([]string(nil), e.preStmts[mark:]...)
			tmp := e.freshTmp("cond")
			test := tmp
			if op == "||" {
				test = "!" + tmp
			}
			e.preStmts = append(e.preStmts[:mark], fmt.Sprintf("bool %s = %s;", tmp, lhs), fmt.Sprintf("if (%s) {", test))
			e.preStmts = append(e.preStmts, rhsStmts...)
			e.preStmts = append(e.preStmts, fmt.Sprintf("%s = %s;", tmp, rhs))
			for _, op := range e.drops.LazyDrops[eid] {
				e.preStmts = append(e.preStmts, e.dropCallStmt(op))
			}
			e.preStmts = append(e.preStmts, "}")
			return tmp
		}
		return fmt.Sprintf("(%s %s %s)", lhs, op, rhs)

	case ast.ExprLambda:
		return e.renderLambda(eid, ex)

	case ast.ExprCall:
		call := e.renderCall(eid, ex)
		drops := e.drops.CallDrops[eid]
		if len(drops) == 0 {
			return call
		}
		// The environments of closures lent to this call end with it.
		out := "(void)0"
		if t := e.checked.ExprTypes[eid]; e.isVoidCall(eid) {
			e.preStmts = append(e.preStmts, call+";")
		} else if e.checked.PlaceCall(eid) != nil && !opaque(t) {
			at := e.freshTmp("at")
			e.preStmts = append(e.preStmts, fmt.Sprintf("%s* %s = &%s;", e.cType(t, false), at, call))
			out = "(*" + at + ")"
		} else {
			out = e.freshTmp("out")
			e.preStmts = append(e.preStmts, fmt.Sprintf("%s %s = %s;", e.valCType(t), out, call))
		}
		for _, op := range drops {
			e.preStmts = append(e.preStmts, e.dropCallStmt(op))
		}
		return out
	}
	return "0"
}

// comparison is the value of a comparison operator, from the call of Eq.eq or Ord.cmp that it stands for.
func comparison(op lexer.Kind, call string) string {
	switch op {
	case lexer.NotEq:
		return fmt.Sprintf("(!(%s))", call)
	case lexer.Lt, lexer.LtEq, lexer.Gt, lexer.GtEq:
		return fmt.Sprintf("(%s %s 0)", call, op)
	}
	return call
}

// renderPlace renders the place that accessor sig gives for args, self first: what the pointer it returns points at. A
// place of opaque type is that pointer.
func (e *Emitter) renderPlace(eid ast.ExprID, sig *types.FnSig, args []ast.ExprID) string {
	var p string
	if e.callsGeneric(sig) {
		p = e.genericCall(sig.Generic, sig.TypeArgs, args, e.panicLoc(eid))
	} else {
		parts := e.renderOrdered(args, func(i int) (string, string) {
			p := sigParam(sig, i)
			return e.renderCallArg(args[i], p, false), e.cParamType(p, false)
		})
		p = fmt.Sprintf("%s(%s, %s)", e.fnCSymbol(sig), strings.Join(parts, ", "), e.panicLoc(eid))
	}
	if opaque(sig.PlaceType) {
		return p
	}
	return fmt.Sprintf("(*(%s*)%s)", e.cType(sig.PlaceType, false), p)
}

// renderIntMethod renders a.wrapping_add(b) and the like, whose result wraps, and a.checked_add(b), which gives None if
// the result does not fit.
func (e *Emitter) renderIntMethod(eid, a, b ast.ExprID, method string) string {
	t := e.checked.ExprTypes[a]
	ct := e.cType(t, false)
	v := e.renderOrdered([]ast.ExprID{a, b}, func(i int) (string, string) { return e.renderExpr([]ast.ExprID{a, b}[i]), ct })
	kind, op, _ := strings.Cut(method, "_")
	if kind == "wrapping" {
		// Computed without a sign, since C makes u16 * u16 an int, which can overflow.
		return fmt.Sprintf("((%s)((uint64_t)%s %s (uint64_t)%s))", ct, v[0], map[string]string{"add": "+", "sub": "-", "mul": "*"}[op], v[1])
	}
	x, y, r, bad, oct := e.freshTmp("x"), e.freshTmp("y"), e.freshTmp("r"), e.freshTmp("bad"), e.cType(e.checked.ExprTypes[eid], false)
	e.preStmts = append(e.preStmts, fmt.Sprintf("%s %s = %s, %s = %s, %s; bool %s = ASTER_OVERFLOWS_%s(%s, %s, %s, &%s);",
		ct, x, v[0], y, v[1], r, bad, op, ct, x, y, r))
	return fmt.Sprintf("(%s ? (%s){ .tag = 1 } : (%s){ .tag = 0, .%s = %s })", bad, oct, oct, MangleField("Some"), r)
}

func (e *Emitter) renderCall(eid ast.ExprID, ex ast.Expr) string {
	callee := e.file.Exprs[ex.LHS]
	if sig := e.checked.PlaceCall(eid); sig != nil {
		return e.renderPlace(eid, sig, append([]ast.ExprID{callee.LHS}, ex.Args...))
	}
	if ct, ok := e.checked.CallableCalls[eid]; ok {
		return e.renderClosureCall(ex, ct)
	}
	if ft, ok := e.checked.CFnCalls[eid]; ok {
		ids := append([]ast.ExprID{ex.LHS}, ex.Args...)
		parts := e.renderOrdered(ids, func(i int) (string, string) {
			if i == 0 {
				return e.renderExpr(ex.LHS), e.cType(ft, false)
			}
			return e.renderCallArg(ids[i], ft.FnParams[i-1], false), e.cParamType(ft.FnParams[i-1], false)
		})
		return fmt.Sprintf("(%s)(%s)", parts[0], strings.Join(parts[1:], ", "))
	}
	if callee.Kind == ast.ExprIdent && callee.Text == "panic" {
		argStr := e.renderExpr(ex.Args[0])
		if e.curFn != nil && e.curFn.Panics && !e.curFn.Borrow {
			return fmt.Sprintf("aster_panic_in(%s, _file, _line, %s)", argStr, e.lineOf(eid))
		}
		return fmt.Sprintf("aster_panic_str(%s, %s)", argStr, e.panicLoc(eid))
	}
	if method, ok := strings.CutPrefix(e.checked.BuiltinMethods[eid], "int."); ok {
		return e.renderIntMethod(eid, callee.LHS, ex.Args[0], method)
	}
	if method, ok := e.checked.BuiltinMethods[eid]; ok && method == "len" {
		if e.checked.ExprTypes[callee.LHS] == types.Str {
			return fmt.Sprintf("ASTER_STR_LEN(%s)", e.renderExpr(callee.LHS))
		}
		return fmt.Sprintf("(%s).len", e.renderExpr(callee.LHS))
	} else if ok && method == "slice.as_ptr" {
		return fmt.Sprintf("(%s).ptr", e.renderExpr(callee.LHS))
	} else if ok {
		return e.renderPtrOp(eid, ex, callee, method)
	}
	if tmRef, ok := e.checked.TraitMethodCalls[eid]; ok {
		wName := witnessName(tmRef.TypeParam, tmRef.Trait)
		args := []string{wName}
		retTmp := ""
		if tmRef.Method.Return == types.SelfType {
			retTmp = e.freshTmp("tm")
			e.preStmts = append(e.preStmts, e.opaqueStorage(tmRef.TypeParam, retTmp))
			args = append(args, retTmp)
		}
		ids := append([]ast.ExprID{callee.LHS}, ex.Args...)
		args = append(args, e.renderOrdered(ids, func(i int) (string, string) {
			p := tmRef.Method.Params[i]
			if i == 0 || p.Type == types.SelfType {
				return e.renderExpr(ids[i]), "void*"
			}
			return e.renderCallArg(ids[i], p, false), e.cParamType(p, false)
		})...)
		call := fmt.Sprintf("%s->m_%s(%s)", wName, tmRef.Method.Name, strings.Join(args, ", "))
		if retTmp != "" {
			e.preStmts = append(e.preStmts, call+";")
			return retTmp
		}
		return call
	}
	if mSig, ok := e.checked.MethodCalls[eid]; ok && e.checked.GenericCalls[eid] != nil {
		g := mSig // a method with type parameters of its own: called with all of them, its type's first
		if mSig.Generic != nil {
			g = mSig.Generic
		}
		return e.genericCall(g, e.checked.GenericCalls[eid], append([]ast.ExprID{callee.LHS}, ex.Args...), e.callLine(g, eid)...)
	}
	if mSig, ok := e.checked.MethodCalls[eid]; ok && e.callsGeneric(mSig) {
		return e.genericCall(mSig.Generic, mSig.TypeArgs, append([]ast.ExprID{callee.LHS}, ex.Args...), e.callLine(mSig, eid)...)
	}
	if mSig, ok := e.checked.MethodCalls[eid]; ok {
		ids := append([]ast.ExprID{callee.LHS}, ex.Args...)
		args := e.renderOrdered(ids, func(i int) (string, string) {
			p := sigParam(mSig, i)
			return e.renderCallArg(ids[i], p, false), e.cParamType(p, false)
		})
		return fmt.Sprintf("%s(%s)", e.fnCSymbol(mSig), strings.Join(append(args, e.callLine(mSig, eid)...), ", "))
	}
	sig := e.checked.PkgFnCalls[eid]
	if sig == nil {
		sig = e.checked.Fns[callee.Text]
	}
	if targs, isGen := e.checked.GenericCalls[eid]; isGen {
		return e.genericCall(sig, targs, ex.Args, e.callLine(sig, eid)...)
	}
	if e.callsGeneric(sig) {
		return e.genericCall(sig.Generic, sig.TypeArgs, ex.Args, e.callLine(sig, eid)...) // a static method, such as Vec<T>.new()
	}
	ext := isForeign(sig)
	args := e.renderOrdered(ex.Args, func(i int) (string, string) {
		return e.renderCallArg(ex.Args[i], sig.Params[i], ext), e.cParamType(sig.Params[i], ext)
	})
	return fmt.Sprintf("%s(%s)", e.fnCSymbol(sig), strings.Join(append(args, e.callLine(sig, eid)...), ", "))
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

var _ = lexer.Plus

// local declares name as a C local from here on: a parameter of the same name, passed as a pointer, is hidden.
// The returned function shows the parameter again.
func (e *Emitter) local(name string) func() {
	if !e.ptrParams[name] {
		return func() {}
	}
	delete(e.ptrParams, name)
	return func() { e.ptrParams[name] = true }
}

// emitForEach emits `for x in v`: v's slice once, then x bound to each element in turn. x is a bitwise copy
// that is never dropped, as for a match binding; for an element of generic type it points at the element.
func (e *Emitter) emitForEach(sid ast.StmtID, s ast.Stmt, acc *types.FnSig) {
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
			e.line("void* %s = (char*)%s.ptr + %s * %s->size;", MangleLocal(s.Name), xs, i, e.typeInfoExpr(elem))
		} else {
			e.line("%s %s = %s.ptr[%s];", e.cType(elem, false), MangleLocal(s.Name), xs, i)
		}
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
