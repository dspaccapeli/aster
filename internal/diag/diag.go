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

func (fs *FileSet) LineText(fileID, line int) string {
	f := fs.File(fileID)
	if f == nil || line < 1 || line > len(f.lineOffsets) {
		return ""
	}
	start := f.lineOffsets[line-1]
	end := len(f.Src)
	if line < len(f.lineOffsets) {
		end = f.lineOffsets[line] - 1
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
		if lineStr := fs.LineText(d.Span.File, p.Line); lineStr != "" {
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
