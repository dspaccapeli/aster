// Package trace prints the stack trace under the message of a panic in a dev build. The program starts `aster trace` with
// the addresses of the calls that led to the panic (runtime/trace.c), and the debug information says where these are.
package trace

import (
	"debug/dwarf"
	"debug/elf"
	"debug/macho"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"

	"aster-lang/internal/ast"
	"aster-lang/internal/codegen"
	"aster-lang/internal/diag"
	"aster-lang/internal/lexer"
	"aster-lang/internal/parser"
)

// anchor is the function whose address in memory the program passes along: it tells how far the program was moved.
const anchor = "aster_trace_with"

// program is a program that panicked. What it reads of object files and sources is kept, since calls are often in the same.
type program struct {
	fns     []function
	debug   *dwarf.Data // nil on macOS, where it is in the object files
	objects map[string]*object
	sources map[string]*source
	root    string // the project's directory
}

// function is a C function of the program, and on macOS the object file it is from.
type function struct {
	symbol string
	addr   uint64
	size   uint64
	object string
	built  int64 // when the object file was written
}

// object is an object file, where functions have other addresses than in the program.
type object struct {
	debug *dwarf.Data
	addrs map[string]uint64
}

type source struct {
	fs   *diag.FileSet
	tree *ast.File
}

func open(file, root string) (*program, error) {
	p := &program{objects: map[string]*object{}, sources: map[string]*source{}, root: root}
	if f, err := elf.Open(file); err == nil {
		defer f.Close()
		symbols, err := f.Symbols()
		if err != nil {
			return nil, err
		}
		for _, s := range symbols {
			if elf.ST_TYPE(s.Info) == elf.STT_FUNC {
				p.fns = append(p.fns, function{symbol: s.Name, addr: s.Value, size: s.Size})
			}
		}
		p.debug, err = f.DWARF()
		return p, err
	}
	f, err := macho.Open(file)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if f.Symtab == nil {
		return nil, errors.New("no symbol table")
	}
	const objectFile, fn = 0x66, 0x24 // N_OSO and N_FUN in <mach-o/stab.h>
	var in function
	for _, s := range f.Symtab.Syms {
		if s.Type == objectFile {
			in.object, in.built = s.Name, int64(s.Value)
		} else if s.Type == fn {
			if s.Name != "" {
				in.symbol, in.addr, in.size = strings.TrimPrefix(s.Name, "_"), s.Value, 0
				p.fns = append(p.fns, in)
			} else if len(p.fns) > 0 { // a second one, without a name, has the function's size
				p.fns[len(p.fns)-1].size = s.Value
			}
		}
	}
	return p, nil
}

// objectOf reads the object file that f is from. It is empty if the file is gone, or not the one that the program was linked
// from.
func (p *program) objectOf(f function) *object {
	if o := p.objects[f.object]; o != nil {
		return o
	}
	o := &object{addrs: map[string]uint64{}}
	p.objects[f.object] = o
	if info, err := os.Stat(f.object); err != nil || info.ModTime().Unix() != f.built {
		return o
	}
	m, err := macho.Open(f.object)
	if err != nil {
		return o
	}
	defer m.Close()
	if o.debug, err = m.DWARF(); err != nil {
		o.debug = nil
		return o
	}
	if m.Symtab == nil {
		o.debug = nil
		return o
	}
	for _, s := range m.Symtab.Syms {
		if s.Sect != 0 {
			o.addrs[strings.TrimPrefix(s.Name, "_")] = s.Value
		}
	}
	return o
}

func lineAt(debug *dwarf.Data, addr uint64) (file string, line int, err error) {
	unit, err := debug.Reader().SeekPC(addr)
	if err != nil {
		return "", 0, err
	}
	lines, err := debug.LineReader(unit)
	if err != nil {
		return "", 0, err
	}
	if lines == nil {
		return "", 0, dwarf.ErrUnknownPC
	}
	var at dwarf.LineEntry
	if err := lines.SeekPC(addr, &at); err != nil {
		return "", 0, err
	}
	file = at.File.Name
	if dir, ok := unit.Val(dwarf.AttrCompDir).(string); ok && !filepath.IsAbs(file) {
		file = filepath.Join(dir, file)
	}
	return file, at.Line, nil
}

// call is a line of the trace: where a call is, and in which function.
type call struct{ file, line, in string }

func (c call) at() string { return c.file + ":" + c.line }

// callAt finds the call at addr. It reports false if that is not in a file of Aster, but in C or in what the compiler made.
func (p *program) callAt(addr uint64) (call, bool) {
	var f function
	for _, g := range p.fns {
		if g.addr <= addr && g.addr > f.addr {
			f = g
		}
	}
	if f.symbol == "" || (f.size > 0 && addr >= f.addr+f.size) {
		return call{}, false
	}
	debug := p.debug
	if f.object != "" {
		o := p.objectOf(f)
		base, ok := o.addrs[f.symbol]
		if !ok {
			return call{}, false
		}
		debug, addr = o.debug, addr-f.addr+base
	}
	if debug == nil {
		return call{}, false
	}
	file, line, err := lineAt(debug, addr)
	if err != nil || !strings.HasSuffix(file, ".aster") {
		return call{}, false
	}
	symbol, _, _ := strings.Cut(f.symbol, ".") // gcc splits functions, into f and f.part.0
	return call{p.sourceName(file, symbol), strconv.Itoa(line), p.functionName(file, line, symbol)}, true
}

