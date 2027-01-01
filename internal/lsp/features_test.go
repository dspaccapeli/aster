package lsp

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestCompletionDotScopeAndIncompleteEdit(t *testing.T) {
	c := startTestServer(t)
	defer c.shutdownAndExit()
	res := c.initialize()
	if res.Capabilities.CompletionProvider == nil || !slices.Contains(res.Capabilities.CompletionProvider.TriggerCharacters, ".") {
		t.Fatalf("expected completion capability with '.' trigger, got %+v", res.Capabilities.CompletionProvider)
	}

	dir := t.TempDir()
	uri := pathToURI(filepath.Join(dir, "main.aster"))

	src := strings.Join([]string{
		`import "std/io"`,
		"",
		"enum Color {",
		"    Red,",
		"    Blue,",
		"}",
		"",
		"struct Point {",
		"    x: i32,",
		"    y: i32,",
		"}",
		"",
		"impl Point {",
		"    fn sum(self) -> i32 {",
		"        return self.x + self.y",
		"    }",
		"}",
		"",
		"fn main() {",
		"    let pt = Point { x: 1, y: 2 }",
		"    let a = pt.",
		"}",
	}, "\n") + "\n"

	c.sendNotification("textDocument/didOpen", DidOpenTextDocumentParams{
		TextDocument: TextDocumentItem{URI: uri, LanguageID: "aster", Version: 1, Text: src},
	})
	// Incomplete `pt.` produces a syntax diagnostic, but completion must still work.
	_ = c.readDiagnostics()

	completeAt := func(line, char int) []CompletionItem {
		c.sendRequest("textDocument/completion", CompletionParams{
			TextDocument: TextDocumentIdentifier{URI: uri},
			Position:     Position{Line: line, Character: char},
		})
		_, _, raw, rpcErr := c.readResponse()
		if rpcErr != nil {
			t.Fatalf("completion(%d,%d) error: %+v", line, char, rpcErr)
		}
		var items []CompletionItem
		if err := json.Unmarshal(raw, &items); err != nil {
			t.Fatalf("unmarshal completion: %v (%s)", err, string(raw))
		}
		return items
	}
	hasLabel := func(items []CompletionItem, label string) bool {
		for _, it := range items {
			if it.Label == label {
				return true
			}
		}
		return false
	}

	// Mid-edit dot completion after `pt.` (line 20, char 15).
	items := completeAt(20, 15)
	for _, want := range []string{"x", "y", "sum"} {
		if !hasLabel(items, want) {
			t.Fatalf("completion after `pt.`: missing %q in %+v", want, items)
		}
	}

	// Update to test package completion (`io.pr`), enum completion (`Color.`), and scope completion.
	src2 := strings.Join([]string{
		`import "std/io"`,
		"",
		"enum Color {",
		"    Red,",
		"    Blue,",
		"}",
		"",
		"struct Point { x: i32, y: i32 }",
		"",
		"fn main() {",
		"    let my_val = 1",
		"    io.pr",
		"    let c = Color.",
		"    let k = my_",
		"}",
	}, "\n") + "\n"
	c.sendNotification("textDocument/didChange", DidChangeTextDocumentParams{
		TextDocument:   VersionedTextDocumentIdentifier{URI: uri, Version: 2},
		ContentChanges: []TextDocumentContentChangeEvent{{Text: src2}},
	})
	_ = c.readDiagnostics()

	// `io.pr` -> `print`, `println`
	pkgItems := completeAt(11, 9)
	if !hasLabel(pkgItems, "println") || !hasLabel(pkgItems, "print") {
		t.Fatalf("completion after `io.pr`: got %+v", pkgItems)
	}
	// `Color.` -> `Red`, `Blue`
	enumItems := completeAt(12, 18)
	if !hasLabel(enumItems, "Red") || !hasLabel(enumItems, "Blue") {
		t.Fatalf("completion after `Color.`: got %+v", enumItems)
	}
	// `my_` -> `my_val`
	scopeItems := completeAt(13, 15)
	if !hasLabel(scopeItems, "my_val") {
		t.Fatalf("scope completion for `my_`: got %+v", scopeItems)
	}
}

