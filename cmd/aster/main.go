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

const version = "aster v0.0.3"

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

// flagValue reads the flag `name` at args[*i], written as `name=value` or `name value`, and moves *i to its last
// argument. ok is false if args[*i] is something else.
func flagValue(args []string, i *int, name string) (value string, ok bool, err error) {
	if v, found := strings.CutPrefix(args[*i], name+"="); found {
		return v, true, nil
	}
	if args[*i] != name {
		return "", false, nil
	}
	if *i+1 >= len(args) {
		return "", true, fmt.Errorf("%s requires an argument", name)
	}
	*i++
	return args[*i], true, nil
}

// parseBuildFlag reads the flag at args[*i] into opts if it is one that every command that builds takes.
func parseBuildFlag(args []string, i *int, opts *driver.Options) (ok bool, err error) {
	if args[*i] == "--release" {
		opts.Release = true
		return true, nil
	}
	if v, ok, err := flagValue(args, i, "--cc"); ok {
		if err == nil && v == "" {
			err = fmt.Errorf("--cc requires a value")
		}
		opts.CC = v
		return true, err
	}
	if v, ok, err := flagValue(args, i, "--sanitizer"); ok {
		opts.Sanitizer = v
		switch v {
		case "", "address", "thread", "undefined":
			return true, err
		}
		return true, fmt.Errorf("unknown sanitizer %q (expected address, thread, or undefined)", v)
	}
	return false, nil
}

func parseArgs(cmd string, args []string) (string, driver.Options, error) {
	var target string
	var opts driver.Options

	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			if cmd != "run" {
				return "", opts, fmt.Errorf("\"--\" argument passthrough is only valid for \"run\"")
			}
			opts.Args = append([]string(nil), args[i+1:]...)
			break
		}
		if arg == "-h" || arg == "--help" {
			return "", opts, errShowHelp
		}
		if ok, err := parseBuildFlag(args, &i, &opts); ok {
			if cmd == "check" {
				return "", opts, fmt.Errorf("flag %q is not valid for %q", arg, cmd)
			}
			if err != nil {
				return "", opts, err
			}
			continue
		}
		if out, ok, err := flagValue(args, &i, "-o"); ok {
			if cmd != "build" {
				return "", opts, fmt.Errorf("flag \"-o\" is only valid for \"build\"")
			}
			if err == nil && out == "" {
				err = fmt.Errorf("-o requires a value")
			}
			if err != nil {
				return "", opts, err
			}
			opts.Output = out
			continue
		}
		if strings.HasPrefix(arg, "-") {
			return "", opts, fmt.Errorf("unknown flag %q", arg)
		}
		if target != "" {
			return "", opts, fmt.Errorf("unexpected extra argument %q", arg)
		}
		target = arg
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

	// A directory is a package, whose project is the directory it is in.
	var rootDir, entryPkg string
	if isDir {
		absDir, err := filepath.Abs(target)
		if err != nil {
			fmt.Fprintf(stderr, "error: %v\n", err)
			return 1
		}
		rootDir, entryPkg = filepath.Dir(absDir), filepath.Base(absDir)
	}

	code := 0
	switch {
	case cmd == "check" && isDir:
		err = driver.CheckProject(rootDir, entryPkg, opts)
	case cmd == "check":
		err = driver.CheckFile(target, opts)
	case cmd == "build" && isDir:
		_, err = driver.BuildProject(rootDir, entryPkg, opts)
	case cmd == "build":
		_, err = driver.BuildFile(target, opts)
	case isDir:
		return runDir(rootDir, entryPkg, opts, stderr)
	default:
		code, err = driver.RunFile(target, opts)
	}
	if err != nil {
		fmt.Fprintln(stderr, strings.TrimRight(err.Error(), "\n"))
		return 1
	}
	return code
}

func runDir(rootDir, entryPkg string, opts driver.Options, stderr io.Writer) int {
	tmpDir, err := os.MkdirTemp("", "aster-run-*")
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	defer os.RemoveAll(tmpDir)

	opts.Output = filepath.Join(tmpDir, "app")
	rep, err := driver.BuildProject(rootDir, entryPkg, opts)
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

func parseTestArgs(args []string) (string, driver.TestOptions, error) {
	var target string
	var topts driver.TestOptions
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "-h" || arg == "--help" {
			return "", topts, errShowHelp
		}
		if arg == "-v" || arg == "--verbose" {
			topts.Verbose = true
			continue
		}
		if ok, err := parseBuildFlag(args, &i, &topts.Build); err != nil {
			return "", topts, err
		} else if ok {
			continue
		}
		if filter, ok, err := flagValue(args, &i, "--filter"); err != nil {
			return "", topts, err
		} else if ok {
			topts.Filter = filter
			continue
		}
		if timeout, ok, err := flagValue(args, &i, "--timeout"); err != nil {
			return "", topts, err
		} else if ok {
			d, err := time.ParseDuration(timeout)
			if err != nil || d <= 0 {
				return "", topts, fmt.Errorf("invalid --timeout %q", timeout)
			}
			topts.Timeout = d
			continue
		}
		if strings.HasPrefix(arg, "-") {
			return "", topts, fmt.Errorf("unknown flag %q", arg)
		}
		if target != "" {
			return "", topts, fmt.Errorf("unexpected extra argument %q", arg)
		}
		target = arg
	}
	return target, topts, nil
}

func runTestCmd(args []string, stdout, stderr io.Writer) int {
	target, topts, err := parseTestArgs(args)
	if err == errShowHelp {
		usage(stdout)
		return 0
	}
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 2
	}
	topts.Stdout = stdout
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
