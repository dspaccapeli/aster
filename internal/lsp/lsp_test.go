package lsp

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"aster-lang/internal/driver"
)

type testClient struct {
	t      *testing.T
	tr     *Transport
	inW    *io.PipeWriter
	outR   *io.PipeReader
	srv    *Server
	doneCh chan error
	nextID int
}

func startTestServer(t *testing.T) *testClient {
	t.Helper()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	srv := NewServer(inR, outW, driver.Options{})
	doneCh := make(chan error, 1)
	go func() {
		err := srv.Serve()
		_ = outW.Close()
		doneCh <- err
	}()
	return &testClient{
		t:      t,
		tr:     NewTransport(outR, inW),
		inW:    inW,
		outR:   outR,
		srv:    srv,
		doneCh: doneCh,
	}
}

func (c *testClient) sendRequest(method string, params any) int {
	c.t.Helper()
	c.nextID++
	id := c.nextID
	msg := map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  method,
	}
	if params != nil {
		msg["params"] = params
	}
	if err := c.tr.WriteMessage(msg); err != nil {
		c.t.Fatalf("WriteMessage(%s): %v", method, err)
	}
	return id
}

func (c *testClient) sendNotification(method string, params any) {
	c.t.Helper()
	msg := map[string]any{
		"jsonrpc": "2.0",
		"method":  method,
	}
	if params != nil {
		msg["params"] = params
	}
	if err := c.tr.WriteMessage(msg); err != nil {
		c.t.Fatalf("WriteMessage(%s): %v", method, err)
	}
}

func (c *testClient) readRaw() []byte {
	c.t.Helper()
	raw, err := c.tr.ReadMessage()
	if err != nil {
		c.t.Fatalf("ReadMessage: %v", err)
	}
	return raw
}

func (c *testClient) readResponse() (raw []byte, id int, result json.RawMessage, rpcErr *rpcError) {
	c.t.Helper()
	raw = c.readRaw()
	var env struct {
		ID     int             `json:"id"`
		Result json.RawMessage `json:"result"`
		Error  *rpcError       `json:"error"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		c.t.Fatalf("unmarshal response %s: %v", string(raw), err)
	}
	return raw, env.ID, env.Result, env.Error
}

func (c *testClient) readDiagnostics() PublishDiagnosticsParams {
	c.t.Helper()
	raw := c.readRaw()
	var env struct {
		Method string                   `json:"method"`
		Params PublishDiagnosticsParams `json:"params"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		c.t.Fatalf("unmarshal notification %s: %v", string(raw), err)
	}
	if env.Method != "textDocument/publishDiagnostics" {
		c.t.Fatalf("expected publishDiagnostics, got %q (%s)", env.Method, string(raw))
	}
	return env.Params
}

func (c *testClient) initialize() InitializeResult {
	c.t.Helper()
	id := c.sendRequest("initialize", InitializeParams{RootURI: pathToURI(c.t.TempDir())})
	_, gotID, resRaw, rpcErr := c.readResponse()
	if rpcErr != nil {
		c.t.Fatalf("initialize error: %+v", rpcErr)
	}
	if gotID != id {
		c.t.Fatalf("initialize id mismatch: got %d want %d", gotID, id)
	}
	var res InitializeResult
	if err := json.Unmarshal(resRaw, &res); err != nil {
		c.t.Fatalf("unmarshal InitializeResult: %v", err)
	}
	c.sendNotification("initialized", map[string]any{})
	return res
}

func (c *testClient) shutdownAndExit() {
	c.t.Helper()
	id := c.sendRequest("shutdown", nil)
	raw, gotID, _, rpcErr := c.readResponse()
	if rpcErr != nil {
		c.t.Fatalf("shutdown error: %+v", rpcErr)
	}
	if gotID != id {
		c.t.Fatalf("shutdown id mismatch: got %d want %d", gotID, id)
	}
	if !bytes.Contains(raw, []byte(`"result":null`)) {
		c.t.Fatalf("shutdown response must contain explicit null result, got %s", string(raw))
	}
	c.sendNotification("exit", nil)
	_ = c.inW.Close()
	if err := <-c.doneCh; err != nil {
		c.t.Fatalf("server returned error: %v", err)
	}
	if c.srv.ExitCode() != 0 {
		c.t.Fatalf("expected exit code 0 after shutdown+exit, got %d", c.srv.ExitCode())
	}
}

