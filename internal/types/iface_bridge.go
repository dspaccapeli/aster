package types

import (
	"maps"
	"slices"
	"strconv"
	"strings"

	"aster-lang/internal/ast"
	"aster-lang/internal/diag"
	"aster-lang/internal/lexer"
	"aster-lang/internal/parser"
	"aster-lang/internal/pkg"
)

type importedPkg struct {
	path   string
	types  map[string]*Type
	traits map[string]*TraitInfo
	fns    map[string]*FnSig
	consts map[string]*Constant

	templates map[string]*Template
	imports   map[string]*importedPkg // what it imports, by alias
}

func newImportedPkg(path string) *importedPkg {
	return &importedPkg{
		path:      path,
		types:     make(map[string]*Type),
		traits:    make(map[string]*TraitInfo),
		fns:       make(map[string]*FnSig),
		consts:    make(map[string]*Constant),
		templates: make(map[string]*Template),
		imports:   make(map[string]*importedPkg),
	}
}

type ifaceLoader struct {
	c      *Checker
	fs     *diag.FileSet
	byPath map[string]*importedPkg
	direct map[string]bool
	ifaces []*pkg.Interface
}

func (c *Checker) loadImports(imports map[string]*pkg.Interface, fs *diag.FileSet) {
	c.imported = make(map[string]*importedPkg)
	c.checked.imported = c.imported
	if len(imports) == 0 {
		return
	}

	// Sort aliases for deterministic loading.
	aliases := slices.Sorted(maps.Keys(imports))

	// An imported signature may mention types of packages this one does not import itself, so the interfaces that the
	// imported ones mention are loaded too; only direct imports can be named in source. The driver rebuilds this package
	// when one of the interfaces loaded here changes.
	loader := &ifaceLoader{
		c:      c,
		fs:     fs,
		byPath: make(map[string]*importedPkg),
		direct: make(map[string]bool),
	}
	c.byPath = loader.byPath
	for _, alias := range aliases {
		if alias != PreludeAlias {
			loader.direct[imports[alias].PkgPath] = true
		}
		loader.collect(imports[alias])
	}

	// Pass 1: register exported types and traits.
	for _, iface := range loader.ifaces {
		loader.registerExports(iface)
	}

	for _, alias := range aliases {
		if alias == PreludeAlias {
			c.prelude = loader.byPath[imports[alias].PkgPath]
			continue
		}
		c.imported[alias] = loader.byPath[imports[alias].PkgPath]
	}

	// Pass 2: resolve fields, variants, trait methods, fns, and trait impls.
	for _, iface := range loader.ifaces {
		loader.resolvePackage(iface)
	}
}

func (l *ifaceLoader) collect(iface *pkg.Interface) {
	if iface == nil || l.byPath[iface.PkgPath] != nil {
		return
	}
	l.byPath[iface.PkgPath] = newImportedPkg(iface.PkgPath)
	l.ifaces = append(l.ifaces, iface)
	for _, dep := range iface.Deps {
		l.collect(dep)
	}
}

