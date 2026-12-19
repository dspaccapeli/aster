package main

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"aster-lang/internal/driver"
	"aster-lang/internal/lsp"
	"aster-lang/internal/pkg"
)

const version = "aster v0.0.2"

func usage(w io.Writer) {
	fmt.Fprintln(w, "Usage:")
	fmt.Fprintln(w, "  aster build  <file.aster|pkg-dir> [-o <output>] [--release] [--cc=clang|gcc|tcc] [--sanitizer=address|thread|undefined]")
	fmt.Fprintln(w, "  aster run    <file.aster|pkg-dir> [--release] [--cc=clang|gcc|tcc] [--sanitizer=address|thread|undefined] [-- args...]")
	fmt.Fprintln(w, "  aster check  <file.aster|pkg-dir>")
	fmt.Fprintln(w, "  aster test   [dir|file|./...] [--filter=<substr>] [-v] [--timeout=30s] [--release] [--cc=clang|gcc|tcc] [--sanitizer=address|thread|undefined]")
	fmt.Fprintln(w, "  aster fetch  [project-dir]")
	fmt.Fprintln(w, "  aster vendor [project-dir]")
	fmt.Fprintln(w, "  aster lsp")
	fmt.Fprintln(w, "  aster --help | --version")
}

func parseArgs(cmd string, args []string) (string, driver.Options, error) {
	var target string
	var opts driver.Options
	allowBuildFlags := cmd == "build" || cmd == "run"
	allowOutput := cmd == "build"

	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--":
			if cmd != "run" {
				return "", opts, fmt.Errorf("\"--\" argument passthrough is only valid for \"run\"")
			}
			opts.Args = append([]string(nil), args[i+1:]...)
			i = len(args)
		case arg == "-h" || arg == "--help":
			return "", opts, errShowHelp
		case arg == "--release":
			if !allowBuildFlags {
				return "", opts, fmt.Errorf("flag %q is not valid for %q", arg, cmd)
			}
			opts.Release = true
		case strings.HasPrefix(arg, "--cc="):
			if !allowBuildFlags {
				return "", opts, fmt.Errorf("flag \"--cc\" is not valid for %q", cmd)
			}
			opts.CC = strings.TrimPrefix(arg, "--cc=")
			if opts.CC == "" {
				return "", opts, fmt.Errorf("--cc requires a value")
			}
		case arg == "--cc":
			if !allowBuildFlags {
				return "", opts, fmt.Errorf("flag \"--cc\" is not valid for %q", cmd)
			}
			if i+1 >= len(args) {
				return "", opts, fmt.Errorf("--cc requires an argument")
			}
			i++
			opts.CC = args[i]
		case strings.HasPrefix(arg, "--sanitizer="):
			if !allowBuildFlags {
				return "", opts, fmt.Errorf("flag \"--sanitizer\" is not valid for %q", cmd)
			}
			opts.Sanitizer = strings.TrimPrefix(arg, "--sanitizer=")
		case arg == "--sanitizer":
			if !allowBuildFlags {
				return "", opts, fmt.Errorf("flag \"--sanitizer\" is not valid for %q", cmd)
			}
			if i+1 >= len(args) {
				return "", opts, fmt.Errorf("--sanitizer requires an argument")
			}
			i++
			opts.Sanitizer = args[i]
		case arg == "-o":
			if !allowOutput {
				return "", opts, fmt.Errorf("flag \"-o\" is only valid for \"build\"")
			}
			if i+1 >= len(args) {
				return "", opts, fmt.Errorf("-o requires an argument")
			}
			i++
			opts.Output = args[i]
		case strings.HasPrefix(arg, "-o="):
			if !allowOutput {
				return "", opts, fmt.Errorf("flag \"-o\" is only valid for \"build\"")
			}
			opts.Output = strings.TrimPrefix(arg, "-o=")
			if opts.Output == "" {
				return "", opts, fmt.Errorf("-o requires a value")
			}
		case strings.HasPrefix(arg, "-"):
			return "", opts, fmt.Errorf("unknown flag %q", arg)
		default:
			if target != "" {
				return "", opts, fmt.Errorf("unexpected extra argument %q", arg)
			}
			target = arg
		}
	}

	if opts.Sanitizer != "" {
		switch opts.Sanitizer {
		case "address", "thread", "undefined":
		default:
			return "", opts, fmt.Errorf("unknown sanitizer %q (expected address, thread, or undefined)", opts.Sanitizer)
		}
	}
	if target == "" {
		return "", opts, fmt.Errorf("%s requires a <file.aster|pkg-dir> target", cmd)
	}
	return target, opts, nil
}