func TestLifecycleInitializeShutdownExit(t *testing.T) {
	c := startTestServer(t)

	// Request before initialize must fail with ServerNotInitialized (-32002).
	c.sendRequest("textDocument/hover", TextDocumentPositionParams{})
	_, _, _, rpcErr := c.readResponse()
	if rpcErr == nil || rpcErr.Code != CodeServerNotInitialized {
		t.Fatalf("expected ServerNotInitialized (-32002), got %+v", rpcErr)
	}

	res := c.initialize()
	if !res.Capabilities.HoverProvider || !res.Capabilities.DefinitionProvider {
		t.Fatalf("expected hover and definition capabilities, got %+v", res.Capabilities)
	}
	if !res.Capabilities.TextDocumentSync.OpenClose || res.Capabilities.TextDocumentSync.Change != SyncFull {
		t.Fatalf("unexpected sync capabilities: %+v", res.Capabilities.TextDocumentSync)
	}

	// Unknown method returns MethodNotFound (-32601).
	c.sendRequest("aster/nonExistent", nil)
	_, _, _, rpcErr = c.readResponse()
	if rpcErr == nil || rpcErr.Code != CodeMethodNotFound {
		t.Fatalf("expected MethodNotFound (-32601), got %+v", rpcErr)
	}

	c.shutdownAndExit()
}

func TestExitWithoutShutdownReturnsOne(t *testing.T) {
	c := startTestServer(t)
	c.initialize()
	c.sendNotification("exit", nil)
	_ = c.inW.Close()
	if err := <-c.doneCh; err != nil {
		t.Fatalf("Serve error: %v", err)
	}
	if c.srv.ExitCode() != 1 {
		t.Fatalf("expected exit code 1 without shutdown, got %d", c.srv.ExitCode())
	}
}