func (l *ifaceLoader) registerExports(iface *pkg.Interface) {
	ip := l.byPath[iface.PkgPath]
	for _, path := range iface.Imports {
		ip.imports[path[strings.LastIndex(path, "/")+1:]] = l.byPath[path]
	}
	for _, t := range iface.Templates {
		ip.templates[t.Name] = l.c.loadTemplate(t, ip, l.fs)
	}

	for _, s := range iface.Structs {
		ip.types[s.Name] = &Type{
			Kind:        KindStruct,
			PkgPath:     iface.PkgPath,
			Pub:         true,
			Imported:    true,
			Name:        s.Name,
			BaseName:    s.Name,
			IsCopy:      s.IsCopy,
			HasDrop:     s.HasDrop,
			DropsParts:  s.DropsParts,
			Lacks:       s.Lacks,
			NotSendable: s.NotSendable,
			Methods:     make(map[string]*FnSig),

			ConstEligible:     s.ConstEligible,
			ConstStructuralEq: s.ConstStructuralEq,
		}
	}
	for _, en := range iface.Enums {
		ip.types[en.Name] = &Type{
			Kind:        KindEnum,
			PkgPath:     iface.PkgPath,
			Pub:         true,
			Imported:    true,
			Name:        en.Name,
			BaseName:    en.Name,
			IsCopy:      en.IsCopy,
			HasDrop:     en.HasDrop,
			DropsParts:  en.DropsParts,
			Lacks:       en.Lacks,
			NotSendable: en.NotSendable,
			Methods:     make(map[string]*FnSig),
		}
	}
	for _, tr := range iface.Traits {
		ti := &TraitInfo{
			PkgPath: iface.PkgPath,
			Pub:     true,
			Name:    tr.Name,
		}
		ip.traits[tr.Name] = ti
		if _, exists := l.c.checked.Traits[tr.Name]; !exists && l.direct[iface.PkgPath] {
			l.c.checked.Traits[tr.Name] = ti
		}
	}
}

// resolveTrait resolves a trait name in the context of ip: a qualified name belongs to another package,
// a bare one to ip's own or to a built-in trait.
func (l *ifaceLoader) resolveTrait(ip *importedPkg, name string) *TraitInfo {
	if path, base := splitQualified(name); path != "" {
		if dep := l.byPath[path]; dep != nil {
			return dep.traits[base]
		}
		return nil
	}
	if tr := ip.traits[name]; tr != nil {
		return tr
	}
	if tr := l.c.checked.Traits[name]; tr != nil && tr.PkgPath == "" {
		return tr
	}
	return nil
}

// resolveParam resolves the type of a parameter, as Checker.resolveParamType does for source.
func (l *ifaceLoader) resolveParam(ip *importedPkg, mode ast.ParamMode, name string, tparams map[string]*Type) *Type {
	return l.c.checked.asParam(mode, l.resolveType(ip, name, tparams))
}

func (l *ifaceLoader) resolveType(ip *importedPkg, name string, tparams map[string]*Type) *Type {
	if inner, ok := strings.CutPrefix(name, "("); ok {
		return l.resolveType(ip, strings.TrimSuffix(inner, ")"), tparams)
	}
	fnName, isC := strings.CutPrefix(name, `extern "C" `)
	fnName, sendable := strings.CutPrefix(fnName, "@sendable ")
	invoke, fnName := cutMode(fnName)
	if inner, retName, ok := splitFnName(fnName); ok {
		var params []ParamInfo
		if strings.TrimSpace(inner) != "" {
			for _, part := range splitTypeArgs(inner) {
				mode, part := cutMode(part)
				params = append(params, ParamInfo{Mode: mode, Type: l.resolveParam(ip, mode, part, tparams)})
			}
		}
		kind := KindFnOwned
		if isC {
			kind = KindCFn
		}
		return l.c.checked.InternFn(kind, invoke, sendable, params, l.resolveType(ip, retName, tparams))
	}
	if name == "Self" {
		return SelfType
	}
	if strings.HasPrefix(name, "[") && strings.HasSuffix(name, "]") {
		inner := name[1 : len(name)-1]
		if semi := lastTopLevelSemi(inner); semi >= 0 {
			elem := l.resolveType(ip, strings.TrimSpace(inner[:semi]), tparams)
			n, err := strconv.ParseInt(strings.TrimSpace(inner[semi+1:]), 10, 64)
			if elem == Invalid || err != nil || n < 0 {
				return Invalid
			}
			return l.c.checked.InternArray(elem, n)
		}
	}
	if strings.HasSuffix(name, ">") {
		if lt := strings.Index(name, "<"); lt > 0 {
			base := name[:lt]
			args := splitTypeArgs(name[lt+1 : len(name)-1])
			owner, tmName := ip, base
			if path, bare := splitQualified(base); path != "" {
				owner, tmName = l.byPath[path], bare
			}
			if owner != nil && owner.templates[tmName] == nil && preludeNames[tmName] && l.c.prelude != nil {
				owner = l.c.prelude
			}
			if owner != nil && owner.templates[tmName] != nil {
				targs := make([]*Type, len(args))
				for i, a := range args {
					if targs[i] = l.resolveType(ip, a, tparams); targs[i] == Invalid {
						return Invalid
					}
				}
				return l.c.instantiate(owner.templates[tmName], targs, diag.Span{})
			}
			switch {
			case base == "Ptr" && len(args) == 1:
				return l.c.checked.InternPtr(l.resolveType(ip, args[0], tparams))
			case base == "Slice" && len(args) == 1:
				return l.c.checked.InternSlice(l.resolveType(ip, args[0], tparams))
			}
		}
	}
	if tparams != nil {
		if tp, ok := tparams[name]; ok {
			return tp
		}
	}
	if pt := LookupPrimitive(name); pt != nil {
		return pt
	}
	if path, base := splitQualified(name); path != "" {
		if dep := l.byPath[path]; dep != nil {
			if t, ok := dep.types[base]; ok {
				return t
			}
		}
		return Invalid
	}
	if t, ok := ip.types[name]; ok {
		return t
	}
	return Invalid
}

