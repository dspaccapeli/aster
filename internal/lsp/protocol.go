package lsp

import (
	"bytes"
	"encoding/json"
	"net/url"
	"path/filepath"
	"runtime"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"aster-lang/internal/diag"
)

// JSON-RPC 2.0 error codes.
const (
	CodeParseError           = -32700
	CodeInvalidRequest       = -32600
	CodeMethodNotFound       = -32601
	CodeInvalidParams        = -32602
	CodeInternalError        = -32603
	CodeServerNotInitialized = -32002
)

// LSP diagnostic severities.
const (
	SeverityError       = 1
	SeverityWarning     = 2
	SeverityInformation = 3
	SeverityHint        = 4
)

// LSP TextDocumentSyncKind.
const (
	SyncNone        = 0
	SyncFull        = 1
	SyncIncremental = 2
)

type rpcMessage struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcSuccess struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result"`
}

type rpcFailure struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Error   *rpcError       `json:"error"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type rpcNotification struct {
	JSONRPC string `json:"jsonrpc"`
	Method  string `json:"method"`
	Params  any    `json:"params"`
}

// --- LSP types ---

type Position struct {
	Line      int `json:"line"`
	Character int `json:"character"`
}

type Range struct {
	Start Position `json:"start"`
	End   Position `json:"end"`
}

type Location struct {
	URI   string `json:"uri"`
	Range Range  `json:"range"`
}

type DiagnosticRelatedInformation struct {
	Location Location `json:"location"`
	Message  string   `json:"message"`
}

type Diagnostic struct {
	Range              Range                          `json:"range"`
	Severity           int                            `json:"severity,omitempty"`
	Source             string                         `json:"source,omitempty"`
	Message            string                         `json:"message"`
	RelatedInformation []DiagnosticRelatedInformation `json:"relatedInformation,omitempty"`
}

type PublishDiagnosticsParams struct {
	URI         string       `json:"uri"`
	Version     *int         `json:"version,omitempty"`
	Diagnostics []Diagnostic `json:"diagnostics"`
}

type InitializeParams struct {
	ProcessID any    `json:"processId,omitempty"`
	RootURI   string `json:"rootUri,omitempty"`
	RootPath  string `json:"rootPath,omitempty"`
}

type ServerInfo struct {
	Name    string `json:"name"`
	Version string `json:"version,omitempty"`
}

type SaveOptions struct {
	IncludeText bool `json:"includeText,omitempty"`
}

type TextDocumentSyncOptions struct {
	OpenClose bool         `json:"openClose"`
	Change    int          `json:"change"`
	Save      *SaveOptions `json:"save,omitempty"`
}

type CompletionOptions struct {
	TriggerCharacters []string `json:"triggerCharacters,omitempty"`
}

type SignatureHelpOptions struct {
	TriggerCharacters []string `json:"triggerCharacters,omitempty"`
}

type ServerCapabilities struct {
	TextDocumentSync           TextDocumentSyncOptions `json:"textDocumentSync"`
	HoverProvider              bool                    `json:"hoverProvider"`
	DefinitionProvider         bool                    `json:"definitionProvider"`
	CompletionProvider         *CompletionOptions      `json:"completionProvider,omitempty"`
	SignatureHelpProvider      *SignatureHelpOptions   `json:"signatureHelpProvider,omitempty"`
	DocumentSymbolProvider     bool                    `json:"documentSymbolProvider,omitempty"`
	ReferencesProvider         bool                    `json:"referencesProvider,omitempty"`
	RenameProvider             bool                    `json:"renameProvider,omitempty"`
	DocumentFormattingProvider bool                    `json:"documentFormattingProvider,omitempty"`
}

type InitializeResult struct {
	Capabilities ServerCapabilities `json:"capabilities"`
	ServerInfo   *ServerInfo        `json:"serverInfo,omitempty"`
}

type TextDocumentIdentifier struct {
	URI string `json:"uri"`
}

type VersionedTextDocumentIdentifier struct {
	URI     string `json:"uri"`
	Version int    `json:"version"`
}

type TextDocumentItem struct {
	URI        string `json:"uri"`
	LanguageID string `json:"languageId"`
	Version    int    `json:"version"`
	Text       string `json:"text"`
}

type DidOpenTextDocumentParams struct {
	TextDocument TextDocumentItem `json:"textDocument"`
}

type TextDocumentContentChangeEvent struct {
	Range *Range `json:"range,omitempty"`
	Text  string `json:"text"`
}

type DidChangeTextDocumentParams struct {
	TextDocument   VersionedTextDocumentIdentifier  `json:"textDocument"`
	ContentChanges []TextDocumentContentChangeEvent `json:"contentChanges"`
}

type DidSaveTextDocumentParams struct {
	TextDocument TextDocumentIdentifier `json:"textDocument"`
	Text         *string                `json:"text,omitempty"`
}

type DidCloseTextDocumentParams struct {
	TextDocument TextDocumentIdentifier `json:"textDocument"`
}

type TextDocumentPositionParams struct {
	TextDocument TextDocumentIdentifier `json:"textDocument"`
	Position     Position               `json:"position"`
}

type MarkupContent struct {
	Kind  string `json:"kind"`
	Value string `json:"value"`
}

type Hover struct {
	Contents MarkupContent `json:"contents"`
	Range    *Range        `json:"range,omitempty"`
}

// LSP CompletionItemKind constants.
const (
	CompletionKindMethod     = 2
	CompletionKindFunction   = 3
	CompletionKindField      = 5
	CompletionKindVariable   = 6
	CompletionKindInterface  = 8
	CompletionKindModule     = 9
	CompletionKindKeyword    = 14
	CompletionKindEnum       = 13
	CompletionKindEnumMember = 20
	CompletionKindConstant   = 21
	CompletionKindStruct     = 22
	CompletionKindTypeParam  = 25
)

type CompletionParams struct {
	TextDocument TextDocumentIdentifier `json:"textDocument"`
	Position     Position               `json:"position"`
}

type CompletionItem struct {
	Label  string `json:"label"`
	Kind   int    `json:"kind,omitempty"`
	Detail string `json:"detail,omitempty"`
}

type SignatureHelpParams struct {
	TextDocument TextDocumentIdentifier `json:"textDocument"`
	Position     Position               `json:"position"`
}

type ParameterInformation struct {
	Label string `json:"label"`
}

type SignatureInformation struct {
	Label      string                 `json:"label"`
	Parameters []ParameterInformation `json:"parameters,omitempty"`
}

type SignatureHelp struct {
	Signatures      []SignatureInformation `json:"signatures"`
	ActiveSignature int                    `json:"activeSignature"`
	ActiveParameter int                    `json:"activeParameter"`
}

// LSP SymbolKind constants.
const (
	SymbolKindClass      = 5
	SymbolKindMethod     = 6
	SymbolKindField      = 8
	SymbolKindEnum       = 10
	SymbolKindInterface  = 11
	SymbolKindFunction   = 12
	SymbolKindConstant   = 14
	SymbolKindEnumMember = 22
	SymbolKindStruct     = 23
)

type DocumentSymbolParams struct {
	TextDocument TextDocumentIdentifier `json:"textDocument"`
}

type DocumentSymbol struct {
	Name           string           `json:"name"`
	Detail         string           `json:"detail,omitempty"`
	Kind           int              `json:"kind"`
	Range          Range            `json:"range"`
	SelectionRange Range            `json:"selectionRange"`
	Children       []DocumentSymbol `json:"children,omitempty"`
}

type ReferenceContext struct {
	IncludeDeclaration bool `json:"includeDeclaration"`
}

type ReferenceParams struct {
	TextDocument TextDocumentIdentifier `json:"textDocument"`
	Position     Position               `json:"position"`
	Context      ReferenceContext       `json:"context"`
}

type RenameParams struct {
	TextDocument TextDocumentIdentifier `json:"textDocument"`
	Position     Position               `json:"position"`
	NewName      string                 `json:"newName"`
}

type TextEdit struct {
	Range   Range  `json:"range"`
	NewText string `json:"newText"`
}

type WorkspaceEdit struct {
	Changes map[string][]TextEdit `json:"changes,omitempty"`
}

type FormattingOptions struct {
	TabSize      int  `json:"tabSize"`
	InsertSpaces bool `json:"insertSpaces"`
}

type DocumentFormattingParams struct {
	TextDocument TextDocumentIdentifier `json:"textDocument"`
	Options      FormattingOptions      `json:"options"`
}

// --- URI / Path / Position conversion helpers ---

func uriToPath(uri string) string {
	if !strings.HasPrefix(uri, "file://") {
		return filepath.Clean(uri)
	}
	u, err := url.Parse(uri)
	if err != nil {
		return filepath.Clean(strings.TrimPrefix(uri, "file://"))
	}
	p := u.Path
	if runtime.GOOS == "windows" && strings.HasPrefix(p, "/") && len(p) >= 3 && p[2] == ':' {
		p = p[1:]
	}
	return filepath.Clean(filepath.FromSlash(p))
}

func pathToURI(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		abs = filepath.Clean(path)
	}
	slashed := filepath.ToSlash(abs)
	if !strings.HasPrefix(slashed, "/") {
		slashed = "/" + slashed
	}
	u := url.URL{Scheme: "file", Path: slashed}
	return u.String()
}

// byteColToUTF16 converts a 0-based byte offset within a single line to a 0-based UTF-16 code unit column.
func byteColToUTF16(line string, byteCol int) int {
	if byteCol < 0 {
		return 0
	}
	if byteCol > len(line) {
		byteCol = len(line)
	}
	col := 0
	for i := 0; i < byteCol; {
		r, sz := utf8.DecodeRuneInString(line[i:])
		if sz == 0 {
			break
		}
		col += utf16.RuneLen(r)
		i += sz
	}
	return col
}

// utf16ColToByte converts a 0-based UTF-16 code unit column within a line to a 0-based byte offset.
func utf16ColToByte(line string, utf16Col int) int {
	if utf16Col <= 0 {
		return 0
	}
	units := 0
	i := 0
	for i < len(line) && units < utf16Col {
		r, sz := utf8.DecodeRuneInString(line[i:])
		if sz == 0 {
			break
		}
		units += utf16.RuneLen(r)
		i += sz
	}
	return i
}

// spanToLocation converts a compiler diag.Span into an LSP file path and 0-based Range.
func spanToLocation(fs *diag.FileSet, sp diag.Span) (string, Range) {
	if fs == nil {
		return "", Range{}
	}
	startPos := fs.Position(sp)
	startLineText := fs.LineText(sp)
	startChar := byteColToUTF16(startLineText, startPos.Col-1)

	endSpan := diag.Span{File: sp.File, Start: sp.End, End: sp.End}
	if sp.End <= sp.Start {
		endSpan.Start = sp.Start
		endSpan.End = sp.Start
	}
	endPos := fs.Position(endSpan)
	var endChar int
	if endPos.File != startPos.File {
		// Clamped at boundary between joined files: end at end of start line.
		endPos = startPos
		endChar = byteColToUTF16(startLineText, len(startLineText))
	} else {
		endLineText := fs.LineText(endSpan)
		endChar = byteColToUTF16(endLineText, endPos.Col-1)
	}

	rng := Range{
		Start: Position{Line: max(0, startPos.Line-1), Character: startChar},
		End:   Position{Line: max(0, endPos.Line-1), Character: endChar},
	}
	return startPos.File, rng
}

// positionToOffset finds the byte offset inside fs.File(fileID) corresponding to a 0-based LSP Position
// in targetPath (accounting for multi-file joined diag.Files).
func positionToOffset(fs *diag.FileSet, fileID int, targetPath string, pos Position) (int, bool) {
	f := fs.File(fileID)
	if f == nil {
		return 0, false
	}
	targetClean := filepath.Clean(targetPath)
	wantLine := pos.Line + 1 // 1-based

	// Scan line starts in f.Src and find the line matching targetClean and wantLine.
	lineStart := 0
	for lineStart <= len(f.Src) {
		p := fs.Position(diag.Span{File: fileID, Start: lineStart, End: lineStart})
		if filepath.Clean(p.File) == targetClean && p.Line == wantLine {
			lineEnd := lineStart
			for lineEnd < len(f.Src) && f.Src[lineEnd] != '\n' {
				lineEnd++
			}
			lineStr := string(f.Src[lineStart:lineEnd])
			lineStr = strings.TrimSuffix(lineStr, "\r")
			colBytes := utf16ColToByte(lineStr, pos.Character)
			return lineStart + colBytes, true
		}
		// Advance to next line.
		nl := bytes.IndexByte(f.Src[lineStart:], '\n')
		if nl < 0 {
			break
		}
		lineStart += nl + 1
	}
	return 0, false
}

// applyContentChange applies a full or incremental LSP content change to text.
func applyContentChange(text string, ch TextDocumentContentChangeEvent) string {
	if ch.Range == nil {
		return ch.Text
	}
	startOff := textPosToOffset(text, ch.Range.Start)
	endOff := textPosToOffset(text, ch.Range.End)
	if startOff > endOff {
		startOff, endOff = endOff, startOff
	}
	if startOff < 0 {
		startOff = 0
	}
	if endOff > len(text) {
		endOff = len(text)
	}
	return text[:startOff] + ch.Text + text[endOff:]
}

func textPosToOffset(text string, pos Position) int {
	line := 0
	off := 0
	for line < pos.Line && off < len(text) {
		nl := strings.IndexByte(text[off:], '\n')
		if nl < 0 {
			return len(text)
		}
		off += nl + 1
		line++
	}
	lineEnd := off
	for lineEnd < len(text) && text[lineEnd] != '\n' {
		lineEnd++
	}
	lineStr := strings.TrimSuffix(text[off:lineEnd], "\r")
	return off + utf16ColToByte(lineStr, pos.Character)
}
