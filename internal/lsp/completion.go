package lsp

import (
	"fmt"
	"sort"
	"strings"

	"aster-lang/internal/ast"
	"aster-lang/internal/diag"
	"aster-lang/internal/driver"
	"aster-lang/internal/pkg"
	"aster-lang/internal/semantic"
	"aster-lang/internal/types"
)

func computeCompletion(res *driver.AnalysisResult, docText, targetPath string, pos Position) []CompletionItem {
	textOff := textPosToOffset(docText, pos)
	if textOff < 0 {
		textOff = 0
	}
	if textOff > len(docText) {
		textOff = len(docText)
	}

	// Extract the identifier prefix immediately before the cursor.
	prefixStart := textOff
	for prefixStart > 0 && isIdentByte(docText[prefixStart-1]) {
		prefixStart--
	}
	prefix := docText[prefixStart:textOff]

	// Check whether this is a member completion (`recv.prefix`).
	dotPos := prefixStart - 1
	for dotPos >= 0 && (docText[dotPos] == ' ' || docText[dotPos] == '\t') {
		dotPos--
	}
	if dotPos >= 0 && docText[dotPos] == '.' {
		chain := extractDotChain(docText[:dotPos])
		if len(chain) > 0 {
			items := completeMember(res, targetPath, pos, chain)
			return filterAndSortCompletions(items, prefix)
		}
	}

	// General identifier completion.
	items := completeScope(res, targetPath, pos)
	return filterAndSortCompletions(items, prefix)
}

func isIdentByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_'
}

// extractDotChain extracts a dotted identifier chain immediately before a '.' (e.g. "a.b" -> ["a", "b"]).
func extractDotChain(beforeDot string) []string {
	s := strings.TrimRight(beforeDot, " \t")
	var rev []string
	for len(s) > 0 {
		end := len(s)
		start := end
		for start > 0 && isIdentByte(s[start-1]) {
			start--
		}
		if start == end {
			break
		}
		rev = append(rev, s[start:end])
		s = strings.TrimRight(s[:start], " \t")
		if len(s) > 0 && s[len(s)-1] == '.' {
			s = strings.TrimRight(s[:len(s)-1], " \t")
			continue
		}
		break
	}
	for i, j := 0, len(rev)-1; i < j; i, j = i+1, j-1 {
		rev[i], rev[j] = rev[j], rev[i]
	}
	return rev
}

func completeMember(res *driver.AnalysisResult, targetPath string, pos Position, chain []string) []CompletionItem {
	if res == nil {
		return nil
	}
	var items []CompletionItem

	// 1. Package alias member completion: `io.` or `geometry.Vec2.`
	if len(chain) == 1 && res.Imports != nil {
		if iface, ok := res.Imports[chain[0]]; ok && iface != nil {
			return completePackageIface(iface)
		}
	}
	if len(chain) == 2 && res.Imports != nil {
		if iface, ok := res.Imports[chain[0]]; ok && iface != nil {
			for _, en := range iface.Enums {
				if en.Name == chain[1] {
					for _, v := range en.Variants {
						detail := v.Name
						if v.Payload != "" {
							detail = fmt.Sprintf("%s(%s)", v.Name, v.Payload)
						}
						items = append(items, CompletionItem{Label: v.Name, Kind: CompletionKindEnumMember, Detail: detail})
					}
					for _, m := range en.Methods {
						if !fnIfaceHasSelf(m) {
							items = append(items, CompletionItem{Label: m.Name, Kind: CompletionKindMethod, Detail: formatFnIface(m)})
						}
					}
					return items
				}
			}
			for _, st := range iface.Structs {
				if st.Name == chain[1] {
					for _, m := range st.Methods {
						if !fnIfaceHasSelf(m) {
							items = append(items, CompletionItem{Label: m.Name, Kind: CompletionKindMethod, Detail: formatFnIface(m)})
						}
					}
					return items
				}
			}
		}
	}

	if res.Checked == nil || res.Checked.File == nil {
		return nil
	}
	cf := res.Checked

	// 2. Local enum or struct static completion: `Option.` / `Tier.` / `Vec.`
	if len(chain) == 1 {
		if t := cf.NamedTypes[chain[0]]; t != nil {
			return completeTypeStatic(cf, t)
		}
	}

	// 3. Value receiver completion: resolve root identifier in enclosing scope, then walk fields.
	off, ok := positionToOffset(res.FileSet, cf.File.FileID, targetPath, pos)
	if !ok {
		return nil
	}
	recvType := resolveChainType(res, off, chain)
	if recvType == nil || recvType.Kind == types.KindInvalid {
		return nil
	}
	return completeTypeMembers(cf, recvType)
}