func (l *ifaceLoader) decodeFn(iface *pkg.Interface, ip *importedPkg, fi pkg.FnIface, owner *Type, trait *TraitInfo) *FnSig {
	tps, tpMap := decodeTypeParams(fi.TypeParams, func(name string) *TraitInfo { return l.resolveTrait(ip, name) }, false)
	params := make([]ParamInfo, 0, len(fi.Params))
	for _, p := range fi.Params {
		pt := l.resolveParam(ip, p.Mode, p.Type, tpMap)
		if p.IsSelf && owner != nil {
			pt = owner
		}
		params = append(params, ParamInfo{Mode: p.Mode, IsSelf: p.IsSelf, Name: p.Name, Type: pt})
	}
	ret := l.resolveType(ip, fi.Return, tpMap)
	var place *Type
	if fi.Borrow && ret.Kind == KindPtr {
		place = ret.Elem
	}
	traitName, traitPkg := "", ""
	if trait != nil {
		traitName, traitPkg = trait.Name, trait.PkgPath
	}
	return &FnSig{
		Borrow:     fi.Borrow,
		View:       fi.View,
		PlaceType:  place,
		PkgPath:    iface.PkgPath,
		Pub:        true,
		Unsafe:     fi.Unsafe,
		Panics:     fi.Panics,
		IsExtern:   fi.Extern,
		Name:       fi.Name,
		OwnerType:  owner,
		TraitName:  traitName,
		TraitPkg:   traitPkg,
		DeclID:     ast.NoDecl,
		TypeParams: tps,
		Params:     params,
		Return:     ret,
	}
}

