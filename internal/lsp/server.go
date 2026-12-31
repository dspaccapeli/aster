package lsp

import (
	"encoding/json"
	"io"
	"path/filepath"

	"aster-lang/internal/asterfmt"
	"aster-lang/internal/diag"
	"aster-lang/internal/driver"
	"aster-lang/internal/semantic"
	"aster-lang/internal/version"
)

type document struct {
	uri      string
	path     string
	version  int
	text     string
	analysis *driver.AnalysisResult
}

// Server implements a zero-dependency LSP server over JSON-RPC 2.0 stdio.
type Server struct {
	transport   *Transport
	opts        driver.Options
	docs        map[string]*document // uri -> open document
	depCache    semantic.ASTCache    // parsed ASTs of unchanged dependency files
	initialized bool
	shutdown    bool
	exitCode    int
	exited      bool
}

// NewServer creates an LSP server reading from in and writing to out.
func NewServer(in io.Reader, out io.Writer, opts driver.Options) *Server {
	return &Server{
		transport: NewTransport(in, out),
		opts:      opts,
		docs:      make(map[string]*document),
		depCache:  make(semantic.ASTCache),
		exitCode:  1,
	}
}

// ExitCode returns 0 if shutdown was requested before exit, or 1 otherwise (per LSP spec).
func (s *Server) ExitCode() int {
	return s.exitCode
}

// Serve runs the JSON-RPC message loop until `exit` or EOF on input.
func (s *Server) Serve() error {
	for !s.exited {
		raw, err := s.transport.ReadMessage()
		if err != nil {
			if err == io.EOF {
				if s.shutdown {
					s.exitCode = 0
				}
				return nil
			}
			return err
		}
		var msg rpcMessage
		if err := json.Unmarshal(raw, &msg); err != nil {
			_ = s.sendError(json.RawMessage("null"), CodeParseError, "parse error: "+err.Error())
			continue
		}
		if msg.Method == "" {
			// Ignore responses or malformed messages without a method.
			continue
		}
		s.handleMessage(msg)
	}
	return nil
}

func (s *Server) isRequest(msg rpcMessage) bool {
	return len(msg.ID) > 0 && string(msg.ID) != "null"
}

func (s *Server) sendResult(id json.RawMessage, result any) error {
	return s.transport.WriteMessage(rpcSuccess{
		JSONRPC: "2.0",
		ID:      id,
		Result:  result,
	})
}

func (s *Server) sendError(id json.RawMessage, code int, message string) error {
	return s.transport.WriteMessage(rpcFailure{
		JSONRPC: "2.0",
		ID:      id,
		Error:   &rpcError{Code: code, Message: message},
	})
}

func (s *Server) sendNotification(method string, params any) error {
	return s.transport.WriteMessage(rpcNotification{
		JSONRPC: "2.0",
		Method:  method,
		Params:  params,
	})
}

func (s *Server) handleMessage(msg rpcMessage) {
	if msg.Method == "exit" {
		if s.shutdown {
			s.exitCode = 0
		} else {
			s.exitCode = 1
		}
		s.exited = true
		return
	}

	if !s.initialized && msg.Method != "initialize" {
		if s.isRequest(msg) {
			_ = s.sendError(msg.ID, CodeServerNotInitialized, "server not initialized")
		}
		return
	}

	switch msg.Method {
	case "initialize":
		s.handleInitialize(msg)
	case "initialized":
		// Notification; nothing to do.
	case "shutdown":
		s.shutdown = true
		if s.isRequest(msg) {
			_ = s.sendResult(msg.ID, nil)
		}
	case "textDocument/didOpen":
		s.handleDidOpen(msg)
	case "textDocument/didChange":
		s.handleDidChange(msg)
	case "textDocument/didSave":
		s.handleDidSave(msg)
	case "textDocument/didClose":
		s.handleDidClose(msg)
	case "textDocument/hover":
		s.handleHover(msg)
	case "textDocument/definition":
		s.handleDefinition(msg)
	case "textDocument/completion":
		s.handleCompletion(msg)
	case "textDocument/signatureHelp":
		s.handleSignatureHelp(msg)
	case "textDocument/documentSymbol":
		s.handleDocumentSymbol(msg)
	case "textDocument/references":
		s.handleReferences(msg)
	case "textDocument/rename":
		s.handleRename(msg)
	case "textDocument/formatting":
		s.handleFormatting(msg)
	case "$/cancelRequest", "$/setTrace":
		// Standard optional notifications; ignore cleanly.
	default:
		if s.isRequest(msg) {
			_ = s.sendError(msg.ID, CodeMethodNotFound, "method not found: "+msg.Method)
		}
	}
}

