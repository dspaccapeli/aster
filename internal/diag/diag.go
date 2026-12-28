// Package diag collects and formats compiler diagnostics with source spans.
package diag

import (
	"bytes"
	"cmp"
	"fmt"
	"path/filepath"
	"slices"
	"sort"
	"strings"
)

// Span identifies a byte range [Start, End) within a File in a FileSet.
type Span struct {
	File  int
	Start int
	End   int
}

// To returns the span from the start of s to the end of last.
func (s Span) To(last Span) Span {
	return Span{File: s.File, Start: s.Start, End: last.End}
}

// IsZero reports whether s is the uninitialized zero span.
func (s Span) IsZero() bool {
	return s.File == 0 && s.Start == 0 && s.End == 0
}

// Pos is a 1-based line and column location in a source file.
type Pos struct {
	File string
	Line int
	Col  int
}

// File holds the source bytes and precomputed line start offsets for one file.
type File struct {
	ID          int
	Name        string
	Src         []byte
	lineOffsets []int
	parts       []part // set by AddFiles
}

// part is one source file inside a File that joins several.
type part struct {
	name  string
	start int // offset of its first byte
	line  int // lines before it
}

// FileSet tracks all source files in a compilation unit.
type FileSet struct {
	files []*File
}

func NewFileSet() *FileSet {
	return &FileSet{}
}

func (fs *FileSet) AddFile(name string, src []byte) *File {
	offsets := []int{0}
	for i, b := range src {
		if b == '\n' {
			offsets = append(offsets, i+1)
		}
	}
	f := &File{
		ID:          len(fs.files),
		Name:        name,
		Src:         src,
		lineOffsets: offsets,
	}
	fs.files = append(fs.files, f)
	return f
}

// AddFiles joins several source files into one File. Positions still name the file and line each came from.
func (fs *FileSet) AddFiles(names []string, srcs [][]byte) *File {
	var joined []byte
	var parts []part
	for i, src := range srcs {
		if i > 0 {
			joined = append(joined, '\n')
		}
		parts = append(parts, part{name: names[i], start: len(joined), line: bytes.Count(joined, []byte("\n"))})
		joined = append(joined, src...)
	}
	f := fs.AddFile(names[0], joined)
	f.parts = parts
	return f
}

// Rename calls each file named in from by the name at the same index of to.
func (fs *FileSet) Rename(from, to []string) {
	rename := func(name *string) {
		if i := slices.Index(from, *name); i >= 0 {
			*name = to[i]
		}
	}
	for _, f := range fs.files {
		rename(&f.Name)
		for i := range f.parts {
			rename(&f.parts[i].name)
		}
	}
}

// Excerpt is a piece of a source file, starting on the given line.
type Excerpt struct {
	File string `json:"file"`
	Line int    `json:"line"`
	Text string `json:"text"`
}

// Excerpt returns the text of a span, padded so that its first line keeps its columns.
func (fs *FileSet) Excerpt(sp Span) Excerpt {
	f, pos := fs.File(sp.File), fs.Position(sp)
	if f == nil {
		return Excerpt{File: pos.File, Line: pos.Line}
	}
	return Excerpt{File: pos.File, Line: pos.Line, Text: strings.Repeat(" ", pos.Col-1) + string(f.Src[sp.Start:sp.End])}
}

// AddExcerpts joins pieces of source files into one File whose positions name the original files and lines.
func (fs *FileSet) AddExcerpts(xs []Excerpt) *File {
	names, srcs := make([]string, len(xs)), make([][]byte, len(xs))
	for i, x := range xs {
		names[i], srcs[i] = x.File, []byte(x.Text)
	}
	f := fs.AddFiles(names, srcs)
	for i := range f.parts {
		f.parts[i].line -= xs[i].Line - 1
	}
	return f
}

func (fs *FileSet) File(id int) *File {
	if id < 0 || id >= len(fs.files) {
		return nil
	}
	return fs.files[id]
}

func (fs *FileSet) Position(sp Span) Pos {
	f := fs.File(sp.File)
	if f == nil {
		return Pos{File: "<unknown>", Line: 1, Col: 1}
	}
	lineIdx, off := f.locate(sp)
	pos := Pos{File: f.Name, Line: lineIdx + 1, Col: off - f.lineOffsets[lineIdx] + 1}
	for _, p := range f.parts {
		if p.start <= off {
			pos.File, pos.Line = p.name, lineIdx+1-p.line
		}
	}
	return pos
}

