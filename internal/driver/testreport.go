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

// parsePanic finds the last panic in a test's output, or returns nil. After the message comes the place in the function that
// was called, if that is known, and then a stack trace, if there is one.
func parsePanic(out string) *Panic {
	place, msg, ok := lastPanicPlace(out)
	if !ok {
		return nil
	}
	p := &Panic{At: parsePlace(place)}
	var lines []string
	for line := range strings.SplitSeq(msg, "\n") {
		if in, ok := lastPanicIn(line); ok {
			at := parsePlace(in)
			p.In = &at
			break
		}
		if line == "called from:" {
			break
		}
		lines = append(lines, line)
	}
	p.Message = strings.TrimRight(strings.Join(lines, "\n"), "\n")
	return p
}

// parsePlace takes apart file:line.
func parsePlace(s string) Place {
	colon := strings.LastIndexByte(s, ':')
	line, _ := strconv.Atoi(s[colon+1:])
	return Place{File: s[:colon], Line: line}
}

// reportPart is what one call of aster_test_report (std/test/test.c) says.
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
	}
	return nil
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
