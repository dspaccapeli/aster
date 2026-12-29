package types

import (
	"maps"
	"slices"

	"aster-lang/internal/ast"
	"aster-lang/internal/diag"
	"aster-lang/internal/pkg"
)

type localVar struct {
	name        string
	typ         *Type
	mutable     bool
	isConst     bool      // function-local `const` (shadows outer names even if its initializer had an error)
	constant    *Constant // non-nil when isConst && initializer succeeded
	fnSig       *FnSig    // non-nil for a function-local `fn` declaration
	span        diag.Span
	owned       *Capture // the `sink` capture that this variable of a closure's body is, or nil
	checkUnused bool     // emit an unused-variable warning if never referenced before scope exit
	used        bool
}

type typeScope struct {
	types     map[string]*Type
	templates map[string]*Template
}

type Checker struct {
	pkgPath     string
	file        *ast.File
	fs          *diag.FileSet
	diags       *diag.Bag
	checked     *CheckedFile
	imported    map[string]*importedPkg
	usedImports map[string]bool
	scopes      []map[string]*localVar
	typeScopes  []typeScope // parallel to scopes: function-local structs, enums, and generic templates
	fnScopeBase int         // index into scopes where the current function's own runtime scopes begin
	nextLocalID int         // monotonic counter for unique IDs of function-local types and functions
	localTmpls  map[int]*Template
	localDepth  map[*Type]int    // scope depth at which each local type was declared
	typeParams  map[string]*Type // active generic type params inside current fn
	curFn       *FnSig
	curSelf     *Type // target type inside an impl block or method body, for resolving Self
	loopDepth   int

	lambdas       []*lambdaCtx            // enclosing closure bodies, innermost last
	unsafeDepth   int                     // > 0 inside an `unsafe { }` block or an `unsafe fn`
	identFields   map[ast.ExprID][]string // root identifier of a field chain -> the fields accessed through it (inside closures)
	templates     map[string]*Template    // this package's generic structs by name
	builtinTraits map[string]*TraitInfo
	byPath        map[string]*importedPkg // every package this one depends on
	prelude       *importedPkg            // the package whose Option and Result are seen without an import
	resolvingInst int                     // > 0 while the fields or payloads of an instance are resolved
	registering   int                     // > 0 while the impls of a generic type are registered
	unchecked     []*Type                 // instances whose layout waits for resolvingInst to return to 0
	home          *importedPkg            // the package whose generic struct is being instantiated, or nil for this one
	pendingImpls  []func()                // impl registrations waiting until traits are known
	boundedImpls  []func()                // impls with bounds, waiting until every other impl is known
	implsReady    bool
	boundsReady   bool    // every explicit impl is known
	vouches       []vouch // the `unsafe impl Sendable`s of this package
	curSameThread bool    // in the body of a @same_thread function
	asked         []*asked
	structural    []*TraitInfo // Eq, Hash, Clone and core.Display: see structural.go
	verdicts      map[structuralKey]*verdict
	deciding      []*decision // the verdicts being worked out, outermost first
	consts        map[string]*constDecl
	structDecls   map[*Type]ast.DeclID // top-level struct *Type (or template Self) -> DeclID, for lazy default eval
	defaultsState map[*Type]int        // 0 = pending, 1 = evaluating, 2 = done
	layoutDone    map[*Type]bool       // types known not to contain themselves
	fieldsReady   bool                 // the fields of all declared types are resolved
}

func Check(file *ast.File, diags *diag.Bag) *CheckedFile {
	return CheckWithImports("main", file, nil, nil, diags)
}

func (c *Checker) recordUndefined(name string) {
	if name == "" || slices.Contains(c.checked.UndefinedNames, name) {
		return
	}
	c.checked.UndefinedNames = append(c.checked.UndefinedNames, name)
}