func completePackageIface(iface *pkg.Interface) []CompletionItem {
	var items []CompletionItem
	for _, fn := range iface.Fns {
		items = append(items, CompletionItem{
			Label:  fn.Name,
			Kind:   CompletionKindFunction,
			Detail: formatFnIface(fn),
		})
	}
	for _, st := range iface.Structs {
		items = append(items, CompletionItem{
			Label:  st.Name,
			Kind:   CompletionKindStruct,
			Detail: "pub struct " + st.Name,
		})
	}
	for _, tm := range iface.Templates {
		items = append(items, CompletionItem{
			Label:  tm.Name,
			Kind:   CompletionKindStruct,
			Detail: "pub struct " + tm.Name + "<...>",
		})
	}
	for _, en := range iface.Enums {
		items = append(items, CompletionItem{
			Label:  en.Name,
			Kind:   CompletionKindEnum,
			Detail: "pub enum " + en.Name,
		})
	}
	for _, tr := range iface.Traits {
		items = append(items, CompletionItem{
			Label:  tr.Name,
			Kind:   CompletionKindInterface,
			Detail: "pub trait " + tr.Name,
		})
	}
	for _, c := range iface.Consts {
		items = append(items, CompletionItem{
			Label:  c.Name,
			Kind:   CompletionKindConstant,
			Detail: fmt.Sprintf("pub const %s: %s", c.Name, c.Type),
		})
	}
	return items
}

func completeTypeStatic(cf *types.CheckedFile, t *types.Type) []CompletionItem {
	var items []CompletionItem
	seen := make(map[string]bool)
	if t.Kind == types.KindEnum {
		for _, v := range t.Variants {
			detail := v.Name
			if v.Payload != nil {
				detail = fmt.Sprintf("%s(%s)", v.Name, v.Payload)
			}
			items = append(items, CompletionItem{Label: v.Name, Kind: CompletionKindEnumMember, Detail: detail})
		}
	}
	for _, m := range t.Methods {
		if !m.HasSelf() {
			seen[m.Name] = true
			items = append(items, CompletionItem{Label: m.Name, Kind: CompletionKindMethod, Detail: semantic.FormatFn(m)})
		}
	}
	for _, impl := range cf.TraitImpls {
		if impl.Target != t {
			continue
		}
		for _, m := range cf.Methods(impl) {
			if !m.HasSelf() && !seen[m.Name] {
				seen[m.Name] = true
				items = append(items, CompletionItem{Label: m.Name, Kind: CompletionKindMethod, Detail: semantic.FormatFn(m)})
			}
		}
	}
	return items
}

