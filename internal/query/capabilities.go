package query

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"aster-lang/internal/ast"
	"aster-lang/internal/diag"
	"aster-lang/internal/driver"
	"aster-lang/internal/pkg"
	"aster-lang/internal/semantic"
	"aster-lang/internal/types"
)

// Capability is something that [allow] would have to list for an external package, and that a function may use.
type Capability struct {
	Name string   // pkg.Unsafe, or the entry of `restricted`
	Path []string // the functions that lead to it, from the one asked about to the one that has it
	At   diag.Range
}

// Unresolved is a call that may use more, since what it calls is not known.
type Unresolved struct {
	In   string // the function with the call
	Text string
	At   diag.Range
}

// Capabilities is what a function may use, by itself or through the calls that the checker resolved.
type Capabilities struct {
	Of         *Symbol
	Found      []Capability
	Unresolved []Unresolved
}

// Capabilities follows the calls from the function called name.
//
// A function value or a type argument is known where it is made, not where it is called. So a closure counts for the function
// that it is written in, and a function that is named without a call for the one that names it. The methods of a type argument
// count for the call that gives it. What is left is what the function asked about gets from its own caller: its type
// parameters, and the function values in its parameters. Calls of those are the unresolved ones.
func (ix *Index) Capabilities(name string) (*Capabilities, Unchecked, error) {
	sym, err := ix.one(name, isFunction)
	if err != nil {
		_, u := ix.Symbols(name)
		return nil, u, err
	}
	t := newTracer(ix)
	root := fn{sym.pkg, sym.decl}
	t.root = root
	open := false
	if sig := t.sig(root); sig != nil {
		open = slices.ContainsFunc(sig.Params, func(p types.ParamInfo) bool { return holdsCallable(p.Type, nil) })
	}
	t.visit(call{to: root, open: open}, nil)
	for len(t.queue) > 0 {
		s := t.queue[0]
		t.queue = t.queue[1:]
		t.follow(s)
	}
	res := &Capabilities{Of: sym, Found: t.found, Unresolved: t.unresolved}
	slices.SortFunc(res.Found, func(a, b Capability) int {
		if (a.Name == pkg.Unsafe) != (b.Name == pkg.Unsafe) {
			return map[bool]int{true: -1, false: 1}[a.Name == pkg.Unsafe]
		}
		return strings.Compare(a.Name, b.Name)
	})
	slices.SortFunc(res.Unresolved, func(a, b Unresolved) int { return cmp.Or(compareRanges(a.At, b.At), strings.Compare(a.Text, b.Text)) })
	res.Unresolved = slices.Compact(res.Unresolved)
	return res, t.unchecked, nil
}

// fn is a declaration of a function or method.
type fn struct {
	pkg  *driver.WorkspacePackage
	decl ast.DeclID
}

// call is an edge of the call graph. open says that a function value from the caller of the root may go along.
type call struct {
	to   fn
	at   diag.Span
	open bool
}

// step is a function that was reached, and how.
type step struct {
	fn
	open bool
	from *step
}

type typeKey struct {
	pkg     *driver.WorkspacePackage // nil for a type or trait of the language
	name    string
	localID int
}

type implKey struct{ trait, target typeKey }

type memberKey struct {
	pkg                *driver.WorkspacePackage
	owner, trait, name string
}

// body is what a function has in it, without the functions declared inside.
type body struct {
	exprs []ast.ExprID
	stmts []ast.StmtID
}

type tracer struct {
	ix         *Index
	root       fn
	names      map[fn]string
	members    map[memberKey]ast.DeclID
	impls      map[implKey][]fn
	bodies     map[*driver.WorkspacePackage]map[ast.DeclID]*body
	seen       map[fn]bool // true if it was reached with open too
	queue      []*step
	found      []Capability
	unresolved []Unresolved
	unchecked  Unchecked
}

