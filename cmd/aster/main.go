package main

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"aster-lang/internal/diag"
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
	fmt.Fprintln(w, "  aster build  [file.aster|pkg-dir] [-o <output>] [--release [--lto] | --debug-std] [--timings] [--cc=clang|gcc] [--sanitizer=address|thread|undefined] [--json]")
	fmt.Fprintln(w, "  aster run    [file.aster|pkg-dir] [--release [--lto] | --debug-std] [--timings] [--cc=clang|gcc] [--sanitizer=address|thread|undefined] [-- args...]")
	fmt.Fprintln(w, "  aster check  [file.aster|pkg-dir|./...] [--tests] [--json]")
	fmt.Fprintln(w, "  aster test   [dir|file|./...] [--filter=<substr>] [-v] [--timings] [--timeout=30s] [--shrink-time=5s] [--release [--lto] | --debug-std] [--cc=clang|gcc] [--sanitizer=address|thread|undefined] [--json]")
	fmt.Fprintln(w, "  aster list   [file.aster|pkg-dir|./...] [--json]")
	fmt.Fprintln(w, "  aster query  symbol|references|exports|capabilities <name> [file.aster|pkg-dir|./...] [--json]")
	fmt.Fprintln(w, "  aster doc    <pkg|pkg.Symbol>")
	fmt.Fprintln(w, "  aster fmt    [file.aster|dir|./...] [--check] [--list] [--stdout]")
	fmt.Fprintln(w, "  aster clean  [project-dir] [--global]")
	fmt.Fprintln(w, "  aster fetch  [project-dir]")
	fmt.Fprintln(w, "  aster vendor [project-dir]")
	fmt.Fprintln(w, "  aster lsp")
	fmt.Fprintln(w, "  aster env")
	fmt.Fprintln(w, "  aster --help | --version")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "Build, run, check and test default to the current directory. For check and test, ./... is every package in it and below.")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "List, by default for ./..., shows the packages, which of them are programs or have tests, and what they import.")
	fmt.Fprintln(w, "For each dependency it shows what it uses of what [allow] restricts, and what [allow] lists without need.")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "Query, by default in ./..., with a name such as push, Vec.push or std/vec.Vec.push:")
	fmt.Fprintln(w, "  symbol         where declarations are that have the name, and how they read.")
	fmt.Fprintln(w, "  references     where one is used.")
	fmt.Fprintln(w, "  exports        what other packages can use of a package, such as std/vec.")
	fmt.Fprintln(w, "  capabilities   which of what [allow] restricts a function may use, also through others: unsafe, std/fs, ...")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "Doc prints the public API of a package, such as std/vec, @org/pkg, one of the project or ./dir, or of one name in it,")
	fmt.Fprintln(w, "such as std/vec.Vec or std/vec.Vec.push.")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "  --json         print the result on stdout as one JSON object: diagnostics with files, lines and columns,")
	fmt.Fprintln(w, "                 for test what happened in each test, and for list and query the answer.")
	fmt.Fprintln(w, "  --shrink-time  with test: how long to look for smaller values that make a test.check fail, by default 5s, or 30s")
	fmt.Fprintln(w, "                 with a sanitizer.")
	fmt.Fprintln(w, "  --tests        with check: check the *_test.aster files of the packages too.")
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
	fmt.Fprintln(w, "  --timings      print build phase times for build/run, or per-test and total times for text test output.")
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

// outputFlags are the flags of build, run and check that do not change how a program is compiled.
type outputFlags struct {
	timings bool
	json    bool
	tests   bool // check the *_test.aster files too
}