func TestSignatureHelpModesAndActiveParam(t *testing.T) {
	c := startTestServer(t)
	defer c.shutdownAndExit()
	res := c.initialize()
	if res.Capabilities.SignatureHelpProvider == nil {
		t.Fatalf("expected signatureHelp capability")
	}

	dir := t.TempDir()
	uri := pathToURI(filepath.Join(dir, "sig.aster"))

	src := strings.Join([]string{
		"struct Box { v: i32 }",
		"impl Box {",
		"    fn add_to(inout self, delta: i32, sink other: Box) -> i32 {",
		"        return self.v + delta + other.v",
		"    }",
		"}",
		"fn transfer(inout dst: Box, sink src: Box) {}",
		"fn main() {",
		"    var a = Box { v: 1 }",
		"    let b = Box { v: 2 }",
		"    transfer(inout a, sink b)",
		"    a.add_to(5, ",
		"}",
	}, "\n") + "\n"

	c.sendNotification("textDocument/didOpen", DidOpenTextDocumentParams{
		TextDocument: TextDocumentItem{URI: uri, LanguageID: "aster", Version: 1, Text: src},
	})
	_ = c.readDiagnostics()

	sigAt := func(line, char int) *SignatureHelp {
		c.sendRequest("textDocument/signatureHelp", SignatureHelpParams{
			TextDocument: TextDocumentIdentifier{URI: uri},
			Position:     Position{Line: line, Character: char},
		})
		_, _, raw, rpcErr := c.readResponse()
		if rpcErr != nil {
			t.Fatalf("signatureHelp(%d,%d) error: %+v", line, char, rpcErr)
		}
		if string(raw) == "null" {
			return nil
		}
		var sh SignatureHelp
		if err := json.Unmarshal(raw, &sh); err != nil {
			t.Fatalf("unmarshal signatureHelp: %v", err)
		}
		return &sh
	}

	// `transfer(inout a, sink b)` — first arg (line 10, char 15), second arg (line 10, char 24).
	sh0 := sigAt(10, 15)
	if sh0 == nil || len(sh0.Signatures) == 0 {
		t.Fatalf("expected signatureHelp for transfer arg 0, got %+v", sh0)
	}
	if sh0.ActiveParameter != 0 {
		t.Fatalf("activeParameter: got %d, want 0", sh0.ActiveParameter)
	}
	if !strings.Contains(sh0.Signatures[0].Label, "inout dst: Box, sink src: Box") {
		t.Fatalf("signature label missing modes: %q", sh0.Signatures[0].Label)
	}

	sh1 := sigAt(10, 24)
	if sh1 == nil || sh1.ActiveParameter != 1 {
		t.Fatalf("expected activeParameter 1 for second arg, got %+v", sh1)
	}

	// Incomplete method call `a.add_to(5, ` (line 11, char 16): `self` omitted so second arg is index 1 (`sink other: Box`).
	shMethod := sigAt(11, 16)
	if shMethod == nil || len(shMethod.Signatures) == 0 {
		t.Fatalf("expected signatureHelp for incomplete method call, got nil")
	}
	if shMethod.ActiveParameter != 1 {
		t.Fatalf("method activeParameter: got %d, want 1", shMethod.ActiveParameter)
	}
	if len(shMethod.Signatures[0].Parameters) != 2 || shMethod.Signatures[0].Parameters[1].Label != "sink other: Box" {
		t.Fatalf("unexpected method params: %+v", shMethod.Signatures[0].Parameters)
	}
}

func TestDocumentSymbolsHierarchy(t *testing.T) {
	c := startTestServer(t)
	defer c.shutdownAndExit()
	c.initialize()

	dir := t.TempDir()
	uri := pathToURI(filepath.Join(dir, "outline.aster"))
	src := strings.Join([]string{
		"const MAX = 10",
		"struct Point { x: i32, y: i32 }",
		"enum Dir { Up, Down }",
		"trait Show { fn show(self) -> str }",
		"impl Show for Point {",
		"    fn show(self) -> str { return \"p\" }",
		"}",
		"fn main() {}",
	}, "\n") + "\n"

	c.sendNotification("textDocument/didOpen", DidOpenTextDocumentParams{
		TextDocument: TextDocumentItem{URI: uri, LanguageID: "aster", Version: 1, Text: src},
	})
	if d := c.readDiagnostics(); len(d.Diagnostics) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", d.Diagnostics)
	}

	c.sendRequest("textDocument/documentSymbol", DocumentSymbolParams{
		TextDocument: TextDocumentIdentifier{URI: uri},
	})
	_, _, raw, rpcErr := c.readResponse()
	if rpcErr != nil {
		t.Fatalf("documentSymbol error: %+v", rpcErr)
	}
	var syms []DocumentSymbol
	if err := json.Unmarshal(raw, &syms); err != nil {
		t.Fatalf("unmarshal documentSymbol: %v", err)
	}
	if len(syms) != 6 {
		t.Fatalf("expected 6 top-level symbols, got %d: %+v", len(syms), syms)
	}
	if syms[1].Name != "Point" || len(syms[1].Children) != 2 {
		t.Fatalf("expected Point with 2 field children, got %+v", syms[1])
	}
	if syms[2].Name != "Dir" || len(syms[2].Children) != 2 {
		t.Fatalf("expected Dir with 2 variant children, got %+v", syms[2])
	}
	if syms[4].Name != "impl Show for Point" || len(syms[4].Children) != 1 {
		t.Fatalf("expected impl Show for Point with 1 method child, got %+v", syms[4])
	}
}