var errShowHelp = fmt.Errorf("help")

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) < 1 {
		usage(stderr)
		return 2
	}

	cmd := args[0]
	switch cmd {
	case "-h", "--help", "help":
		usage(stdout)
		return 0
	case "-v", "--version", "version":
		fmt.Fprintln(stdout, version)
		return 0
	case "check", "build", "run":
	case "test":
		return runTestCmd(args[1:], stdout, stderr)
	case "fetch", "vendor":
		return runPkgCmd(cmd, args[1:], stdout, stderr)
	case "lsp":
		return runLSPCmd(args[1:], os.Stdin, stdout, stderr)
	default:
		fmt.Fprintf(stderr, "error: unknown command %q\n", cmd)
		usage(stderr)
		return 2
	}

	target, opts, err := parseArgs(cmd, args[1:])
	if err == errShowHelp {
		usage(stdout)
		return 0
	}
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 2
	}

	info, statErr := os.Stat(target)
	isDir := statErr == nil && info.IsDir()

	switch cmd {
	case "check":
		var err error
		if isDir {
			absDir, absErr := filepath.Abs(target)
			if absErr != nil {
				fmt.Fprintf(stderr, "error: %v\n", absErr)
				return 1
			}
			err = driver.CheckProject(filepath.Dir(absDir), filepath.Base(absDir), opts)
		} else {
			err = driver.CheckFile(target, opts)
		}
		if err != nil {
			fmt.Fprintln(stderr, strings.TrimRight(err.Error(), "\n"))
			return 1
		}
		return 0

	case "build":
		if isDir {
			absDir, absErr := filepath.Abs(target)
			if absErr != nil {
				fmt.Fprintf(stderr, "error: %v\n", absErr)
				return 1
			}
			if _, err := driver.BuildProject(filepath.Dir(absDir), filepath.Base(absDir), opts); err != nil {
				fmt.Fprintf(stderr, "%v\n", err)
				return 1
			}
		} else {
			if _, err := driver.BuildFile(target, opts); err != nil {
				fmt.Fprintf(stderr, "%v\n", err)
				return 1
			}
		}
		return 0

	case "run":
		if isDir {
			return runDir(target, opts, stderr)
		}
		code, err := driver.RunFile(target, opts)
		if err != nil {
			fmt.Fprintf(stderr, "%v\n", err)
			return 1
		}
		return code
	}
	return 2
}

func runDir(target string, opts driver.Options, stderr io.Writer) int {
	tmpDir, err := os.MkdirTemp("", "aster-run-*")
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	defer os.RemoveAll(tmpDir)

	opts.Output = filepath.Join(tmpDir, "app")
	absDir, absErr := filepath.Abs(target)
	if absErr != nil {
		fmt.Fprintf(stderr, "error: %v\n", absErr)
		return 1
	}
	rep, err := driver.BuildProject(filepath.Dir(absDir), filepath.Base(absDir), opts)
	if err != nil {
		fmt.Fprintf(stderr, "%v\n", err)
		return 1
	}
	c := exec.Command(rep.OutputBin, opts.Args...)
	c.Stdout = os.Stdout
	c.Stderr = os.Stderr
	c.Stdin = os.Stdin
	if err := c.Run(); err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			return exitErr.ExitCode()
		}
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	return 0
}