func (l *ifaceLoader) resolvePackage(iface *pkg.Interface) {
	ip := l.byPath[iface.PkgPath]
	resolveType := func(name string, tparams map[string]*Type) *Type {
		return l.resolveType(ip, name, tparams)
	}
	resolveTrait := func(name string) *TraitInfo {
		return l.resolveTrait(ip, name)
	}

	for _, g := range iface.Generics {
		l.c.checked.ImportedGenerics[g.Sym] = &ImportedGeneric{GenericIface: g, resolveType: resolveType, resolveTrait: resolveTrait}
	}

	for _, t := range iface.Templates {
		tm := ip.templates[t.Name]
		tm.inferred, tm.Lacks = make(map[string][]*TraitInfo), t.Lacks
		tm.defaults = make(map[string]*pkg.ConstValue, len(t.Defaults))
		for _, d := range t.Defaults {
			tm.defaults[d.Name] = d.Decode()
		}
		for _, inf := range t.Inferred {
			tr := l.resolveTrait(ip, inf.Trait)
			if tr == nil {
				continue
			}
			var bounds []*TraitInfo
			for _, b := range inf.Bounds {
				bounds = append(bounds, l.resolveTrait(ip, b))
			}
			tm.inferred[tr.Key()] = bounds
		}
	}

	for _, s := range iface.Structs {
		st := ip.types[s.Name]
		for _, f := range s.Fields {
			fi := FieldInfo{Pub: f.Pub, Name: f.Name, Type: l.resolveType(ip, f.Type, nil)}
			if f.Default != nil {
				fi.Default = f.Default.Decode()
			}
			st.Fields = append(st.Fields, fi)
		}
		for _, m := range s.Methods {
			st.Methods[m.Name] = l.decodeFn(iface, ip, m, st, nil)
		}
	}
	for _, en := range iface.Enums {
		et := ip.types[en.Name]
		for _, v := range en.Variants {
			var payload *Type
			if v.Payload != "" {
				payload = l.resolveType(ip, v.Payload, nil)
			}
			et.Variants = append(et.Variants, VariantInfo{Name: v.Name, Payload: payload})
		}
		for _, m := range en.Methods {
			et.Methods[m.Name] = l.decodeFn(iface, ip, m, et, nil)
		}
	}
	for _, tr := range iface.Traits {
		ti := ip.traits[tr.Name]
		for _, m := range tr.Methods {
			ti.Methods = append(ti.Methods, l.decodeFn(iface, ip, m, nil, ti))
		}
	}
	for _, f := range iface.Fns {
		ip.fns[f.Name] = l.decodeFn(iface, ip, f, nil, nil)
	}
	for _, k := range iface.Consts {
		if t, v := l.resolveType(ip, k.Type, nil), k.Decode(); t != nil && t != Invalid && v != nil {
			ip.consts[k.Name] = &Constant{Type: t, Value: v}
		}
	}
	for _, imp := range iface.Impls {
		tr := l.resolveTrait(ip, imp.Trait)
		tgt := l.resolveType(ip, imp.Target, nil)
		if tr == nil || tgt == Invalid {
			continue
		}
		methods := make(map[string]*FnSig)
		for _, m := range imp.Methods {
			methods[m.Name] = l.decodeFn(iface, ip, m, tgt, tr)
		}
		if imp.Synthesized {
			for _, m := range tr.Methods {
				methods[m.Name] = l.c.synthesizedSig(tr, m, tgt, diag.Span{})
				methods[m.Name].PkgPath = iface.PkgPath
			}
		}
		key := TraitImplKey{Trait: tr.Key(), Target: tgt.String()}
		if _, exists := l.c.checked.TraitImpls[key]; !exists {
			l.c.checked.addImpl(key, &TraitImpl{
				PkgPath:     iface.PkgPath,
				Trait:       tr,
				Target:      tgt,
				Methods:     methods,
				Synthesized: imp.Synthesized,
				Imported:    true,
			})
		}
	}
}

// loadTemplate parses the source of a generic struct that another package exports.
func (c *Checker) loadTemplate(t pkg.TemplateIface, ip *importedPkg, fs *diag.FileSet) *Template {
	src := fs.AddExcerpts(t.Source)
	file := parser.Parse(src.ID, lexer.Scan(src, c.diags), c.diags)
	tm := &Template{Name: t.Name, Pub: true, Copy: t.IsCopy, src: file, pkgPath: ip.path, home: ip}
	for _, did := range file.Top {
		if d := file.Decls[did]; d.Kind == ast.DeclStruct || d.Kind == ast.DeclEnum {
			tm.decl, tm.params, tm.Enum = did, d.TypeParams, d.Kind == ast.DeclEnum
		} else {
			tm.impls = append(tm.impls, did)
		}
	}
	return tm
}