// locate returns the index of the line a span starts on, and its start offset kept inside the file.
func (f *File) locate(sp Span) (lineIdx, off int) {
	off = sp.Start
	if off < 0 {
		off = 0
	}
	if off > len(f.Src) {
		off = len(f.Src)
	}
	lineIdx = sort.Search(len(f.lineOffsets), func(i int) bool {
		return f.lineOffsets[i] > off
	}) - 1
	if lineIdx < 0 {
		lineIdx = 0
	}
	return lineIdx, off
}

// Severity indicates whether a diagnostic is a fatal error or a non-fatal warning.
type Severity uint8

const (
	SeverityError Severity = iota
	SeverityWarning
)

func (s Severity) String() string {
	switch s {
	case SeverityWarning:
		return "warning"
	default:
		return "error"
	}
}

// Label attaches a secondary source span and explanatory message to a diagnostic.
type Label struct {
	Span Span
	Msg  string
}

// Diag represents a single compiler diagnostic with optional secondary labels and notes.
type Diag struct {
	Severity Severity
	Span     Span
	Msg      string
	Labels   []Label
	Notes    []string
}

// Label attaches a secondary source span to d. A zero span is ignored.
func (d *Diag) Label(sp Span, format string, args ...any) *Diag {
	if !sp.IsZero() {
		d.Labels = append(d.Labels, Label{
			Span: sp,
			Msg:  fmt.Sprintf(format, args...),
		})
	}
	return d
}

// Note attaches a plain explanatory note (without a source span) to d.
func (d *Diag) Note(format string, args ...any) *Diag {
	d.Notes = append(d.Notes, fmt.Sprintf(format, args...))
	return d
}

// Bag collects diagnostics across compiler stages.
type Bag struct {
	Diags []Diag
}

// Add appends an error diagnostic and returns a pointer to it for chaining Label/Note calls.
// The returned pointer is valid until the next Add or Warn call on the same Bag.
func (b *Bag) Add(sp Span, format string, args ...any) *Diag {
	b.Diags = append(b.Diags, Diag{
		Severity: SeverityError,
		Span:     sp,
		Msg:      fmt.Sprintf(format, args...),
	})
	return &b.Diags[len(b.Diags)-1]
}

// Warn appends a warning diagnostic and returns a pointer to it for chaining Label/Note calls.
// The returned pointer is valid until the next Add or Warn call on the same Bag.
func (b *Bag) Warn(sp Span, format string, args ...any) *Diag {
	b.Diags = append(b.Diags, Diag{
		Severity: SeverityWarning,
		Span:     sp,
		Msg:      fmt.Sprintf(format, args...),
	})
	return &b.Diags[len(b.Diags)-1]
}

// ErrorCount returns the number of error diagnostics in the bag.
func (b *Bag) ErrorCount() int {
	n := 0
	for _, d := range b.Diags {
		if d.Severity == SeverityError {
			n++
		}
	}
	return n
}

func (b *Bag) HasErrors() bool {
	return b.ErrorCount() > 0
}

// HasWarnings reports whether the bag contains any warning diagnostics.
func (b *Bag) HasWarnings() bool {
	for _, d := range b.Diags {
		if d.Severity == SeverityWarning {
			return true
		}
	}
	return false
}

// LineText returns the source line a span starts on.
func (fs *FileSet) LineText(sp Span) string {
	f := fs.File(sp.File)
	if f == nil {
		return ""
	}
	line, _ := f.locate(sp)
	start, end := f.lineOffsets[line], len(f.Src)
	if line+1 < len(f.lineOffsets) {
		end = f.lineOffsets[line+1] - 1
	}
	if end > start && f.Src[end-1] == '\r' {
		end--
	}
	if end < start {
		return ""
	}
	return string(f.Src[start:end])
}

func writeSnippet(sb *strings.Builder, fs *FileSet, sp Span, primary bool) {
	lineStr := fs.LineText(sp)
	if lineStr == "" {
		return
	}
	p := fs.Position(sp)
	numStr := fmt.Sprintf("%d", p.Line)
	pad := strings.Repeat(" ", len(numStr))
	fmt.Fprintf(sb, " %s | %s\n", numStr, lineStr)
	caretCol := p.Col - 1
	if caretCol < 0 {
		caretCol = 0
	}
	spanLen := sp.End - sp.Start
	if spanLen < 1 {
		spanLen = 1
	}
	if caretCol+spanLen > len(lineStr) {
		spanLen = len(lineStr) - caretCol
		if spanLen < 1 {
			spanLen = 1
		}
	}
	var underline string
	if primary {
		underline = "^"
		if spanLen > 1 {
			underline += strings.Repeat("~", spanLen-1)
		}
	} else {
		underline = strings.Repeat("-", spanLen)
	}
	fmt.Fprintf(sb, " %s | %s%s\n", pad, strings.Repeat(" ", caretCol), underline)
}