// sourceName is what a panic calls the file (see pkg.Package.SourceName).
func (p *program) sourceName(file, symbol string) string {
	if in, _ := codegen.ParseSymbol(symbol); strings.HasPrefix(in, "std/") || strings.HasPrefix(in, "@") {
		return path.Join(in, filepath.Base(file))
	}
	if rel, err := filepath.Rel(p.root, file); err == nil && filepath.IsLocal(rel) {
		return filepath.ToSlash(rel)
	}
	return file
}

// functionName is what the source calls the function at a line of file, or "" if that is not the function with this symbol,
// since the file has changed.
func (p *program) functionName(file string, line int, symbol string) string {
	in, closure := codegen.ParseSymbol(symbol)
	if closure {
		return "a closure"
	}
	src := p.sources[file]
	if src == nil {
		text, _ := os.ReadFile(file) // nothing is in a file that is gone
		src = &source{fs: diag.NewFileSet()}
		f, diags := src.fs.AddFile(file, text), &diag.Bag{}
		src.tree = parser.Parse(f.ID, lexer.Scan(f, diags), diags)
		p.sources[file] = src
	}
	// std does not change, but the C compiler optimizes it and may have moved the line into another function.
	std := strings.HasPrefix(in, "std/")
	name := func(id ast.DeclID, owner string) string {
		d := src.tree.Decls[id]
		end := d.Span
		end.Start = end.End
		if d.Kind != ast.DeclFn || line < src.fs.Position(d.Span).Line || line > src.fs.Position(end).Line ||
			!std && !codegen.IsSymbolOf(symbol, d.Name) {
			return ""
		}
		if d.Name == "borrow[]" {
			return owner + "[i]"
		}
		if owner != "" {
			return owner + "." + d.Name
		}
		return d.Name
	}
	for _, id := range src.tree.Top {
		if n := name(id, ""); n != "" {
			return n
		}
		for _, m := range src.tree.Decls[id].Methods {
			if n := name(m, src.tree.Decls[id].Name); n != "" {
				return n
			}
		}
	}
	return ""
}

// Print writes the trace that args ask for: the program's file, the place that the panic's message names, the project's
// directory, the anchor's address, and those of the calls, innermost first. The last is "..." if there are more.
func Print(w io.Writer, args []string) error {
	if len(args) < 4 {
		return errors.New("aster trace is for programs that panic")
	}
	place := args[1]
	var addrs []uint64
	more := false
	for _, a := range args[3:] {
		if more = a == "..."; more {
			break
		}
		addr, err := strconv.ParseUint(a, 16, 64)
		if err != nil {
			return err
		}
		addrs = append(addrs, addr)
	}
	if len(addrs) < 2 {
		return nil
	}
	p, err := open(args[0], args[2])
	if err != nil {
		return err
	}
	var moved uint64
	found := false
	for _, f := range p.fns {
		if f.symbol == anchor {
			moved, found = addrs[0]-f.addr, true
			break
		}
	}
	if !found {
		return nil
	}

	var calls []call
	known := map[uint64]call{} // a recursive function is at the same address many times
	for _, addr := range addrs[1:] {
		if addr < moved+1 {
			continue
		}
		c, ok := known[addr]
		if !ok {
			if c, ok = p.callAt(addr - moved - 1); !ok { // a call returns to what comes after it
				continue
			}
			known[addr] = c
		}
		calls = append(calls, c)
	}

	// The message has said what happened below the place that it names.
	start, file := -1, strings.TrimRight(strings.TrimRight(place, "0123456789"), ":")
	for i, c := range calls {
		if c.at() == place {
			start = i
			break
		}
		if start < 0 && c.file == file { // a statement of several lines
			start = i
		}
	}
	calls = calls[max(start, 0):]
	if len(calls) < 2 { // nothing that the message does not say
		return nil
	}

	width := 0
	for _, c := range calls {
		width = max(width, len(c.at()))
	}
	var b strings.Builder
	b.WriteString("called from:\n")
	for i := 0; i < len(calls); {
		n := 1
		for i+n < len(calls) && calls[i+n] == calls[i] {
			n++
		}
		s := fmt.Sprintf("  %-*s  %s", width, calls[i].at(), calls[i].in)
		if n > 1 {
			s += fmt.Sprintf(" (%d times)", n)
		}
		b.WriteString(strings.TrimRight(s, " ") + "\n")
		i += n
	}
	if more {
		b.WriteString("  ...\n")
	}
	_, err = io.WriteString(w, b.String())
	return err
}