// signatureExcerpt is the source of declaration id without its method bodies, which are compiled where they are
// declared (D3), and without the defaults of its fields, whose values the interface has. An array length is given by its
// value, since the expression may go through what is private, such as a field of a constant. Its line is not recorded: an
// edit above it must not change the interface.
func (cf *CheckedFile) signatureExcerpt(fs *diag.FileSet, id ast.DeclID) diag.Excerpt {
	file := cf.File
	d := file.Decls[id]
	x := fs.Excerpt(d.Span)
	pad := len(x.Text) - (d.Span.End - d.Span.Start)
	var sb strings.Builder
	at := d.Span.Start
	sb.WriteString(x.Text[:pad])
	// cut leaves out sp, and has text in its place.
	cut := func(sp diag.Span, text string) {
		sb.WriteString(x.Text[pad+at-d.Span.Start : pad+sp.Start-d.Span.Start])
		sb.WriteString(text)
		at = sp.End
	}
	var cutLens func(tid ast.TypeID)
	cutLens = func(tid ast.TypeID) {
		if tid == ast.NoType {
			return
		}
		te := file.Types[tid]
		for _, a := range te.Args {
			cutLens(a)
		}
		switch te.Kind {
		case ast.TypeFn, ast.TypeCFn:
			cutLens(te.ReturnType)
		case ast.TypeArray:
			if n, ok := cf.arrayLens[tid]; ok {
				cut(te.LenSpan, " "+strconv.FormatInt(n, 10))
			}
		}
	}
	for _, v := range d.Variants {
		cutLens(v.Payload)
	}
	for _, f := range d.Fields {
		cutLens(f.Type)
		if f.Default != ast.NoExpr {
			cut(diag.Span{Start: file.Types[f.Type].Span.End, End: file.Exprs[f.Default].Span.End}, "")
		}
	}
	for _, a := range d.TargetArgs {
		cutLens(a)
	}
	for _, mid := range d.Methods {
		m := file.Decls[mid]
		for _, p := range m.Params {
			cutLens(p.Type)
		}
		cutLens(m.ReturnType)
		if m.Body != ast.NoStmt {
			stub := "{}"
			if m.Panics { // calls depend on it (FnSig.CallLine)
				stub = "{ panic() }"
			}
			cut(file.Stmts[m.Body].Span, stub)
		}
	}
	sb.WriteString(x.Text[pad+at-d.Span.Start:])
	return diag.Excerpt{File: x.File, Line: 1, Text: sb.String()}
}

// ImportedGeneric is a generic function of another package, which a release build makes a version of per type.
type ImportedGeneric struct {
	pkg.GenericIface
	resolveType  func(name string, tparams map[string]*Type) *Type
	resolveTrait func(name string) *TraitInfo
}

// decodeTypeParams converts interface type parameters into Type nodes. If strict is true, an unresolvable
// bound aborts and returns (nil, nil).
func decodeTypeParams(in []pkg.TypeParamIface, resolveTrait func(string) *TraitInfo, strict bool) ([]*Type, map[string]*Type) {
	var tps []*Type
	tpMap := make(map[string]*Type, len(in))
	for i, p := range in {
		var bounds []*TraitInfo
		for _, b := range append([]string{p.Bound}, p.More...) {
			if b == "" {
				continue
			}
			tr := resolveTrait(b)
			if tr == nil {
				if strict {
					return nil, nil
				}
				continue
			}
			bounds = append(bounds, tr)
		}
		bounds, send := splitSendable(bounds)
		tp := &Type{Kind: KindTypeParam, Name: p.Name, TypeParamIndex: i, Bounds: bounds, Sendable: send}
		tps = append(tps, tp)
		tpMap[p.Name] = tp
	}
	return tps, tpMap
}

// TypeParams are its type parameters, or nil if this package cannot name the traits that bound them.
func (g *ImportedGeneric) TypeParams() []*Type {
	tps, _ := decodeTypeParams(g.Params, g.resolveTrait, true)
	return tps
}