func completeTypeMembers(cf *types.CheckedFile, t *types.Type) []CompletionItem {
	var items []CompletionItem
	samePkg := t.PkgPath == "" || t.PkgPath == cf.PkgPath

	if t.Kind == types.KindStruct {
		for _, f := range t.Fields {
			if !samePkg && !f.Pub {
				continue
			}
			items = append(items, CompletionItem{
				Label:  f.Name,
				Kind:   CompletionKindField,
				Detail: f.Type.String(),
			})
		}
	}

	for _, m := range t.Methods {
		if m.Borrow && m.Name == "borrow[]" {
			continue
		}
		if !samePkg && !m.Pub {
			continue
		}
		if len(m.Params) > 0 && m.Params[0].IsSelf {
			items = append(items, CompletionItem{
				Label:  m.Name,
				Kind:   CompletionKindMethod,
				Detail: semantic.FormatFn(m),
			})
		}
	}

	// Trait methods implemented for t.
	for _, impl := range cf.TraitImpls {
		if impl.Target != t {
			continue
		}
		for _, m := range cf.Methods(impl) {
			if len(m.Params) > 0 && m.Params[0].IsSelf {
				items = append(items, CompletionItem{
					Label:  m.Name,
					Kind:   CompletionKindMethod,
					Detail: semantic.FormatFn(m),
				})
			}
		}
	}

	// Built-in methods on Slice<T>, str, and Ptr<T>.
	switch t.Kind {
	case types.KindSlice:
		items = append(items,
			CompletionItem{Label: "len", Kind: CompletionKindMethod, Detail: "fn len(self) -> usize"},
			CompletionItem{Label: "get", Kind: CompletionKindMethod, Detail: "fn get(self, i: usize) -> Option<T>"},
			CompletionItem{Label: "as_ptr", Kind: CompletionKindMethod, Detail: "unsafe fn as_ptr(self) -> Ptr<T>"},
		)
	case types.KindArray:
		items = append(items,
			CompletionItem{Label: "len", Kind: CompletionKindMethod, Detail: "fn len(self) -> usize"},
			CompletionItem{Label: "as_slice", Kind: CompletionKindMethod, Detail: "fn as_slice(self) -> Slice<T>"},
		)
	case types.KindStr:
		items = append(items,
			CompletionItem{Label: "len", Kind: CompletionKindMethod, Detail: "fn len(self) -> usize"},
			CompletionItem{Label: "is_empty", Kind: CompletionKindMethod, Detail: "fn is_empty(self) -> bool"},
			CompletionItem{Label: "as_ptr", Kind: CompletionKindMethod, Detail: "unsafe fn as_ptr(self) -> Ptr<u8>"},
		)
	case types.KindPtr:
		items = append(items,
			CompletionItem{Label: "is_null", Kind: CompletionKindMethod, Detail: "fn is_null(self) -> bool"},
			CompletionItem{Label: "add", Kind: CompletionKindMethod, Detail: "unsafe fn add(self, n: usize) -> Ptr<T>"},
			CompletionItem{Label: "read", Kind: CompletionKindMethod, Detail: "unsafe fn read(self) -> T"},
			CompletionItem{Label: "write", Kind: CompletionKindMethod, Detail: "unsafe fn write(self, sink v: T)"},
			CompletionItem{Label: "take", Kind: CompletionKindMethod, Detail: "unsafe fn take(self) -> T"},
		)
	}

	return items
}

func resolveChainType(res *driver.AnalysisResult, off int, chain []string) *types.Type {
	if res == nil || res.Checked == nil || len(chain) == 0 {
		return nil
	}
	cf := res.Checked
	t := lookupLocalType(cf, off, chain[0])
	if t == nil {
		if c := cf.Consts[chain[0]]; c != nil {
			t = c.Type
		}
	}
	if t == nil {
		return nil
	}
	for _, field := range chain[1:] {
		if t.Kind != types.KindStruct {
			return nil
		}
		var next *types.Type
		for _, f := range t.Fields {
			if f.Name == field {
				next = f.Type
				break
			}
		}
		if next == nil {
			return nil
		}
		t = next
	}
	return t
}

// lookupLocalType finds the type of local binding, parameter, or `self` named name visible at off.
func lookupLocalType(cf *types.CheckedFile, off int, name string) *types.Type {
	if cf == nil || cf.File == nil {
		return nil
	}
	file := cf.File
	// Search enclosing function or method.
	for _, did := range file.Top {
		d := file.Decls[did]
		if d.Kind == ast.DeclFn && spanCoversOrBefore(d.Span, off) {
			if t := lookupInFn(cf, did, nil, off, name); t != nil {
				return t
			}
		}
		if d.Kind == ast.DeclImpl && spanCoversOrBefore(d.Span, off) {
			selfType := cf.NamedTypes[d.Name]
			for _, mid := range d.Methods {
				md := file.Decls[mid]
				if spanCoversOrBefore(md.Span, off) {
					if t := lookupInFn(cf, mid, selfType, off, name); t != nil {
						return t
					}
				}
			}
		}
	}
	return nil
}

func spanCoversOrBefore(sp diag.Span, off int) bool {
	return sp.Start <= off && off <= sp.End
}

