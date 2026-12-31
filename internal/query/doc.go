package query

import (
	"fmt"
	"slices"
	"strings"

	"aster-lang/internal/ast"
	"aster-lang/internal/diag"
	"aster-lang/internal/lexer"
	"aster-lang/internal/parser"
	"aster-lang/internal/pkg"
	"aster-lang/internal/semantic"
)

// Doc is the public API of a package, as `aster doc` shows it. It is made from the package's interface alone.
type Doc struct {
	name   string
	consts []docMember
	types  []*docType // and traits
	fns    []docMember
	// foreign are the impls for types of other packages and built-in ones. Those of the same trait are together.
	foreign []*docImpl
}

type docMember struct {
	name string
	text string
	note string // a comment to show after it, or ""
	fn   bool
}

type docType struct {
	name     string
	head     string
	members  []docMember // fields, variants, or the methods of a trait
	trait    bool
	private  bool // it has private fields
	impls    []*docImpl
	inferred []string // traits that it has without an impl
	generic  bool
}

type docImpl struct {
	trait   string // "" if the methods are the type's own
	params  string // `<T: Ord>`
	target  string
	methods []docMember
}

// NewDoc describes a package by its interface. name is what the package is called.
func NewDoc(name string, iface *pkg.Interface) *Doc {
	d := &Doc{name: name}
	for _, k := range iface.Consts {
		text := "pub const " + k.Name + ": " + k.Type
		if v := constText(k); v != "" {
			text += " = " + v
		}
		d.consts = append(d.consts, docMember{name: k.Name, text: text})
	}
	for _, s := range iface.Structs {
		t := &docType{name: s.Name, head: typeAttrs(s.IsCopy, s.Linear) + "pub struct " + s.Name}
		for _, f := range s.Fields {
			if f.Pub {
				t.addField(f.Name, f.Name+": "+f.Type, f.Default)
			} else {
				t.private = true
			}
		}
		d.addType(t, s.Methods)
	}
	for _, e := range iface.Enums {
		t := &docType{name: e.Name, head: typeAttrs(e.IsCopy, e.Linear) + "pub enum " + e.Name}
		for _, v := range e.Variants {
			text := v.Name
			if v.Payload != "" {
				text += "(" + v.Payload + ")"
			}
			t.members = append(t.members, docMember{name: v.Name, text: text})
		}
		d.addType(t, e.Methods)
	}
	for _, tm := range iface.Templates {
		d.types = append(d.types, templateDoc(tm))
	}
	for _, tr := range iface.Traits {
		d.types = append(d.types, &docType{name: tr.Name, head: "pub trait " + tr.Name, trait: true, members: fnDocs(tr.Methods, "")})
	}
	d.fns = fnDocs(iface.Fns, "pub ")
	for _, imp := range iface.Impls {
		if hiddenTrait(imp.Trait, iface) {
			continue
		}
		i := slices.IndexFunc(d.types, func(t *docType) bool { return t.name == imp.Target && !t.trait })
		switch {
		case i < 0:
			d.foreign = append(d.foreign, &docImpl{trait: imp.Trait, target: imp.Target, methods: fnDocs(imp.Methods, "")})
		case imp.Synthesized:
			d.types[i].inferred = append(d.types[i].inferred, imp.Trait)
		default:
			d.types[i].impls = append(d.types[i].impls, &docImpl{trait: imp.Trait, target: imp.Target, methods: fnDocs(imp.Methods, "")})
		}
	}
	return d
}

func (d *Doc) addType(t *docType, methods []pkg.FnIface) {
	if len(methods) > 0 {
		t.impls = append(t.impls, &docImpl{target: t.name, methods: fnDocs(methods, "pub ")})
	}
	d.types = append(d.types, t)
}

func (t *docType) addField(name, text string, def *pkg.ConstIface) {
	m := docMember{name: name, text: "pub " + text}
	if def != nil {
		if v := constText(*def); v != "" {
			m.text += " = " + v
		} else {
			m.note = " // has a default"
		}
	}
	t.members = append(t.members, m)
}

func typeAttrs(isCopy, linear bool) string {
	attrs := ""
	if isCopy {
		attrs += "@copy "
	}
	if linear {
		attrs += "@linear "
	}
	return attrs
}

// hiddenTrait reports whether nobody outside of the package can use an impl of a trait: Drop, whose method cannot be called,
// and private traits of the package. The name has the package in it for a trait of another one.
func hiddenTrait(name string, iface *pkg.Interface) bool {
	switch name {
	case "Eq", "Hash", "Clone", "Sendable":
		return false
	}
	return !strings.Contains(name, ".") && !slices.ContainsFunc(iface.Traits, func(tr pkg.TraitIface) bool { return tr.Name == name })
}