// The method that the compiler writes for an impl names the fields of the type, but is not in the text.
func TestWrittenMethodIsNotShown(t *testing.T) {
	c := startTestServer(t)
	defer c.shutdownAndExit()
	c.initialize()

	uri := pathToURI(filepath.Join(t.TempDir(), "conf.aster"))
	c.sendNotification("textDocument/didOpen", DidOpenTextDocumentParams{
		TextDocument: TextDocumentItem{URI: uri, LanguageID: "aster", Version: 1, Text: `import "std/core"
struct Conf { host: str, port: u16 = 80 }
impl core.Decode for Conf {}
fn show(c: Conf) -> str { return c.host }
`},
	})
	if d := c.readDiagnostics(); len(d.Diagnostics) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", d.Diagnostics)
	}

	c.sendRequest("textDocument/documentSymbol", DocumentSymbolParams{TextDocument: TextDocumentIdentifier{URI: uri}})
	_, _, raw, rpcErr := c.readResponse()
	var syms []DocumentSymbol
	if err := json.Unmarshal(raw, &syms); rpcErr != nil || err != nil {
		t.Fatalf("documentSymbol: %+v, %v", rpcErr, err)
	}
	if len(syms) != 3 || len(syms[1].Children) != 0 {
		t.Errorf("want an impl without methods, got %+v", syms)
	}

	c.sendRequest("textDocument/rename", RenameParams{
		TextDocument: TextDocumentIdentifier{URI: uri},
		Position:     Position{Line: 3, Character: 36},
		NewName:      "address",
	})
	_, _, raw, rpcErr = c.readResponse()
	var edit WorkspaceEdit
	if err := json.Unmarshal(raw, &edit); rpcErr != nil || err != nil {
		t.Fatalf("rename: %+v, %v", rpcErr, err)
	}
	for _, e := range edit.Changes[uri] {
		if e.Range.Start.Line == 2 {
			t.Errorf("rename changes the impl: %+v", e)
		}
	}
}

