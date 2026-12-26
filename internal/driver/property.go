package driver

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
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

var (
	panicPlace = regexp.MustCompile(`(?m)^panic at (.*?:\d+): `)
	panicIn    = regexp.MustCompile(`(?m)^  in (.*:\d+)$`) // the line after the message, if the first one names a call
	sanSummary = regexp.MustCompile(`(?m)^SUMMARY: \S+ \S+`)
)

// failureKind tells apart the ways a test can fail, without the values that a message has: by the line of the program where it
// panicked, or else by what the sanitizer or the system says.
func failureKind(out string, err error) string {
	if all := panicPlace.FindAllStringSubmatchIndex(out, -1); all != nil {
		last := all[len(all)-1]
		msg := out[last[1]:]
		if strings.HasPrefix(msg, "the property is false\n") { // std/test/property.aster says so at several lines
			return "false"
		}
		place := out[last[2]:last[3]]
		ins := panicIn.FindAllStringSubmatch(msg, -1)
		if ins == nil {
			return place
		}
		in := ins[len(ins)-1][1]
		if strings.HasPrefix(in, "std/") || strings.HasPrefix(in, "@") {
			return place + " in " + in // each call of a library's function, such as unwrap, can be a mistake of its own
		}
		return in // the same mistake, whichever call led there
	}
	if s := sanSummary.FindString(out); s != "" {
		return s
	}
	return fmt.Sprint(err)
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