func parseArgs(cmd string, args []string) (string, driver.Options, outputFlags, error) {
	var target string
	var opts driver.Options
	var flags outputFlags

	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			if cmd != "run" {
				return "", opts, flags, fmt.Errorf("\"--\" argument passthrough is only valid for \"run\"")
			}
			opts.Args = append([]string(nil), args[i+1:]...)
			break
		}
		if arg == "-h" || arg == "--help" {
			return "", opts, flags, errShowHelp
		}
		if arg == "--timings" {
			if cmd != "build" && cmd != "run" {
				return "", opts, flags, fmt.Errorf("flag \"--timings\" is only valid for \"build\" and \"run\"")
			}
			flags.timings = true
			continue
		}
		if arg == "--json" {
			if cmd == "run" {
				return "", opts, flags, fmt.Errorf("flag \"--json\" is only valid for \"build\", \"check\" and \"test\"")
			}
			flags.json = true
			continue
		}
		if arg == "--tests" {
			if cmd != "check" {
				return "", opts, flags, fmt.Errorf("flag \"--tests\" is only valid for \"check\"")
			}
			flags.tests = true
			continue
		}
		if ok, err := parseBuildFlag(args, &i, &opts); ok {
			if cmd == "check" {
				return "", opts, flags, fmt.Errorf("flag %q is not valid for %q", arg, cmd)
			}
			if err != nil {
				return "", opts, flags, err
			}
			continue
		}
		if out, ok, err := flagValue(args, &i, "-o"); ok {
			if cmd != "build" {
				return "", opts, flags, fmt.Errorf("flag \"-o\" is only valid for \"build\"")
			}
			if err == nil && out == "" {
				err = fmt.Errorf("-o requires a value")
			}
			if err != nil {
				return "", opts, flags, err
			}
			opts.Output = out
			continue
		}
		if strings.HasPrefix(arg, "-") {
			return "", opts, flags, fmt.Errorf("unknown flag %q", arg)
		}
		if target != "" {
			return "", opts, flags, fmt.Errorf("unexpected extra argument %q", arg)
		}
		target = arg
	}

	if target == "" {
		target = "."
	}
	return target, opts, flags, nil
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
	case "list":
		return runListCmd(args[1:], stdout, stderr)
	case "query":
		return runQueryCmd(args[1:], stdout, stderr)
	case "doc":
		return runDocCmd(args[1:], stdout, stderr)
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

	target, opts, flags, err := parseArgs(cmd, args[1:])
	if err == errShowHelp {
		usage(stdout)
		return 0
	}
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 2
	}
	opts.Tracer = self
	if cmd == "check" {
		return runCheckCmd(target, opts, flags, stdout, stderr)
	}
	var msgs []diag.Message
	opts.Warn = func(m diag.Message) { msgs = append(msgs, m) }
	opts.CacheOutput = cmd == "run"

	info, statErr := os.Stat(target)
	isDir := statErr == nil && info.IsDir()

	var rootDir, entryPkg string
	if isDir {
		if rootDir, entryPkg, err = packageAt(target); err != nil {
			fmt.Fprintf(stderr, "error: %v\n", err)
			return 1
		}
	}

	var rep *driver.BuildReport
	if isDir {
		rep, err = driver.BuildProject(rootDir, entryPkg, opts)
	} else {
		rep, err = driver.BuildFileReport(target, opts)
	}
	msgs = append(msgs, diag.ErrorMessages(err)...)
	diag.SortMessages(msgs)
	if flags.json {
		writeJSON(stdout, buildResult(rep, msgs, flags.timings))
	} else {
		for _, m := range msgs {
			fmt.Fprint(stderr, m.Rendered)
		}
		if rep != nil && (cmd == "build" || flags.timings) {
			reportBuild(stderr, rep, flags.timings)
		}
	}
	if err != nil {
		return 1
	}
	if cmd == "run" {
		return runBinary(rep.OutputBin, opts.Args, stderr)
	}
	return 0
}

// packageAt returns the project and the name of the package in dir. Its project is the directory it is in.
func packageAt(dir string) (rootDir, entryPkg string, err error) {
	abs, err := filepath.Abs(dir)
	return filepath.Dir(abs), filepath.Base(abs), err
}

