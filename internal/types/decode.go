package types

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"aster-lang/internal/ast"
	"aster-lang/internal/diag"
	"aster-lang/internal/lexer"
	"aster-lang/internal/parser"
	"aster-lang/internal/pkg"
)

// The compiler writes core.Decode for a type that asks for it, `impl core.Decode for Conf {}`, as Aster code, before
// anything is checked. A value that is read in part has to be dropped where an error ends it, and that is what the
// ownership checker and code generation do for any function. The other methods that the compiler writes only read a value,
// so code generation writes them (codegen/synth.go).
//
// The code has no text in a file. Its place is the empty span where the impl begins, which no position in the source is in.

// writeDecodes adds the methods of the impls in this file that ask for core.Decode.
func (c *Checker) writeDecodes() {
	if c.pkgPath == pkg.Prelude || c.preludeTrait("Decode") == nil {
		return
	}
	types := make(map[string]ast.DeclID)
	for _, did := range c.file.Top {
		if d := c.file.Decls[did]; d.Kind == ast.DeclStruct || d.Kind == ast.DeclEnum {
			types[d.Name] = did
		}
	}
	for _, did := range c.file.Top {
		d := c.file.Decls[did]
		if d.Kind != ast.DeclImpl || len(d.Methods) > 0 || d.TraitName == "" {
			continue
		}
		core, name, ok := strings.Cut(d.TraitName, ".")
		target, declared := types[d.Name]
		if !ok || name != "Decode" || c.imported[core] != c.prelude || !declared || len(d.TargetArgs) != len(c.file.Decls[target].TypeParams) {
			continue
		}
		w := &decodeWriter{file: c.file, impl: d, target: c.file.Decls[target], core: core}
		_, w.ownOption = types["Option"]
		c.file.Decls[did].Methods = []ast.DeclID{w.write()}
	}
}

// decodeWriter puts together one core.Decode.decode. Names that begin with __ in what it writes are replaced: __T and __D
// with a number stand for the type and the default of that field, or the payload of that variant, __U begins a name of the
// source that begins with __ itself, and the others become variables that no source can name.
type decodeWriter struct {
	file      *ast.File
	impl      ast.Decl
	target    ast.Decl
	core      string // what the file calls std/core
	ownOption bool   // Option is a type of this package
	sb        strings.Builder
}

func (w *decodeWriter) line(format string, args ...any) {
	fmt.Fprintf(&w.sb, strings.ReplaceAll(format, "core.", inSource(w.core)+".")+"\n", args...)
}

// inSource is a name of the source as the writer writes it.
func inSource(name string) string {
	if strings.HasPrefix(name, "__") {
		return "__U" + name
	}
	return name
}

func (w *decodeWriter) write() ast.DeclID {
	w.line("fn decode(sink __first: core.Event, __next: inout fn() -> core.Result<core.Event, core.DecodeError>) -> core.Result<Self, core.DecodeError> {")
	if w.target.Kind == ast.DeclStruct {
		w.structBody()
	} else {
		w.enumBody()
	}
	w.line("}")
	return w.parse()
}

func (w *decodeWriter) structBody() {
	name := w.target.Name
	w.line("var __fields = core.Fields.begin(sink __first, %q)", name)
	for i, f := range w.target.Fields {
		init := "core.Option.None"
		switch {
		case f.Default != ast.NoExpr:
			init = fmt.Sprintf("core.Option.Some(__D%d)", i)
		case w.isOption(f.Type):
			init = "core.Option.Some(core.Option.None)"
		}
		w.line("var __f%d: core.Option<__T%d> = "+init, i, i)
	}
	// An exit drops all that there is so far, so the only one is at the end, and the arms are no more than a call.
	w.line("var __more = true")
	w.line("while __more {")
	w.line("match __fields.next(inout __next) {")
	w.line("Option.Some(__name) => { match __name {")
	for i, f := range w.target.Fields {
		w.line("%q => { __fields.read(inout __f%d, inout __next) }", f.Name, i)
	}
	w.line("_ => { __fields.skip(inout __next) }")
	w.line("} }")
	w.line("Option.None => { __more = false }")
	w.line("}")
	w.line("}")
	inits := make([]string, len(w.target.Fields))
	for i, f := range w.target.Fields {
		if f.Default == ast.NoExpr && !w.isOption(f.Type) {
			w.line("__fields.need(__f%d.is_some(), %q)", i, f.Name)
		}
		inits[i] = fmt.Sprintf("%s: __f%d.unwrap()", inSource(f.Name), i)
	}
	w.line("__fields.end()?")
	w.line("return core.Result.Ok(%s { %s })", inSource(name), strings.Join(inits, ", "))
}