func TestReferencesAndRename(t *testing.T) {
	c := startTestServer(t)
	defer c.shutdownAndExit()
	c.initialize()

	dir := t.TempDir()
	uri := pathToURI(filepath.Join(dir, "refs.aster"))
	src := strings.Join([]string{
		"fn helper(n: i32) -> i32 {",
		"    return n + n",
		"}",
		"fn other() -> i32 {",
		"    let n = 10",
		"    return helper(n)",
		"}",
	}, "\n") + "\n"

	c.sendNotification("textDocument/didOpen", DidOpenTextDocumentParams{
		TextDocument: TextDocumentItem{URI: uri, LanguageID: "aster", Version: 1, Text: src},
	})
	if d := c.readDiagnostics(); len(d.Diagnostics) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", d.Diagnostics)
	}

	// References to `helper` from call site on line 5, char 12 (including declaration -> 2 locations).
	c.sendRequest("textDocument/references", ReferenceParams{
		TextDocument: TextDocumentIdentifier{URI: uri},
		Position:     Position{Line: 5, Character: 12},
		Context:      ReferenceContext{IncludeDeclaration: true},
	})
	_, _, raw, rpcErr := c.readResponse()
	if rpcErr != nil {
		t.Fatalf("references error: %+v", rpcErr)
	}
	var locs []Location
	if err := json.Unmarshal(raw, &locs); err != nil {
		t.Fatalf("unmarshal references: %v", err)
	}
	if len(locs) != 2 {
		t.Fatalf("expected 2 references to `helper` (decl + call), got %d: %+v", len(locs), locs)
	}

	// Rename parameter `n` in `helper` (line 1, char 11) -> should touch only line 0 and line 1 (3 edits), not `other`'s `n`.
	c.sendRequest("textDocument/rename", RenameParams{
		TextDocument: TextDocumentIdentifier{URI: uri},
		Position:     Position{Line: 1, Character: 11},
		NewName:      "val",
	})
	_, _, raw, rpcErr = c.readResponse()
	if rpcErr != nil {
		t.Fatalf("rename error: %+v", rpcErr)
	}
	var edit WorkspaceEdit
	if err := json.Unmarshal(raw, &edit); err != nil {
		t.Fatalf("unmarshal rename: %v", err)
	}
	edits := edit.Changes[uri]
	if len(edits) != 3 {
		t.Fatalf("expected 3 edits for `n` in helper (param + 2 uses), got %d: %+v", len(edits), edits)
	}
	for _, e := range edits {
		if e.Range.Start.Line > 1 {
			t.Fatalf("rename leaked outside helper scope: %+v", e)
		}
		if e.NewText != "val" {
			t.Fatalf("unexpected NewText %q", e.NewText)
		}
	}

	// Renaming to a keyword must fail with InvalidParams.
	c.sendRequest("textDocument/rename", RenameParams{
		TextDocument: TextDocumentIdentifier{URI: uri},
		Position:     Position{Line: 1, Character: 11},
		NewName:      "return",
	})
	_, _, _, rpcErr = c.readResponse()
	if rpcErr == nil || rpcErr.Code != CodeInvalidParams {
		t.Fatalf("expected InvalidParams when renaming to keyword, got %+v", rpcErr)
	}
}

// A rename reaches the condition and the message of compile-time assertions, and an assertion has no place in the outline.
func TestConstAssertRenameAndSymbols(t *testing.T) {
	c := startTestServer(t)
	defer c.shutdownAndExit()
	c.initialize()

	uri := pathToURI(filepath.Join(t.TempDir(), "assert.aster"))
	src := strings.Join([]string{
		"const CAP = 64",
		"const WHY = \"why\"",
		"const assert(CAP > 0, WHY)",
		"fn f() {",
		"    const CAP = 2",
		"    const assert(CAP == 2, WHY)",
		"}",
	}, "\n") + "\n"
	c.sendNotification("textDocument/didOpen", DidOpenTextDocumentParams{
		TextDocument: TextDocumentItem{URI: uri, LanguageID: "aster", Version: 1, Text: src},
	})
	if d := c.readDiagnostics(); len(d.Diagnostics) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", d.Diagnostics)
	}

	for _, tc := range []struct {
		name string
		at   Position
		want []int // the lines that change
	}{
		{"top-level constant", Position{Line: 0, Character: 6}, []int{0, 2}},
		{"local constant", Position{Line: 5, Character: 17}, []int{4, 5}},
		{"message", Position{Line: 1, Character: 6}, []int{1, 2, 5}},
	} {
		c.sendRequest("textDocument/rename", RenameParams{
			TextDocument: TextDocumentIdentifier{URI: uri},
			Position:     tc.at,
			NewName:      "RENAMED",
		})
		_, _, raw, rpcErr := c.readResponse()
		if rpcErr != nil {
			t.Fatalf("%s: rename error: %+v", tc.name, rpcErr)
		}
		var edit WorkspaceEdit
		if err := json.Unmarshal(raw, &edit); err != nil {
			t.Fatalf("%s: unmarshal rename: %v", tc.name, err)
		}
		var lines []int
		for _, e := range edit.Changes[uri] {
			lines = append(lines, e.Range.Start.Line)
		}
		if !slices.Equal(lines, tc.want) {
			t.Errorf("%s: rename changed lines %v, want %v", tc.name, lines, tc.want)
		}
	}

	c.sendRequest("textDocument/documentSymbol", DocumentSymbolParams{TextDocument: TextDocumentIdentifier{URI: uri}})
	_, _, raw, rpcErr := c.readResponse()
	if rpcErr != nil {
		t.Fatalf("documentSymbol error: %+v", rpcErr)
	}
	var syms []DocumentSymbol
	if err := json.Unmarshal(raw, &syms); err != nil {
		t.Fatalf("unmarshal symbols: %v", err)
	}
	if len(syms) != 3 {
		t.Errorf("expected CAP, WHY and f in the outline, got %+v", syms)
	}
}