func (s *Server) handleInitialize(msg rpcMessage) {
	var params InitializeParams
	if len(msg.Params) > 0 {
		_ = json.Unmarshal(msg.Params, &params)
	}
	s.initialized = true
	res := InitializeResult{
		Capabilities: ServerCapabilities{
			TextDocumentSync: TextDocumentSyncOptions{
				OpenClose: true,
				Change:    SyncFull,
				Save:      &SaveOptions{IncludeText: true},
			},
			HoverProvider:      true,
			DefinitionProvider: true,
			CompletionProvider: &CompletionOptions{
				TriggerCharacters: []string{"."},
			},
			SignatureHelpProvider: &SignatureHelpOptions{
				TriggerCharacters: []string{"(", ","},
			},
			DocumentSymbolProvider:     true,
			ReferencesProvider:         true,
			RenameProvider:             true,
			DocumentFormattingProvider: true,
		},
		ServerInfo: &ServerInfo{
			Name:    "aster-lsp",
			Version: version.Number,
		},
	}
	if s.isRequest(msg) {
		_ = s.sendResult(msg.ID, res)
	}
}

func (s *Server) handleDidOpen(msg rpcMessage) {
	var params DidOpenTextDocumentParams
	if err := json.Unmarshal(msg.Params, &params); err != nil {
		return
	}
	td := params.TextDocument
	doc := &document{
		uri:     td.URI,
		path:    uriToPath(td.URI),
		version: td.Version,
		text:    td.Text,
	}
	s.docs[td.URI] = doc
	s.invalidateDir(filepath.Dir(doc.path))
	s.analyzeAndPublish(doc)
}

func (s *Server) handleDidChange(msg rpcMessage) {
	var params DidChangeTextDocumentParams
	if err := json.Unmarshal(msg.Params, &params); err != nil {
		return
	}
	doc, ok := s.docs[params.TextDocument.URI]
	if !ok {
		doc = &document{
			uri:  params.TextDocument.URI,
			path: uriToPath(params.TextDocument.URI),
		}
		s.docs[params.TextDocument.URI] = doc
	}
	doc.version = params.TextDocument.Version
	for _, ch := range params.ContentChanges {
		doc.text = applyContentChange(doc.text, ch)
	}
	s.invalidateDir(filepath.Dir(doc.path))
	s.analyzeAndPublish(doc)
}

func (s *Server) handleDidSave(msg rpcMessage) {
	var params DidSaveTextDocumentParams
	if err := json.Unmarshal(msg.Params, &params); err != nil {
		return
	}
	doc, ok := s.docs[params.TextDocument.URI]
	if !ok {
		return
	}
	if params.Text != nil {
		doc.text = *params.Text
	}
	s.invalidateDir(filepath.Dir(doc.path))
	s.analyzeAndPublish(doc)
}

func (s *Server) handleDidClose(msg rpcMessage) {
	var params DidCloseTextDocumentParams
	if err := json.Unmarshal(msg.Params, &params); err != nil {
		return
	}
	if doc, ok := s.docs[params.TextDocument.URI]; ok {
		dir := filepath.Dir(doc.path)
		delete(s.docs, params.TextDocument.URI)
		s.invalidateDir(dir)
	}
	// Clear diagnostics for the closed document.
	_ = s.sendNotification("textDocument/publishDiagnostics", PublishDiagnosticsParams{
		URI:         params.TextDocument.URI,
		Diagnostics: []Diagnostic{},
	})
}

