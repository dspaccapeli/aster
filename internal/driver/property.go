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
	out, err, timedOut := runTestProcess(binPath, name, record, timeout)
	if err != nil || timedOut {
		if rec, ok := readRecord(record); ok && rec[recActive] == 1 {
			out = shrinkFailure(binPath, name, record, rec, out, err, timedOut, timeout, shrink)
		}
	}
	return TestCaseResult{
		Name:     name,
		Passed:   err == nil && !timedOut,
		TimedOut: timedOut,
		Duration: time.Since(start),
		Output:   out,
	}
}

func runTestProcess(binPath, name, record string, timeout time.Duration, env ...string) (out string, err error, timedOut bool) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, binPath, "--run", name)
	cmd.Env = append(append(os.Environ(), "ASTER_TEST_RECORD="+record), env...)
	b, err := cmd.CombinedOutput()
	return string(b), err, errors.Is(ctx.Err(), context.DeadlineExceeded)
}

// shrinkFailure starts the test again and again. Each process tries smaller lists of choices than the best one so far, and
// ends when one fails, or when there are no more.
func shrinkFailure(binPath, name, record string, rec []uint64, out string, err error, timedOut bool, timeout, shrink time.Duration) string {
	check, run, best := rec[recCheck], rec[recRun], madeChoices(rec)
	want := failureKind(out, err)
	again := func(mode, attempt uint64, timeout time.Duration) (string, error, bool) {
		if err := writeRecord(record, mode, check, attempt, best); err != nil {
			return "", nil, false
		}
		if mode == modeShrink {
			return runTestProcess(binPath, name, record, timeout, "ASTER_TRACE=0") // its output is not shown
		}
		return runTestProcess(binPath, name, record, timeout)
	}

	// A property that does not end would take all the time for the first smaller list.
	deadline := time.Now().Add(shrink)
	for attempt := uint64(0); !timedOut; {
		out, err, late := again(modeShrink, attempt, time.Until(deadline))
		rec, ok := readRecord(record)
		if late || err == nil || !ok || rec[recActive] != 1 {
			break
		}
		if failureKind(out, err) == want {
			best, attempt = madeChoices(rec), 0
		} else {
			attempt = rec[recAttempt] + 1 // another mistake than the one to report
		}
	}

	if timedOut {
		timeout = min(timeout, shrink)
	}
	last, err, late := again(modeShow, 0, timeout)
	if err == nil && !late {
		return out + fmt.Sprintf("test.check failed on run %d, but not when it ran again with the same values: the property depends on something else\n", run)
	}
	found := "The smallest values found:"
	if rec, ok := readRecord(record); ok && rec[recLen] == 0 {
		found = "It made no values."
	} else if timedOut {
		found = "The values:"
	}
	return fmt.Sprintf("test.check failed on run %d. %s\n", run, found) + last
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