func TestDiagnosticsLiveSyntaxTypeBorrowAndClear(t *testing.T) {
	c := startTestServer(t)
	defer c.shutdownAndExit()
	c.initialize()

	dir := t.TempDir()
	uri := pathToURI(filepath.Join(dir, "main.aster"))

	// 1. Valid file -> empty diagnostics array.
	c.sendNotification("textDocument/didOpen", DidOpenTextDocumentParams{
		TextDocument: TextDocumentItem{
			URI:        uri,
			LanguageID: "aster",
			Version:    1,
			Text:       "fn main() {\n    let _x = 42\n}\n",
		},
	})
	diagParams := c.readDiagnostics()
	if diagParams.URI != uri || len(diagParams.Diagnostics) != 0 {
		t.Fatalf("expected 0 diagnostics for valid code, got %+v", diagParams)
	}

	// 2. Syntax error via didChange.
	c.sendNotification("textDocument/didChange", DidChangeTextDocumentParams{
		TextDocument: VersionedTextDocumentIdentifier{URI: uri, Version: 2},
		ContentChanges: []TextDocumentContentChangeEvent{
			{Text: "fn main( {\n}\n"},
		},
	})
	diagParams = c.readDiagnostics()
	if len(diagParams.Diagnostics) == 0 {
		t.Fatalf("expected syntax diagnostic, got none")
	}

	// 3. Type error via didChange.
	c.sendNotification("textDocument/didChange", DidChangeTextDocumentParams{
		TextDocument: VersionedTextDocumentIdentifier{URI: uri, Version: 3},
		ContentChanges: []TextDocumentContentChangeEvent{
			{Text: "fn main() {\n    let x: i32 = \"hello\"\n}\n"},
		},
	})
	diagParams = c.readDiagnostics()
	if len(diagParams.Diagnostics) == 0 {
		t.Fatalf("expected type diagnostic, got none")
	}
	if diagParams.Diagnostics[0].Range.Start.Line != 1 {
		t.Fatalf("expected type error on line 1, got line %d (%+v)", diagParams.Diagnostics[0].Range.Start.Line, diagParams.Diagnostics[0])
	}

	// 4. Borrow / ownership error (use after move) via didChange.
	borrowErrSrc := strings.Join([]string{
		"struct Box { v: i32 }",
		"fn take(sink b: Box) {}",
		"fn main() {",
		"    let b = Box { v: 1 }",
		"    take(sink b)",
		"    take(sink b)",
		"}",
	}, "\n") + "\n"
	c.sendNotification("textDocument/didChange", DidChangeTextDocumentParams{
		TextDocument: VersionedTextDocumentIdentifier{URI: uri, Version: 4},
		ContentChanges: []TextDocumentContentChangeEvent{
			{Text: borrowErrSrc},
		},
	})
	diagParams = c.readDiagnostics()
	if len(diagParams.Diagnostics) == 0 {
		t.Fatalf("expected borrow/ownership diagnostic, got none")
	}
	if !strings.Contains(strings.ToLower(diagParams.Diagnostics[0].Message), "move") {
		t.Fatalf("expected move diagnostic, got %q", diagParams.Diagnostics[0].Message)
	}
	if len(diagParams.Diagnostics[0].RelatedInformation) != 1 {
		t.Fatalf("expected 1 relatedInformation entry for move site, got %+v", diagParams.Diagnostics[0].RelatedInformation)
	}
	if rel := diagParams.Diagnostics[0].RelatedInformation[0]; rel.Location.Range.Start.Line != 4 || !strings.Contains(rel.Message, "moved here") {
		t.Fatalf("unexpected relatedInformation: %+v", rel)
	}

	// 5. Fix via didSave with text -> diagnostics cleared.
	fixed := "fn main() {\n    let _x = 1\n}\n"
	c.sendNotification("textDocument/didSave", DidSaveTextDocumentParams{
		TextDocument: TextDocumentIdentifier{URI: uri},
		Text:         &fixed,
	})
	diagParams = c.readDiagnostics()
	if len(diagParams.Diagnostics) != 0 {
		t.Fatalf("expected 0 diagnostics after fix, got %+v", diagParams.Diagnostics)
	}

	// 6. didClose clears diagnostics.
	c.sendNotification("textDocument/didClose", DidCloseTextDocumentParams{
		TextDocument: TextDocumentIdentifier{URI: uri},
	})
	diagParams = c.readDiagnostics()
	if diagParams.URI != uri || len(diagParams.Diagnostics) != 0 {
		t.Fatalf("expected empty diagnostics on didClose, got %+v", diagParams)
	}
}

