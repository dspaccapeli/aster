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
	"aster-lang/internal/trace"
	"aster-lang/internal/version"
)

const cliVersion = "aster v" + version.Number

func usage(w io.Writer) {
	fmt.Fprintln(w, "Usage:")
	fmt.Fprintln(w, "  aster init   [name]")
	fmt.Fprintln(w, "  aster build  [file.aster|pkg-dir] [-o <output>] [--release [--lto] | --debug-std] [--timings] [--cc=clang|gcc] [--sanitizer=address|thread|undefined]")
	fmt.Fprintln(w, "  aster run    [file.aster|pkg-dir] [--release [--lto] | --debug-std] [--timings] [--cc=clang|gcc] [--sanitizer=address|thread|undefined] [-- args...]")
	fmt.Fprintln(w, "  aster check  [file.aster|pkg-dir]")
	fmt.Fprintln(w, "  aster test   [dir|file|./...] [--filter=<substr>] [-v] [--timeout=30s] [--release [--lto] | --debug-std] [--cc=clang|gcc] [--sanitizer=address|thread|undefined]")
	fmt.Fprintln(w, "  aster fmt    [file.aster|dir|./...] [--check] [--list] [--stdout]")
	fmt.Fprintln(w, "  aster clean  [project-dir] [--global]")
	fmt.Fprintln(w, "  aster fetch  [project-dir]")
	fmt.Fprintln(w, "  aster vendor [project-dir]")
	fmt.Fprintln(w, "  aster lsp")
	fmt.Fprintln(w, "  aster env")
	fmt.Fprintln(w, "  aster --help | --version")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "Build, run, check and test default to the current directory.")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "Build profiles (build, run and test):")
	fmt.Fprintln(w, "  dev (default)  fast to build. Your packages: -O0 -g. std and dependencies, built once per machine")
	fmt.Fprintln(w, "                 and cached: -O2. Only what changed is recompiled; an unchanged program is not relinked.")
	fmt.Fprintln(w, "  --release      fast to run. -O2 everywhere, with per-type generic specializations and small std/ helpers")
	fmt.Fprintln(w, "                 inlined in headers, without LTO so builds stay fast.")
	fmt.Fprintln(w, "  --lto          with --release: enable link-time optimization across packages (ThinLTO with a cache")
	fmt.Fprintln(w, "                 for clang+lld/Apple ld64, full LTO without lld, gcc's LTO with gcc).")
	fmt.Fprintln(w, "  --debug-std    dev, for work on std: compile std and dependencies like your packages, -O0 -g, from where their")
	fmt.Fprintln(w, "                 files are and into the project's own cache. Debuggers then lead to the std you edit.")
	fmt.Fprintln(w, "  --timings      print where the build's time went: Aster to C, C to objects, and linking.")
}

