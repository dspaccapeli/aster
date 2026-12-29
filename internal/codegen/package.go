package codegen

import (
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"aster-lang/internal/ast"
	"aster-lang/internal/borrow"
	"aster-lang/internal/diag"
	"aster-lang/internal/pkg"
	"aster-lang/internal/types"
)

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

type protoMode int

const (
	protosAll protoMode = iota
	protosHeader
	protosSource
)

// emitDeclProtos emits forward prototypes for top-level functions, externs, and impl methods filtered by mode.
func (e *Emitter) emitDeclProtos(mode protoMode) {
	for _, did := range e.file.Top {
		d := e.file.Decls[did]
		switch d.Kind {
		case ast.DeclExternFn:
			if isRuntimeHeaderInline(d.Name) {
				continue
			}
			if mode == protosHeader && !d.Pub {
				continue
			}
			e.emitFnProto(e.checked.DeclSigs[did], true)
			e.sb.WriteString(";\n")
		case ast.DeclFn:
			if mode == protosHeader && !d.Pub || mode == protosSource && d.Pub {
				continue
			}
			if mode == protosHeader && e.inlined[did] {
				e.sb.WriteString("static inline ")
			}
			e.emitFnProto(e.checked.DeclSigs[did], false)
			e.sb.WriteString(";\n")
		case ast.DeclImpl:
			for _, mid := range d.Methods {
				md := e.file.Decls[mid]
				exported := md.Pub || d.TraitName != ""
				if mode == protosHeader && !exported || mode == protosSource && exported {
					continue
				}
				if mode == protosHeader && e.inlined[mid] {
					e.sb.WriteString("static inline ")
				}
				e.emitFnProto(e.checked.DeclSigs[mid], false)
				e.sb.WriteString(";\n")
			}
		}
	}
	if mode != protosHeader {
		for _, did := range e.checked.LocalFns {
			e.emitFnProto(e.checked.DeclSigs[did], false)
			e.sb.WriteString(";\n")
		}
	}
}

// emitFnBodies emits all function and method definitions into a temporary buffer first so lifted closure
// bodies and fn-ptr thunks precede the functions that reference them.
func (e *Emitter) emitFnBodies() {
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
	for _, did := range e.checked.LocalFns {
		e.emitFnDef(did, e.file.Decls[did])
	}
	bodyStr := e.sb.String()
	e.sb = savedSB
	if e.lifted.Len() > 0 {
		e.sb.WriteString(e.lifted.String())
		e.sb.WriteByte('\n')
	}
	e.sb.WriteString(bodyStr)
}

// emitMainEntry emits the C `main()` entry point for a binary or test package.
func (e *Emitter) emitMainEntry(tracer, sourceRoot string, isTestPkg bool) {
	if isTestPkg {
		var tests []*types.FnSig
		for _, did := range e.file.Top {
			if sig := e.checked.DeclSigs[did]; sig != nil && sig.IsTest {
				tests = append(tests, sig)
			}
		}
		e.emitMainHeader(tracer, sourceRoot)
		e.line("aster_test_report_start();")
		e.line("if (argc == 2 && strcmp(argv[1], \"--list\") == 0) {")
		e.indent++
		for _, t := range tests {
			e.line("puts(%q);", t.Name)
		}
		e.line("return 0;")
		e.indent--
		e.line("}")
		e.line("if (argc == 3 && strcmp(argv[1], \"--run\") == 0) {")
		e.indent++
		for _, t := range tests {
			e.line("if (strcmp(argv[2], %q) == 0) { %s(); return 0; }", t.Name, mangleFn(e.pkgName, t.Name))
		}
		e.line("fprintf(stderr, \"unknown test: %%s\\n\", argv[2]);")
		e.line("return 2;")
		e.indent--
		e.line("}")
		for _, t := range tests {
			e.line("%s();", mangleFn(e.pkgName, t.Name))
		}
		e.line("return 0;")
		e.indent--
		e.line("}")
		return
	}
	mainSig, ok := e.checked.Fns["main"]
	if !ok || mainSig.IsExtern {
		return
	}
	mangled := mangleFn(e.pkgName, "main")
	e.emitMainHeader(tracer, sourceRoot)
	if mainSig.Return == types.Unit {
		e.line("%s();", mangled)
		e.line("return 0;")
	} else {
		e.line("return (int)%s();", mangled)
	}
	e.indent--
	e.line("}")
}

func (e *Emitter) emitMainHeader(tracer, sourceRoot string) {
	e.line("uint64_t aster_hash_seed;")
	e.line("int aster_argc;")
	e.line("char** aster_argv;")
	e.line("int main(int argc, char** argv) {")
	e.indent++
	e.line("aster_argc = argc;")
	e.line("aster_argv = argv;")
	e.line("aster_hash_init();")
	e.traceWith(tracer, sourceRoot)
}