func newTracer(ix *Index) *tracer {
	t := &tracer{
		ix: ix, names: make(map[fn]string), members: make(map[memberKey]ast.DeclID), impls: make(map[implKey][]fn),
		bodies: make(map[*driver.WorkspacePackage]map[ast.DeclID]*body), seen: make(map[fn]bool),
	}
	for _, s := range ix.symbols {
		if s.decl == ast.NoDecl {
			continue
		}
		f := fn{s.pkg, s.decl}
		t.names[f] = s.Name
		sig := t.sig(f)
		if sig == nil {
			continue
		}
		key := memberKey{pkg: s.pkg, trait: sig.TraitName, name: sig.Name}
		if sig.OwnerType != nil {
			key.owner = semantic.TypeName(sig.OwnerType)
		}
		t.members[key] = s.decl
		if sig.TraitName != "" {
			impl := implKey{t.traitKey(s.pkg, sig.TraitPkg, sig.TraitName), t.typeKey(s.pkg, sig.OwnerType)}
			t.impls[impl] = append(t.impls[impl], f)
		}
	}
	return t
}

func (t *tracer) sig(f fn) *types.FnSig {
	if cf := f.pkg.Analysis.Checked; cf != nil {
		return cf.DeclSigs[f.decl]
	}
	return nil
}

func (t *tracer) name(f fn) string {
	if name := t.names[f]; name != "" {
		return name
	}
	return f.pkg.Name + "." + f.pkg.Analysis.AST.Decls[f.decl].Name // declared in a function
}

func (t *tracer) traitKey(from *driver.WorkspacePackage, path, name string) typeKey {
	if path == "" {
		return typeKey{name: name}
	}
	return typeKey{pkg: t.ix.ws.Imported(from, path), name: name}
}

func (t *tracer) typeKey(from *driver.WorkspacePackage, typ *types.Type) typeKey {
	key := typeKey{name: semantic.TypeName(typ), localID: max(typ.LocalID, typ.OriginLocalID)}
	if path := semantic.TypePkg(typ); path != "" {
		key.pkg = t.ix.ws.Imported(from, path)
	}
	return key
}

// declOf finds the declaration of a function that p calls. A method that the compiler writes has none.
func (t *tracer) declOf(p *driver.WorkspacePackage, sig *types.FnSig) (fn, bool) {
	if sig.Generic != nil {
		sig = sig.Generic
	}
	owner := p
	if sig.PkgPath != "" {
		owner = t.ix.ws.Imported(p, sig.PkgPath)
	}
	if owner == nil {
		return fn{}, false
	}
	if owner == p && sig.LocalID > 0 {
		return fn{p, sig.DeclID}, true
	}
	key := memberKey{pkg: owner, trait: sig.TraitName, name: sig.Name}
	if sig.OwnerType != nil {
		key.owner = semantic.TypeName(sig.OwnerType)
	}
	id, ok := t.members[key]
	return fn{owner, id}, ok
}

// visit notes that a call was found in from, or that the search starts at c.
func (t *tracer) visit(c call, from *step) {
	open, seen := t.seen[c.to]
	if seen && (open || !c.open) {
		return
	}
	t.seen[c.to] = c.open
	s := &step{fn: c.to, open: c.open, from: from}
	t.queue = append(t.queue, s)
	if entry := c.to.pkg.RestrictedBy; entry != "" {
		if from == nil {
			t.capability(entry, s, t.nameSpan(c.to), c.to.pkg)
		} else {
			t.capability(entry, s, c.at, from.pkg)
		}
	}
}

func (t *tracer) nameSpan(f fn) diag.Span {
	d := f.pkg.Analysis.AST.Decls[f.decl]
	return semantic.IdentSpan(f.pkg.Analysis.FileSet, d.Span, d.Name)
}

// capability notes that s has a capability. The functions are visited in the order of their distance from the root, so the
// first way to it is the shortest.
func (t *tracer) capability(name string, s *step, at diag.Span, in *driver.WorkspacePackage) {
	if slices.ContainsFunc(t.found, func(c Capability) bool { return c.Name == name }) {
		return
	}
	var path []string
	for ; s != nil; s = s.from {
		path = append(path, t.name(s.fn))
	}
	slices.Reverse(path)
	t.found = append(t.found, Capability{Name: name, Path: path, At: in.Analysis.FileSet.Range(at)})
}

// bodyOf returns what is in a function.
func (t *tracer) bodyOf(f fn) *body {
	bodies := t.bodies[f.pkg]
	if bodies == nil {
		bodies = bodiesOf(f.pkg.Analysis.AST)
		t.bodies[f.pkg] = bodies
	}
	if b := bodies[f.decl]; b != nil {
		return b
	}
	return &body{}
}