func TestHoverInferredTypesAndSignatures(t *testing.T) {
	c := startTestServer(t)
	defer c.shutdownAndExit()
	c.initialize()

	src := strings.Join([]string{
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
		"fn add(a: i32, b: i32) -> i32 {",
		"    return a + b",
		"}",
		"",
		"fn main() {",
		"    let p = Point { x: 1, y: 2 }",
		"    let s = p.sum()",
		"    let z = add(s, 3)",
		"    give(1, || 2)",
		"    give(1, [sink z] || z)",
		"}",
		"",
		"fn give<T: Eq + Sendable>(x: T, sink f: @sendable sink fn() -> T) {}",
		"impl Point { borrow width(inout self) -> i32 { return self.x } }",
		"fn wide(p: Point) -> i32 { return p.width() }",
		"const LOW = 80",
		"struct Conf { port: i32 = LOW + 1, on: bool }",
		"fn conf() -> Conf { return Conf { port: 1, on: true } }",
	}, "\n") + "\n"

	dir := t.TempDir()
	uri := pathToURI(filepath.Join(dir, "main.aster"))
	c.sendNotification("textDocument/didOpen", DidOpenTextDocumentParams{
		TextDocument: TextDocumentItem{URI: uri, LanguageID: "aster", Version: 1, Text: src},
	})
	if d := c.readDiagnostics(); len(d.Diagnostics) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", d.Diagnostics)
	}

	hoverAt := func(line, char int) *Hover {
		c.sendRequest("textDocument/hover", TextDocumentPositionParams{
			TextDocument: TextDocumentIdentifier{URI: uri},
			Position:     Position{Line: line, Character: char},
		})
		_, _, raw, rpcErr := c.readResponse()
		if rpcErr != nil {
			t.Fatalf("hover(%d,%d) error: %+v", line, char, rpcErr)
		}
		if string(raw) == "null" {
			return nil
		}
		var h Hover
		if err := json.Unmarshal(raw, &h); err != nil {
			t.Fatalf("unmarshal hover: %v", err)
		}
		return &h
	}

	// Line 16: "    let p = Point { x: 1, y: 2 }" -> hover on `p` (char 8)
	if h := hoverAt(16, 8); h == nil || !strings.Contains(h.Contents.Value, "Point") {
		t.Fatalf("hover on `p` binding: got %+v, want Point", h)
	}
	// Line 17: "    let s = p.sum()" -> hover on `s` (char 8)
	if h := hoverAt(17, 8); h == nil || !strings.Contains(h.Contents.Value, "i32") {
		t.Fatalf("hover on `s` binding: got %+v, want i32", h)
	}
	// Line 17: "    let s = p.sum()" -> hover on `sum` (char 15)
	if h := hoverAt(17, 15); h == nil || !strings.Contains(h.Contents.Value, "fn sum(self) -> i32") {
		t.Fatalf("hover on `sum` call: got %+v, want fn sum(self) -> i32", h)
	}
	// Line 18: "    let z = add(s, 3)" -> hover on `add` (char 13)
	if h := hoverAt(18, 13); h == nil || !strings.Contains(h.Contents.Value, "fn add(a: i32, b: i32) -> i32") {
		t.Fatalf("hover on `add` call: got %+v, want fn add signature", h)
	}
	// Line 18: "    let z = add(s, 3)" -> hover on `s` arg (char 16)
	if h := hoverAt(18, 16); h == nil || !strings.Contains(h.Contents.Value, "i32") {
		t.Fatalf("hover on `s` arg: got %+v, want i32", h)
	}
	// Line 19: "    give(1, || 2)" -> hover on `give` (char 5)
	if h := hoverAt(19, 5); h == nil || !strings.Contains(h.Contents.Value, "fn give<T: Eq + Sendable>(x: T, sink f: @sendable sink fn() -> T)") {
		t.Fatalf("hover on `give` call: got %+v, want its Sendable bound and @sendable closure", h)
	}
	// Line 20: "    give(1, [sink z] || z)" -> hover on the captured `z` (char 18)
	if h := hoverAt(20, 18); h == nil || !strings.Contains(h.Contents.Value, "z: i32") {
		t.Fatalf("hover on captured `z`: got %+v, want z: i32", h)
	}
	// Line 25: hover on `width`, an accessor, shows the type of the place
	if h := hoverAt(25, 38); h == nil || !strings.Contains(h.Contents.Value, "borrow width(inout self) -> i32") {
		t.Fatalf("hover on `width` call: got %+v, want its accessor's signature", h)
	}
	// A field with a default shows it, in its declaration and in a literal. The default itself is an expression.
	for _, at := range [][2]int{{27, 14}, {28, 34}} {
		if h := hoverAt(at[0], at[1]); h == nil || !strings.Contains(h.Contents.Value, "(field) port: i32 = 81") {
			t.Fatalf("hover on `port` at %v: got %+v, want its type and default", at, h)
		}
	}
	if h := hoverAt(27, 26); h == nil || strings.Contains(h.Contents.Value, "(field)") || !strings.Contains(h.Contents.Value, "i32") {
		t.Fatalf("hover on `LOW` in a default: got %+v, want i32", h)
	}
	// Empty line 4 -> null
	if h := hoverAt(4, 0); h != nil {
		t.Fatalf("expected nil hover on blank line, got %+v", h)
	}
}