func lookupInFn(cf *types.CheckedFile, did ast.DeclID, selfType *types.Type, off int, name string) *types.Type {
	file := cf.File
	d := file.Decls[did]
	var found *types.Type

	if sig := cf.DeclSigs[did]; sig != nil {
		for _, p := range sig.Params {
			if p.IsSelf && name == "self" {
				if p.Type != nil {
					found = p.Type
				} else {
					found = selfType
				}
			} else if !p.IsSelf && p.Name == name {
				found = p.Type
			}
		}
	}

	if d.Body != ast.NoStmt {
		if t := lookupInStmt(cf, d.Body, off, name); t != nil {
			found = t
		}
	}
	return found
}

func lookupInStmt(cf *types.CheckedFile, sid ast.StmtID, off int, name string) *types.Type {
	if sid == ast.NoStmt {
		return nil
	}
	file := cf.File
	s := file.Stmts[sid]
	if s.Span.Start > off {
		return nil
	}
	var found *types.Type
	switch s.Kind {
	case ast.StmtBlock:
		for _, child := range s.Stmts {
			cs := file.Stmts[child]
			if cs.Span.Start > off {
				break
			}
			if (cs.Kind == ast.StmtLet || cs.Kind == ast.StmtVar || cs.Kind == ast.StmtConst) && cs.Name == name {
				if int(child) < len(cf.StmtTypes) && cf.StmtTypes[child] != nil {
					found = cf.StmtTypes[child]
				}
			}
			if cs.Kind == ast.StmtUnpack {
				for i, part := range cs.Unpack.Parts {
					if part.Name == name && i < len(cf.UnpackTypes[child]) {
						found = cf.UnpackTypes[child][i]
					}
				}
			}
			if spanCoversOrBefore(cs.Span, off) {
				if t := lookupInStmt(cf, child, off, name); t != nil {
					found = t
				}
			}
		}
	case ast.StmtIf:
		if s.Body != ast.NoStmt && spanCoversOrBefore(file.Stmts[s.Body].Span, off) {
			return lookupInStmt(cf, s.Body, off, name)
		}
		if s.ElseBody != ast.NoStmt && spanCoversOrBefore(file.Stmts[s.ElseBody].Span, off) {
			return lookupInStmt(cf, s.ElseBody, off, name)
		}
	case ast.StmtWhile:
		if s.Body != ast.NoStmt && spanCoversOrBefore(file.Stmts[s.Body].Span, off) {
			return lookupInStmt(cf, s.Body, off, name)
		}
	case ast.StmtFor:
		if s.Name == name && int(sid) < len(cf.StmtTypes) && cf.StmtTypes[sid] != nil {
			found = cf.StmtTypes[sid]
		}
		if s.Body != ast.NoStmt && spanCoversOrBefore(file.Stmts[s.Body].Span, off) {
			if t := lookupInStmt(cf, s.Body, off, name); t != nil {
				found = t
			}
		}
	case ast.StmtMatch:
		for i, arm := range s.Arms {
			if !spanCoversOrBefore(arm.Span, off) {
				continue
			}
			if arm.Binding() == name {
				found = bindingType(cf, sid, i)
			}
			if arm.Body != ast.NoStmt {
				if t := lookupInStmt(cf, arm.Body, off, name); t != nil {
					found = t
				}
			}
		}
	}
	return found
}