func bodiesOf(file *ast.File) map[ast.DeclID]*body {
	bodies := make(map[ast.DeclID]*body)
	var fns []ast.DeclID
	for i, d := range file.Decls {
		if d.Kind == ast.DeclFn && d.Body != ast.NoStmt {
			fns = append(fns, ast.DeclID(i))
			bodies[ast.DeclID(i)] = &body{}
		}
	}
	start := func(id ast.DeclID) int { return file.Decls[id].Span.Start }
	slices.SortFunc(fns, func(a, b ast.DeclID) int { return start(a) - start(b) })
	enclosing := func(sp diag.Span) *body {
		i, _ := slices.BinarySearchFunc(fns, sp.Start+1, func(id ast.DeclID, at int) int { return start(id) - at })
		for i--; i >= 0; i-- { // the last one to start before sp that has not ended, which is the innermost
			if file.Decls[fns[i]].Span.End > sp.Start {
				return bodies[fns[i]]
			}
		}
		return nil
	}
	for i, e := range file.Exprs {
		if b := enclosing(e.Span); b != nil {
			b.exprs = append(b.exprs, ast.ExprID(i))
		}
	}
	for i, s := range file.Stmts {
		if b := enclosing(s.Span); b != nil {
			b.stmts = append(b.stmts, ast.StmtID(i))
		}
	}
	return bodies
}

// follow looks at one function, and goes on with those that it calls.
func (t *tracer) follow(s *step) {
	t.unchecked.add(s.pkg)
	cf := s.pkg.Analysis.Checked
	if cf == nil {
		return
	}
	d := cf.File.Decls[s.decl]
	b := t.bodyOf(s.fn)
	// [allow] never asks about std, which comes with the compiler.
	if s.pkg.SourceBase != "std" {
		if d.Unsafe || d.Kind == ast.DeclExternFn {
			t.capability(pkg.Unsafe, s, t.nameSpan(s.fn), s.pkg)
		}
		for _, sid := range b.stmts {
			if st := cf.File.Stmts[sid]; st.Unsafe {
				t.capability(pkg.Unsafe, s, st.Span, s.pkg)
				break
			}
		}
	}
	if d.Kind == ast.DeclFn && d.Body == ast.NoStmt {
		t.unknown(s, t.nameSpan(s.fn), "a trait's method has no body: which one runs depends on the type")
		return
	}

	w := &walker{tracer: t, step: s, cf: cf}
	for _, eid := range b.exprs {
		w.expr(eid)
	}
	for _, sid := range b.stmts {
		w.stmt(sid)
	}
	if sig := cf.DeclSigs[s.decl]; sig != nil {
		for _, p := range sig.Params {
			if p.Mode == ast.ModeSink {
				w.drop(p.Type, t.nameSpan(s.fn))
			}
		}
	}
	slices.SortStableFunc(w.calls, func(a, b call) int { return a.at.Start - b.at.Start })
	for _, c := range w.calls {
		t.visit(c, s)
	}
}

func (t *tracer) unknown(s *step, at diag.Span, text string) {
	t.unresolved = append(t.unresolved, Unresolved{In: t.name(s.fn), Text: text, At: s.pkg.Analysis.FileSet.Range(at)})
}

// walker collects the calls in one function.
type walker struct {
	*tracer
	step  *step
	cf    *types.CheckedFile
	calls []call
}