// templateDoc describes a generic type, which an interface has as source.
func templateDoc(tm pkg.TemplateIface) *docType {
	fs, ignored := diag.NewFileSet(), &diag.Bag{}
	src := fs.AddExcerpts(tm.Source)
	file := parser.Parse(src.ID, lexer.Scan(src, ignored), ignored)
	t := &docType{name: tm.Name, generic: true}
	for _, inf := range tm.Inferred {
		t.inferred = append(t.inferred, inf.Trait)
	}
	for _, did := range file.Top {
		decl := file.Decls[did]
		if decl.Kind != ast.DeclImpl {
			t.head = typeAttrs(tm.IsCopy, tm.Linear) + "pub " + head(fs, decl.Span)
			for _, f := range decl.Fields {
				if !f.Pub {
					t.private = true
					continue
				}
				var def *pkg.ConstIface
				if i := slices.IndexFunc(tm.Defaults, func(k pkg.ConstIface) bool { return k.Name == f.Name }); i >= 0 {
					def = &tm.Defaults[i]
				}
				t.addField(f.Name, source(fs, f.Span), def)
			}
			for _, v := range decl.Variants {
				t.members = append(t.members, docMember{name: v.Name, text: source(fs, v.Span)})
			}
			continue
		}
		if decl.TraitName == "Drop" { // private traits are not allowed here
			continue
		}
		imp := &docImpl{trait: decl.TraitName}
		// The text is `impl<...> Trait for Target` or `impl<...> Target`.
		text := strings.TrimPrefix(head(fs, decl.Span), "unsafe ")
		text = strings.TrimPrefix(text, "impl")
		imp.params, text = cutTypeParams(strings.TrimSpace(text))
		if _, target, ok := strings.Cut(text, " for "); ok && decl.TraitName != "" {
			text = target
		}
		imp.target = strings.TrimSpace(text)
		for _, mid := range decl.Methods {
			m := file.Decls[mid]
			if !m.Pub && decl.TraitName == "" {
				continue
			}
			text := head(fs, m.Span)
			if m.Unsafe {
				text = "unsafe " + text
			}
			if m.Pub {
				text = "pub " + text
			}
			imp.methods = append(imp.methods, docMember{name: m.Name, text: text, fn: true})
		}
		if len(imp.methods) > 0 || imp.trait != "" {
			t.impls = append(t.impls, imp)
		}
	}
	return t
}

// cutTypeParams splits `<T: Ord> Vec<T>` after the type parameters.
func cutTypeParams(s string) (params, rest string) {
	depth := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '<':
			depth++
		case '>':
			if depth--; depth == 0 {
				return s[:i+1], s[i+1:]
			}
		}
		if depth == 0 {
			break
		}
	}
	return "", s
}

func fnDocs(fns []pkg.FnIface, pub string) []docMember {
	var out []docMember
	for _, f := range fns {
		out = append(out, docMember{name: f.Name, text: pub + fnText(f), fn: true})
	}
	return out
}

// fnText shows a function as it is declared.
func fnText(f pkg.FnIface) string {
	var sb strings.Builder
	if f.Unsafe {
		sb.WriteString("unsafe ")
	}
	if f.Extern {
		sb.WriteString("extern \"C\" ")
	}
	params, ret := f.Params, f.Return
	switch {
	case f.Borrow: // `borrow [i: usize](self) -> T`, whose interface returns where the T is
		sb.WriteString("borrow [")
		for i, p := range params {
			if !p.IsSelf {
				sb.WriteString(paramText(p))
				params = slices.Concat(params[:i], params[i+1:])
				break
			}
		}
		sb.WriteString("]")
		if elem, ok := strings.CutPrefix(ret, "Ptr<"); ok {
			ret = strings.TrimSuffix(elem, ">")
		}
	case f.View:
		sb.WriteString("borrow " + f.Name)
	default:
		sb.WriteString("fn " + f.Name)
	}
	if len(f.TypeParams) > 0 {
		var tps []string
		for _, tp := range f.TypeParams {
			text := tp.Name
			if tp.Linear {
				text = "@linear " + text
			}
			if tp.Bound != "" {
				text += ": " + strings.Join(append([]string{tp.Bound}, tp.More...), " + ")
			}
			tps = append(tps, text)
		}
		sb.WriteString("<" + strings.Join(tps, ", ") + ">")
	}
	var ps []string
	for _, p := range params {
		ps = append(ps, paramText(p))
	}
	sb.WriteString("(" + strings.Join(ps, ", ") + ")")
	if ret != "unit" {
		sb.WriteString(" -> " + ret)
	}
	return sb.String()
}

func paramText(p pkg.ParamIface) string {
	text := p.Name + ": " + p.Type
	if p.IsSelf {
		text = "self"
	}
	if p.Mode != ast.ModeLet {
		text = p.Mode.String() + " " + text
	}
	return text
}

// constText shows the value of a constant, or is "" for one with a struct in it, whose fields may be private.
func constText(k pkg.ConstIface) string {
	if k.Variant == "" {
		return k.Value
	}
	text := k.Type + "." + k.Variant
	if k.Payload != nil {
		payload := constText(*k.Payload)
		if payload == "" {
			return ""
		}
		text += "(" + payload + ")"
	}
	return text
}

// Text shows all of the package. The methods of a trait's impl are left out, since the trait has them.
func (d *Doc) Text() string {
	parts := []string{"package " + d.name + "\n"}
	add := func(s string) {
		if s != "" {
			parts = append(parts, s)
		}
	}
	add(memberLines(d.consts))
	for _, t := range d.types {
		add(t.text(false))
	}
	add(memberLines(d.fns))
	add(d.foreignText(""))
	if len(parts) == 1 {
		return d.name + " exports nothing\n"
	}
	return strings.Join(parts, "\n")
}