func completeScope(res *driver.AnalysisResult, targetPath string, pos Position) []CompletionItem {
	var items []CompletionItem

	if res != nil && res.Checked != nil && res.Checked.File != nil {
		cf := res.Checked
		file := cf.File

		// Local variables & parameters visible at cursor.
		if off, ok := positionToOffset(res.FileSet, file.FileID, targetPath, pos); ok {
			items = append(items, collectLocals(cf, off)...)
		}

		// Top-level functions, structs, enums, traits, consts.
		for name, sig := range cf.Fns {
			items = append(items, CompletionItem{Label: name, Kind: CompletionKindFunction, Detail: semantic.FormatFn(sig)})
		}
		for name, t := range cf.NamedTypes {
			kind := CompletionKindStruct
			if t.Kind == types.KindEnum {
				kind = CompletionKindEnum
			}
			items = append(items, CompletionItem{Label: name, Kind: kind, Detail: semantic.FormatType(t)})
		}
		for name := range cf.Traits {
			items = append(items, CompletionItem{Label: name, Kind: CompletionKindInterface, Detail: "trait " + name})
		}
		for name, c := range cf.Consts {
			items = append(items, CompletionItem{Label: name, Kind: CompletionKindConstant, Detail: fmt.Sprintf("const %s: %s", name, c.Type)})
		}
	}

	// Imported package aliases.
	if res != nil && res.Imports != nil {
		for alias, iface := range res.Imports {
			if alias == types.PreludeAlias {
				continue
			}
			detail := "package"
			if iface != nil && iface.PkgPath != "" {
				detail = fmt.Sprintf("package %q", iface.PkgPath)
			}
			items = append(items, CompletionItem{Label: alias, Kind: CompletionKindModule, Detail: detail})
		}
	}

	// Built-in types and keywords.
	for _, bt := range []string{
		"i8", "i16", "i32", "i64", "isize",
		"u8", "u16", "u32", "u64", "usize",
		"f32", "f64", "bool", "str", "Slice", "Ptr", "Option", "Result",
	} {
		items = append(items, CompletionItem{Label: bt, Kind: CompletionKindTypeParam})
	}
	for _, kw := range []string{
		"pub", "import", "struct", "enum", "trait", "impl", "fn", "extern", "unsafe", "borrow",
		"let", "var", "const", "inout", "sink", "return", "if", "else", "while", "for", "in",
		"match", "break", "continue", "true", "false", "as",
	} {
		items = append(items, CompletionItem{Label: kw, Kind: CompletionKindKeyword})
	}

	return items
}

func collectLocals(cf *types.CheckedFile, off int) []CompletionItem {
	file := cf.File
	var items []CompletionItem

	collectFn := func(did ast.DeclID) {
		d := file.Decls[did]
		if sig := cf.DeclSigs[did]; sig != nil {
			for _, p := range sig.Params {
				if p.IsSelf {
					items = append(items, CompletionItem{Label: "self", Kind: CompletionKindVariable, Detail: p.Type.String()})
				} else {
					items = append(items, CompletionItem{Label: p.Name, Kind: CompletionKindVariable, Detail: p.Type.String()})
				}
			}
		}
		if d.Body != ast.NoStmt {
			collectStmtLocals(cf, d.Body, off, &items)
		}
	}

	for _, did := range file.Top {
		d := file.Decls[did]
		if d.Kind == ast.DeclFn && spanCoversOrBefore(d.Span, off) {
			collectFn(did)
		} else if d.Kind == ast.DeclImpl && spanCoversOrBefore(d.Span, off) {
			for _, mid := range d.Methods {
				if spanCoversOrBefore(file.Decls[mid].Span, off) {
					collectFn(mid)
				}
			}
		}
	}
	return items
}