func TestLetElseNavigation(t *testing.T) {
	c := startTestServer(t)
	defer c.shutdownAndExit()
	c.initialize()

	uri := pathToURI(filepath.Join(t.TempDir(), "main.aster"))
	src := strings.Join([]string{
		"struct Point { x: i32, y: i32 }",
		"fn find() -> Option<Point> { return Option.None }",
		"fn f(p: i32) -> i32 {",
		"    let Option.Some(p) = find() else { return p }",
		"    let q = p.x",
		"    return q",
		"}",
	}, "\n") + "\n"
	c.sendNotification("textDocument/didOpen", DidOpenTextDocumentParams{
		TextDocument: TextDocumentItem{URI: uri, LanguageID: "aster", Version: 1, Text: src},
	})
	if d := c.readDiagnostics(); len(d.Diagnostics) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", d.Diagnostics)
	}
	request := func(method string, params, result any) {
		t.Helper()
		c.sendRequest(method, params)
		_, _, raw, rpcErr := c.readResponse()
		if rpcErr != nil {
			t.Fatalf("%s: %+v", method, rpcErr)
		}
		if err := json.Unmarshal(raw, result); err != nil {
			t.Fatalf("%s: %v", method, err)
		}
	}
	at := func(line, char int) TextDocumentPositionParams {
		return TextDocumentPositionParams{TextDocument: TextDocumentIdentifier{URI: uri}, Position: Position{Line: line, Character: char}}
	}

	var hover Hover
	request("textDocument/hover", at(3, 20), &hover)
	if !strings.Contains(hover.Contents.Value, "p: ") || !strings.Contains(hover.Contents.Value, "Point") {
		t.Errorf("hover over the pattern's name: %+v", hover)
	}
	for _, tc := range []struct {
		name string
		at   TextDocumentPositionParams
		want Position
	}{
		{"after the let", at(4, 12), Position{Line: 3, Character: 20}},
		{"in the else block", at(3, 46), Position{Line: 2, Character: 5}},
		{"a let after it", at(5, 11), Position{Line: 4, Character: 8}},
	} {
		var loc Location
		request("textDocument/definition", tc.at, &loc)
		if loc.Range.Start != tc.want {
			t.Errorf("%s: definition at %+v, want %+v", tc.name, loc.Range.Start, tc.want)
		}
	}
	var items []CompletionItem
	request("textDocument/completion", CompletionParams{TextDocument: TextDocumentIdentifier{URI: uri}, Position: Position{Line: 4, Character: 14}}, &items)
	var labels []string
	for _, it := range items {
		labels = append(labels, it.Label)
	}
	if !slices.Contains(labels, "x") || !slices.Contains(labels, "y") {
		t.Errorf("completion after `p.` gave %v", labels)
	}
}

func TestDocumentFormatting(t *testing.T) {
	c := startTestServer(t)
	defer c.shutdownAndExit()
	res := c.initialize()
	if !res.Capabilities.DocumentFormattingProvider {
		t.Fatalf("expected documentFormattingProvider capability")
	}

	dir := t.TempDir()
	uri := pathToURI(filepath.Join(dir, "fmt.aster"))
	unformatted := "fn   main(){\nlet  x=1+2\n}\n"

	c.sendNotification("textDocument/didOpen", DidOpenTextDocumentParams{
		TextDocument: TextDocumentItem{URI: uri, LanguageID: "aster", Version: 1, Text: unformatted},
	})
	_ = c.readDiagnostics()

	c.sendRequest("textDocument/formatting", DocumentFormattingParams{
		TextDocument: TextDocumentIdentifier{URI: uri},
		Options:      FormattingOptions{TabSize: 4, InsertSpaces: true},
	})
	_, _, raw, rpcErr := c.readResponse()
	if rpcErr != nil {
		t.Fatalf("formatting error: %+v", rpcErr)
	}
	var edits []TextEdit
	if err := json.Unmarshal(raw, &edits); err != nil {
		t.Fatalf("unmarshal formatting: %v", err)
	}
	if len(edits) != 1 {
		t.Fatalf("expected 1 full-document edit, got %d", len(edits))
	}
	want := "fn main() {\n    let x = 1 + 2\n}\n"
	if edits[0].NewText != want {
		t.Fatalf("formatted text mismatch:\n--- got ---\n%s--- want ---\n%s", edits[0].NewText, want)
	}
}

