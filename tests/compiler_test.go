package tests

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

// These tests only know the compiler as a program, so they can test any implementation of it. ASTER_TEST_COMPILER names the
// one to test. Without it, they build cmd/aster once per run.

// repository is this checkout, whose std, runtime and templates the compiler uses unless options say otherwise.
var repository string

// compilerDir is where the compiler goes that the tests build.
var compilerDir string

func TestMain(m *testing.M) {
	os.Exit(runAllTests(m))
}

func runAllTests(m *testing.M) int {
	var err error
	if repository, err = filepath.Abs(".."); err == nil {
		compilerDir, err = os.MkdirTemp("", "aster-compiler-*")
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer os.RemoveAll(compilerDir)
	// Most tests compare all that a program prints, and only those of stack traces want one after a panic.
	os.Setenv("ASTER_TRACE", "0")
	return m.Run()
}

var findCompiler = sync.OnceValues(func() (string, error) {
	// `go test` does not know what other programs read. It has to run the tests again when one of these files changes, and
	// so has to see that they are looked at here.
	for _, dir := range []string{"cmd", "internal", "std", "runtime", "templates"} {
		err := filepath.WalkDir(filepath.Join(repository, dir), func(_ string, _ fs.DirEntry, err error) error { return err })
		if err != nil {
			return "", err
		}
	}
	if given := os.Getenv("ASTER_TEST_COMPILER"); given != "" {
		if !filepath.IsAbs(given) {
			given = filepath.Join(repository, given) // `go test` runs the tests in their own folder, wherever it was started
		}
		_, err := os.Stat(given)
		return given, err
	}
	bin := filepath.Join(compilerDir, "aster")
	// Without the state of the checkout in it, the compiler only differs, and with it what it has cached, if its code does.
	cmd := exec.Command("go", "build", "-buildvcs=false", "-o", bin, "./cmd/aster")
	cmd.Dir = repository
	if out, err := cmd.CombinedOutput(); err != nil {
		return "", fmt.Errorf("build the compiler: %w\n%s", err, out)
	}
	return bin, nil
})

// compiler returns the path of the compiler under test.
func compiler(t testing.TB) string {
	t.Helper()
	bin, err := findCompiler()
	if err != nil {
		t.Fatal(err)
	}
	return bin
}

// options say how the compiler is run. The zero value is a dev build with the std and runtime of this repository.
type options struct {
	Output    string // where the program goes, or "" for the compiler's default
	Release   bool
	LTO       bool
	DebugStd  bool
	CC        string
	Sanitizer string

	Home     string // has the std and runtime to use, if not this repository
	CacheDir string // the cache that projects share, if not the user's
	Compiler string // if not the one under test
	Dir      string // the working directory, if not that of the tests
	Trace    bool   // programs that `aster test` runs print a stack trace when they panic
}

// buildFlags returns the flags of the commands that compile.
func (o options) buildFlags() []string {
	var flags []string
	for _, f := range []struct {
		name string
		set  bool
	}{{"--release", o.Release}, {"--lto", o.LTO}, {"--debug-std", o.DebugStd}} {
		if f.set {
			flags = append(flags, f.name)
		}
	}
	if o.CC != "" {
		flags = append(flags, "--cc="+o.CC)
	}
	if o.Sanitizer != "" {
		flags = append(flags, "--sanitizer="+o.Sanitizer)
	}
	return flags
}

// command returns the command that runs the compiler with args.
func (o options) command(t testing.TB, args ...string) *exec.Cmd {
	t.Helper()
	bin, home := o.Compiler, o.Home
	if bin == "" {
		bin = compiler(t)
	}
	if home == "" {
		home = repository
	}
	cmd := exec.Command(bin, args...)
	cmd.Dir = o.Dir
	// Go's test cache tracks explicit environment reads, including when CGO is disabled.
	_ = os.Getenv("CC")
	cmd.Env = append(os.Environ(), "ASTER_HOME="+home)
	if o.CacheDir != "" {
		cmd.Env = append(cmd.Env, "ASTER_CACHE_DIR="+o.CacheDir)
	}
	if o.Trace {
		cmd.Env = append(cmd.Env, "ASTER_TRACE=1")
	}
	return cmd
}

// aster runs the compiler. An error has what it wrote to stderr as its text.
func aster(t testing.TB, opts options, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	cmd := opts.command(t, args...)
	var out, errs bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errs
	err = cmd.Run()
	var exit *exec.ExitError
	if err != nil && (!errors.As(err, &exit) || exit.ExitCode() != 1) { // it did not start, crashed, or does not know a flag
		t.Fatalf("aster %s: %v\n%s", strings.Join(args, " "), err, errs.String())
	}
	if err != nil {
		err = &compilerError{text: strings.TrimRight(errs.String(), "\n")}
	}
	return out.String(), errs.String(), err
}

// compilerError is what the compiler says is wrong, as text for people.
type compilerError struct{ text string }

func (e *compilerError) Error() string { return e.text }

func (o options) buildArgs(target string) []string {
	args := append([]string{"build", target}, o.buildFlags()...)
	if o.Output != "" {
		args = append(args, "-o", o.Output)
	}
	return args
}

// buildProject builds the package entry of the project in root.
func buildProject(t testing.TB, root, entry string, opts options) error {
	t.Helper()
	return buildFile(t, filepath.Join(root, entry), opts)
}

// buildFile builds a single file.
func buildFile(t testing.TB, path string, opts options) error {
	t.Helper()
	_, _, err := aster(t, opts, opts.buildArgs(path)...)
	return err
}

// buildReport is what a build did.
type buildReport struct {
	OutputBin  string
	Profile    string
	Recompiled []string
	Cached     []string
	RanCC      bool // whether it compiled any C
	Linked     bool
}

// buildWithReport builds the package app of a project, for tests of what is built again.
func buildWithReport(t testing.TB, root string, opts options) (*buildReport, error) {
	t.Helper()
	var res struct {
		OK          bool
		Diagnostics []message
		Output      string
		Profile     string
		Timings     struct {
			CCompileMS float64 `json:"c_compile_ms"`
			Recompiled []string
			Cached     []string
			Linked     bool
		}
	}
	asterJSON(t, opts, &res, append(opts.buildArgs(filepath.Join(root, "app")), "--timings")...)
	if !res.OK {
		return nil, messagesError(res.Diagnostics)
	}
	return &buildReport{
		OutputBin:  res.Output,
		Profile:    res.Profile,
		Recompiled: res.Timings.Recompiled,
		Cached:     res.Timings.Cached,
		RanCC:      res.Timings.CCompileMS > 0,
		Linked:     res.Timings.Linked,
	}, nil
}

// runFile runs a file with `aster run` and returns the exit status and what the program writes to stdout.
func runFile(t testing.TB, path string, opts options) (status int, stdout string) {
	t.Helper()
	cmd := opts.command(t, append([]string{"run", path}, opts.buildFlags()...)...)
	out, err := cmd.Output()
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		t.Fatal(err)
	}
	return cmd.ProcessState.ExitCode(), string(out)
}