// reportBuild prints the line that says what a build made and how, and with timings where its time went.
func reportBuild(w io.Writer, rep *driver.BuildReport, timings bool) {
	ms := func(d time.Duration) string { return fmt.Sprintf("%7.1f ms", float64(d.Microseconds())/1000) }
	fmt.Fprintf(w, "built %s in %s (%s)\n", rep.OutputBin, strings.TrimSpace(ms(rep.Total)), rep.Profile)
	if !timings {
		return
	}
	n := len(rep.Recompiled) + len(rep.Cached)
	fmt.Fprintf(w, "  Aster -> C     %s   %d of %d packages checked and emitted as C, %d cached\n", ms(rep.FrontEnd), len(rep.Recompiled), n, len(rep.Cached))
	if rep.CJobs == 0 {
		fmt.Fprintf(w, "  C -> objects   %s   nothing to compile\n", ms(0))
	} else {
		runs := "1 compiler run"
		if rep.CJobs > 1 {
			runs = fmt.Sprintf("%d compiler runs in parallel, %s summed", rep.CJobs, strings.TrimSpace(ms(rep.CCompileSum)))
		}
		fmt.Fprintf(w, "  C -> objects   %s   %s\n", ms(rep.CCompile), runs)
	}
	switch {
	case !rep.Linked:
		fmt.Fprintf(w, "  link           %s   skipped: up to date\n", ms(rep.Link))
	case strings.Contains(rep.Profile, "LTO"):
		fmt.Fprintf(w, "  link           %s   includes link-time optimization and code generation\n", ms(rep.Link))
	default:
		fmt.Fprintf(w, "  link           %s\n", ms(rep.Link))
	}
	fmt.Fprintf(w, "  total          %s\n", ms(rep.Total))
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
	if args[*i] == "--lto" {
		opts.LTO = true
		return true, nil
	}
	if args[*i] == "--debug-std" {
		opts.DebugStd = true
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

func parseArgs(cmd string, args []string) (string, driver.Options, bool, error) {
	var target string
	var opts driver.Options
	var timings bool

	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			if cmd != "run" {
				return "", opts, false, fmt.Errorf("\"--\" argument passthrough is only valid for \"run\"")
			}
			opts.Args = append([]string(nil), args[i+1:]...)
			break
		}
		if arg == "-h" || arg == "--help" {
			return "", opts, false, errShowHelp
		}
		if arg == "--timings" {
			if cmd != "build" && cmd != "run" {
				return "", opts, false, fmt.Errorf("flag \"--timings\" is only valid for \"build\" and \"run\"")
			}
			timings = true
			continue
		}
		if ok, err := parseBuildFlag(args, &i, &opts); ok {
			if cmd == "check" {
				return "", opts, false, fmt.Errorf("flag %q is not valid for %q", arg, cmd)
			}
			if err != nil {
				return "", opts, false, err
			}
			continue
		}
		if out, ok, err := flagValue(args, &i, "-o"); ok {
			if cmd != "build" {
				return "", opts, false, fmt.Errorf("flag \"-o\" is only valid for \"build\"")
			}
			if err == nil && out == "" {
				err = fmt.Errorf("-o requires a value")
			}
			if err != nil {
				return "", opts, false, err
			}
			opts.Output = out
			continue
		}
		if strings.HasPrefix(arg, "-") {
			return "", opts, false, fmt.Errorf("unknown flag %q", arg)
		}
		if target != "" {
			return "", opts, false, fmt.Errorf("unexpected extra argument %q", arg)
		}
		target = arg
	}

	if target == "" {
		target = "."
	}
	return target, opts, timings, nil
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
		fmt.Fprintln(stdout, cliVersion)
		return 0
	case "check", "build", "run":
	case "init":
		return runInitCmd(args[1:], stdout, stderr)
	case "test":
		return runTestCmd(args[1:], stdout, stderr)
	case "fmt":
		return runFmtCmd(args[1:], os.Stdin, stdout, stderr)
	case "clean":
		return runCleanCmd(args[1:], stdout, stderr)
	case "fetch", "vendor":
		return runPkgCmd(cmd, args[1:], stdout, stderr)
	case "lsp":
		return runLSPCmd(args[1:], os.Stdin, stdout, stderr)
	case "env":
		return runEnvCmd(args[1:], stdout, stderr)
	case "trace": // not in the usage text: only programs that panic start it
		if err := trace.Print(stderr, args[1:]); err != nil {
			return 1 // the panic's message is what counts
		}
		return 0
	default:
		fmt.Fprintf(stderr, "error: unknown command %q\n", cmd)
		usage(stderr)
		return 2
	}

	target, opts, timings, err := parseArgs(cmd, args[1:])
	if err == errShowHelp {
		usage(stdout)
		return 0
	}
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 2
	}
	opts.Tracer = self
	opts.WarnWriter = stderr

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
	var rep *driver.BuildReport
	switch {
	case cmd == "check" && isDir:
		err = driver.CheckProject(rootDir, entryPkg, opts)
	case cmd == "check":
		err = driver.CheckFile(target, opts)
	case cmd == "build" && isDir:
		rep, err = driver.BuildProject(rootDir, entryPkg, opts)
	case cmd == "build":
		rep, err = driver.BuildFileReport(target, opts)
	case isDir:
		return runDir(rootDir, entryPkg, opts, timings, stderr)
	default:
		code, err = runFile(target, opts, timings, stderr)
	}
	if rep != nil {
		reportBuild(stderr, rep, timings)
	}
	if err != nil {
		fmt.Fprintln(stderr, strings.TrimRight(err.Error(), "\n"))
		return 1
	}
	return code
}