// `x` in `let Point { x, y: h } = p` is the field and declares a variable.
func TestUnpackNavigation(t *testing.T) {
	c := startTestServer(t)
	defer c.shutdownAndExit()
	c.initialize()

	uri := pathToURI(filepath.Join(t.TempDir(), "main.aster"))
	src := strings.Join([]string{
		"struct Point { x: i32, y: i32 }",
		"fn f(sink p: Point) -> i32 {",
		"    let Point { x, y: h } = sink p",
		"    return x + h",
		"}",
	}, "\n") + "\n"
	c.sendNotification("textDocument/didOpen", DidOpenTextDocumentParams{
		TextDocument: TextDocumentItem{URI: uri, LanguageID: "aster", Version: 1, Text: src},
	})
	if d := c.readDiagnostics(); len(d.Diagnostics) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", d.Diagnostics)
	}
	request := func(method string, params, result any) {
		t.Helper()
		c.sendRequest(method, params)
		_, _, raw, rpcErr := c.readResponse()
		if rpcErr != nil {
			t.Fatalf("%s: %+v", method, rpcErr)
		}
		if err := json.Unmarshal(raw, result); err != nil {
			t.Fatalf("%s: %v", method, err)
		}
	}
	doc := TextDocumentIdentifier{URI: uri}
	at := func(line, char int) TextDocumentPositionParams {
		return TextDocumentPositionParams{TextDocument: doc, Position: Position{Line: line, Character: char}}
	}

	for _, tc := range []struct {
		name string
		at   TextDocumentPositionParams
		want string
	}{
		{"a field's own name", at(2, 16), "let x: i32"},
		{"another name", at(2, 22), "let h: i32"},
	} {
		var hover Hover
		request("textDocument/hover", tc.at, &hover)
		if !strings.Contains(hover.Contents.Value, tc.want) {
			t.Errorf("hover over %s: %+v, want %q", tc.name, hover, tc.want)
		}
	}
	for _, tc := range []struct {
		name string
		at   TextDocumentPositionParams
		want Position
	}{
		{"x", at(3, 11), Position{Line: 2, Character: 16}},
		{"h", at(3, 15), Position{Line: 2, Character: 22}},
		{"the field y", at(2, 19), Position{Line: 0, Character: 23}},
		{"Point", at(2, 9), Position{Line: 0, Character: 7}},
	} {
		var loc Location
		request("textDocument/definition", tc.at, &loc)
		if loc.Range.Start != tc.want {
			t.Errorf("definition of %s at %+v, want %+v", tc.name, loc.Range.Start, tc.want)
		}
	}
	for _, tc := range []struct {
		name string
		at   TextDocumentPositionParams
		want []string
	}{
		{"the variable", at(3, 11), []string{"2:16 x: z", "3:11 z"}},
		{"the field", at(0, 15), []string{"0:15 z", "2:16 z: x"}},
		{"another name", at(3, 15), []string{"2:22 z", "3:15 z"}},
	} {
		var edit WorkspaceEdit
		request("textDocument/rename", RenameParams{TextDocument: doc, Position: tc.at.Position, NewName: "z"}, &edit)
		var got []string
		for _, e := range edit.Changes[uri] {
			got = append(got, fmt.Sprintf("%d:%d %s", e.Range.Start.Line, e.Range.Start.Character, e.NewText))
		}
		if !slices.Equal(got, tc.want) {
			t.Errorf("renaming %s: %v, want %v", tc.name, got, tc.want)
		}
	}
	var items []CompletionItem
	request("textDocument/completion", CompletionParams{TextDocument: doc, Position: Position{Line: 3, Character: 11}}, &items)
	for _, want := range []string{"x", "h"} {
		if !slices.ContainsFunc(items, func(it CompletionItem) bool { return it.Label == want && it.Detail == "i32" }) {
			t.Errorf("completion has no %q", want)
		}
	}
}