func TestDefinitionLocalAndCrossPackage(t *testing.T) {
	c := startTestServer(t)
	defer c.shutdownAndExit()
	c.initialize()

	root := t.TempDir()
	geomDir := filepath.Join(root, "geometry")
	appDir := filepath.Join(root, "app")
	if err := os.MkdirAll(geomDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(appDir, 0o755); err != nil {
		t.Fatal(err)
	}

	geomPath := filepath.Join(geomDir, "vec.aster")
	geomSrc := strings.Join([]string{
		"pub struct Vec2 {",
		"    pub x: i32,",
		"    pub y: i32,",
		"}",
		"",
		"pub fn dot(a: Vec2, b: Vec2) -> i32 {",
		"    return a.x * b.x + a.y * b.y",
		"}",
	}, "\n") + "\n"
	if err := os.WriteFile(geomPath, []byte(geomSrc), 0o644); err != nil {
		t.Fatal(err)
	}

	appPath := filepath.Join(appDir, "main.aster")
	appSrc := strings.Join([]string{
		`import "geometry"`,
		"",
		"struct Pair {",
		"    left: i32,",
		"    right: i32,",
		"}",
		"",
		"impl Pair {",
		"    fn total(self) -> i32 {",
		"        return self.left + self.right",
		"    }",
		"}",
		"",
		"fn helper(n: i32) -> i32 {",
		"    return n + 1",
		"}",
		"",
		"fn main() {",
		"    let p = Pair { left: 2, right: 3 }",
		"    let a = p.left",
		"    let b = p.total()",
		"    let c = helper(a)",
		"    let v = geometry.Vec2 { x: b, y: c }",
		"    let d = geometry.dot(v, v)",
		"    let f: fn() -> i32 = [sink d] || d",
		"    let _ = f()",
		"}",
	}, "\n") + "\n"
	if err := os.WriteFile(appPath, []byte(appSrc), 0o644); err != nil {
		t.Fatal(err)
	}

	appURI := pathToURI(appPath)
	geomURI := pathToURI(geomPath)

	c.sendNotification("textDocument/didOpen", DidOpenTextDocumentParams{
		TextDocument: TextDocumentItem{URI: appURI, LanguageID: "aster", Version: 1, Text: appSrc},
	})
	if d := c.readDiagnostics(); len(d.Diagnostics) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", d.Diagnostics)
	}

	defAt := func(line, char int) *Location {
		c.sendRequest("textDocument/definition", TextDocumentPositionParams{
			TextDocument: TextDocumentIdentifier{URI: appURI},
			Position:     Position{Line: line, Character: char},
		})
		_, _, raw, rpcErr := c.readResponse()
		if rpcErr != nil {
			t.Fatalf("definition(%d,%d) error: %+v", line, char, rpcErr)
		}
		if string(raw) == "null" {
			return nil
		}
		var loc Location
		if err := json.Unmarshal(raw, &loc); err != nil {
			t.Fatalf("unmarshal Location: %v", err)
		}
		return &loc
	}

	// Local variable `a` in `helper(a)` (line 21, char 19) -> line 19 `let a = p.left`
	if loc := defAt(21, 19); loc == nil || loc.URI != appURI || loc.Range.Start.Line != 19 {
		t.Fatalf("def for local `a`: got %+v, want line 19", loc)
	}
	// Function `helper` in `helper(a)` (line 21, char 13) -> line 13 `fn helper`
	if loc := defAt(21, 13); loc == nil || loc.URI != appURI || loc.Range.Start.Line != 13 {
		t.Fatalf("def for fn `helper`: got %+v, want line 13", loc)
	}
	// Struct field `left` in `p.left` (line 19, char 15) -> line 3 `left: i32`
	if loc := defAt(19, 15); loc == nil || loc.URI != appURI || loc.Range.Start.Line != 3 {
		t.Fatalf("def for field `left`: got %+v, want line 3", loc)
	}
	// Method `total` in `p.total()` (line 20, char 15) -> line 8 `fn total`
	if loc := defAt(20, 15); loc == nil || loc.URI != appURI || loc.Range.Start.Line != 8 {
		t.Fatalf("def for method `total`: got %+v, want line 8", loc)
	}
	// Parameter `n` in `return n + 1` (line 14, char 11) -> line 13 `n: i32`
	if loc := defAt(14, 11); loc == nil || loc.URI != appURI || loc.Range.Start.Line != 13 {
		t.Fatalf("def for param `n`: got %+v, want line 13", loc)
	}
	// Captured `d` in `[sink d]` (line 24, char 31) -> line 23 `let d`
	if loc := defAt(24, 31); loc == nil || loc.URI != appURI || loc.Range.Start.Line != 23 {
		t.Fatalf("def for captured `d`: got %+v, want line 23", loc)
	}
	// Cross-package function `geometry.dot` (line 23, char 22) -> geomURI line 5 `pub fn dot`
	if loc := defAt(23, 22); loc == nil || loc.URI != geomURI || loc.Range.Start.Line != 5 {
		t.Fatalf("def for cross-pkg `geometry.dot`: got %+v, want %s line 5", loc, geomURI)
	}
	c.sendRequest("textDocument/rename", RenameParams{
		TextDocument: TextDocumentIdentifier{URI: appURI},
		Position:     Position{Line: 23, Character: 22},
		NewName:      "product",
	})
	_, _, edit, rpcErr := c.readResponse()
	if rpcErr != nil || string(edit) != "null" {
		t.Fatalf("rename without the declaration should return null, got %s, error %v", edit, rpcErr)
	}
	// Cross-package struct `geometry.Vec2` (line 22, char 22) -> geomURI line 0 `pub struct Vec2`
	if loc := defAt(22, 22); loc == nil || loc.URI != geomURI || loc.Range.Start.Line != 0 {
		t.Fatalf("def for cross-pkg `geometry.Vec2`: got %+v, want %s line 0", loc, geomURI)
	}
}