func (s *Server) handleHover(msg rpcMessage) {
	s.answerAtPosition(msg, "hover", func(doc *document, pos Position) any {
		return computeHover(doc.analysis, doc.path, pos)
	})
}

func (s *Server) handleDefinition(msg rpcMessage) {
	s.answerAtPosition(msg, "definition", func(doc *document, pos Position) any {
		return computeDefinition(doc.analysis, doc.path, pos, s.overlays(), s.depCache)
	})
}

func (s *Server) handleCompletion(msg rpcMessage) {
	s.answerAtPosition(msg, "completion", func(doc *document, pos Position) any {
		return computeCompletion(doc.analysis, doc.text, doc.path, pos)
	})
}

func (s *Server) handleSignatureHelp(msg rpcMessage) {
	s.answerAtPosition(msg, "signatureHelp", func(doc *document, pos Position) any {
		return computeSignatureHelp(doc.analysis, doc.text, doc.path, pos)
	})
}

func (s *Server) handleDocumentSymbol(msg rpcMessage) {
	if !s.isRequest(msg) {
		return
	}
	var params DocumentSymbolParams
	if err := json.Unmarshal(msg.Params, &params); err != nil {
		_ = s.sendError(msg.ID, CodeInvalidParams, "invalid documentSymbol params: "+err.Error())
		return
	}
	doc := s.ensureAnalyzed(params.TextDocument.URI)
	if doc == nil || doc.analysis == nil {
		_ = s.sendResult(msg.ID, []DocumentSymbol{})
		return
	}
	_ = s.sendResult(msg.ID, computeDocumentSymbols(doc.analysis, doc.path))
}

func (s *Server) handleReferences(msg rpcMessage) {
	if !s.isRequest(msg) {
		return
	}
	var params ReferenceParams
	if err := json.Unmarshal(msg.Params, &params); err != nil {
		_ = s.sendError(msg.ID, CodeInvalidParams, "invalid references params: "+err.Error())
		return
	}
	doc := s.ensureAnalyzed(params.TextDocument.URI)
	if doc == nil || doc.analysis == nil {
		_ = s.sendResult(msg.ID, []Location{})
		return
	}
	locs, _ := computeReferences(doc.analysis, doc.path, params.Position, params.Context.IncludeDeclaration, s.overlays(), s.depCache)
	if locs == nil {
		locs = []Location{}
	}
	_ = s.sendResult(msg.ID, locs)
}

func (s *Server) handleRename(msg rpcMessage) {
	if !s.isRequest(msg) {
		return
	}
	var params RenameParams
	if err := json.Unmarshal(msg.Params, &params); err != nil {
		_ = s.sendError(msg.ID, CodeInvalidParams, "invalid rename params: "+err.Error())
		return
	}
	doc := s.ensureAnalyzed(params.TextDocument.URI)
	if doc == nil || doc.analysis == nil {
		_ = s.sendResult(msg.ID, nil)
		return
	}
	edit, err := computeRename(doc.analysis, doc.path, params.Position, params.NewName, s.overlays(), s.depCache)
	if err != nil {
		_ = s.sendError(msg.ID, CodeInvalidParams, err.Error())
		return
	}
	_ = s.sendResult(msg.ID, edit)
}