func (w *walker) expr(eid ast.ExprID) {
	cf, e := w.cf, w.cf.File.Exprs[eid]
	at := e.Span
	operands := []ast.ExprID{e.LHS, e.RHS}
	if e.Kind == ast.ExprCall {
		callee := cf.File.Exprs[e.LHS]
		at = callee.Span
		operands = e.Args
		if callee.Kind == ast.ExprField {
			operands = append([]ast.ExprID{callee.LHS}, e.Args...)
			at.Start = at.End - len(callee.Text)
		}
	}
	open := w.step.open && slices.ContainsFunc(operands, w.givesCallable)

	if sig := cf.MethodCalls[eid]; sig != nil {
		w.call(sig, cf.GenericCalls[eid], at, open)
	}
	if sig := cf.PkgFnCalls[eid]; sig != nil {
		w.call(sig, cf.GenericCalls[eid], at, open)
	} else if e.Kind == ast.ExprCall && cf.CallableCalls[eid] == nil && cf.CFnCalls[eid] == nil && cf.BuiltinMethods[eid] == "" {
		if callee := cf.File.Exprs[e.LHS]; callee.Kind == ast.ExprIdent {
			if sig := cf.Fns[callee.Text]; sig != nil {
				w.call(sig, cf.GenericCalls[eid], at, open)
			}
		}
	}
	if sig := cf.BorrowIndex[eid]; sig != nil {
		w.call(sig, nil, at, open)
	}
	for _, sig := range []*types.FnSig{cf.NamedCallables[eid], cf.CFnPointers[eid]} {
		if sig != nil {
			w.call(sig, nil, at, false)
		}
	}
	if ref, ok := cf.TraitMethodCalls[eid]; ok && w.isRoot() {
		w.unknown(w.step, at, fmt.Sprintf("calls %s.%s of the type parameter %s", ref.Trait.Name, ref.Method.Name, ref.TypeParam.Name))
	}
	if cf.CFnCalls[eid] != nil {
		w.unknown(w.step, at, "calls through a C function pointer")
	}
	if cf.CallableCalls[eid] != nil && w.step.open && !w.isLocalClosure(e.LHS) {
		w.unknown(w.step, at, fmt.Sprintf("calls the function value `%s`, which may come from the caller", source(w.step.pkg.Analysis.FileSet, cf.File.Exprs[e.LHS].Span)))
	}
	if e.Kind == ast.ExprCall || e.Kind == ast.ExprStructLit {
		if typ := semantic.ExprType(cf, eid); typ != nil && cf.PlaceCall(eid) == nil {
			w.drop(typ, at)
		}
	}
}

func (w *walker) stmt(sid ast.StmtID) {
	s := w.cf.File.Stmts[sid]
	if sig := w.cf.ForEach[sid]; sig != nil {
		w.call(sig, nil, w.cf.File.Exprs[s.Expr].Span, w.step.open && w.givesCallable(s.Expr))
	}
	if sig := w.cf.MatchEq[sid]; sig != nil {
		w.call(sig, nil, w.cf.File.Exprs[s.Expr].Span, w.step.open && w.givesCallable(s.Expr))
	}
	if s.Kind == ast.StmtAssign {
		if typ := semantic.ExprType(w.cf, s.Target); typ != nil {
			w.drop(typ, w.cf.File.Exprs[s.Target].Span)
		}
	}
}

func (w *walker) isRoot() bool { return w.step.fn == w.root }

// givesCallable reports whether an operand may pass on a function value that this function did not make itself.
func (w *walker) givesCallable(eid ast.ExprID) bool {
	if eid == ast.NoExpr || w.cf.File.Exprs[eid].Kind == ast.ExprLambda || w.cf.NamedCallables[eid] != nil || w.cf.CFnPointers[eid] != nil {
		return false
	}
	typ := semantic.ExprType(w.cf, eid)
	return typ != nil && holdsCallable(typ, nil)
}

// isLocalClosure reports whether an expression is a variable that a `let` in this function gives a closure or named function.
func (w *walker) isLocalClosure(eid ast.ExprID) bool {
	file := w.cf.File
	e := file.Exprs[eid]
	if e.Kind != ast.ExprIdent {
		return false
	}
	sp, ok := semantic.LocalBinding(w.step.pkg.Analysis.FileSet, file, e.Text, e.Span.Start)
	return ok && slices.ContainsFunc(w.bodyOf(w.step.fn).stmts, func(sid ast.StmtID) bool {
		s := file.Stmts[sid]
		return s.Kind == ast.StmtLet && s.Name == e.Text && semantic.Contains(s.Span, sp.Start) &&
			semantic.IdentSpan(w.step.pkg.Analysis.FileSet, s.Span, s.Name) == sp && !w.givesCallable(s.Expr)
	})
}