// checkProject checks the package entry of the project in root.
func checkProject(t testing.TB, root, entry string, opts options) error {
	t.Helper()
	return checkFile(t, filepath.Join(root, entry), opts)
}

// checkFile checks a single file.
func checkFile(t testing.TB, path string, opts options) error {
	t.Helper()
	_, _, err := aster(t, opts, "check", path)
	return err
}

// checkSource checks a program of one file with this name. text is what is wrong, with the name of the file and no folder.
func checkSource(t testing.TB, name, src string) (text string, err error) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "main")
	writeFile(t, filepath.Join(dir, name), src)
	if err = checkFile(t, name, options{Dir: dir}); err != nil {
		text = err.Error()
	}
	return text, err
}

// generatedC returns the C that a dev build makes of a program of one file with this name. It leaves out the folder that the
// program is in, which differs each time.
func generatedC(t testing.TB, name, src string) string {
	t.Helper()
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "main", name), src)
	if err := buildProject(t, root, "main", options{Output: filepath.Join(root, "program")}); err != nil {
		t.Fatal(err)
	}
	return strings.ReplaceAll(cachedFile(t, root, "main.c"), root, "")
}

// cachedFile returns the contents of the file with this name that the one build of the project in root left in its cache.
func cachedFile(t testing.TB, root, name string) string {
	t.Helper()
	found, err := filepath.Glob(filepath.Join(root, ".aster-cache", "*", name))
	if err != nil || len(found) != 1 {
		t.Fatalf("%s in the cache: found %v (%v)", name, found, err)
	}
	data, err := os.ReadFile(found[0])
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// lineCol is a place in a file, counted from 1.
type lineCol struct{ Line, Column int }

// message is a diagnostic as docs/JSON.md describes it.
type message struct {
	Severity string
	Code     string
	Message  string
	File     string // or "" if it is not about a place in a source file
	Start    lineCol
	Labels   []struct {
		Message string
		File    string
		Start   lineCol
	}
	Notes []string
}

// asterJSON runs the compiler with --json and reads its result into res.
func asterJSON(t testing.TB, opts options, res any, args ...string) {
	t.Helper()
	out, stderr, runErr := aster(t, opts, append(args, "--json")...)
	var status struct{ OK *bool }
	if err := json.Unmarshal([]byte(out), &status); err != nil {
		t.Fatalf("aster %s --json: %v in %q", strings.Join(args, " "), err, out)
	}
	if status.OK == nil {
		t.Fatalf("aster %s --json: missing ok field in %q", strings.Join(args, " "), out)
	}
	exitCode := 0
	if runErr != nil {
		exitCode = 1
	}
	if *status.OK != (exitCode == 0) {
		t.Fatalf("aster %s --json: exit %d disagrees with ok=%t, stderr %q", strings.Join(args, " "), exitCode, *status.OK, stderr)
	}
	if err := json.Unmarshal([]byte(out), res); err != nil {
		t.Fatalf("aster %s --json: %v in %q", strings.Join(args, " "), err, out)
	}
}

// messagesError returns an error that has the errors among msgs, or nil if there are none.
func messagesError(msgs []message) error {
	var text strings.Builder
	for _, m := range msgs {
		if m.Severity != "error" {
			continue
		}
		if m.File != "" {
			fmt.Fprintf(&text, "%s:%d:%d: ", m.File, m.Start.Line, m.Start.Column)
		}
		fmt.Fprintf(&text, "error: %s\n", m.Message)
		for _, note := range m.Notes {
			fmt.Fprintf(&text, "note: %s\n", note)
		}
	}
	if text.Len() == 0 {
		return nil
	}
	return &compilerError{text: text.String()}
}

// checkMessages returns what checkProject finds.
func checkMessages(t testing.TB, root, entry string, opts options) []message {
	t.Helper()
	return messages(t, opts, "check", filepath.Join(root, entry))
}

// buildMessages returns what buildProject finds.
func buildMessages(t testing.TB, root, entry string, opts options) []message {
	t.Helper()
	return messages(t, opts, opts.buildArgs(filepath.Join(root, entry))...)
}

func messages(t testing.TB, opts options, args ...string) []message {
	t.Helper()
	var res struct{ Diagnostics []message }
	asterJSON(t, opts, &res, args...)
	return res.Diagnostics
}

// testOptions say how `aster test` is run.
type testOptions struct {
	Build   options
	Filter  string
	Verbose bool
	Timings bool
	Timeout time.Duration
	Shrink  time.Duration // how long to look for smaller values that make a test fail
}

func (o testOptions) args(target string) []string {
	args := append([]string{"test", target}, o.Build.buildFlags()...)
	if o.Filter != "" {
		args = append(args, "--filter="+o.Filter)
	}
	if o.Verbose {
		args = append(args, "-v")
	}
	if o.Timings {
		args = append(args, "--timings")
	}
	if o.Timeout != 0 {
		args = append(args, "--timeout="+o.Timeout.String())
	}
	if o.Shrink != 0 {
		args = append(args, "--shrink-time="+o.Shrink.String())
	}
	return args
}

// testSummary is what `aster test --json` prints.
type testSummary struct {
	OK          bool
	Passed      int
	Failed      int
	Diagnostics []message
	Tests       []testResult
}

type testResult struct {
	Package        string
	Name           string
	Status         string // "passed", "failed" or "timeout"
	Output         string
	Assertion      *assertion
	Counterexample *counterexample
	Panic          *testPanic
}

type assertion struct {
	Op              string
	Actual          string
	Expected        *string
	NotExpected     *string `json:"not_expected"`
	Differences     []difference
	MoreDifferences int `json:"more_differences"`
}

type difference struct {
	Path             string
	Actual, Expected *string
}

type counterexample struct {
	Run                      int
	Shrunk, Flaky, Truncated bool
	Values                   []generatedValue
}

type generatedValue struct{ Method, Value string }

type place struct {
	File string
	Line int
}

type testPanic struct {
	Message string
	place
	In *place
}

// runTests runs the tests of target. It fails if they cannot all run, and not if some of them fail.
func runTests(t testing.TB, target string, opts testOptions) testSummary {
	t.Helper()
	var sum testSummary
	asterJSON(t, opts.Build, &sum, opts.args(target)...)
	if err := messagesError(sum.Diagnostics); err != nil {
		t.Fatalf("aster test %s: %v", target, err)
	}
	return sum
}

// testOutput runs the tests of target and returns what people see. It fails if they cannot all run, as runTests does.
func testOutput(t testing.TB, target string, opts testOptions) string {
	t.Helper()
	out, errs, _ := aster(t, opts.Build, opts.args(target)...)
	if errs != "" {
		t.Fatalf("aster test %s: %s", target, errs)
	}
	return out
}

// lockedDep is what aster.lock says about a dependency.
type lockedDep struct{ Rev, SHA256 string }

// fetch fetches the dependencies of the project in root into a shared cache, and returns what its aster.lock says then.
func fetch(t testing.TB, root, cache string) (map[string]lockedDep, error) {
	t.Helper()
	if _, _, err := aster(t, options{CacheDir: cache}, "fetch", root); err != nil {
		return nil, err
	}
	data, err := os.ReadFile(filepath.Join(root, "aster.lock"))
	if err != nil {
		t.Fatal(err)
	}
	locked := make(map[string]lockedDep)
	name := ""
	for _, line := range regexp.MustCompile(`(?m)^\s*(?:\[pkg\."(.*)"\]|(\w+) = "(.*)")\s*$`).FindAllStringSubmatch(string(data), -1) {
		if line[1] != "" {
			name = line[1]
		}
		dep := locked[name]
		switch line[2] {
		case "rev":
			dep.Rev = line[3]
		case "sha256":
			dep.SHA256 = line[3]
		}
		locked[name] = dep
	}
	return locked, nil
}

// cCompiler returns the C compiler that the compiler uses, and the flags that it needs to find the system's headers.
func cCompiler(t testing.TB) (path string, flags []string) {
	t.Helper()
	out, _, err := aster(t, options{}, "env")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?m)^CC=(.*)$`).FindStringSubmatch(out)
	if m == nil {
		t.Fatalf("aster env does not name the C compiler:\n%s", out)
	}
	// On macOS, clang is in a folder of developer tools, and the headers are in the SDK there.
	for _, dir := range []struct{ clang, sdk string }{
		{"/Toolchains/XcodeDefault.xctoolchain/usr/bin/clang", "Platforms/MacOSX.platform/Developer/SDKs/MacOSX.sdk"},
		{"/usr/bin/clang", "SDKs/MacOSX.sdk"},
	} {
		if tools, ok := strings.CutSuffix(m[1], dir.clang); ok {
			if sdk := filepath.Join(tools, dir.sdk); isDir(sdk) {
				return m[1], []string{"-isysroot", sdk}
			}
		}
	}
	return m[1], nil
}

func isDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}