func (w *decodeWriter) enumBody() {
	name := w.target.Name
	w.line("let __v = core.read_variant(sink __first, %q, inout __next)?", name)
	w.line("if __v.has_payload {")
	w.line("match __v.name {")
	for i, v := range w.target.Variants {
		if v.Payload != ast.NoType {
			w.line("%q => {", v.Name)
			w.line("var __p: core.Option<__T%d> = core.Option.None", i)
			w.line("core.read_payload(inout __p, inout __next)?")
			w.line("return core.Result.Ok(%s.%s(__p.unwrap()))", inSource(name), inSource(v.Name))
			w.line("}")
		}
	}
	w.line("_ => {}")
	w.line("}")
	w.line("} else {")
	w.line("match __v.name {")
	for _, v := range w.target.Variants {
		if v.Payload == ast.NoType {
			w.line("%q => { return core.Result.Ok(%s.%s) }", v.Name, inSource(name), inSource(v.Name))
		}
	}
	w.line("_ => {}")
	w.line("}")
	w.line("}")
	w.line("return core.Result.Err(core.unknown_variant(__v, %q))", name)
}

// isOption reports whether a field is written as an Option, which a value may leave out.
func (w *decodeWriter) isOption(tid ast.TypeID) bool {
	te := w.file.Types[tid]
	return te.Kind == ast.TypeNamed && te.Name == "Option" && (te.Pkg == w.core || te.Pkg == "" && !w.ownOption)
}

// parse adds what was written to the file.
func (w *decodeWriter) parse() ast.DeclID {
	fs, diags := diag.NewFileSet(), &diag.Bag{}
	toks := lexer.Scan(fs.AddFile("decode", []byte(w.sb.String())), diags)
	at := diag.Span{File: w.impl.Span.File, Start: w.impl.Span.Start, End: w.impl.Span.Start}
	for i := range toks {
		toks[i].Span = at
		if name, ok := strings.CutPrefix(toks[i].Text, "__"); ok && toks[i].Kind == lexer.Ident {
			if source, ok := strings.CutPrefix(name, "U"); ok {
				toks[i].Text = source
			} else {
				toks[i].Text = WrittenName + name
			}
		}
	}
	exprs, types := len(w.file.Exprs), len(w.file.Types)
	id := parser.ParseMethod(w.file, toks, diags)
	if diags.HasErrors() {
		panic(fmt.Sprintf("types: the decode written for %s does not parse: %v\n%s", w.target.Name, diags.Diags, w.sb.String()))
	}
	for i := exprs; i < len(w.file.Exprs); i++ {
		if n, ok := placeholder(w.file.Exprs[i].Text, WrittenName+"D"); ok && w.file.Exprs[i].Kind == ast.ExprIdent {
			w.file.Exprs[i] = w.file.Exprs[w.target.Fields[n].Default]
		}
	}
	for i, end := types, len(w.file.Types); i < end; i++ { // bound adds more
		if n, ok := placeholder(w.file.Types[i].Name, WrittenName+"T"); ok {
			part := w.file.Types[w.partType(n)]
			w.file.Types[i] = w.bound(part)
		}
	}
	w.file.Decls[id].Written = true
	return id
}

func placeholder(name, prefix string) (int, bool) {
	digits, ok := strings.CutPrefix(name, prefix)
	if !ok {
		return 0, false
	}
	n, err := strconv.Atoi(digits)
	return n, err == nil
}

func (w *decodeWriter) partType(i int) ast.TypeID {
	if w.target.Kind == ast.DeclStruct {
		return w.target.Fields[i].Type
	}
	return w.target.Variants[i].Payload
}

// bound is te, a type in the declaration of a generic type, as the impl sees it: with the impl's type arguments for the
// type's parameters.
func (w *decodeWriter) bound(te ast.TypeExpr) ast.TypeExpr {
	if i := typeParam(w.target.TypeParams, te); i >= 0 {
		return w.argument(w.file.Types[w.impl.TargetArgs[i]])
	}
	return w.mapParts(te, w.bound)
}

// argument is te, a type argument that the impl gives, with the names that its own type parameters have in the method.
func (w *decodeWriter) argument(te ast.TypeExpr) ast.TypeExpr {
	if typeParam(w.impl.TypeParams, te) >= 0 {
		te.Name = writtenParam + te.Name
		return te
	}
	return w.mapParts(te, w.argument)
}

// typeParam is the index of the type parameter that te names, or -1.
func typeParam(params []ast.TypeParam, te ast.TypeExpr) int {
	if te.Kind != ast.TypeNamed || te.Pkg != "" {
		return -1
	}
	return slices.IndexFunc(params, func(p ast.TypeParam) bool { return p.Name == te.Name })
}

// mapParts is te with f applied to the types that it is made of.
func (w *decodeWriter) mapParts(te ast.TypeExpr, f func(ast.TypeExpr) ast.TypeExpr) ast.TypeExpr {
	if len(w.target.TypeParams) == 0 {
		return te
	}
	args := make([]ast.TypeID, len(te.Args))
	for i, a := range te.Args {
		args[i] = w.file.AddType(f(w.file.Types[a]))
	}
	te.Args = args
	if te.ReturnType != ast.NoType && (te.Kind == ast.TypeFn || te.Kind == ast.TypeCFn) {
		te.ReturnType = w.file.AddType(f(w.file.Types[te.ReturnType]))
	}
	return te
}

// WrittenName begins the names of the variables in code that the compiler writes. No identifier in the source does.
const WrittenName = "0"

// writtenParam begins the names of the impl's type parameters in such code, which has the types of the fields as the
// declaration of the type has them. A type there may be called what the impl calls a parameter.
const writtenParam = WrittenName + ":"
