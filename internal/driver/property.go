package driver

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// The record that a property test shares with `aster test`: see std/test/property.aster, which has the same layout.
const (
	recMode = iota
	recCheck
	recSeen
	recActive
	recRun
	recAttempt
	recStartLen
	recLen
	recHeader

	recMaxChoices = 65536

	modeShrink = 1
	modeShow   = 2
)

// shrinkTime limits how long `aster test` looks for smaller values that make a test fail. With a sanitizer, a process can take
// half a second to start, where it takes 5 ms without.
func shrinkTime(sanitizer string) time.Duration {
	if sanitizer != "" {
		return 30 * time.Second
	}
	return 5 * time.Second
}

// runTest runs one test in a process of its own. If it fails inside test.check, the values are reduced to small ones, and the
// output is that of a last run with these.
func runTest(binPath, name, record string, timeout, shrink time.Duration) TestCaseResult {
	start := time.Now()
	run := runTestProcess(binPath, name, record, timeout)
	res := TestCaseResult{Name: name, Passed: run.err == nil && !run.timedOut, TimedOut: run.timedOut}
	if !res.Passed {
		if rec, ok := readRecord(record); ok && rec[recActive] == 1 {
			run, res.Counterexample = shrinkFailure(binPath, name, record, rec, run, timeout, shrink)
		}
		res.Assertion = run.assertion()
		res.Panic = parsePanic(run.out)
	}
	res.Duration = time.Since(start)
	res.Output = run.out
	return res
}

// testRun is what a process that ran a test left behind.
type testRun struct {
	out      string
	err      error
	timedOut bool
	report   []reportPart
}

func runTestProcess(binPath, name, record string, timeout time.Duration, env ...string) testRun {
	report := record + ".report"
	_ = os.Remove(report) // of the run before
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, binPath, "--run", name)
	cmd.Env = append(append(os.Environ(), "ASTER_TEST_RECORD="+record, "ASTER_TEST_REPORT="+report), env...)
	b, err := cmd.CombinedOutput()
	return testRun{string(b), err, errors.Is(ctx.Err(), context.DeadlineExceeded), readReport(report)}
}

// shrinkFailure starts the test again and again. Each process tries smaller lists of choices than the best one so far, and
// ends when one fails, or when there are no more. It returns a last run with the best list.
func shrinkFailure(binPath, name, record string, rec []uint64, first testRun, timeout, shrink time.Duration) (testRun, *Counterexample) {
	check, best := rec[recCheck], madeChoices(rec)
	found := &Counterexample{Run: int(rec[recRun])}
	want := failureKind(first.out, first.err)
	again := func(mode, attempt uint64, timeout time.Duration) testRun {
		if err := writeRecord(record, mode, check, attempt, best); err != nil {
			return testRun{}
		}
		if mode == modeShrink {
			return runTestProcess(binPath, name, record, timeout, "ASTER_TRACE=0", "ASTER_TEST_REPORT=") // its output is not shown
		}
		return runTestProcess(binPath, name, record, timeout)
	}

	// A property that does not end would take all the time for the first smaller list.
	deadline := time.Now().Add(shrink)
	for attempt := uint64(0); !first.timedOut; {
		run := again(modeShrink, attempt, time.Until(deadline))
		rec, ok := readRecord(record)
		if run.timedOut || run.err == nil || !ok || rec[recActive] != 1 {
			break
		}
		if failureKind(run.out, run.err) == want {
			best, attempt = madeChoices(rec), 0
		} else {
			attempt = rec[recAttempt] + 1 // another mistake than the one to report
		}
	}

	if first.timedOut {
		timeout = min(timeout, shrink)
	}
	last := again(modeShow, 0, timeout)
	if last.err == nil && !last.timedOut {
		found.Flaky = true
		first.out += fmt.Sprintf("test.check failed on run %d, but not when it ran again with the same values: the property depends on something else\n", found.Run)
		return first, found
	}
	found.Shrunk = !first.timedOut
	found.Values, found.Truncated = last.values()
	what := "The smallest values found:"
	if rec, ok := readRecord(record); ok && rec[recLen] == 0 {
		what = "It made no values."
	} else if first.timedOut {
		what = "The values:"
	}
	last.out = fmt.Sprintf("test.check failed on run %d. %s\n", found.Run, what) + last.out
	return last, found
}