func (s *Server) handleFormatting(msg rpcMessage) {
	if !s.isRequest(msg) {
		return
	}
	var params DocumentFormattingParams
	if err := json.Unmarshal(msg.Params, &params); err != nil {
		_ = s.sendError(msg.ID, CodeInvalidParams, "invalid formatting params: "+err.Error())
		return
	}
	doc, ok := s.docs[params.TextDocument.URI]
	if !ok {
		_ = s.sendResult(msg.ID, []TextEdit{})
		return
	}
	formatted, err := asterfmt.FormatFile(doc.path, []byte(doc.text))
	if err != nil || string(formatted) == doc.text {
		_ = s.sendResult(msg.ID, []TextEdit{})
		return
	}
	endPos := textEndPosition(doc.text)
	_ = s.sendResult(msg.ID, []TextEdit{
		{
			Range: Range{
				Start: Position{Line: 0, Character: 0},
				End:   endPos,
			},
			NewText: string(formatted),
		},
	})
}

func textEndPosition(text string) Position {
	line := 0
	lastNL := -1
	for i := 0; i < len(text); i++ {
		if text[i] == '\n' {
			line++
			lastNL = i
		}
	}
	lastLine := text[lastNL+1:]
	return Position{Line: line, Character: byteColToUTF16(lastLine, len(lastLine))}
}

// answerAtPosition answers a request about a position in a document with what compute finds there, or with null if the
// document could not be analyzed.
func (s *Server) answerAtPosition(msg rpcMessage, what string, compute func(*document, Position) any) {
	if !s.isRequest(msg) {
		return
	}
	var params TextDocumentPositionParams
	if err := json.Unmarshal(msg.Params, &params); err != nil {
		_ = s.sendError(msg.ID, CodeInvalidParams, "invalid "+what+" params: "+err.Error())
		return
	}
	doc := s.ensureAnalyzed(params.TextDocument.URI)
	if doc == nil || doc.analysis == nil {
		_ = s.sendResult(msg.ID, nil)
		return
	}
	_ = s.sendResult(msg.ID, compute(doc, params.Position))
}

func (s *Server) overlays() map[string][]byte {
	m := make(map[string][]byte, len(s.docs))
	for _, d := range s.docs {
		m[d.path] = []byte(d.text)
	}
	return m
}

func (s *Server) invalidateDir(dir string) {
	for _, d := range s.docs {
		if filepath.Dir(d.path) == dir {
			d.analysis = nil
		}
	}
}

func (s *Server) ensureAnalyzed(uri string) *document {
	doc, ok := s.docs[uri]
	if !ok {
		return nil
	}
	if doc.analysis == nil {
		doc.analysis = driver.AnalyzeFile(doc.path, s.overlays(), s.opts)
	}
	return doc
}

func (s *Server) analyzeAndPublish(doc *document) {
	res := driver.AnalyzeFile(doc.path, s.overlays(), s.opts)
	doc.analysis = res

	diags := make([]Diagnostic, 0)
	targetClean := filepath.Clean(doc.path)
	if res != nil && res.Diags != nil {
		for _, d := range res.Diags.Sorted(res.FileSet) {
			fpath, rng := spanToLocation(res.FileSet, d.Span)
			if fpath != "" && filepath.Clean(fpath) != targetClean {
				continue
			}
			sev := SeverityError
			if d.Severity == diag.SeverityWarning {
				sev = SeverityWarning
			}
			var related []DiagnosticRelatedInformation
			for _, lbl := range d.Labels {
				lpath, lrng := spanToLocation(res.FileSet, lbl.Span)
				uri := doc.uri
				if lpath != "" {
					uri = pathToURI(lpath)
				}
				related = append(related, DiagnosticRelatedInformation{
					Location: Location{URI: uri, Range: lrng},
					Message:  lbl.Msg,
				})
			}
			msg := d.Msg
			for _, note := range d.Notes {
				msg += "\nnote: " + note
			}
			diags = append(diags, Diagnostic{
				Range:              rng,
				Severity:           sev,
				Source:             "aster",
				Message:            msg,
				RelatedInformation: related,
			})
		}
	}

	ver := doc.version
	_ = s.sendNotification("textDocument/publishDiagnostics", PublishDiagnosticsParams{
		URI:         doc.uri,
		Version:     &ver,
		Diagnostics: diags,
	})
}