func TestIncrementalDidChange(t *testing.T) {
	c := startTestServer(t)
	defer c.shutdownAndExit()
	c.initialize()

	uri := pathToURI(filepath.Join(t.TempDir(), "inc.aster"))
	c.sendNotification("textDocument/didOpen", DidOpenTextDocumentParams{
		TextDocument: TextDocumentItem{
			URI:        uri,
			LanguageID: "aster",
			Version:    1,
			Text:       "fn main() {\n    let _x: i32 = 1\n}\n",
		},
	})
	if d := c.readDiagnostics(); len(d.Diagnostics) != 0 {
		t.Fatalf("expected 0 diags, got %+v", d.Diagnostics)
	}

	// Replace `1` at line 1, char 18..19 with `"bad"`.
	c.sendNotification("textDocument/didChange", DidChangeTextDocumentParams{
		TextDocument: VersionedTextDocumentIdentifier{URI: uri, Version: 2},
		ContentChanges: []TextDocumentContentChangeEvent{
			{
				Range: &Range{
					Start: Position{Line: 1, Character: 18},
					End:   Position{Line: 1, Character: 19},
				},
				Text: `"bad"`,
			},
		},
	})
	if d := c.readDiagnostics(); len(d.Diagnostics) == 0 {
		t.Fatalf("expected type error after incremental edit, got none")
	}
}