// runCheckCmd checks a file, a package, or all packages below a directory.
func runCheckCmd(target string, opts driver.Options, flags outputFlags, stdout, stderr io.Writer) int {
	sum := &driver.CheckSummary{}
	info, err := os.Stat(target)
	isDir := err == nil && info.IsDir()
	switch {
	case driver.IsRecursive(target) || isDir && flags.tests:
		var all *driver.CheckSummary
		if all, err = driver.CheckPackages(target, driver.CheckOptions{Build: opts, Tests: flags.tests}); all != nil {
			sum = all
		}
	case isDir:
		opts.Warn = func(m diag.Message) { sum.Diagnostics = append(sum.Diagnostics, m) }
		var rootDir, entryPkg string
		if rootDir, entryPkg, err = packageAt(target); err == nil {
			err = driver.CheckProject(rootDir, entryPkg, opts)
		}
	default:
		opts.Warn = func(m diag.Message) { sum.Diagnostics = append(sum.Diagnostics, m) }
		err = driver.CheckFile(target, opts)
	}
	sum.Diagnostics = append(sum.Diagnostics, diag.ErrorMessages(err)...)
	diag.SortMessages(sum.Diagnostics)

	if flags.json {
		writeJSON(stdout, checkJSON{OK: sum.OK(), Diagnostics: diagnosticsJSON(sum.Diagnostics), NotChecked: sum.NotChecked})
	} else {
		for _, m := range sum.Diagnostics {
			fmt.Fprint(stderr, m.Rendered)
		}
		for _, dir := range sum.NotChecked {
			fmt.Fprintf(stderr, "note: %s was not checked, since a package that it imports has errors\n", dir)
		}
	}
	if !sum.OK() {
		return 1
	}
	return 0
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

// durationFlag reads the flag `name` at args[*i] into d, if it is that one.
func durationFlag(args []string, i *int, name string, d *time.Duration) (ok bool, err error) {
	value, ok, err := flagValue(args, i, name)
	if !ok || err != nil {
		return ok, err
	}
	if *d, err = time.ParseDuration(value); err != nil || *d <= 0 {
		return true, fmt.Errorf("invalid %s %q", name, value)
	}
	return true, nil
}

func parseTestArgs(args []string) (target string, topts driver.TestOptions, asJSON bool, err error) {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "-h" || arg == "--help" {
			return "", topts, asJSON, errShowHelp
		}
		if arg == "-v" || arg == "--verbose" {
			topts.Verbose = true
			continue
		}
		if arg == "--timings" {
			topts.Timings = true
			continue
		}
		if arg == "--json" {
			asJSON = true
			continue
		}
		if ok, err := parseBuildFlag(args, &i, &topts.Build); err != nil {
			return "", topts, asJSON, err
		} else if ok {
			continue
		}
		if filter, ok, err := flagValue(args, &i, "--filter"); err != nil {
			return "", topts, asJSON, err
		} else if ok {
			topts.Filter = filter
			continue
		}
		if ok, err := durationFlag(args, &i, "--timeout", &topts.Timeout); err != nil {
			return "", topts, asJSON, err
		} else if ok {
			continue
		}
		if ok, err := durationFlag(args, &i, "--shrink-time", &topts.Shrink); err != nil {
			return "", topts, asJSON, err
		} else if ok {
			continue
		}
		if strings.HasPrefix(arg, "-") {
			return "", topts, asJSON, fmt.Errorf("unknown flag %q", arg)
		}
		if target != "" {
			return "", topts, asJSON, fmt.Errorf("unexpected extra argument %q", arg)
		}
		target = arg
	}
	return target, topts, asJSON, nil
}

func runTestCmd(args []string, stdout, stderr io.Writer) int {
	target, topts, asJSON, err := parseTestArgs(args)
	if err == errShowHelp {
		usage(stdout)
		return 0
	}
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 2
	}
	topts.Stdout = stdout
	var msgs []diag.Message
	if asJSON {
		topts.Stdout = io.Discard
		seen := make(map[string]bool) // since a package is built again for each one with tests that imports it
		topts.Build.Warn = func(m diag.Message) {
			if !seen[m.Rendered] {
				seen[m.Rendered] = true
				msgs = append(msgs, m)
			}
		}
	}
	topts.Build.Tracer = self
	summary, err := driver.RunTests(target, topts)
	if asJSON {
		writeJSON(stdout, testsResult(summary, err, msgs, topts.Verbose))
	} else if err != nil {
		fmt.Fprintf(stderr, "%v\n", err)
	}
	if err != nil || summary.Failed > 0 {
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

// runEnvCmd prints the version and the toolchain's paths, one NAME=value per line.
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
