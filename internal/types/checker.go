package types

import (
	"aster-lang/internal/ast"
	"aster-lang/internal/diag"
	"aster-lang/internal/pkg"
)

type localVar struct {
	typ     *Type
	mutable bool
	span    diag.Span
}

type Checker struct {
	pkgPath    string
	file       *ast.File
	diags      *diag.Bag
	checked    *CheckedFile
	imported   map[string]*importedPkg
	scopes     []map[string]localVar
	typeParams map[string]*Type // active generic type params inside current fn
	curFn      *FnSig
	loopDepth  int

	lambdas          []*lambdaCtx            // enclosing closure bodies, innermost last
	unsafeDepth      int                     // > 0 inside an `unsafe { }` block or an `unsafe fn`
	identFields      map[ast.ExprID][]string // root identifier of a field chain -> the fields accessed through it (inside closures)
	templates        map[string]*Template    // this package's generic structs by name
	builtinTraits    map[string]*TraitInfo
	byPath           map[string]*importedPkg    // every package this one depends on
	home             *importedPkg               // the package whose generic struct is being instantiated, or nil for this one
	declEnv          map[ast.DeclID]instanceEnv // instance method decl -> the names its body sees
	pendingBodies    []ast.DeclID               // instance methods whose bodies still need checking
	pendingImpls     []func()                   // impl registrations waiting until traits are known
	boundedImpls     []func()                   // impls with bounds, waiting until every other impl is known
	implsReady       bool
	boundsReady      bool
	derives          map[*Type]map[string]bool // traits each type derives
	provingBounds    map[TraitImplKey]bool
	consts           map[string]*constDecl
	argOK            map[ast.ExprID]bool // expressions in a position where a closure value may appear
	sliceInit        map[ast.ExprID]bool // slice literals that initialize a variable, which then owns their elements
	layoutDone       map[*Type]bool      // types known not to contain themselves
	fieldsReady      bool                // the fields of all declared types are resolved
	allowClosureType bool                // resolving a function parameter type, where scoped fn(...) is allowed
}

func Check(file *ast.File, diags *diag.Bag) *CheckedFile {
	return CheckWithImports("main", file, nil, nil, diags)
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
		ExprTypes:        make([]*Type, len(file.Exprs)),
		StmtTypes:        make([]*Type, len(file.Stmts)),
		VariantExprs:     make(map[ast.ExprID]VariantRef),
		BuiltinMethods:   make(map[ast.ExprID]string),
		MethodCalls:      make(map[ast.ExprID]*FnSig),
		PkgFnCalls:       make(map[ast.ExprID]*FnSig),
		BorrowIndex:      make(map[ast.ExprID]*FnSig),
		PlaceReturns:     make(map[ast.StmtID]bool),
		ForEach:          make(map[ast.StmtID]*FnSig),
		FnValExprs:       make(map[ast.ExprID]*FnSig),
		FnClosureExprs:   make(map[ast.ExprID]*FnSig),
		TraitMethodCalls: make(map[ast.ExprID]TraitMethodRef),
		GenericCalls:     make(map[ast.ExprID][]*Type),
		DeclSigs:         make(map[ast.DeclID]*FnSig),
		ArmVariantIdx:    make(map[ast.StmtID][]int),
		ClosureTypes:     make(map[string]*Type),
		Lambdas:          make(map[ast.ExprID]*LambdaInfo),
		ClosureCalls:     make(map[ast.ExprID]*Type),
		FnPtrCalls:       make(map[ast.ExprID]*Type),
		CaptureIdents:    make(map[ast.ExprID]bool),
		Consts:           make(map[string]*Constant),
		ConstExprs:       make(map[ast.ExprID]*pkg.ConstValue),
	}
	c := &Checker{
		pkgPath:    pkgPath,
		file:       file,
		diags:      diags,
		checked:    cf,
		consts:     make(map[string]*constDecl),
		argOK:      make(map[ast.ExprID]bool),
		sliceInit:  make(map[ast.ExprID]bool),
		layoutDone: make(map[*Type]bool),

		templates:     make(map[string]*Template),
		builtinTraits: make(map[string]*TraitInfo),
		declEnv:       make(map[ast.DeclID]instanceEnv),
		derives:       make(map[*Type]map[string]bool),

		provingBounds: make(map[TraitImplKey]bool),
	}

	c.registerBuiltinTraits()
	c.loadImports(imports, fs)

	// Pass 1a: register user struct/enum names (forward declarations). A generic struct is a
	// template, instantiated on use.
	for _, did := range file.Top {
		d := file.Decls[did]
		if d.Kind == ast.DeclStruct && len(d.TypeParams) > 0 {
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
	// Templates are never checked or emitted themselves, only their instances; take them out of Top
	// (they stay in the arenas for cloning).
	top := file.Top[:0:0]
	for _, did := range file.Top {
		d := file.Decls[did]
		if (d.Kind == ast.DeclStruct && c.templates[d.Name] != nil && len(d.TypeParams) > 0) ||
			(d.Kind == ast.DeclImpl && c.templates[d.Name] != nil) {
			continue
		}
		top = append(top, did)
	}
	file.Top = top
	// Instances add their impl blocks to file.Top as they are created; those are registered and checked
	// separately, so the passes below go over the declarations that were written.
	top = append(top[:0:0], top...)
	for _, did := range top {
		if d := file.Decls[did]; d.Kind == ast.DeclStruct || d.Kind == ast.DeclEnum {
			c.noteDerives(d)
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
			c.resolveEnumVariants(d)
		case ast.DeclTrait:
			c.registerTrait(d)
		}
	}

	c.checkLayouts()

	// Pass 1c: register all top-level function signatures and impl blocks.
	c.flushPendingImpls()
	for _, did := range top {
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
		if d := file.Decls[did]; d.Kind == ast.DeclConst {
			c.registerConst(d)
		}
	}
	for _, did := range file.Top {
		if d := file.Decls[did]; d.Kind == ast.DeclConst && c.consts[d.Name] != nil {
			c.constant(d.Name, d.Span)
		}
	}

	// Pass 1d: process @derive(...) attributes and validate @copy constraints.
	for _, did := range file.Top {
		d := file.Decls[did]
		if d.Kind == ast.DeclStruct || d.Kind == ast.DeclEnum {
			c.processDerives(d)
			c.validateCopyAttr(d)
		}
	}
	c.flushBoundedImpls()
	for _, name := range sortedKeys(c.templates) {
		c.checkExportable(c.templates[name])
	}

	// Pass 2: type-check function and method bodies.
	for _, did := range top {
		d := file.Decls[did]
		switch d.Kind {
		case ast.DeclFn:
			c.checkFnBody(did, d)
		case ast.DeclImpl:
			if c.templates[d.Name] != nil {
				continue // checked once per instance
			}
			for _, mid := range d.Methods {
				c.checkFnBody(mid, file.Decls[mid])
			}
		}
	}
	// Bodies of generic struct instances, which may themselves instantiate more types.
	for len(c.pendingBodies) > 0 {
		id := c.pendingBodies[0]
		c.pendingBodies = c.pendingBodies[1:]
		c.checkFnBody(id, c.file.Decls[id])
	}

	return cf
}
