package driver

import (
	"bytes"
	"fmt"
	"os"
	"strconv"
	"strings"
)

// Assertion is a test.eq or test.ne that failed.
type Assertion struct {
	Op   string // "eq" or "ne"
	Got  string
	Want string // for "ne", what got should not have been

	Differences     []Difference // of an "eq": where in the values they are, unless they differ as a whole
	MoreDifferences int          // how many are left out
}

// Difference is a place where the two values of a test.eq differ.
type Difference struct {
	Path string  // from the whole value, such as .items[3].name
	Got  *string // or nil if got has no such element or key
	Want *string // or nil if want has none
}

// Counterexample has the values for which a property is false.
type Counterexample struct {
	Run       int  // which run of test.check failed first
	Shrunk    bool // whether these are the smallest values found, and not just those of that run
	Flaky     bool // whether it did not fail again with the same values. Then there are none here
	Truncated bool // whether there are more values
	Values    []GeneratedValue
}

// GeneratedValue is a value that a test.Gen made.
type GeneratedValue struct {
	Method string // of the Gen, such as "any_i64"
	Value  string // as it is written in Aster
}

// Panic is what ended a test.
type Panic struct {
	Message string
	At      Place
	In      *Place // where in the function that is called there, or nil if that is not known
}

// Place is a line of a source file.
type Place struct {
	File string
	Line int
}

// locate replaces the names that a panic has for files by their paths, as sources has them.
func (p *Panic) locate(sources map[string]string) {
	if p == nil {
		return
	}
	for _, at := range []*Place{&p.At, p.In} {
		if at != nil && sources[at.File] != "" {
			at.File = sources[at.File]
		}
	}
}

// parsePlace takes apart file:line. A file name may itself contain colons.
func parsePlace(s string) (Place, bool) {
	colon := strings.LastIndexByte(s, ':')
	if colon <= 0 {
		return Place{}, false
	}
	line, err := strconv.Atoi(s[colon+1:])
	return Place{File: s[:colon], Line: line}, err == nil && line > 0
}

func (r testRun) panicDetails() *Panic {
	for _, part := range r.report {
		if part.kind != "panic" {
			continue
		}
		at, in, _ := strings.Cut(part.b, "\x00")
		place, ok := parsePlace(at)
		if !ok {
			continue
		}
		p := &Panic{Message: part.a, At: place}
		if inside, ok := parsePlace(in); ok {
			p.In = &inside
		}
		return p
	}
	return nil
}

// reportPart is one record from the runtime test report.
type reportPart struct{ kind, a, b string }

// readReport reads the file that a test's process may have written. If it did not finish the last part, that is left out.
func readReport(path string) []reportPart {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var parts []reportPart
	for {
		head, rest, ok := bytes.Cut(data, []byte("\n"))
		var kind string
		var a, b int
		if !ok {
			return parts
		}
		if _, err := fmt.Sscanf(string(head), "%s %d %d", &kind, &a, &b); err != nil || a < 0 || b < 0 || a > len(rest) || b > len(rest)-a {
			return parts
		}
		parts = append(parts, reportPart{kind, string(rest[:a]), string(rest[a : a+b])})
		data = rest[a+b:]
	}
}

func (r testRun) assertion() *Assertion {
	for _, p := range r.report {
		if p.kind == "eq" || p.kind == "ne" { // the first one ends the test
			return &Assertion{Op: p.kind, Got: p.a, Want: p.b}
		}
		if p.kind == "diff" {
			return parseDifferences(p)
		}
	}
	return nil
}

// parseDifferences reads what report_differences in std/test/test.aster writes.
func parseDifferences(p reportPart) *Assertion {
	rest := p.b
	next := func() *string {
		if after, none := strings.CutPrefix(rest, "-"); none {
			rest = after
			return nil
		}
		size, after, _ := strings.Cut(rest, ":")
		n, err := strconv.Atoi(size)
		if err != nil || n < 0 || n > len(after) {
			rest = ""
			return nil
		}
		s := after[:n]
		rest = after[n:]
		return &s
	}
	a := &Assertion{Op: "eq", Got: p.a}
	if want := next(); want != nil {
		a.Want = *want
	}
	if more := next(); more != nil {
		a.MoreDifferences, _ = strconv.Atoi(*more)
	}
	for rest != "" {
		if path := next(); path != nil {
			a.Differences = append(a.Differences, Difference{Path: *path, Got: next(), Want: next()})
		}
	}
	return a
}

func (r testRun) values() (vals []GeneratedValue, truncated bool) {
	for _, p := range r.report {
		switch p.kind {
		case "value":
			vals = append(vals, GeneratedValue{Method: p.a, Value: p.b})
		case "more":
			truncated = true
		}
	}
	return vals, truncated
}
