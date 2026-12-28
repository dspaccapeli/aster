package diag

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

func TestRange(t *testing.T) {
	fs := NewFileSet()
	a, b := "fn a() {\n    é\n}", "fn b() {}\n"
	f := fs.AddFiles([]string{"/p/a.aster", "/p/b.aster"}, [][]byte{[]byte(a), []byte(b)})
	inB := len(a) + 1 // after the line ending between them
	for _, tc := range []struct {
		name       string
		start, end int
		want       Range
	}{
		{"a word", 3, 4, Range{"/p/a.aster", LineCol{1, 4}, LineCol{1, 5}}},
		{"columns count bytes", 13, 15, Range{"/p/a.aster", LineCol{2, 5}, LineCol{2, 7}}},
		{"several lines, to the end of the file", 0, len(a), Range{"/p/a.aster", LineCol{1, 1}, LineCol{3, 2}}},
		{"the file joined after it", inB + 3, inB + 4, Range{"/p/b.aster", LineCol{1, 4}, LineCol{1, 5}}},
		{"from one file into the next", len(a) - 1, inB + 2, Range{"/p/a.aster", LineCol{3, 1}, LineCol{3, 2}}},
		{"nothing, at the end", inB + len(b), inB + len(b), Range{"/p/b.aster", LineCol{2, 1}, LineCol{2, 1}}},
		{"an end before the start", 5, 2, Range{"/p/a.aster", LineCol{1, 6}, LineCol{1, 6}}},
	} {
		if got := fs.Range(Span{File: f.ID, Start: tc.start, End: tc.end}); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestMessagesAsJSON(t *testing.T) {
	fs := NewFileSet()
	f := fs.AddFile("main.aster", []byte("let x = y\n"))
	bag := Bag{Stage: Type}
	bag.Warn(Span{File: f.ID, Start: 4, End: 5}, "a warning")
	bag.Add(Span{File: f.ID, Start: 8, End: 9}, "undefined %q", "y").WithCode(UndefinedName).
		Label(Span{File: f.ID, Start: 4, End: 5}, "for this").
		Note("a note")
	bag.Add(Span{File: f.ID, Start: 0, End: 3}, "the stage's")

	err := bag.Err(fs)
	if got, want := err.Error(), bag.FormatErrors(fs); got != want {
		t.Errorf("Error() = %q, want what FormatErrors gives: %q", got, want)
	}
	if len(err.Messages) != 2 || err.Messages[1].Code != Type {
		t.Fatalf("got %+v, want the two errors, the second with the code of the stage", err.Messages)
	}
	m := err.Messages[0]
	m.Rendered = ""
	got, jsonErr := json.Marshal(m)
	if jsonErr != nil {
		t.Fatal(jsonErr)
	}
	abs, absErr := filepath.Abs("main.aster")
	if absErr != nil {
		t.Fatal(absErr)
	}
	want := strings.ReplaceAll(`{"severity":"error","code":"undefined-name","message":"undefined \"y\"",`+
		`"file":"FILE","start":{"line":1,"column":9},"end":{"line":1,"column":10},`+
		`"labels":[{"message":"for this","file":"FILE","start":{"line":1,"column":5},"end":{"line":1,"column":6}}],"notes":["a note"]}`, "FILE", abs)
	if string(got) != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}

	// The build cache keeps warnings this way.
	var back Message
	if err := json.Unmarshal(got, &back); err != nil || back.Range == nil || *back.Range != *m.Range {
		t.Errorf("read back: %+v, %v", back, err)
	}
}

func TestErrorMessages(t *testing.T) {
	fs := NewFileSet()
	f := fs.AddFile("main.aster", []byte("x\n"))
	bag := Bag{Stage: Syntax}
	bag.Add(Span{File: f.ID, Start: 0, End: 1}, "bad")

	for _, tc := range []struct {
		name string
		err  error
		code Code
		text string
	}{
		{"none", nil, "", ""},
		{"any error", errors.New("broken\n"), Other, "broken"},
		{"with a code", WithCode(Linker, errors.New("broken")), Linker, "broken"},
		{"with a code, wrapped", fmt.Errorf("build: %w", WithCode(Linker, errors.New("broken"))), Linker, "build: broken"},
		{"the first code stays", WithCode(Other, WithCode(Linker, errors.New("broken"))), Linker, "broken"},
		{"diagnostics keep theirs", WithCode(Linker, fmt.Errorf("build: %w", bag.Err(fs))), Syntax, "bad"},
	} {
		msgs := ErrorMessages(tc.err)
		if tc.err == nil {
			if msgs != nil {
				t.Errorf("%s: got %+v", tc.name, msgs)
			}
			continue
		}
		if len(msgs) != 1 || msgs[0].Code != tc.code || msgs[0].Text != tc.text || msgs[0].Severity != "error" {
			t.Errorf("%s: got %+v, want %s: %s", tc.name, msgs, tc.code, tc.text)
		}
	}
	if WithCode(Linker, nil) != nil {
		t.Error("WithCode made an error of nil")
	}
}