// CheckWithImports checks a package against the interfaces of its imports, by alias. The source of imported
// generic structs is added to fs.
func CheckWithImports(pkgPath string, file *ast.File, imports map[string]*pkg.Interface, fs *diag.FileSet, diags *diag.Bag) *CheckedFile {
	cf := &CheckedFile{
		PkgPath:          pkgPath,
		File:             file,
		Fns:              make(map[string]*FnSig),
		NamedTypes:       make(map[string]*Type),
		Traits:           make(map[string]*TraitInfo),
		TraitImpls:       make(map[TraitImplKey]*TraitImpl),
		implsOf:          make(map[*Type][]*TraitImpl),
		ExprTypes:        make([]*Type, len(file.Exprs)),
		StmtTypes:        make([]*Type, len(file.Stmts)),
		VariantExprs:     make(map[ast.ExprID]VariantRef),
		BuiltinMethods:   make(map[ast.ExprID]string),
		MethodCalls:      make(map[ast.ExprID]*FnSig),
		PkgFnCalls:       make(map[ast.ExprID]*FnSig),
		BorrowIndex:      make(map[ast.ExprID]*FnSig),
		PlaceReturns:     make(map[ast.StmtID]bool),
		ForEach:          make(map[ast.StmtID]*FnSig),
		NamedCallables:   make(map[ast.ExprID]*FnSig),
		CFnPointers:      make(map[ast.ExprID]*FnSig),
		Lent:             make(map[ast.ExprID]bool),
		TraitMethodCalls: make(map[ast.ExprID]TraitMethodRef),
		GenericCalls:     make(map[ast.ExprID][]*Type),
		DeclSigs:         make(map[ast.DeclID]*FnSig),
		LocalTypes:       make(map[ast.DeclID]*Type),
		ArmPatterns:      make(map[ast.StmtID][][]MatchedPattern),
		MatchEq:          make(map[ast.StmtID]*FnSig),
		FrozenScrutinee:  make(map[ast.StmtID]bool),
		FnTypes:          make(map[string]*Type),
		Lambdas:          make(map[ast.ExprID]*LambdaInfo),
		CallableCalls:    make(map[ast.ExprID]*Type),
		CFnCalls:         make(map[ast.ExprID]*Type),
		CaptureIdents:    make(map[ast.ExprID]*Capture),
		Consts:           make(map[string]*Constant),
		ConstExprs:       make(map[ast.ExprID]*pkg.ConstValue),
		Defaulted:        make(map[ast.ExprID][]FieldDefault),
		ImportedGenerics: make(map[string]*ImportedGeneric),
	}
	c := &Checker{
		pkgPath:       pkgPath,
		file:          file,
		fs:            fs,
		diags:         diags,
		checked:       cf,
		consts:        make(map[string]*constDecl),
		structDecls:   make(map[*Type]ast.DeclID),
		defaultsState: make(map[*Type]int),
		layoutDone:    make(map[*Type]bool),
		usedImports:   make(map[string]bool),
		localTmpls:    make(map[int]*Template),
		localDepth:    make(map[*Type]int),
		templates:     make(map[string]*Template),
		builtinTraits: make(map[string]*TraitInfo),
		verdicts:      make(map[structuralKey]*verdict),
	}

	c.registerBuiltinTraits()
	c.loadImports(imports, fs)

	// Pass 1a: register user struct/enum names (forward declarations). A generic struct is a
	// template, instantiated on use.
	for _, did := range file.Top {
		d := file.Decls[did]
		if (d.Kind == ast.DeclStruct || d.Kind == ast.DeclEnum) && len(d.TypeParams) > 0 {
			c.registerTemplate(did, d)
		} else if d.Kind == ast.DeclStruct || d.Kind == ast.DeclEnum {
			c.registerTypeName(d)
		}
	}
	for _, did := range file.Top {
		if d := file.Decls[did]; d.Kind == ast.DeclImpl {
			if tm := c.templates[d.Name]; tm != nil && tm.src == file {
				tm.impls = append(tm.impls, did)
			}
		}
	}
	for _, did := range file.Top {
		c.checkAttrs(file.Decls[did])
	}
	cf.instantiate = func(t *Type, args []*Type) *Type { return c.instantiate(c.templateOf(t), args, diag.Span{}) }
	cf.Try = c.try

	// Register constants before Pass 1b so array lengths `[T; N]` in struct/enum/fn types can name them.
	for _, did := range file.Top {
		if d := file.Decls[did]; d.Kind == ast.DeclConst {
			c.registerConst(d)
		}
	}

	// Pass 1b: resolve struct fields, enum variant payloads, and trait definitions.
	for _, did := range file.Top {
		d := file.Decls[did]
		switch d.Kind {
		case ast.DeclStruct:
			if len(d.TypeParams) == 0 {
				c.resolveStructFields(d)
			}
		case ast.DeclEnum:
			if len(d.TypeParams) == 0 {
				c.resolveEnumVariants(d)
			}
		case ast.DeclTrait:
			c.registerTrait(d)
		}
	}

	c.findStructuralTraits()
	c.checkLayouts()

	// Pass 1c: register all top-level function signatures and impl blocks. The impl blocks of a generic struct are
	// registered once, as generic code.
	c.flushPendingImpls()
	for _, name := range slices.Sorted(maps.Keys(c.templates)) {
		c.registerGeneric(c.templates[name])
	}
	for _, did := range file.Top {
		d := file.Decls[did]
		switch d.Kind {
		case ast.DeclFn, ast.DeclExternFn:
			c.registerFn(did, d)
		case ast.DeclImpl:
			if c.templates[d.Name] == nil {
				c.registerImpl(d)
			}
		}
	}

	for _, did := range file.Top {
		if d := file.Decls[did]; d.Kind == ast.DeclStruct {
			if tm := c.templates[d.Name]; tm != nil && tm.decl == did {
				c.structDecls[tm.Self] = did
			} else if t := c.checked.NamedTypes[d.Name]; t != nil && t.Kind == KindStruct {
				c.structDecls[t] = did
			}
		}
	}
	for _, did := range file.Top {
		d := file.Decls[did]
		switch d.Kind {
		case ast.DeclConst:
			if c.consts[d.Name] != nil {
				c.constant(d.Name, d.Span)
			}
		case ast.DeclConstAssert:
			c.checkConstAssert(d)
		}
	}
	for _, did := range file.Top {
		if d := file.Decls[did]; d.Kind == ast.DeclStruct {
			c.evalDefaults(did, d)
		}
	}

	// Pass 1d: validate @copy constraints, and infer the structural traits now that every explicit impl is known.
	for _, did := range file.Top {
		d := file.Decls[did]
		if d.Kind == ast.DeclStruct || d.Kind == ast.DeclEnum {
			c.validateCopyAttr(d)
		}
	}
	c.boundsReady = true
	c.inferImpls()
	c.checkAsked()
	c.flushIfSettled()
	c.checkVouches()
	for _, name := range slices.Sorted(maps.Keys(c.templates)) {
		c.checkExportable(c.templates[name])
	}

	// Pass 2: type-check function and method bodies, generic ones once.
	for _, did := range file.Top {
		d := file.Decls[did]
		switch d.Kind {
		case ast.DeclFn:
			c.checkFnBody(did, d)
		case ast.DeclImpl:
			for _, mid := range d.Methods {
				c.checkFnBody(mid, file.Decls[mid])
			}
		}
	}

	if !c.diags.HasErrors() {
		for _, imp := range file.Imports {
			alias := imp.Alias
			if alias == "" {
				alias = pkg.ImportAlias(imp.Path)
			}
			if !c.usedImports[alias] && c.imported[alias] != nil {
				c.diags.Warn(imp.Span, "unused import %q", imp.Path).WithCode(diag.UnusedImport)
			}
		}
	}
	return cf
}
