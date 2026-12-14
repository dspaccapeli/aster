package diag

import (
	"bytes"
	"fmt"
	"sort"
	"strings"
)

// Span identifies a byte range [Start, End) within a File in a FileSet.
type Span struct {
	File  int
	Start int
	End   int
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

// Diag represents a single compiler diagnostic.
type Diag struct {
	Span Span
	Msg  string
}

// Bag collects diagnostics across compiler stages.
type Bag struct {
	Diags []Diag
}

func (b *Bag) Add(sp Span, format string, args ...any) {
	b.Diags = append(b.Diags, Diag{
		Span: sp,
		Msg:  fmt.Sprintf(format, args...),
	})
}

func (b *Bag) HasErrors() bool {
	return len(b.Diags) > 0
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

func (b *Bag) Format(fs *FileSet) string {
	var sb strings.Builder
	for _, d := range b.Diags {
		p := fs.Position(d.Span)
		fmt.Fprintf(&sb, "%s:%d:%d: error: %s\n", p.File, p.Line, p.Col, d.Msg)
		if lineStr := fs.LineText(d.Span); lineStr != "" {
			numStr := fmt.Sprintf("%d", p.Line)
			pad := strings.Repeat(" ", len(numStr))
			fmt.Fprintf(&sb, " %s | %s\n", numStr, lineStr)
			caretCol := p.Col - 1
			if caretCol < 0 {
				caretCol = 0
			}
			spanLen := d.Span.End - d.Span.Start
			if spanLen < 1 {
				spanLen = 1
			}
			if caretCol+spanLen > len(lineStr) {
				spanLen = len(lineStr) - caretCol
				if spanLen < 1 {
					spanLen = 1
				}
			}
			underline := "^"
			if spanLen > 1 {
				underline += strings.Repeat("~", spanLen-1)
			}
			fmt.Fprintf(&sb, " %s | %s%s\n", pad, strings.Repeat(" ", caretCol), underline)
		}
	}
	return sb.String()
}