func formatDiag(sb *strings.Builder, fs *FileSet, d Diag) {
	p := fs.Position(d.Span)
	fmt.Fprintf(sb, "%s:%d:%d: %s: %s\n", p.File, p.Line, p.Col, d.Severity, d.Msg)
	writeSnippet(sb, fs, d.Span, true)
	for _, lbl := range d.Labels {
		lp := fs.Position(lbl.Span)
		fmt.Fprintf(sb, "%s:%d:%d: note: %s\n", lp.File, lp.Line, lp.Col, lbl.Msg)
		writeSnippet(sb, fs, lbl.Span, false)
	}
	for _, note := range d.Notes {
		fmt.Fprintf(sb, "note: %s\n", note)
	}
}

// Report is a rendered diagnostic with its primary location and message. It
// retains the sort keys when diagnostics come from different filesets or a cache.
// Pos is only for sorting and names the file by its absolute path; Text has the
// path to show.
type Report struct {
	Pos     Pos
	Message string
	Text    string
}

// sortPosition returns the position of a span with an absolute file path, so that
// the order does not depend on how the path was given or on the working directory.
func sortPosition(fs *FileSet, sp Span) Pos {
	pos := fs.Position(sp)
	if abs, err := filepath.Abs(pos.File); err == nil {
		pos.File = abs
	}
	return pos
}

func compareLocation(a Pos, aMsg string, b Pos, bMsg string) int {
	if order := cmp.Compare(a.File, b.File); order != 0 {
		return order
	}
	if order := cmp.Compare(a.Line, b.Line); order != 0 {
		return order
	}
	if order := cmp.Compare(a.Col, b.Col); order != 0 {
		return order
	}
	return cmp.Compare(aMsg, bMsg)
}

// FormatReports formats diagnostics in canonical order without changing the input.
func FormatReports(reports []Report) string {
	ordered := slices.SortedFunc(slices.Values(reports), func(a, b Report) int {
		if order := compareLocation(a.Pos, a.Message, b.Pos, b.Message); order != 0 {
			return order
		}
		// Identical primary diagnostics may have different notes or underlines.
		return cmp.Compare(a.Text, b.Text)
	})
	var sb strings.Builder
	for _, report := range ordered {
		sb.WriteString(report.Text)
	}
	return sb.String()
}

func renderDiag(fs *FileSet, d Diag) string {
	var sb strings.Builder
	formatDiag(&sb, fs, d)
	return sb.String()
}

// Sorted returns the structured diagnostics in the same order as Format.
func (b *Bag) Sorted(fs *FileSet) []Diag {
	type located struct {
		pos  Pos
		diag Diag
	}
	items := make([]located, len(b.Diags))
	for i, d := range b.Diags {
		items[i] = located{sortPosition(fs, d.Span), d}
	}
	slices.SortFunc(items, func(a, b located) int {
		if order := compareLocation(a.pos, a.diag.Msg, b.pos, b.diag.Msg); order != 0 {
			return order
		}
		return cmp.Compare(renderDiag(fs, a.diag), renderDiag(fs, b.diag))
	})
	ordered := make([]Diag, len(items))
	for i, item := range items {
		ordered[i] = item.diag
	}
	return ordered
}

func (b *Bag) reports(fs *FileSet, accept func(Diag) bool) []Report {
	var reports []Report
	for _, d := range b.Diags {
		if accept(d) {
			reports = append(reports, Report{sortPosition(fs, d.Span), d.Msg, renderDiag(fs, d)})
		}
	}
	return reports
}

func (b *Bag) Format(fs *FileSet) string {
	return FormatReports(b.reports(fs, func(Diag) bool { return true }))
}

// ErrorReports returns rendered error diagnostics in the bag.
func (b *Bag) ErrorReports(fs *FileSet) []Report {
	return b.reports(fs, func(d Diag) bool { return d.Severity == SeverityError })
}

// WarningReports returns rendered warning diagnostics in the bag.
func (b *Bag) WarningReports(fs *FileSet) []Report {
	return b.reports(fs, func(d Diag) bool { return d.Severity == SeverityWarning })
}

// FormatErrors formats only error diagnostics in the bag.
func (b *Bag) FormatErrors(fs *FileSet) string {
	return FormatReports(b.ErrorReports(fs))
}

// FormatWarnings formats only warning diagnostics in the bag.
func (b *Bag) FormatWarnings(fs *FileSet) string {
	return FormatReports(b.WarningReports(fs))
}
