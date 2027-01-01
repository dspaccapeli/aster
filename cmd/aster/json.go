package main

import (
	"encoding/json"
	"io"
	"path/filepath"
	"time"

	"aster-lang/internal/diag"
	"aster-lang/internal/driver"
)

// What the commands print with --json: one object on one line. docs/JSON.md describes it.

type checkJSON struct {
	OK          bool           `json:"ok"`
	Diagnostics []diag.Message `json:"diagnostics"`
	NotChecked  []string       `json:"not_checked,omitempty"`
}

type buildJSON struct {
	OK          bool           `json:"ok"`
	Diagnostics []diag.Message `json:"diagnostics"`
	Output      string         `json:"output,omitempty"`
	Profile     string         `json:"profile,omitempty"`
	Timings     *timingsJSON   `json:"timings,omitempty"`
}

type timingsJSON struct {
	FrontEndMS float64  `json:"front_end_ms"`
	CCompileMS float64  `json:"c_compile_ms"`
	LinkMS     float64  `json:"link_ms"`
	TotalMS    float64  `json:"total_ms"`
	Recompiled []string `json:"recompiled"`
	Cached     []string `json:"cached"`
	Linked     bool     `json:"linked"`
}

type testsJSON struct {
	OK          bool           `json:"ok"`
	Passed      int            `json:"passed"`
	Failed      int            `json:"failed"`
	DurationMS  float64        `json:"duration_ms"`
	Diagnostics []diag.Message `json:"diagnostics"`
	Tests       []testJSON     `json:"tests"`
}

type testJSON struct {
	Package        string              `json:"package"`
	Name           string              `json:"name"`
	Status         string              `json:"status"` // "passed", "failed" or "timeout"
	DurationMS     float64             `json:"duration_ms"`
	Assertion      *assertionJSON      `json:"assertion,omitempty"`
	Counterexample *counterexampleJSON `json:"counterexample,omitempty"`
	Panic          *panicJSON          `json:"panic,omitempty"`
	Output         string              `json:"output,omitempty"`
}

type assertionJSON struct {
	Op          string  `json:"op"`
	Actual      string  `json:"actual"`
	Expected    *string `json:"expected,omitempty"`     // of test.eq
	NotExpected *string `json:"not_expected,omitempty"` // of test.ne

	Differences     []differenceJSON `json:"differences,omitempty"`
	MoreDifferences int              `json:"more_differences,omitempty"`
}

type differenceJSON struct {
	Path     string  `json:"path"`
	Actual   *string `json:"actual,omitempty"`
	Expected *string `json:"expected,omitempty"`
}

type counterexampleJSON struct {
	Run       int         `json:"run"`
	Shrunk    bool        `json:"shrunk"`
	Flaky     bool        `json:"flaky,omitempty"`
	Values    []valueJSON `json:"values"`
	Truncated bool        `json:"truncated,omitempty"`
}

type valueJSON struct {
	Method string `json:"method"`
	Value  string `json:"value"`
}

type placeJSON struct {
	File string `json:"file"`
	Line int    `json:"line"`
}

type panicJSON struct {
	Message string `json:"message"`
	placeJSON
	In *placeJSON `json:"in,omitempty"`
}

// writeJSON prints v on one line.
func writeJSON(w io.Writer, v any) {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
}

// diagnosticsJSON returns msgs without the text that is made of their other fields.
func diagnosticsJSON(msgs []diag.Message) []diag.Message {
	out := make([]diag.Message, len(msgs)) // not nil, which would be null
	for i, m := range msgs {
		m.Rendered = ""
		out[i] = m
	}
	return out
}

func milliseconds(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }

// buildResult is what `aster build --json` prints. rep is nil if the build failed.
func buildResult(rep *driver.BuildReport, msgs []diag.Message, timings bool) buildJSON {
	res := buildJSON{OK: rep != nil, Diagnostics: diagnosticsJSON(msgs)}
	if rep == nil {
		return res
	}
	res.Output, res.Profile = rep.OutputBin, rep.Profile
	if abs, err := filepath.Abs(rep.OutputBin); err == nil {
		res.Output = abs
	}
	if timings {
		res.Timings = &timingsJSON{
			FrontEndMS: milliseconds(rep.FrontEnd),
			CCompileMS: milliseconds(rep.CCompile),
			LinkMS:     milliseconds(rep.Link),
			TotalMS:    milliseconds(rep.Total),
			Recompiled: append([]string{}, rep.Recompiled...),
			Cached:     append([]string{}, rep.Cached...),
			Linked:     rep.Linked,
		}
	}
	return res
}

// testsResult is what `aster test --json` prints. err is why the tests did not all run, and sum may be nil then. Like the text,
// it has the output of tests that passed only if verbose is set.
func testsResult(sum *driver.TestSummary, err error, msgs []diag.Message, verbose bool) testsJSON {
	msgs = append(msgs, diag.ErrorMessages(err)...)
	diag.SortMessages(msgs)
	res := testsJSON{Diagnostics: diagnosticsJSON(msgs), Tests: []testJSON{}}
	if sum == nil {
		return res
	}
	res.OK = err == nil && sum.Failed == 0
	res.Passed, res.Failed, res.DurationMS = sum.Passed, sum.Failed, milliseconds(sum.Duration)
	for _, r := range sum.Results {
		t := testJSON{Package: r.Pkg, Name: r.Name, Status: "failed", DurationMS: milliseconds(r.Duration)}
		if r.TimedOut {
			t.Status = "timeout"
		} else if r.Passed {
			t.Status = "passed"
		}
		if !r.Passed || verbose {
			t.Output = r.Output
		}
		if a := r.Assertion; a != nil {
			t.Assertion = &assertionJSON{Op: a.Op, Actual: a.Got}
			if a.Op == "ne" {
				t.Assertion.NotExpected = &a.Want
			} else {
				t.Assertion.Expected = &a.Want
			}
			for _, d := range a.Differences {
				t.Assertion.Differences = append(t.Assertion.Differences, differenceJSON{Path: d.Path, Actual: d.Got, Expected: d.Want})
			}
			t.Assertion.MoreDifferences = a.MoreDifferences
		}
		if c := r.Counterexample; c != nil {
			t.Counterexample = &counterexampleJSON{Run: c.Run, Shrunk: c.Shrunk, Flaky: c.Flaky, Values: []valueJSON{}, Truncated: c.Truncated}
			for _, v := range c.Values {
				t.Counterexample.Values = append(t.Counterexample.Values, valueJSON(v))
			}
		}
		if p := r.Panic; p != nil {
			t.Panic = &panicJSON{Message: p.Message, placeJSON: placeJSON(p.At)}
			if p.In != nil {
				in := placeJSON(*p.In)
				t.Panic.In = &in
			}
		}
		res.Tests = append(res.Tests, t)
	}
	return res
}