// runFile builds a file to the build cache and runs it, printing where the build's time went first if timings is set.
func runFile(target string, opts driver.Options, timings bool, stderr io.Writer) (int, error) {
	opts.CacheOutput = true
	rep, err := driver.BuildFileReport(target, opts)
	if err != nil {
		return 1, err
	}
	if timings {
		reportBuild(stderr, rep, true)
	}
	return runBinary(rep.OutputBin, opts.Args, stderr), nil
}

func runDir(rootDir, entryPkg string, opts driver.Options, timings bool, stderr io.Writer) int {
	// The program goes in the build cache, so running it again unchanged does not link it again.
	opts.CacheOutput = true
	rep, err := driver.BuildProject(rootDir, entryPkg, opts)
	if err != nil {
		fmt.Fprintf(stderr, "%v\n", err)
		return 1
	}
	if timings {
		reportBuild(stderr, rep, true)
	}
	return runBinary(rep.OutputBin, opts.Args, stderr)
}

func runBinary(bin string, args []string, stderr io.Writer) int {
	c := exec.Command(bin, args...)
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
	topts.Build.Tracer = self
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

func runCleanCmd(args []string, stdout, stderr io.Writer) int {
	var opts driver.CleanOptions
	for _, arg := range args {
		switch arg {
		case "-h", "--help":
			usage(stdout)
			return 0
		case "--global":
			opts.Global = true
		default:
			if strings.HasPrefix(arg, "-") {
				fmt.Fprintf(stderr, "error: unknown flag %q for \"clean\"\n", arg)
				return 2
			}
			if opts.Dir != "" {
				fmt.Fprintf(stderr, "error: unexpected extra argument %q\n", arg)
				return 2
			}
			opts.Dir = arg
		}
	}
	res, err := driver.Clean(opts)
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	if res.LocalRemoved {
		fmt.Fprintf(stdout, "removed %s\n", res.LocalDir)
	}
	if res.GlobalRemoved {
		fmt.Fprintf(stdout, "removed %s\n", res.GlobalDir)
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
	if len(args) > 0 {
		if args[0] == "-h" || args[0] == "--help" {
			usage(stdout)
			return 0
		}
		fmt.Fprintf(stderr, "error: unexpected argument %q for \"lsp\"\n", args[0])
		return 2
	}
	srv := lsp.NewServer(stdin, stdout, driver.Options{})
	if err := srv.Serve(); err != nil {
		fmt.Fprintf(stderr, "error: lsp: %v\n", err)
		return 1
	}
	return srv.ExitCode()
}

// runEnvCmd prints the version and the toolchain's paths, one NAME=value per line. Finding std may unpack the copy
// embedded in the binary.
func runEnvCmd(args []string, stdout, stderr io.Writer) int {
	if len(args) > 0 {
		if args[0] == "-h" || args[0] == "--help" {
			usage(stdout)
			return 0
		}
		fmt.Fprintf(stderr, "error: unexpected argument %q for \"env\"\n", args[0])
		return 2
	}
	env, err := driver.Env(driver.Options{})
	fmt.Fprintf(stdout, "ASTER_VERSION=v%s\n", version.Number)
	fmt.Fprintf(stdout, "ASTER_STD=%s\n", env.StdDir)
	fmt.Fprintf(stdout, "ASTER_RUNTIME=%s\n", env.RuntimeDir)
	fmt.Fprintf(stdout, "ASTER_CACHE_DIR=%s\n", env.CacheDir)
	fmt.Fprintf(stdout, "CC=%s\n", env.CC)
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	return 0
}

// self is this program, which the programs it builds start to print a stack trace. Only main sets it: in a test of this
// package, the program is the test.
var self string

func main() {
	self, _ = os.Executable()
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}