// failureKind tells apart the ways a test can fail, without the values that a message has: by the line of the program where it
// panicked, or else by what the sanitizer or the system says.
func failureKind(out string, err error) string {
	if place, msg, ok := lastPanicPlace(out); ok {
		if strings.HasPrefix(msg, "the property is false\n") { // std/test/property.aster says so at several lines
			return "false"
		}
		in, hasIn := lastPanicIn(msg)
		if !hasIn {
			return place
		}
		if strings.HasPrefix(in, "std/") || strings.HasPrefix(in, "@") {
			return place + " in " + in // each call of a library's function, such as unwrap, can be a mistake of its own
		}
		return in // the same mistake, whichever call led there
	}
	if s := firstSanSummary(out); s != "" {
		return s
	}
	return fmt.Sprint(err)
}

func isDigits(s string) bool {
	if len(s) == 0 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func isASCIIWhitespace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\f' || b == '\r'
}

// parsePanicLine matches a line of the form "panic at <file>:<line>: <msg>" and returns
// "<file>:<line>" and the index in line where <msg> starts.
func parsePanicLine(line string) (place string, msgStart int, ok bool) {
	const prefix = "panic at "
	if !strings.HasPrefix(line, prefix) {
		return "", 0, false
	}
	rest := line[len(prefix):]
	for search := 0; ; {
		sep := strings.Index(rest[search:], ": ")
		if sep < 0 {
			return "", 0, false
		}
		sep += search
		cand := rest[:sep]
		if colon := strings.LastIndexByte(cand, ':'); colon >= 0 && isDigits(cand[colon+1:]) {
			return cand, len(prefix) + sep + 2, true
		}
		search = sep + 2
	}
}

func lastPanicPlace(out string) (place, msg string, ok bool) {
	for start := 0; start <= len(out); {
		end := strings.IndexByte(out[start:], '\n')
		var line string
		var next int
		if end < 0 {
			line = out[start:]
			next = len(out) + 1
		} else {
			line = out[start : start+end]
			next = start + end + 1
		}
		if p, off, matched := parsePanicLine(line); matched {
			place = p
			msg = out[start+off:]
			ok = true
		}
		start = next
	}
	return place, msg, ok
}

// lastPanicIn finds the last "  in <file>:<line>" line in msg (the line after the panic message,
// if the first one names a call).
func lastPanicIn(msg string) (string, bool) {
	const prefix = "  in "
	var last string
	found := false
	for line := range strings.SplitSeq(msg, "\n") {
		if !strings.HasPrefix(line, prefix) {
			continue
		}
		cand := line[len(prefix):]
		if colon := strings.LastIndexByte(cand, ':'); colon >= 0 && isDigits(cand[colon+1:]) {
			last = cand
			found = true
		}
	}
	return last, found
}

// firstSanSummary finds the first "SUMMARY: <tool> <kind>" prefix in sanitizer output.
func firstSanSummary(out string) string {
	const prefix = "SUMMARY: "
	for line := range strings.SplitSeq(out, "\n") {
		if !strings.HasPrefix(line, prefix) {
			continue
		}
		i := len(prefix)
		tok1Start := i
		for i < len(line) && !isASCIIWhitespace(line[i]) {
			i++
		}
		if i > tok1Start && i < len(line) && line[i] == ' ' {
			i++
			tok2Start := i
			for i < len(line) && !isASCIIWhitespace(line[i]) {
				i++
			}
			if i > tok2Start {
				return line[:i]
			}
		}
	}
	return ""
}

// readRecord reports false if there is no record, since the test does not use test.check.
func readRecord(path string) ([]uint64, bool) {
	b, err := os.ReadFile(path)
	if err != nil || len(b) != 8*(recHeader+2*recMaxChoices) {
		return nil, false
	}
	rec := make([]uint64, len(b)/8)
	for i := range rec {
		rec[i] = binary.NativeEndian.Uint64(b[8*i:])
	}
	return rec, rec[recLen] <= recMaxChoices
}

// madeChoices are the choices of the last run. Zeros at the end are left out, since they follow every list.
func madeChoices(rec []uint64) []uint64 {
	made := rec[recHeader+recMaxChoices:][:rec[recLen]]
	for len(made) > 0 && made[len(made)-1] == 0 {
		made = made[:len(made)-1]
	}
	return made
}

func writeRecord(path string, mode, check, attempt uint64, choices []uint64) error {
	rec := make([]uint64, recHeader+2*recMaxChoices)
	rec[recMode], rec[recCheck], rec[recAttempt], rec[recStartLen] = mode, check, attempt, uint64(len(choices))
	copy(rec[recHeader:], choices)
	b := make([]byte, 0, 8*len(rec))
	for _, v := range rec {
		b = binary.NativeEndian.AppendUint64(b, v)
	}
	return os.WriteFile(path, b, 0600)
}

func recordPath(binPath string, test int) string {
	return filepath.Join(filepath.Dir(binPath), fmt.Sprintf("record-%d", test))
}