func runTestCmd(args []string, stdout, stderr io.Writer) int {
	var target string
	topts := driver.TestOptions{Stdout: stdout}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "-h" || arg == "--help":
			usage(stdout)
			return 0
		case arg == "-v" || arg == "--verbose":
			topts.Verbose = true
		case arg == "--release":
			topts.Build.Release = true
		case strings.HasPrefix(arg, "--filter="):
			topts.Filter = strings.TrimPrefix(arg, "--filter=")
		case arg == "--filter":
			if i+1 >= len(args) {
				fmt.Fprintln(stderr, "error: --filter requires an argument")
				return 2
			}
			i++
			topts.Filter = args[i]
		case strings.HasPrefix(arg, "--timeout="):
			d, err := time.ParseDuration(strings.TrimPrefix(arg, "--timeout="))
			if err != nil || d <= 0 {
				fmt.Fprintf(stderr, "error: invalid --timeout %q\n", strings.TrimPrefix(arg, "--timeout="))
				return 2
			}
			topts.Timeout = d
		case arg == "--timeout":
			if i+1 >= len(args) {
				fmt.Fprintln(stderr, "error: --timeout requires an argument")
				return 2
			}
			i++
			d, err := time.ParseDuration(args[i])
			if err != nil || d <= 0 {
				fmt.Fprintf(stderr, "error: invalid --timeout %q\n", args[i])
				return 2
			}
			topts.Timeout = d
		case strings.HasPrefix(arg, "--cc="):
			topts.Build.CC = strings.TrimPrefix(arg, "--cc=")
			if topts.Build.CC == "" {
				fmt.Fprintln(stderr, "error: --cc requires a value")
				return 2
			}
		case arg == "--cc":
			if i+1 >= len(args) {
				fmt.Fprintln(stderr, "error: --cc requires an argument")
				return 2
			}
			i++
			topts.Build.CC = args[i]
		case strings.HasPrefix(arg, "--sanitizer="):
			topts.Build.Sanitizer = strings.TrimPrefix(arg, "--sanitizer=")
		case arg == "--sanitizer":
			if i+1 >= len(args) {
				fmt.Fprintln(stderr, "error: --sanitizer requires an argument")
				return 2
			}
			i++
			topts.Build.Sanitizer = args[i]
		case strings.HasPrefix(arg, "-"):
			fmt.Fprintf(stderr, "error: unknown flag %q\n", arg)
			return 2
		default:
			if target != "" {
				fmt.Fprintf(stderr, "error: unexpected extra argument %q\n", arg)
				return 2
			}
			target = arg
		}
	}
	if topts.Build.Sanitizer != "" {
		switch topts.Build.Sanitizer {
		case "address", "thread", "undefined":
		default:
			fmt.Fprintf(stderr, "error: unknown sanitizer %q (expected address, thread, or undefined)\n", topts.Build.Sanitizer)
			return 2
		}
	}
	summary, err := driver.RunTests(target, topts)
	if err != nil {
		fmt.Fprintf(stderr, "%v\n", err)
		return 1
	}
	if summary.Failed > 0 {
		return 1
	}
	return 0
}

func runPkgCmd(cmd string, args []string, stdout, stderr io.Writer) int {
	target := "."
	for _, arg := range args {
		if arg == "-h" || arg == "--help" {
			usage(stdout)
			return 0
		}
		if strings.HasPrefix(arg, "-") {
			fmt.Fprintf(stderr, "error: unknown flag %q for %q\n", arg, cmd)
			return 2
		}
		if target != "." {
			fmt.Fprintf(stderr, "error: unexpected extra argument %q\n", arg)
			return 2
		}
		target = arg
	}
	root, ok := pkg.FindProjectRoot(target)
	if !ok {
		fmt.Fprintf(stderr, "error: no %s found in %s or any parent directory\n", pkg.ManifestFile, target)
		return 1
	}
	if cmd == "fetch" {
		lf, err := pkg.Fetch(root, "")
		if err != nil {
			fmt.Fprintf(stderr, "error: %v\n", err)
			return 1
		}
		fmt.Fprintf(stdout, "fetched %d package(s) into %s\n", len(lf.Packages), filepath.Join(root, pkg.LockFile))
		return 0
	}
	n, err := pkg.Vendor(root, "")
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "vendored %d package(s) into %s\n", n, filepath.Join(root, "vendor"))
	return 0
}

func runLSPCmd(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	for _, arg := range args {
		if arg == "-h" || arg == "--help" {
			usage(stdout)
			return 0
		}
		fmt.Fprintf(stderr, "error: unexpected argument %q for \"lsp\"\n", arg)
		return 2
	}
	srv := lsp.NewServer(stdin, stdout, driver.Options{})
	if err := srv.Serve(); err != nil {
		fmt.Fprintf(stderr, "error: lsp: %v\n", err)
		return 1
	}
	return srv.ExitCode()
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}
