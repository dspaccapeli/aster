package diag

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"
)

// LineCol is a place in a source file. Both numbers start at 1, and columns count bytes.
type LineCol struct {
	Line   int `json:"line"`
	Column int `json:"column"`
}

// Range is a piece of a source file. End is the place after its last character.
type Range struct {
	File  string  `json:"file"` // an absolute path
	Start LineCol `json:"start"`
	End   LineCol `json:"end"`
}

// Message is a diagnostic that says where it is without a FileSet, so it can be stored, and printed as text or JSON.
type Message struct {
	Severity string         `json:"severity"`
	Code     Code           `json:"code"`
	Text     string         `json:"message"`
	*Range                  // nil if it is not about a place in a source file
	Labels   []MessageLabel `json:"labels,omitempty"`
	Notes    []string       `json:"notes,omitempty"`
	// Rendered is the message as text for people, with the lines of source it is about.
	Rendered string `json:"rendered,omitempty"`
}

// MessageLabel says something about another place that has to do with a Message.
type MessageLabel struct {
	Text string `json:"message"`
	Range
}

// Range returns the files, lines and columns of a span.
func (fs *FileSet) Range(sp Span) Range {
	start, end := fs.Position(sp), fs.Position(Span{File: sp.File, Start: max(sp.Start, sp.End)})
	if end.File != start.File { // A span ends in the file it starts in, also where files are joined.
		end = start
		end.Col = len(fs.LineText(sp)) + 1
	}
	file := start.File
	if abs, err := filepath.Abs(file); err == nil {
		file = abs
	}
	return Range{File: file, Start: LineCol{start.Line, start.Col}, End: LineCol{end.Line, end.Col}}
}

// Messages returns the bag's diagnostics with this severity.
func (b *Bag) Messages(fs *FileSet, severity Severity) []Message {
	var msgs []Message
	for _, d := range b.Diags {
		if d.Severity != severity {
			continue
		}
		var text strings.Builder
		formatDiag(&text, fs, d)
		at := fs.Range(d.Span)
		m := Message{Severity: d.Severity.String(), Code: d.Code, Text: d.Msg, Range: &at, Notes: d.Notes, Rendered: text.String()}
		if m.Code == "" {
			m.Code = Other
		}
		for _, l := range d.Labels {
			m.Labels = append(m.Labels, MessageLabel{Text: l.Msg, Range: fs.Range(l.Span)})
		}
		msgs = append(msgs, m)
	}
	SortMessages(msgs)
	return msgs
}

// SortMessages orders diagnostics by source position and message, with
// diagnostics that have no source location at the end.
func SortMessages(msgs []Message) {
	slices.SortFunc(msgs, compareMessages)
}

func compareMessages(a, b Message) int {
	switch {
	case a.Range == nil && b.Range != nil:
		return 1
	case a.Range != nil && b.Range == nil:
		return -1
	case a.Range != nil:
		first := Pos{File: a.File, Line: a.Start.Line, Col: a.Start.Column}
		second := Pos{File: b.File, Line: b.Start.Line, Col: b.Start.Column}
		if order := compareLocation(first, a.Text, second, b.Text); order != 0 {
			return order
		}
	default:
		if order := cmp.Compare(a.Text, b.Text); order != 0 {
			return order
		}
	}
	if order := cmp.Compare(a.Rendered, b.Rendered); order != 0 {
		return order
	}
	// The rendered text can be identical even when codes or ranges differ.
	first, _ := json.Marshal(a)
	second, _ := json.Marshal(b)
	return bytes.Compare(first, second)
}

// Error is an error that consists of diagnostics.
type Error struct {
	Messages []Message
}

func (e *Error) Error() string {
	var sb strings.Builder
	for _, m := range slices.SortedFunc(slices.Values(e.Messages), compareMessages) {
		sb.WriteString(m.Rendered)
	}
	return sb.String()
}

// Err returns the bag's errors as an *Error.
func (b *Bag) Err(fs *FileSet) *Error {
	return &Error{Messages: b.Messages(fs, SeverityError)}
}

// codedError is an error that is not about a place in a source file.
type codedError struct {
	code Code
	error
}

func (e *codedError) Unwrap() error { return e.error }

// WithCode gives err a code. An error that has one keeps it.
func WithCode(code Code, err error) error {
	var de *Error
	var ce *codedError
	if err == nil || errors.As(err, &de) || errors.As(err, &ce) {
		return err
	}
	return &codedError{code, err}
}

// ErrorMessages returns the diagnostics that err consists of. Any other error is one without a position.
func ErrorMessages(err error) []Message {
	if err == nil {
		return nil
	}
	var de *Error
	if errors.As(err, &de) {
		return de.Messages
	}
	code := Other
	var ce *codedError
	if errors.As(err, &ce) {
		code = ce.code
	}
	text := strings.TrimRight(err.Error(), "\n")
	return []Message{{Severity: SeverityError.String(), Code: code, Text: text, Rendered: text + "\n"}}
}