// Resolve gives the types that names, which it calls a function with, stand for when its type parameters are targs. It
// gives nil if this package cannot name one of them.
func (g *ImportedGeneric) Resolve(names []string, targs []*Type) []*Type {
	bound := make(map[string]*Type, len(targs))
	for i, p := range g.Params {
		bound[p.Name] = targs[i]
	}
	ts := make([]*Type, len(names))
	for i, n := range names {
		if ts[i] = g.resolveType(n, bound); mentionsInvalid(ts[i]) {
			return nil
		}
	}
	return ts
}

func mentionsInvalid(t *Type) bool {
	return anyType(t, func(x *Type) bool { return x == Invalid })
}

// encodeTrait names trait tr in the interface of package pkgPath.
func encodeTrait(pkgPath string, tr *TraitInfo) string {
	if tr.PkgPath == pkgPath {
		return tr.Name
	}
	return tr.Key()
}

// EncodeTypeParam describes type parameter tp in the interface of package pkgPath.
func EncodeTypeParam(pkgPath string, tp *Type) pkg.TypeParamIface {
	tpi := pkg.TypeParamIface{Name: tp.Name}
	for i, b := range tp.Bounds {
		if i == 0 {
			tpi.Bound = encodeTrait(pkgPath, b)
		} else {
			tpi.More = append(tpi.More, encodeTrait(pkgPath, b))
		}
	}
	if tp.Sendable {
		if tpi.Bound == "" {
			tpi.Bound = "Sendable"
		} else {
			tpi.More = append(tpi.More, "Sendable")
		}
	}
	return tpi
}

// MentionType notes in iface the packages that the name of t, or the bounds of a type parameter, names something of.
func MentionType(iface *pkg.Interface, t *Type) {
	walkType(t, func(x *Type) {
		iface.Mention(x.PkgPath)
		iface.Mention(x.OriginPkg)
		for _, b := range x.Bounds {
			iface.Mention(b.PkgPath)
		}
	})
}

// mentionSource notes in iface the packages that x, the source of an exported generic type, may name something of: those
// imported under a name in it, and those with a trait of that name, since a trait can be written without its package.
func (cf *CheckedFile) mentionSource(iface *pkg.Interface, x diag.Excerpt) {
	for _, tok := range lexer.Scan(diag.NewFileSet().AddFile(x.File, []byte(x.Text)), &diag.Bag{}) {
		if tok.Kind != lexer.Ident {
			continue
		}
		if ip := cf.imported[tok.Text]; ip != nil {
			iface.MentionImport(ip.path)
		}
		if tr := cf.Traits[tok.Text]; tr != nil {
			iface.MentionImport(tr.PkgPath)
		}
	}
}