func (e *Emitter) emitFile() {
	e.line("#include \"runtime.h\"")
	e.sb.WriteByte('\n')

	// 1. Emit struct, enum, and slice typedefs in dependency order.
	e.emitTypes()

	// 1b. Emit trait witness struct typedefs.
	e.emitWitnessDecls(false)

	// 2. Emit extern declarations and forward prototypes (functions + methods + synthesized + drop helpers).
	e.emitDeclProtos(protosAll)
	e.eachSynthesized(func(impl *types.TraitImpl, sig *types.FnSig) {
		if !private(impl) {
			e.emitFnProto(sig, false)
			e.sb.WriteString(";\n")
		}
	})
	for _, t := range e.checked.TypeOrder {
		if t.NeedsDrop() && !types.ContainsTypeParam(t) && !types.ContainsSelf(t) {
			e.line("static void %s(%s* self);", mangleDropType(e.pkgName, t), e.cType(t, false))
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

	// 4. Emit function and method definitions.
	e.emitFnBodies()
	e.splice(mark)

	// 5. Emit C entry point if `main` exists.
	e.emitMainEntry("", "", false)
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
	h.emitDeclProtos(protosHeader)
	h.emitTemplateDrops(true, false)
	h.emitInferredGeneric(true)
	for _, t := range h.checked.TypeOrder {
		if t.Pub && t.PkgPath == pkgName && t.NeedsDrop() {
			h.line("void %s(%s* self);", mangleDrop(pkgName, t.Name), h.cType(t, false))
		}
		if t.Pub && t.PkgPath == pkgName && (t.Kind == types.KindStruct || t.Kind == types.KindEnum) {
			h.line("extern const AsterTypeInfo %s;", mangleTypeInfo(pkgName, t.Name))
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

	// The header includes those of the packages it names something of and no others, so that iface.Mentions says which
	// headers a package that includes this one reads.
	for t := range h.named {
		types.MentionType(iface, t)
	}
	for _, tr := range h.traits {
		iface.Mention(tr.PkgPath)
	}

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
	c.inlineStd = perType && p.Immutable && p.SourceBase == "std"
	if c.inlineStd {
		c.collectPrivateSyms(inSource, p.Imports, iface.Mentions)
	}
	c.emitDeclProtos(protosSource)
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

	c.emitFnBodies()
	c.splice(mark)
	if isTestPkg || isMainPkg {
		c.emitMainEntry(tracer, p.SourceRoot, isTestPkg)
	}
	c.emitCCalls(p.Link, p.HFiles)
	if perType {
		c.listGenerics(iface)
	}

	// Re-emit header declarations without non-static prototypes for functions inlined into bodyDefs.
	if len(c.inlined) > 0 {
		h.inlined = c.inlined
		h.sb.Reset()
		h.emitWitnessDecls(true)
		h.emitDeclProtos(protosHeader)
		h.emitTemplateDrops(true, false)
		h.emitInferredGeneric(true)
		for _, t := range h.checked.TypeOrder {
			if t.Pub && t.PkgPath == pkgName && t.NeedsDrop() {
				h.line("void %s(%s* self);", mangleDrop(pkgName, t.Name), h.cType(t, false))
			}
			if t.Pub && t.PkgPath == pkgName && (t.Kind == types.KindStruct || t.Kind == types.KindEnum) {
				h.line("extern const AsterTypeInfo %s;", mangleTypeInfo(pkgName, t.Name))
			}
		}
		h.eachSynthesized(func(impl *types.TraitImpl, sig *types.FnSig) {
			if !private(impl) {
				h.emitFnProto(sig, false)
				h.sb.WriteString(";\n")
			}
		})
		h.genericDecls()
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
	h.sb.WriteString(c.bodyDefs.String())
	h.line("#endif // %s", guard)
	return h.sb.String(), markLines(c.sb.String())
}

func (e *Emitter) collectPrivateSyms(inSource []*types.Type, imports, mentions []string) {
	for _, dep := range imports {
		if !slices.Contains(mentions, dep) {
			e.privateSyms = append(e.privateSyms, "aster_"+SanitizePkgName(dep)+"_")
		}
	}
	for _, t := range inSource {
		if t.Kind == types.KindCFn || t.Kind == types.KindSlice || t.Kind == types.KindArray {
			e.privateSyms = append(e.privateSyms, e.cType(t, false))
		}
		if t.PkgPath == e.pkgName && (t.Kind == types.KindStruct || t.Kind == types.KindEnum) && !t.Pub && t.Name != "" {
			e.privateSyms = append(e.privateSyms, e.cType(t, false), "aster_Inst_"+SanitizePkgName(e.pkgName)+"_"+t.Name, mangleDropType(e.pkgName, t), mangleTypeInfoType(e.pkgName, t))
		}
	}
	for _, tm := range e.checked.Templates {
		if !tm.Pub && tm.Name != "" {
			e.privateSyms = append(e.privateSyms, "aster_Inst_"+SanitizePkgName(e.pkgName)+"_"+tm.Name)
		}
	}
	for _, did := range e.file.Top {
		d := e.file.Decls[did]
		switch d.Kind {
		case ast.DeclExternFn:
			if !d.Pub && !isRuntimeHeaderInline(d.Name) {
				e.privateSyms = append(e.privateSyms, e.fnCSymbol(e.checked.DeclSigs[did]))
			}
		case ast.DeclFn:
			if !d.Pub {
				e.privateSyms = append(e.privateSyms, e.fnCSymbol(e.checked.DeclSigs[did]))
			}
		case ast.DeclImpl:
			for _, mid := range d.Methods {
				md := e.file.Decls[mid]
				if !md.Pub && d.TraitName == "" {
					e.privateSyms = append(e.privateSyms, e.fnCSymbol(e.checked.DeclSigs[mid]))
				}
			}
		}
	}
	for _, did := range e.checked.LocalFns {
		e.privateSyms = append(e.privateSyms, e.fnCSymbol(e.checked.DeclSigs[did]))
	}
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