// call notes a call of sig with these type arguments, those of its receiver's type first.
func (w *walker) call(sig *types.FnSig, args []*types.Type, at diag.Span, open bool) {
	generic := sig
	if sig.Generic != nil {
		generic = sig.Generic
	}
	if args == nil {
		args = sig.TypeArgs
	}
	for i, tp := range generic.TypeParams {
		if i < len(args) && args[i] != nil {
			for _, b := range tp.Bounds {
				w.implOf(w.traitKey(w.step.pkg, b.PkgPath, b.Name), args[i], at, nil)
			}
			w.drop(args[i], at)
		}
	}
	if to, ok := w.declOf(w.step.pkg, sig); ok {
		w.calls = append(w.calls, call{to, at, open})
	} else if sig.TraitName != "" && sig.OwnerType != nil {
		w.implOf(w.traitKey(w.step.pkg, sig.TraitPkg, sig.TraitName), sig.OwnerType, at, nil)
	} else {
		w.unknown(w.step, at, fmt.Sprintf("calls %s, whose declaration was not found", sig.Name))
	}
}

// implOf notes that the methods of a trait may be called on a value of type typ.
func (w *walker) implOf(trait typeKey, typ *types.Type, at diag.Span, seen []*types.Type) {
	if typ == nil || slices.Contains(seen, typ) {
		return
	}
	seen = append(seen, typ)
	if typ.Kind == types.KindTypeParam {
		if w.isRoot() {
			w.unknown(w.step, at, fmt.Sprintf("may call the %s methods of the type parameter %s", trait.name, typ.Name))
		}
		return // or else it counts for the call that gives the type
	}
	methods := w.impls[implKey{trait, w.typeKey(w.step.pkg, typ)}]
	if methods == nil { // the compiler writes it, and it calls the impls of the parts
		eachPart(typ, func(part *types.Type) { w.implOf(trait, part, at, seen) })
		return
	}
	open := w.step.open && holdsCallable(typ, nil)
	for _, m := range methods {
		w.calls = append(w.calls, call{m, at, open})
	}
	sig := w.sig(methods[0])
	for i, arg := range sig.OwnerType.InstArgs {
		if arg.Kind != types.KindTypeParam || i >= len(typ.InstArgs) || arg.TypeParamIndex >= len(sig.TypeParams) {
			continue
		}
		for _, b := range sig.TypeParams[arg.TypeParamIndex].Bounds {
			w.implOf(w.traitKey(methods[0].pkg, b.PkgPath, b.Name), typ.InstArgs[i], at, seen)
		}
	}
}

// drop notes that a value of type typ may be dropped.
func (w *walker) drop(typ *types.Type, at diag.Span) { w.dropPart(typ, at, make(map[*types.Type]bool)) }

func (w *walker) dropPart(typ *types.Type, at diag.Span, seen map[*types.Type]bool) {
	if typ == nil || seen[typ] || typ.Kind == types.KindPtr {
		return
	}
	seen[typ] = true
	if typ.Kind == types.KindTypeParam {
		if w.isRoot() {
			w.unknown(w.step, at, fmt.Sprintf("may drop a value of the type parameter %s", typ.Name))
		}
		return
	}
	for _, m := range w.impls[implKey{typeKey{name: "Drop"}, w.typeKey(w.step.pkg, typ)}] {
		w.calls = append(w.calls, call{m, at, w.step.open && holdsCallable(typ, nil)})
	}
	eachPart(typ, func(part *types.Type) { w.dropPart(part, at, seen) })
	for _, arg := range typ.InstArgs { // a Vec<T> has its elements behind a pointer
		w.dropPart(arg, at, seen)
	}
}

// eachPart calls f with the types of what a value holds in place.
func eachPart(t *types.Type, f func(*types.Type)) {
	for _, field := range t.Fields {
		f(field.Type)
	}
	for _, v := range t.Variants {
		f(v.Payload)
	}
	if t.Kind == types.KindArray || t.Kind == types.KindSlice {
		f(t.Elem)
	}
}

// holdsCallable reports whether a value of type t can have a function value in it.
func holdsCallable(t *types.Type, seen map[*types.Type]bool) bool {
	if t == nil || seen[t] {
		return false
	}
	if seen == nil {
		seen = make(map[*types.Type]bool)
	}
	seen[t] = true
	switch t.Kind {
	case types.KindFnLent, types.KindFnOwned, types.KindCFn, types.KindTypeParam, types.KindSelf:
		return true
	case types.KindPtr:
		return holdsCallable(t.Elem, seen)
	}
	found := slices.ContainsFunc(t.InstArgs, func(arg *types.Type) bool { return holdsCallable(arg, seen) })
	eachPart(t, func(part *types.Type) { found = found || holdsCallable(part, seen) })
	return found
}
