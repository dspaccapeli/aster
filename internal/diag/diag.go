package diag

import (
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
	off := sp.Start
	if off < 0 {
		off = 0
	}
	if off > len(f.Src) {
		off = len(f.Src)
	}
	lineIdx := sort.Search(len(f.lineOffsets), func(i int) bool {
		return f.lineOffsets[i] > off
	}) - 1
	if lineIdx < 0 {
		lineIdx = 0
	}
	return Pos{
		File: f.Name,
		Line: lineIdx + 1,
		Col:  (off - f.lineOffsets[lineIdx]) + 1,
	}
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

func (b *Bag) Format(fs *FileSet) string {
	var sb strings.Builder
	for _, d := range b.Diags {
		p := fs.Position(d.Span)
		fmt.Fprintf(&sb, "%s:%d:%d: error: %s\n", p.File, p.Line, p.Col, d.Msg)
	}
	return sb.String()
}