// A name before an argument is a use of the parameter.
func TestArgumentNameNavigation(t *testing.T) {
	c := startTestServer(t)
	defer c.shutdownAndExit()
	c.initialize()

	uri := pathToURI(filepath.Join(t.TempDir(), "main.aster"))
	src := strings.Join([]string{
		`import "std/json"`,
		"trait Put { fn put(self, item: i32) }",
		"fn size(w: i32, h: i32) -> i32 { return w * h }",
		"fn f<T: Put>(t: T, w: i32) -> i32 {",
		"    t.put(item: 1)",
		"    let s = json.encode(v: 1)",
		"    return size(w: w, h: s.len() as i32)",
		"}",
		`extern "C" fn abs(n: i32) -> i32`,
		"unsafe fn absolute() -> i32 { return abs(n: 1) }",
		"struct Box<T> { value: T }",
		"impl<T> Put for Box<T> { fn put(self, item: i32) { if item == 0 { return } } }",
		"struct Ignore { value: i32 }",
		"impl Put for Ignore { fn put(self, _: i32) {} }",
		"fn calls(b: Box<i32>) { b.put(item: 2) }",
	}, "\n") + "\n"
	c.sendNotification("textDocument/didOpen", DidOpenTextDocumentParams{
		TextDocument: TextDocumentItem{URI: uri, LanguageID: "aster", Version: 1, Text: src},
	})
	if d := c.readDiagnostics(); len(d.Diagnostics) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", d.Diagnostics)
	}
	request := func(method string, params, result any) {
		t.Helper()
		c.sendRequest(method, params)
		_, _, raw, rpcErr := c.readResponse()
		if rpcErr != nil {
			t.Fatalf("%s: %+v", method, rpcErr)
		}
		if err := json.Unmarshal(raw, result); err != nil {
			t.Fatalf("%s: %v", method, err)
		}
	}
	doc := TextDocumentIdentifier{URI: uri}
	at := func(line, char int) TextDocumentPositionParams {
		return TextDocumentPositionParams{TextDocument: doc, Position: Position{Line: line, Character: char}}
	}

	var hover Hover
	request("textDocument/hover", at(6, 16), &hover)
	if !strings.Contains(hover.Contents.Value, "w: i32") || hover.Range == nil || hover.Range.Start.Character != 16 || hover.Range.End.Character != 17 {
		t.Errorf("hover over a name: %+v", hover)
	}
	for _, tc := range []struct {
		name string
		at   TextDocumentPositionParams
		want Position
	}{
		{"a name", at(6, 16), Position{Line: 2, Character: 8}},
		{"the argument after it", at(6, 19), Position{Line: 3, Character: 19}},
		{"a name from a trait", at(4, 10), Position{Line: 1, Character: 25}},
		{"a name from an extern declaration", at(9, 41), Position{Line: 8, Character: 18}},
	} {
		var loc Location
		request("textDocument/definition", tc.at, &loc)
		if loc.URI != uri || loc.Range.Start != tc.want {
			t.Errorf("definition of %s at %+v, want %+v", tc.name, loc, tc.want)
		}
	}
	var loc Location
	request("textDocument/definition", at(5, 24), &loc)
	if !strings.HasSuffix(loc.URI, "json.aster") || loc.Range.End.Character != loc.Range.Start.Character+1 {
		t.Errorf("definition of a name from another package: %+v", loc)
	}
	var edit WorkspaceEdit
	request("textDocument/rename", RenameParams{TextDocument: doc, Position: Position{Line: 2, Character: 8}, NewName: "z"}, &edit)
	var got []string
	for _, e := range edit.Changes[uri] {
		got = append(got, fmt.Sprintf("%d:%d", e.Range.Start.Line, e.Range.Start.Character))
	}
	if want := []string{"2:8", "2:40", "6:16"}; !slices.Equal(got, want) {
		t.Errorf("renaming a parameter: %v, want %v", got, want)
	}
	for _, line := range []int{1, 4, 11, 14} {
		lines := strings.Split(src, "\n")
		char := strings.Index(lines[line], "item")
		var edit WorkspaceEdit
		request("textDocument/rename", RenameParams{TextDocument: doc, Position: Position{Line: line, Character: char}, NewName: "element"}, &edit)
		var got []string
		for _, e := range edit.Changes[uri] {
			got = append(got, fmt.Sprintf("%d:%d %s", e.Range.Start.Line, e.Range.Start.Character, e.NewText))
		}
		slices.Sort(got)
		want := []string{"1:25 element", "11:38 element", "11:54 element", "14:30 element", "4:10 element"}
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Errorf("renaming a trait parameter from line %d: %v, want %v", line, got, want)
		}
	}
}
