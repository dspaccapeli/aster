package lsp

import (
	"strings"

	"aster-lang/internal/ast"
	"aster-lang/internal/driver"
	"aster-lang/internal/pkg"
	"aster-lang/internal/semantic"
	"aster-lang/internal/types"
)

func computeSignatureHelp(res *driver.AnalysisResult, docText, targetPath string, pos Position) *SignatureHelp {
	if res == nil {
		return nil
	}
	textOff := textPosToOffset(docText, pos)
	if textOff <= 0 || textOff > len(docText) {
		return nil
	}

	openParen, activeParam, ok := findEnclosingCallParen(docText, textOff)
	if !ok {
		return nil
	}

	// 1. If the AST has a checked ExprCall covering this open paren, use its exact resolved signature.
	if res.Checked != nil && res.Checked.File != nil {
		if fileOff, ok := positionToOffset(res.FileSet, res.Checked.File.FileID, targetPath, pos); ok {
			if sig := findCallSigAtOffset(res.Checked, fileOff); sig != nil {
				return buildSignatureHelpFromSig(sig, activeParam)
			}
		}
	}

	// 2. Fallback for incomplete calls mid-edit (e.g. `add(1, ` before `)` is typed).
	calleeChain := extractDotChain(docText[:openParen])
	if len(calleeChain) == 0 {
		return nil
	}

	// Package function call: `pkg.fn(`
	if len(calleeChain) == 2 && res.Imports != nil {
		if iface, ok := res.Imports[calleeChain[0]]; ok && iface != nil {
			for _, fn := range iface.Fns {
				if fn.Name == calleeChain[1] {
					return buildSignatureHelpFromIface(fn, activeParam)
				}
			}
		}
	}

	if res.Checked == nil || res.Checked.File == nil {
		return nil
	}
	cf := res.Checked

	// Plain function call: `fn(`
	if len(calleeChain) == 1 {
		if sig := cf.Fns[calleeChain[0]]; sig != nil {
			return buildSignatureHelpFromSig(sig, activeParam)
		}
		return nil
	}

	// Static or method call: `Type.method(` or `recv.method(`
	methodName := calleeChain[len(calleeChain)-1]
	recvChain := calleeChain[:len(calleeChain)-1]

	if len(recvChain) == 1 {
		if t := cf.NamedTypes[recvChain[0]]; t != nil {
			if sig := findMethodOnType(cf, t, methodName); sig != nil {
				return buildSignatureHelpFromSig(sig, activeParam)
			}
		}
	}

	if fileOff, ok := positionToOffset(res.FileSet, cf.File.FileID, targetPath, pos); ok {
		if t := resolveChainType(res, fileOff, recvChain); t != nil {
			if sig := findMethodOnType(cf, t, methodName); sig != nil {
				return buildSignatureHelpFromSig(sig, activeParam)
			}
		}
	}

	return nil
}

// findEnclosingCallParen scans backwards from off to find the nearest unclosed '('
// and counts top-level commas between it and off.
func findEnclosingCallParen(text string, off int) (parenPos int, activeParam int, ok bool) {
	depthParen := 0
	depthBracket := 0
	depthBrace := 0
	inStr := false

	for i := off - 1; i >= 0; i-- {
		ch := text[i]
		if ch == '"' && (i == 0 || text[i-1] != '\\') {
			inStr = !inStr
			continue
		}
		if inStr {
			continue
		}
		switch ch {
		case ')':
			depthParen++
		case '(':
			if depthParen == 0 && depthBracket == 0 && depthBrace == 0 {
				return i, activeParam, true
			}
			if depthParen > 0 {
				depthParen--
			}
		case ']':
			depthBracket++
		case '[':
			if depthBracket > 0 {
				depthBracket--
			}
		case '}':
			depthBrace++
		case '{':
			if depthBrace > 0 {
				depthBrace--
			} else if depthParen == 0 {
				// Entered an enclosing block before finding '('
				return 0, 0, false
			}
		case ',':
			if depthParen == 0 && depthBracket == 0 && depthBrace == 0 {
				activeParam++
			}
		}
	}
	return 0, 0, false
}

func findCallSigAtOffset(cf *types.CheckedFile, off int) *types.FnSig {
	file := cf.File
	best := ast.NoExpr
	bestLen := 0
	for i, e := range file.Exprs {
		if e.Kind != ast.ExprCall {
			continue
		}
		if e.Span.Start <= off && off <= e.Span.End {
			l := e.Span.End - e.Span.Start
			if best == ast.NoExpr || l < bestLen {
				best = ast.ExprID(i)
				bestLen = l
			}
		}
	}
	if best == ast.NoExpr {
		return nil
	}
	if sig := cf.MethodCalls[best]; sig != nil {
		return sig
	}
	if sig := cf.PkgFnCalls[best]; sig != nil {
		return sig
	}
	if tm, ok := cf.TraitMethodCalls[best]; ok && tm.Method != nil {
		return tm.Method
	}
	callee := file.Exprs[file.Exprs[best].LHS]
	if callee.Kind == ast.ExprIdent {
		return cf.Fns[callee.Text]
	}
	return nil
}

func findMethodOnType(cf *types.CheckedFile, t *types.Type, name string) *types.FnSig {
	for _, m := range t.Methods {
		if m.Name == name {
			return m
		}
	}
	for _, impl := range cf.TraitImpls {
		if impl.Target != t {
			continue
		}
		for _, m := range cf.Methods(impl) {
			if m.Name == name {
				return m
			}
		}
	}
	return nil
}

func buildSignatureHelpFromSig(sig *types.FnSig, activeParam int) *SignatureHelp {
	var params []ParameterInformation
	for _, p := range sig.Params {
		if p.IsSelf {
			continue
		}
		var sb strings.Builder
		if p.Mode != ast.ModeLet {
			sb.WriteString(p.Mode.String())
			sb.WriteByte(' ')
		}
		sb.WriteString(p.Name)
		sb.WriteString(": ")
		sb.WriteString(p.Type.String())
		params = append(params, ParameterInformation{Label: sb.String()})
	}
	if len(params) > 0 && activeParam >= len(params) {
		activeParam = len(params) - 1
	}
	return &SignatureHelp{
		Signatures: []SignatureInformation{
			{
				Label:      semantic.FormatFn(sig),
				Parameters: params,
			},
		},
		ActiveSignature: 0,
		ActiveParameter: activeParam,
	}
}

func buildSignatureHelpFromIface(fn pkg.FnIface, activeParam int) *SignatureHelp {
	var params []ParameterInformation
	for _, p := range fn.Params {
		if p.IsSelf {
			continue
		}
		var sb strings.Builder
		if p.Mode != ast.ModeLet {
			sb.WriteString(p.Mode.String())
			sb.WriteByte(' ')
		}
		sb.WriteString(p.Name)
		sb.WriteString(": ")
		sb.WriteString(p.Type)
		params = append(params, ParameterInformation{Label: sb.String()})
	}
	if len(params) > 0 && activeParam >= len(params) {
		activeParam = len(params) - 1
	}
	return &SignatureHelp{
		Signatures: []SignatureInformation{
			{
				Label:      formatFnIface(fn),
				Parameters: params,
			},
		},
		ActiveSignature: 0,
		ActiveParameter: activeParam,
	}
}
