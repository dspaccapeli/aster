package semantic

import (
	"fmt"
	"strings"

	"aster-lang/internal/ast"
	"aster-lang/internal/types"
)

func FormatFn(sig *types.FnSig) string {
	var sb strings.Builder
	if sig.Pub {
		sb.WriteString("pub ")
	}
	if sig.Unsafe {
		sb.WriteString("unsafe ")
	}
	if sig.IsExtern {
		sb.WriteString("extern ")
		if sig.ABI != "" {
			fmt.Fprintf(&sb, "%q ", sig.ABI)
		}
	}
	ret := sig.Return
	if sig.Borrow || sig.View {
		sb.WriteString("borrow ")
	} else {
		sb.WriteString("fn ")
	}
	if sig.Borrow {
		ret = sig.PlaceType
	}
	sb.WriteString(sig.Name)
	if len(sig.TypeParams) > 0 {
		sb.WriteByte('<')
		for i, tp := range sig.TypeParams {
			if i > 0 {
				sb.WriteString(", ")
			}
			if tp.Linear {
				sb.WriteString("@linear ")
			}
			sb.WriteString(tp.Name)
			var bounds []string
			for _, b := range tp.Bounds {
				bounds = append(bounds, b.Name)
			}
			if tp.Sendable {
				bounds = append(bounds, "Sendable")
			}
			if len(bounds) > 0 {
				sb.WriteString(": " + strings.Join(bounds, " + "))
			}
		}
		sb.WriteByte('>')
	}
	sb.WriteByte('(')
	for i, p := range sig.Params {
		if i > 0 {
			sb.WriteString(", ")
		}
		sb.WriteString(FormatParam(p))
	}
	sb.WriteByte(')')
	if ret != nil && ret.Kind != types.KindUnit {
		sb.WriteString(" -> ")
		sb.WriteString(ret.String())
	}
	return sb.String()
}

// FormatParam shows a parameter as its declaration does.
func FormatParam(p types.ParamInfo) string {
	s := "self"
	if !p.IsSelf {
		s = p.SourceName() + ": " + p.Type.String()
	}
	if p.Mode != ast.ModeLet {
		s = p.Mode.String() + " " + s
	}
	return s
}

func FormatType(t *types.Type) string {
	switch t.Kind {
	case types.KindStruct:
		return "struct " + t.String()
	case types.KindEnum:
		return "enum " + t.String()
	default:
		return t.String()
	}
}

// FormatField shows a field as its declaration does, with the default that a struct literal can rely on.
func FormatField(f *types.FieldInfo) string {
	s := fmt.Sprintf("(field) %s: %s", f.Name, f.Type)
	if f.Default != nil {
		s += " = " + types.FormatConst(f.Type, f.Default)
	}
	return s
}