func TestHoverAndDefinitionLocalConst(t *testing.T) {
	t.Parallel()
	c := startTestServer(t)
	defer c.shutdownAndExit()
	c.initialize()

	src := strings.Join([]string{
		"const TOP = 100",
		"fn f(code: i32) -> i32 {",
		"    const NOT_FOUND = 404",
		"    const TOP = 7",
		"    let x = NOT_FOUND + TOP",
		"    return x + code",
		"}",
		"",
	}, "\n")
	uri := pathToURI(filepath.Join(t.TempDir(), "local_const.aster"))
	c.sendNotification("textDocument/didOpen", DidOpenTextDocumentParams{
		TextDocument: TextDocumentItem{URI: uri, LanguageID: "aster", Version: 1, Text: src},
	})
	if d := c.readDiagnostics(); len(d.Diagnostics) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", d.Diagnostics)
	}

	hoverAt := func(line, char int) string {
		c.sendRequest("textDocument/hover", TextDocumentPositionParams{
			TextDocument: TextDocumentIdentifier{URI: uri},
			Position:     Position{Line: line, Character: char},
		})
		_, _, raw, rpcErr := c.readResponse()
		if rpcErr != nil {
			t.Fatalf("hover(%d,%d) error: %+v", line, char, rpcErr)
		}
		if string(raw) == "null" {
			return ""
		}
		var h Hover
		if err := json.Unmarshal(raw, &h); err != nil {
			t.Fatalf("unmarshal Hover: %v", err)
		}
		return h.Contents.Value
	}

	defAt := func(line, char int) *Location {
		c.sendRequest("textDocument/definition", TextDocumentPositionParams{
			TextDocument: TextDocumentIdentifier{URI: uri},
			Position:     Position{Line: line, Character: char},
		})
		_, _, raw, rpcErr := c.readResponse()
		if rpcErr != nil {
			t.Fatalf("definition(%d,%d) error: %+v", line, char, rpcErr)
		}
		if string(raw) == "null" {
			return nil
		}
		var loc Location
		if err := json.Unmarshal(raw, &loc); err != nil {
			t.Fatalf("unmarshal Location: %v", err)
		}
		return &loc
	}

	// Hover on local const declaration name `NOT_FOUND` (line 2, char 12).
	if got := hoverAt(2, 12); !strings.Contains(got, "const NOT_FOUND: i32") {
		t.Fatalf("hover on local const decl: got %q, want const NOT_FOUND: i32", got)
	}
	// Hover on local const use `NOT_FOUND` (line 4, char 14).
	if got := hoverAt(4, 14); !strings.Contains(got, "const NOT_FOUND: i32") {
		t.Fatalf("hover on local const use: got %q, want const NOT_FOUND: i32", got)
	}
	// Go-to-definition on local const use `NOT_FOUND` (line 4, char 14) -> line 2.
	if loc := defAt(4, 14); loc == nil || loc.URI != uri || loc.Range.Start.Line != 2 {
		t.Fatalf("def for local const NOT_FOUND: got %+v, want line 2", loc)
	}
	// Go-to-definition on shadowed local const `TOP` (line 4, char 25) -> line 3 (not line 0).
	if loc := defAt(4, 25); loc == nil || loc.URI != uri || loc.Range.Start.Line != 3 {
		t.Fatalf("def for shadowed local const TOP: got %+v, want line 3", loc)
	}
}

