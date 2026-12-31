package semantic

import (
	"os"
	"path/filepath"
	"strings"
	"time"

	"aster-lang/internal/ast"
	"aster-lang/internal/diag"
	"aster-lang/internal/lexer"
	"aster-lang/internal/parser"
	"aster-lang/internal/types"
)

type cachedAST struct {
	modTime time.Time
	size    int64
	fs      *diag.FileSet
	file    *ast.File
}

// ASTCache caches parsed ASTs of dependency files keyed by clean path, invalidated by mtime/size.
type ASTCache map[string]cachedAST

func (c ASTCache) Parse(fpath string, overlays map[string][]byte) (*diag.FileSet, *ast.File) {
	clean := filepath.Clean(fpath)
	if overlays != nil {
		if data, ok := overlays[clean]; ok {
			fs := diag.NewFileSet()
			f := fs.AddFile(fpath, data)
			return fs, parser.Parse(f.ID, lexer.Scan(f, &diag.Bag{}), &diag.Bag{})
		}
	}
	info, err := os.Stat(fpath)
	if err != nil {
		return nil, nil
	}
	if c != nil {
		if hit, ok := c[clean]; ok && hit.modTime.Equal(info.ModTime()) && hit.size == info.Size() {
			return hit.fs, hit.file
		}
	}
	src, err := os.ReadFile(fpath)
	if err != nil {
		return nil, nil
	}
	fs := diag.NewFileSet()
	f := fs.AddFile(fpath, src)
	astFile := parser.Parse(f.ID, lexer.Scan(f, &diag.Bag{}), &diag.Bag{})
	if c != nil {
		c[clean] = cachedAST{modTime: info.ModTime(), size: info.Size(), fs: fs, file: astFile}
	}
	return fs, astFile
}

func Contains(sp diag.Span, off int) bool {
	if sp.End <= sp.Start {
		return false
	}
	return off >= sp.Start && off < sp.End
}

func InnermostExpr(file *ast.File, off int) ast.ExprID {
	return ast.ExprID(innermost(len(file.Exprs), func(i int) diag.Span { return file.Exprs[i].Span }, off))
}

func InnermostType(file *ast.File, off int) ast.TypeID {
	return ast.TypeID(innermost(len(file.Types), func(i int) diag.Span { return file.Types[i].Span }, off))
}

// innermost returns the index of the shortest of n spans that covers off, the last one if several are, or -1.
func innermost(n int, span func(int) diag.Span, off int) int {
	best := -1
	var bestSpan diag.Span
	for i := range n {
		sp := span(i)
		if Contains(sp, off) && (best < 0 || sp.End-sp.Start <= bestSpan.End-bestSpan.Start) {
			best, bestSpan = i, sp
		}
	}
	return best
}

func ExprType(cf *types.CheckedFile, eid ast.ExprID) *types.Type {
	return validType(cf.ExprTypes, int(eid))
}

func StmtType(cf *types.CheckedFile, sid ast.StmtID) *types.Type {
	return validType(cf.StmtTypes, int(sid))
}

// validType returns ts[i], or nil if there is none or it is not a valid type.
func validType(ts []*types.Type, i int) *types.Type {
	if i < 0 || i >= len(ts) || ts[i] == nil || ts[i].Kind == types.KindInvalid {
		return nil
	}
	return ts[i]
}

func ParentCall(file *ast.File, callee ast.ExprID) ast.ExprID {
	for i := range file.Exprs {
		if file.Exprs[i].Kind == ast.ExprCall && file.Exprs[i].LHS == callee {
			return ast.ExprID(i)
		}
	}
	return ast.NoExpr
}

// IdentSpan scans the source text inside container and returns the span of the first
// identifier (or `self`) token matching name.
func IdentSpan(fs *diag.FileSet, container diag.Span, name string) diag.Span {
	if fs == nil || name == "" || container.End <= container.Start {
		return container
	}
	f := fs.File(container.File)
	if f == nil || container.Start < 0 || container.End > len(f.Src) {
		return container
	}
	sub := f.Src[container.Start:container.End]
	subFS := diag.NewFileSet()
	subF := subFS.AddFile(f.Name, sub)
	toks := lexer.Scan(subF, &diag.Bag{})
	for _, tok := range toks {
		if (tok.Kind == lexer.Ident || tok.Kind == lexer.KwSelf || tok.Kind == lexer.KwSelfType) && tok.Text == name {
			return diag.Span{
				File:  container.File,
				Start: container.Start + tok.Span.Start,
				End:   container.Start + tok.Span.End,
			}
		}
	}
	return container
}

// BareName returns name without the package before it.
func BareName(name string) string { return name[strings.LastIndex(name, ".")+1:] }
