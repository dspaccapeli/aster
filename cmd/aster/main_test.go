package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestCLIHelpAndVersion(t *testing.T) {
	for _, flag := range []string{"--help", "-h", "help"} {
		var out, errBuf bytes.Buffer
		if code := run([]string{flag}, &out, &errBuf); code != 0 {
			t.Fatalf("%s: exit %d, stderr %q", flag, code, errBuf.String())
		}
		if !strings.Contains(out.String(), "Usage:") {
			t.Fatalf("%s: expected usage in stdout, got %q", flag, out.String())
		}
	}
	for _, flag := range []string{"--version", "-v", "version"} {
		var out, errBuf bytes.Buffer
		if code := run([]string{flag}, &out, &errBuf); code != 0 {
			t.Fatalf("%s: exit %d, stderr %q", flag, code, errBuf.String())
		}
		if !strings.Contains(out.String(), "aster") {
			t.Fatalf("%s: expected version in stdout, got %q", flag, out.String())
		}
	}
}

func TestCLIParseArgsFlexibleAndValidated(t *testing.T) {
	target, opts, _, err := parseArgs("build", []string{"--release", "--sanitizer=undefined", "-o", "outbin", "examples/hello.aster"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if target != "examples/hello.aster" || !opts.Release || opts.Sanitizer != "undefined" || opts.Output != "outbin" {
		t.Fatalf("unexpected parse result: target=%q opts=%+v", target, opts)
	}

	rTarget, rOpts, _, err := parseArgs("run", []string{"examples/hello.aster", "--", "--flag", "arg1"})
	if err != nil {
		t.Fatalf("run -- args error: %v", err)
	}
	if rTarget != "examples/hello.aster" || len(rOpts.Args) != 2 || rOpts.Args[0] != "--flag" || rOpts.Args[1] != "arg1" {
		t.Fatalf("unexpected run args: target=%q args=%v", rTarget, rOpts.Args)
	}
	for _, cmd := range []string{"build", "run", "check"} {
		if target, _, _, err := parseArgs(cmd, nil); err != nil || target != "." {
			t.Fatalf("%s: target=%q, err=%v", cmd, target, err)
		}
	}
	if target, opts, _, err := parseArgs("build", []string{"--release"}); err != nil || target != "." || !opts.Release || opts.LTO {
		t.Fatalf("build --release: target=%q opts=%+v err=%v", target, opts, err)
	}
	if target, opts, _, err := parseArgs("build", []string{"--release", "--lto"}); err != nil || target != "." || !opts.Release || !opts.LTO {
		t.Fatalf("build --release --lto: target=%q opts=%+v err=%v", target, opts, err)
	}
	if target, opts, _, err := parseArgs("run", []string{"--", "--flag", "arg1"}); err != nil || target != "." || strings.Join(opts.Args, " ") != "--flag arg1" {
		t.Fatalf("run -- args: target=%q args=%v err=%v", target, opts.Args, err)
	}

	rejects := []struct {
		cmd  string
		args []string
		want string
	}{
		{"check", []string{"--release", "app"}, "not valid for \"check\""},
		{"check", []string{"-o", "out", "app"}, "only valid for \"build\""},
		{"run", []string{"-o", "out", "app"}, "only valid for \"build\""},
		{"build", []string{"--sanitizer=bogus", "app"}, "unknown sanitizer"},
		{"build", []string{"-o"}, "requires a"},
		{"build", []string{"a", "b"}, "unexpected extra argument"},
	}
	for _, tc := range rejects {
		if _, _, _, err := parseArgs(tc.cmd, tc.args); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%s %v: got %v, want error containing %q", tc.cmd, tc.args, err, tc.want)
		}
	}
}

func TestCLILSPHelpAndArgs(t *testing.T) {
	var out, errBuf bytes.Buffer
	if code := run([]string{"lsp", "--help"}, &out, &errBuf); code != 0 {
		t.Fatalf("lsp --help: exit %d, stderr %q", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "aster lsp") {
		t.Fatalf("expected aster lsp in usage, got %q", out.String())
	}

	out.Reset()
	errBuf.Reset()
	if code := run([]string{"lsp", "--bogus"}, &out, &errBuf); code != 2 {
		t.Fatalf("lsp --bogus: expected exit 2, got %d", code)
	}
}

func TestCLITestHelpAndFlags(t *testing.T) {
	var out, errBuf bytes.Buffer
	if code := run([]string{"test", "--help"}, &out, &errBuf); code != 0 {
		t.Fatalf("test --help: exit %d, stderr %q", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "aster test") {
		t.Fatalf("expected aster test in usage, got %q", out.String())
	}

	out.Reset()
	errBuf.Reset()
	if code := run([]string{"test", "--bogus"}, &out, &errBuf); code != 2 {
		t.Fatalf("test --bogus: expected exit 2, got %d", code)
	}

	out.Reset()
	errBuf.Reset()
	if code := run([]string{"test", "--timeout=bad"}, &out, &errBuf); code != 2 {
		t.Fatalf("test --timeout=bad: expected exit 2, got %d", code)
	}
}

// --timings belongs to build and run, and is left alone after "--", where it is the program's argument.
func TestParseArgsTimings(t *testing.T) {
	target, opts, flags, err := parseArgs("run", []string{"--timings", "a.aster", "--", "--timings"})
	if err != nil || !flags.timings || target != "a.aster" || strings.Join(opts.Args, " ") != "--timings" {
		t.Fatalf("run: target %q, args %v, timings %v, err %v", target, opts.Args, flags.timings, err)
	}
	if _, _, flags, _ := parseArgs("build", []string{"a.aster"}); flags.timings {
		t.Fatal("timings on without the flag")
	}
	if _, _, _, err := parseArgs("check", []string{"--timings", "a.aster"}); err == nil {
		t.Fatal("check accepted --timings")
	}
}