// BuildInterface extracts the `.iface` summary of all `pub` items from a checked package.
func BuildInterface(pkgPath string, cf *CheckedFile, fs *diag.FileSet) *pkg.Interface {
	iface := &pkg.Interface{PkgPath: pkgPath}

	traitRef := func(tr *TraitInfo) string {
		iface.Mention(tr.PkgPath)
		return encodeTrait(pkgPath, tr)
	}
	typeRef := func(t *Type) string {
		MentionType(iface, t)
		return t.String()
	}
	var encodeConst func(name string, t *Type, v *pkg.ConstValue) pkg.ConstIface
	encodeConst = func(name string, t *Type, v *pkg.ConstValue) pkg.ConstIface {
		// A constant re-exported from another package may contain fields of types private to that package.
		typ := v.Type
		if t != Invalid {
			typ = typeRef(t)
		}
		if v.Fields == nil {
			return pkg.EncodeConst(name, typ, v)
		}
		fields := make([]pkg.ConstIface, len(v.Fields))
		for i, f := range v.Fields {
			fields[i] = encodeConst(f.Name, constFieldType(t, f.Name), f.Value)
		}
		return pkg.ConstIface{Name: name, Type: typ, Fields: fields}
	}

	for _, tm := range cf.Templates {
		if !tm.Pub {
			continue
		}
		ti := pkg.TemplateIface{Name: tm.Name, IsCopy: tm.Copy, Lacks: tm.Lacks}
		for _, id := range append([]ast.DeclID{tm.decl}, tm.impls...) {
			x := cf.signatureExcerpt(fs, id)
			cf.mentionSource(iface, x)
			ti.Source = append(ti.Source, x)
		}
		for _, gi := range tm.Inferred {
			inf := pkg.InferredIface{Trait: traitRef(gi.Trait)}
			for _, b := range gi.Params[0].Bounds {
				inf.Bounds = append(inf.Bounds, traitRef(b))
			}
			ti.Inferred = append(ti.Inferred, inf)
		}
		for _, f := range tm.Self.Fields {
			if v := tm.defaults[f.Name]; f.Pub && v != nil {
				ti.Defaults = append(ti.Defaults, encodeConst(f.Name, f.Type, v))
			}
		}
		iface.Templates = append(iface.Templates, ti)
	}

	encodeFn := func(sig *FnSig) pkg.FnIface {
		var tps []pkg.TypeParamIface
		for _, tp := range sig.TypeParams {
			MentionType(iface, tp)
			tps = append(tps, EncodeTypeParam(pkgPath, tp))
		}
		var params []pkg.ParamIface
		for _, p := range sig.Params {
			params = append(params, pkg.ParamIface{
				Mode:   p.Mode,
				IsSelf: p.IsSelf,
				Name:   p.Name,
				Type:   typeRef(p.Type),
			})
		}
		return pkg.FnIface{
			Name:       sig.Name,
			TypeParams: tps,
			Params:     params,
			Return:     typeRef(sig.Return),
			Unsafe:     sig.Unsafe,
			Panics:     sig.Panics,
			Extern:     sig.IsExtern,
			Borrow:     sig.Borrow,
			View:       sig.View,
		}
	}

	// A type's pub methods, in order of name.
	pubMethods := func(t *Type) []pkg.FnIface {
		var methods []pkg.FnIface
		for _, name := range slices.Sorted(maps.Keys(t.Methods)) {
			if m := t.Methods[name]; m.Pub {
				methods = append(methods, encodeFn(m))
			}
		}
		return methods
	}

	for _, t := range cf.TypeOrder {
		if !t.Pub || t.PkgPath != pkgPath {
			continue
		}
		switch t.Kind {
		case KindStruct:
			si := pkg.StructIface{
				Name:        t.Name,
				IsCopy:      t.IsCopy,
				HasDrop:     t.HasDrop,
				DropsParts:  t.partsNeedDrop(),
				Lacks:       t.Lacks,
				NotSendable: whyNotSendable(t),

				ConstEligible:     t.isConst(),
				ConstStructuralEq: cf.hasConstEq(t),
			}
			for _, f := range t.Fields {
				fi := pkg.FieldIface{Pub: f.Pub, Name: f.Name, Type: typeRef(f.Type)}
				if f.Pub && f.Default != nil {
					k := encodeConst(f.Name, f.Type, f.Default)
					fi.Default = &k
				}
				si.Fields = append(si.Fields, fi)
			}
			si.Methods = pubMethods(t)
			iface.Structs = append(iface.Structs, si)
		case KindEnum:
			ei := pkg.EnumIface{
				Name:        t.Name,
				IsCopy:      t.IsCopy,
				HasDrop:     t.HasDrop,
				DropsParts:  t.partsNeedDrop(),
				Lacks:       t.Lacks,
				NotSendable: whyNotSendable(t),
			}
			for _, v := range t.Variants {
				pName := ""
				if v.Payload != nil {
					pName = typeRef(v.Payload)
				}
				ei.Variants = append(ei.Variants, pkg.VariantIface{Name: v.Name, Payload: pName})
			}
			ei.Methods = pubMethods(t)
			iface.Enums = append(iface.Enums, ei)
		}
	}

	for _, tr := range cf.TraitOrder {
		if !tr.Pub || tr.PkgPath != pkgPath {
			continue
		}
		ti := pkg.TraitIface{Name: tr.Name}
		for _, m := range tr.Methods {
			ti.Methods = append(ti.Methods, encodeFn(m))
		}
		iface.Traits = append(iface.Traits, ti)
	}

	for _, did := range cf.File.Top {
		d := cf.File.Decls[did]
		if k := cf.Consts[d.Name]; d.Kind == ast.DeclConst && d.Pub && k != nil {
			iface.Consts = append(iface.Consts, encodeConst(d.Name, k.Type, k.Value))
		}
		if (d.Kind != ast.DeclFn && d.Kind != ast.DeclExternFn) || !d.Pub {
			continue
		}
		if sig := cf.DeclSigs[did]; sig != nil {
			iface.Fns = append(iface.Fns, encodeFn(sig))
		}
	}

	for _, imp := range cf.TraitImplOrder {
		if imp.Imported || imp.IsBuiltin || imp.PkgPath != pkgPath {
			continue
		}
		if !imp.Target.Pub && imp.Target.PkgPath != "" || imp.Target.InstArgs != nil {
			continue // importers add the impls of a generic struct to the instances they create
		}
		ii := pkg.ImplIface{
			Trait:       traitRef(imp.Trait),
			Target:      typeRef(imp.Target),
			Synthesized: imp.Synthesized,
		}
		for _, tm := range imp.Trait.Methods {
			if m := imp.Methods[tm.Name]; m != nil && !imp.Synthesized {
				ii.Methods = append(ii.Methods, encodeFn(m))
			}
		}
		iface.Impls = append(iface.Impls, ii)
	}

	return iface
}

