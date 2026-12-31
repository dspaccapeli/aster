package types

import (
	"strings"

	"aster-lang/internal/ast"
)

// How an interface file writes types: taking the text apart.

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
