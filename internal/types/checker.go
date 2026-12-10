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

	lambdas          []*lambdaCtx        // enclosing closure bodies, innermost last
	argOK            map[ast.ExprID]bool // expressions in a position where a closure value may appear
	allowClosureType bool                // resolving a function parameter type, where Fn(...) is allowed
}

func Check(file *ast.File, diags *diag.Bag) *CheckedFile {
	return CheckWithImports("main", file, nil, diags)
}

func CheckWithImports(pkgPath string, file *ast.File, imports map[string]*pkg.Interface, diags *diag.Bag) *CheckedFile {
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
		FnValExprs:       make(map[ast.ExprID]*FnSig),
		TraitMethodCalls: make(map[ast.ExprID]TraitMethodRef),
		GenericCalls:     make(map[ast.ExprID][]*Type),
		DeclSigs:         make(map[ast.DeclID]*FnSig),
		ArmVariantIdx:    make(map[ast.StmtID][]int),
		ClosureTypes:     make(map[string]*Type),
		Lambdas:          make(map[ast.ExprID]*LambdaInfo),
		ClosureCalls:     make(map[ast.ExprID]*Type),
		CaptureIdents:    make(map[ast.ExprID]bool),
	}
	c := &Checker{
		pkgPath: pkgPath,
		file:    file,
		diags:   diags,
		checked: cf,
		argOK:   make(map[ast.ExprID]bool),
	}

	c.registerBuiltinTraits()
	c.loadImports(imports)

	// Pass 1a: register user struct/enum names (forward declarations).
	for _, did := range file.Top {
		d := file.Decls[did]
		if d.Kind == ast.DeclStruct || d.Kind == ast.DeclEnum {
			c.registerTypeName(d)
		}
	}

	// Pass 1b: resolve struct fields, enum variant payloads, and trait definitions.
	for _, did := range file.Top {
		d := file.Decls[did]
		switch d.Kind {
		case ast.DeclStruct:
			c.resolveStructFields(d)
		case ast.DeclEnum:
			c.resolveEnumVariants(d)
		case ast.DeclTrait:
			c.registerTrait(d)
		}
	}

	// Pass 1c: register all top-level function signatures and impl blocks.
	for _, did := range file.Top {
		d := file.Decls[did]
		switch d.Kind {
		case ast.DeclFn, ast.DeclExternFn:
			c.registerFn(did, d)
		case ast.DeclImpl:
			c.registerImpl(d)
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

	// Pass 2: type-check function and method bodies.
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

	return cf
}