func collectStmtLocals(cf *types.CheckedFile, sid ast.StmtID, off int, out *[]CompletionItem) {
	if sid == ast.NoStmt {
		return
	}
	file := cf.File
	s := file.Stmts[sid]
	if s.Span.Start > off {
		return
	}
	switch s.Kind {
	case ast.StmtBlock:
		for _, child := range s.Stmts {
			cs := file.Stmts[child]
			if cs.Span.Start > off {
				break
			}
			switch cs.Kind {
			case ast.StmtLet, ast.StmtVar:
				detail := ""
				if int(child) < len(cf.StmtTypes) && cf.StmtTypes[child] != nil {
					detail = cf.StmtTypes[child].String()
				}
				*out = append(*out, CompletionItem{Label: cs.Name, Kind: CompletionKindVariable, Detail: detail})
			case ast.StmtUnpack:
				for i, part := range cs.Unpack.Parts {
					if part.Name != "_" && i < len(cf.UnpackTypes[child]) {
						*out = append(*out, CompletionItem{Label: part.Name, Kind: CompletionKindVariable, Detail: cf.UnpackTypes[child][i].String()})
					}
				}
			case ast.StmtConst:
				detail := ""
				if int(child) < len(cf.StmtTypes) && cf.StmtTypes[child] != nil {
					detail = "const " + cf.StmtTypes[child].String()
				}
				*out = append(*out, CompletionItem{Label: cs.Name, Kind: CompletionKindConstant, Detail: detail})
			}
			if spanCoversOrBefore(cs.Span, off) {
				collectStmtLocals(cf, child, off, out)
			}
		}
	case ast.StmtIf:
		if s.Body != ast.NoStmt && spanCoversOrBefore(file.Stmts[s.Body].Span, off) {
			collectStmtLocals(cf, s.Body, off, out)
		}
		if s.ElseBody != ast.NoStmt && spanCoversOrBefore(file.Stmts[s.ElseBody].Span, off) {
			collectStmtLocals(cf, s.ElseBody, off, out)
		}
	case ast.StmtWhile:
		if s.Body != ast.NoStmt && spanCoversOrBefore(file.Stmts[s.Body].Span, off) {
			collectStmtLocals(cf, s.Body, off, out)
		}
	case ast.StmtFor:
		detail := ""
		if int(sid) < len(cf.StmtTypes) && cf.StmtTypes[sid] != nil {
			detail = cf.StmtTypes[sid].String()
		}
		*out = append(*out, CompletionItem{Label: s.Name, Kind: CompletionKindVariable, Detail: detail})
		if s.Body != ast.NoStmt && spanCoversOrBefore(file.Stmts[s.Body].Span, off) {
			collectStmtLocals(cf, s.Body, off, out)
		}
	case ast.StmtMatch:
		for i, arm := range s.Arms {
			if spanCoversOrBefore(arm.Span, off) {
				if b := arm.Binding(); b != "" {
					detail := ""
					if t := bindingType(cf, sid, i); t != nil {
						detail = t.String()
					}
					*out = append(*out, CompletionItem{Label: b, Kind: CompletionKindVariable, Detail: detail})
				}
				if arm.Body != ast.NoStmt {
					collectStmtLocals(cf, arm.Body, off, out)
				}
			}
		}
	}
}

func filterAndSortCompletions(items []CompletionItem, prefix string) []CompletionItem {
	lowerPrefix := strings.ToLower(prefix)
	seen := make(map[string]bool, len(items))
	out := make([]CompletionItem, 0, len(items))
	for _, it := range items {
		if it.Label == "" || seen[it.Label] {
			continue
		}
		if lowerPrefix != "" && !strings.HasPrefix(strings.ToLower(it.Label), lowerPrefix) {
			continue
		}
		seen[it.Label] = true
		out = append(out, it)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Kind != out[j].Kind {
			return out[i].Kind < out[j].Kind
		}
		return out[i].Label < out[j].Label
	})
	return out
}

func fnIfaceHasSelf(fn pkg.FnIface) bool {
	return len(fn.Params) > 0 && fn.Params[0].IsSelf
}

func formatFnIface(fn pkg.FnIface) string {
	var sb strings.Builder
	if fn.Unsafe {
		sb.WriteString("unsafe ")
	}
	if fn.Extern {
		sb.WriteString(`extern "C" `)
	}
	if fn.Borrow || fn.View {
		sb.WriteString("borrow ")
	} else {
		sb.WriteString("fn ")
	}
	sb.WriteString(fn.Name)
	if len(fn.TypeParams) > 0 {
		sb.WriteByte('<')
		for i, tp := range fn.TypeParams {
			if i > 0 {
				sb.WriteString(", ")
			}
			if tp.Linear {
				sb.WriteString("@linear ")
			}
			sb.WriteString(tp.Name)
			if tp.Bound != "" {
				bounds := append([]string{tp.Bound}, tp.More...)
				sb.WriteString(": " + strings.Join(bounds, " + "))
			}
		}
		sb.WriteByte('>')
	}
	sb.WriteByte('(')
	for i, p := range fn.Params {
		if i > 0 {
			sb.WriteString(", ")
		}
		if p.Mode != ast.ModeLet {
			sb.WriteString(p.Mode.String())
			sb.WriteByte(' ')
		}
		if p.IsSelf {
			sb.WriteString("self")
		} else {
			sb.WriteString(p.Name)
			sb.WriteString(": ")
			sb.WriteString(p.Type)
		}
	}
	sb.WriteByte(')')
	if fn.Return != "" && fn.Return != "unit" {
		sb.WriteString(" -> ")
		sb.WriteString(fn.Return)
	}
	return sb.String()
}