// cutMode takes a leading `inout ` or `sink ` off a type's name: the mode of a parameter, or how a callable is called.
func cutMode(s string) (ast.ParamMode, string) {
	for _, m := range []ast.ParamMode{ast.ModeInout, ast.ModeSink} {
		if rest, ok := strings.CutPrefix(s, m.String()+" "); ok {
			return m, rest
		}
	}
	return ast.ModeLet, s
}

// splitTypeArgs splits "A, Result<B, C>" at the top-level commas.
func splitTypeArgs(s string) []string {
	var out []string
	depth, start := 0, 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '<', '(', '[':
			depth++
		case '>', ')', ']':
			if s[i] == '>' && i > 0 && s[i-1] == '-' {
				continue // the arrow of a fn type
			}
			depth--
		case ',':
			if depth == 0 {
				out = append(out, strings.TrimSpace(s[start:i]))
				start = i + 1
			}
		}
	}
	return append(out, strings.TrimSpace(s[start:]))
}

// splitFnName splits the canonical name "fn(params) -> ret" at the parenthesis that closes the
// parameter list; either side may itself contain fn types.
func splitFnName(name string) (params, ret string, ok bool) {
	if !strings.HasPrefix(name, "fn(") {
		return "", "", false
	}
	depth := 0
	for i := 2; i < len(name); i++ {
		switch name[i] {
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				ret, ok = strings.CutPrefix(name[i+1:], " -> ")
				return name[3:i], ret, ok
			}
		}
	}
	return "", "", false
}

// lastTopLevelSemi returns the byte offset of the last ';' in s at bracket/paren/angle depth 0, or -1.
func lastTopLevelSemi(s string) int {
	depth, pos := 0, -1
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '<', '(', '[':
			depth++
		case '>', ')', ']':
			if s[i] == '>' && i > 0 && s[i-1] == '-' {
				continue
			}
			depth--
		case ';':
			if depth == 0 {
				pos = i
			}
		}
	}
	return pos
}

// name. Type arguments may contain further qualified names, so only the part before them counts.
func splitQualified(name string) (path, base string) {
	if strings.HasPrefix(name, "[") {
		return "", name
	}
	head := name
	if lt := strings.IndexByte(name, '<'); lt >= 0 {
		head = name[:lt]
	}
	if dot := strings.LastIndexByte(head, '.'); dot >= 0 {
		return name[:dot], name[dot+1:]
	}
	return "", name
}