func memberLines(ms []docMember) string {
	var sb strings.Builder
	for _, m := range ms {
		sb.WriteString(m.text + "\n")
	}
	return sb.String()
}

// foreignText lists the impls for types of other packages, on one line for each trait. trait picks one, unless it is "".
func (d *Doc) foreignText(trait string) string {
	var traits []string
	targets := make(map[string][]string)
	for _, imp := range d.foreign {
		if trait != "" && imp.trait != trait {
			continue
		}
		if targets[imp.trait] == nil {
			traits = append(traits, imp.trait)
		}
		targets[imp.trait] = append(targets[imp.trait], imp.target)
	}
	var sb strings.Builder
	for _, tr := range traits {
		fmt.Fprintf(&sb, "impl %s for %s\n", tr, strings.Join(targets[tr], ", "))
	}
	return sb.String()
}

// text shows a type or trait with what belongs to it, and with full the methods of its impls of traits too.
func (t *docType) text(full bool) string {
	var sb strings.Builder
	sb.WriteString(t.head + " {\n")
	for _, m := range t.members {
		comma := ","
		if t.trait {
			comma = ""
		}
		sb.WriteString("    " + m.text + comma + m.note + "\n")
	}
	if t.private {
		sb.WriteString("    // private fields\n")
	}
	sb.WriteString("}\n")
	for _, imp := range t.impls {
		if imp.trait == "" || full && len(imp.methods) > 0 {
			sb.WriteString(imp.text(imp.methods))
		} else {
			sb.WriteString(imp.head() + "\n")
		}
	}
	if len(t.inferred) > 0 {
		sb.WriteString("// has " + strings.Join(t.inferred, ", "))
		if t.generic {
			sb.WriteString(" if its type arguments do")
		}
		sb.WriteString("\n")
	}
	return sb.String()
}

func (imp *docImpl) head() string {
	if imp.trait == "" {
		return "impl" + imp.params + " " + imp.target
	}
	return "impl" + imp.params + " " + imp.trait + " for " + imp.target
}

func (imp *docImpl) text(methods []docMember) string {
	var sb strings.Builder
	sb.WriteString(imp.head() + " {\n")
	for _, m := range methods {
		sb.WriteString("    " + m.text + "\n")
	}
	sb.WriteString("}\n")
	return sb.String()
}

// Symbol shows what is called name in the package: `Vec`, `Vec.push`, `Vec.Eq.eq` for a method of a trait's impl, or `from`. With
// () at its end, it is only for functions and methods. If there is none, the Failure says what there is.
func (d *Doc) Symbol(name string) (string, error) {
	bare, called := strings.CutSuffix(name, "()")
	first, member, isMember := strings.Cut(bare, ".")
	if !isMember {
		var found, all []string
		for _, m := range slices.Concat(d.consts, d.fns) {
			if all = append(all, m.name); m.name == bare && (m.fn || !called) {
				found = append(found, m.text+"\n")
			}
		}
		for _, t := range d.types {
			if all = append(all, t.name); t.name == bare && !called {
				text := t.text(true)
				if t.trait {
					text += d.foreignText(t.name)
				}
				found = append(found, text)
			}
		}
		return foundOr(found, d.name, name, all)
	}
	t := &docType{name: first} // of another package, unless it is found
	if i := slices.IndexFunc(d.types, func(t *docType) bool { return t.name == first }); i >= 0 {
		t = d.types[i]
	} else {
		for _, imp := range d.foreign {
			if semantic.BareName(imp.target) == first {
				t.impls = append(t.impls, imp)
			}
		}
		if t.impls == nil {
			if _, err := d.Symbol(first); err != nil { // which says what there is
				return "", err
			}
		}
	}
	var found, all []string
	for _, m := range t.members {
		if all = append(all, m.name); m.name != member || called && !m.fn {
			continue
		}
		if t.trait {
			found = append(found, t.head+" {\n    "+m.text+"\n}\n")
		} else {
			found = append(found, m.text+m.note+"\n")
		}
	}
	for _, imp := range t.impls {
		var same []docMember
		for _, m := range imp.methods {
			all = append(all, m.name)
			if m.name == member || imp.trait != "" && semantic.BareName(imp.trait)+"."+m.name == member {
				same = append(same, m)
			}
		}
		if same != nil {
			found = append(found, imp.text(same))
		}
	}
	return foundOr(found, d.name+"."+t.name, strings.TrimPrefix(name, first+"."), all)
}

func foundOr(found []string, in, name string, all []string) (string, error) {
	if len(found) > 0 {
		return strings.Join(found, "\n"), nil
	}
	text := fmt.Sprintf("%s has no public %q", in, name)
	if len(all) > 0 {
		slices.Sort(all)
		text += ", but these: " + strings.Join(slices.Compact(all), ", ")
	}
	return "", &Failure{Code: diag.UndefinedName, Text: text}
}