func TestHoverAndDefinitionLocalDecls(t *testing.T) {
	t.Parallel()
	c := startTestServer(t)
	defer c.shutdownAndExit()
	c.initialize()

	src := strings.Join([]string{
		"struct Pair { top: i32 }",
		"fn helper() -> i32 { return 0 }",
		"fn f() -> i32 {",
		"    struct Pair { a: i32, b: i32 }",
		"    enum Kind { One, Two }",
		"    fn helper(p: Pair) -> i32 { return p.a + p.b }",
		"    let p: Pair = Pair { a: 1, b: 2 }",
		"    let _k = Kind.One",
		"    return helper(p)",
		"}",
		"",
	}, "\n")
	uri := pathToURI(filepath.Join(t.TempDir(), "local_decls.aster"))
	c.sendNotification("textDocument/didOpen", DidOpenTextDocumentParams{
		TextDocument: TextDocumentItem{URI: uri, LanguageID: "aster", Version: 1, Text: src},
	})
	if d := c.readDiagnostics(); len(d.Diagnostics) != 0 {
		t.Fatalf("unexpected diagnostics: %+v", d.Diagnostics)
	}

	hoverAt := func(line, char int) string {
		c.sendRequest("textDocument/hover", TextDocumentPositionParams{
			TextDocument: TextDocumentIdentifier{URI: uri},
			Position:     Position{Line: line, Character: char},
		})
		_, _, raw, rpcErr := c.readResponse()
		if rpcErr != nil {
			t.Fatalf("hover(%d,%d) error: %+v", line, char, rpcErr)
		}
		if string(raw) == "null" {
			return ""
		}
		var h Hover
		if err := json.Unmarshal(raw, &h); err != nil {
			t.Fatalf("unmarshal Hover: %v", err)
		}
		return h.Contents.Value
	}

	defAt := func(line, char int) *Location {
		c.sendRequest("textDocument/definition", TextDocumentPositionParams{
			TextDocument: TextDocumentIdentifier{URI: uri},
			Position:     Position{Line: line, Character: char},
		})
		_, _, raw, rpcErr := c.readResponse()
		if rpcErr != nil {
			t.Fatalf("definition(%d,%d) error: %+v", line, char, rpcErr)
		}
		if string(raw) == "null" {
			return nil
		}
		var loc Location
		if err := json.Unmarshal(raw, &loc); err != nil {
			t.Fatalf("unmarshal Location: %v", err)
		}
		return &loc
	}

	// Hover on local struct type annotation `Pair` (line 6, char 12).
	if got := hoverAt(6, 12); !strings.Contains(got, "struct Pair") {
		t.Fatalf("hover on local struct Pair: got %q, want struct Pair", got)
	}
	// Hover on local struct field `p.a` inside local fn `helper` (line 5, char 41).
	if got := hoverAt(5, 41); !strings.Contains(got, "(field) a: i32") {
		t.Fatalf("hover on local struct field a: got %q, want (field) a: i32", got)
	}
	// Hover on local enum `Kind` (line 7, char 14).
	if got := hoverAt(7, 14); !strings.Contains(got, "enum Kind") {
		t.Fatalf("hover on local enum Kind: got %q, want enum Kind", got)
	}
	// Hover on local fn call `helper` (line 8, char 13) -> local helper(p: Pair) -> i32.
	if got := hoverAt(8, 13); !strings.Contains(got, "fn helper(p: Pair) -> i32") {
		t.Fatalf("hover on local fn helper: got %q, want fn helper(p: Pair) -> i32", got)
	}
	// Go-to-definition on shadowed local struct `Pair` (line 6, char 12) -> line 3 (not line 0).
	if loc := defAt(6, 12); loc == nil || loc.URI != uri || loc.Range.Start.Line != 3 {
		t.Fatalf("def for local struct Pair: got %+v, want line 3", loc)
	}
	// Go-to-definition on local enum `Kind` (line 7, char 14) -> line 4.
	if loc := defAt(7, 14); loc == nil || loc.URI != uri || loc.Range.Start.Line != 4 {
		t.Fatalf("def for local enum Kind: got %+v, want line 4", loc)
	}
	// Go-to-definition on shadowed local fn `helper` (line 8, char 13) -> line 5 (not line 1).
	if loc := defAt(8, 13); loc == nil || loc.URI != uri || loc.Range.Start.Line != 5 {
		t.Fatalf("def for local fn helper: got %+v, want line 5", loc)
	}
}

func TestLSPWarningsAndRelatedInformation(t *testing.T) {
	c := startTestServer(t)
	defer c.shutdownAndExit()
	c.initialize()

	root := t.TempDir()
	helperDir := filepath.Join(root, "helper")
	appDir := filepath.Join(root, "app")
	if err := os.MkdirAll(helperDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(appDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(helperDir, "helper.aster"), []byte("pub fn noop() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	uri := pathToURI(filepath.Join(appDir, "warn.aster"))
	src := strings.Join([]string{
		`import "helper"`,
		`fn main() {`,
		`    let unused = 42`,
		`}`,
	}, "\n") + "\n"
	c.sendNotification("textDocument/didOpen", DidOpenTextDocumentParams{
		TextDocument: TextDocumentItem{
			URI:        uri,
			LanguageID: "aster",
			Version:    1,
			Text:       src,
		},
	})
	d := c.readDiagnostics()
	if len(d.Diagnostics) != 2 {
		t.Fatalf("expected 2 warnings, got %+v", d.Diagnostics)
	}
	for _, diag := range d.Diagnostics {
		if diag.Severity != SeverityWarning {
			t.Errorf("expected SeverityWarning (%d), got %d for %q", SeverityWarning, diag.Severity, diag.Message)
		}
	}
}
