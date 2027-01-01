package main

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"aster-lang/internal/driver"
)

// beAster makes this test binary run as the aster command, so the tests below can install it without building
// aster.
const beAster = "ASTER_TEST_BE_ASTER"

func TestMain(m *testing.M) {
	if os.Getenv(beAster) == "1" || len(os.Args) > 1 && os.Args[1] == "trace" { // which a program that panics starts
		main()
	}
	os.Exit(m.Run())
}

// copyBinary copies this binary to path.
func copyBinary(t *testing.T, path string) {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	in, err := os.Open(self)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	out, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0755)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(out, in); err != nil {
		t.Fatal(err)
	}
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
}

// installedAster lays this binary out like an installed compiler, with a link to it in another folder, and returns the
// link's path.
func installedAster(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	version := filepath.Join(home, "versions", "v1")
	copyBinary(t, filepath.Join(version, "bin", "aster"))
	for _, dir := range []string{"std", "runtime", "templates"} {
		if err := os.CopyFS(filepath.Join(version, dir), os.DirFS(filepath.Join("..", "..", dir))); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(home, "bin", "aster")
	if err := os.Mkdir(filepath.Dir(link), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../versions/v1/bin/aster", link); err != nil {
		t.Fatal(err)
	}
	return link
}

// useRepositoryStd lets a test that runs aster's code itself, and not as another program, leave the repository.
func useRepositoryStd(t *testing.T) {
	t.Helper()
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("ASTER_HOME", root)
}

// asterCmd runs bin in dir with ASTER_HOME unset and cache as the cache.
func asterCmd(bin, dir, cache string, args ...string) *exec.Cmd {
	cmd := exec.Command(bin, args...)
	cmd.Dir = dir
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "ASTER_HOME=") && !strings.HasPrefix(kv, "ASTER_CACHE_DIR=") {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	cmd.Env = append(cmd.Env, beAster+"=1", "ASTER_CACHE_DIR="+cache)
	return cmd
}

func needCC(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath(driver.ResolveCC("").Compiler); err != nil {
		t.Skip("no C compiler")
	}
}

const vecProgram = `import "std/io"
import "std/time"
import "std/vec"

fn main() -> i32 {
    time.sleep(time.Duration.zero())
    var v = vec.Vec<i32>.new()
    for i in 0..5 { v.push(i * i) }
    var sum = 0
    for i in 0..v.len() { sum = sum + v[i] }
    io.println(sum)
    return 0
}
`

func writeFile(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0644); err != nil {
		t.Fatal(err)
	}
}

// An installed compiler, with ASTER_HOME unset and an empty cache, builds and runs a program that imports std.
func TestInstalledCompilerRunsStdProgram(t *testing.T) {
	needCC(t)
	bin := installedAster(t)
	// Brackets in the cache path are literal. std/time needs symbols from runtime/core.c.
	cache := filepath.Join(t.TempDir(), "cache[1]")
	work := t.TempDir()
	writeFile(t, filepath.Join(work, "main.aster"), vecProgram)

	out, err := asterCmd(bin, work, cache, "run", "main.aster").CombinedOutput()
	if err != nil || strings.TrimSpace(string(out)) != "30" {
		t.Fatalf("aster run: %v\n%s", err, out)
	}

	out, err = asterCmd(bin, work, cache, "env").Output()
	if err != nil {
		t.Fatalf("aster env: %v\n%s", err, out)
	}
	env := map[string]string{}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		name, value, ok := strings.Cut(line, "=")
		if !ok {
			t.Fatalf("aster env printed %q, which is not NAME=value", line)
		}
		env[name] = value
	}
	if env["ASTER_VERSION"] == "" || env["CC"] == "" {
		t.Errorf("aster env printed no version or C compiler:\n%s", out)
	}
	if env["ASTER_CACHE_DIR"] != cache {
		t.Errorf("ASTER_CACHE_DIR=%s, want %s", env["ASTER_CACHE_DIR"], cache)
	}
	version, err := filepath.EvalSymlinks(filepath.Join(filepath.Dir(bin), "..", "versions", "v1"))
	if err != nil {
		t.Fatal(err)
	}
	for name, dir := range map[string]string{"ASTER_STD": "std", "ASTER_RUNTIME": "runtime"} {
		if want := filepath.Join(version, dir); env[name] != want {
			t.Errorf("%s=%s, want %s", name, env[name], want)
		}
	}
}

// The binary without the files beside it says what is missing and what to do.
func TestBinaryWithoutItsFiles(t *testing.T) {
	bin, work := filepath.Join(t.TempDir(), "aster"), t.TempDir()
	copyBinary(t, bin)
	writeFile(t, filepath.Join(work, "main.aster"), vecProgram)
	for args, dir := range map[string]string{"check main.aster": "std", "run main.aster": "std", "init hello": "templates"} {
		out, err := asterCmd(bin, work, t.TempDir(), strings.Fields(args)...).CombinedOutput()
		if err == nil || !strings.Contains(string(out), "cannot find "+dir) || !strings.Contains(string(out), "ASTER_HOME") {
			t.Errorf("aster %s: %v\n%s", args, err, out)
		}
	}
	if _, err := os.Stat(filepath.Join(work, "hello")); err == nil {
		t.Error("aster init made a folder though it has no templates")
	}
}

// A program that panics starts the compiler that built it, to print a stack trace.
func TestStackTraceFromCommandLine(t *testing.T) {
	needCC(t)
	aster, dir, cache := installedAster(t), filepath.Join(t.TempDir(), "a directory"), t.TempDir()
	const src = `fn half(n: i32) -> i32 {
    if n % 2 != 0 { panic("odd") }
    return n / 2
}

fn quarter(n: i32) -> i32 {
    return half(half(n))
}
`
	writeFile(t, filepath.Join(dir, "code", "main.aster"), src+"\nfn main() {\n    let n = quarter(6)\n}\n")
	writeFile(t, filepath.Join(dir, "code", "main_test.aster"), src+"\n@test\nfn quarters() {\n    let n = quarter(6)\n}\n")
	for _, tt := range []struct{ args, want string }{
		{"run code/main.aster", `panic at main.aster:7: odd
  in main.aster:2
called from:
  main.aster:7   quarter
  main.aster:11  main
`},
		{"run --release code/main.aster", "panic at main.aster:7: odd\n  in main.aster:2\n"},
		{"test code/main_test.aster", `panic at main_test.aster:7: odd
  in main_test.aster:2
called from:
  main_test.aster:7   quarter
  main_test.aster:12  quarters
`},
	} {
		out, _ := asterCmd(aster, dir, cache, strings.Fields(tt.args)...).CombinedOutput()
		_, got, _ := strings.Cut(string(out), "panic at ")
		got = "panic at " + strings.ReplaceAll(got, "\n    ", "\n") // `aster test` indents what a test printed
		if !strings.HasPrefix(got, tt.want) || strings.Contains(got, "called from") != strings.Contains(tt.want, "called from") {
			t.Errorf("aster %s: got\n%swant\n%s", tt.args, out, tt.want)
		}
	}
}

// Several first runs at once, on one empty cache, all succeed.
func TestConcurrentFirstRuns(t *testing.T) {
	needCC(t)
	bin := installedAster(t)
	cache := t.TempDir()
	const n = 6
	outs := make([]string, n)
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := range n {
		work := t.TempDir()
		writeFile(t, filepath.Join(work, "main.aster"), vecProgram)
		cmd := asterCmd(bin, work, cache, "run", "main.aster")
		wg.Add(1)
		go func() {
			defer wg.Done()
			out, err := cmd.CombinedOutput()
			outs[i], errs[i] = string(out), err
		}()
	}
	wg.Wait()
	for i := range n {
		if errs[i] != nil || strings.TrimSpace(outs[i]) != "30" {
			t.Errorf("run %d: %v\n%s", i, errs[i], outs[i])
		}
	}
	entries, err := os.ReadDir(filepath.Join(cache, "toolchain"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		var names []string
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Errorf("want one copy of std and nothing else, found %v", names)
	}
}

// copyDir copies the folder src to dst.
func copyDir(t *testing.T, src, dst string) {
	t.Helper()
	err := filepath.Walk(src, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		writeFile(t, filepath.Join(dst, rel), string(data))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// Inside a checkout, its std/ is used, not the installed one, so an edit to it takes effect without rebuilding the
// compiler.
func TestCheckoutStdEditTakesEffect(t *testing.T) {
	needCC(t)
	bin := installedAster(t)
	cache := t.TempDir()
	checkout := t.TempDir()
	for _, dir := range []string{"std", "runtime"} {
		copyDir(t, filepath.Join("..", "..", dir), filepath.Join(checkout, dir))
	}
	app := filepath.Join(checkout, "app")
	writeFile(t, filepath.Join(app, "main.aster"), "import \"std/io\"\n\nfn main() -> i32 {\n    io.println(io.checkout_probe())\n    return 0\n}\n")

	for _, n := range []int{1, 2} {
		writeFile(t, filepath.Join(checkout, "std", "io", "probe.aster"), fmt.Sprintf("pub fn checkout_probe() -> i32 { return %d }\n", n))
		out, err := asterCmd(bin, app, cache, "run", "main.aster").CombinedOutput()
		if err != nil || strings.TrimSpace(string(out)) != fmt.Sprint(n) {
			t.Fatalf("with probe returning %d: %v\n%s", n, err, out)
		}
	}
	copies, err := filepath.Glob(filepath.Join(cache, "toolchain", "*"))
	if err != nil || len(copies) != 2 {
		t.Errorf("want a copy of each version of the checkout's std, got %v, %v", copies, err)
	}
	for _, dir := range copies {
		if _, err := os.Stat(filepath.Join(dir, "std", "io", "probe.aster")); err != nil {
			t.Errorf("the installed std was copied, though the checkout has one: %v", err)
		}
	}
}

// An unwritable cache and a missing C compiler each say what is wrong and what to do.
func TestInstalledCompilerErrors(t *testing.T) {
	bin := installedAster(t)
	work := t.TempDir()
	writeFile(t, filepath.Join(work, "main.aster"), vecProgram)

	run := func(t *testing.T, cache string, args ...string) string {
		t.Helper()
		out, err := asterCmd(bin, work, cache, args...).CombinedOutput()
		if err == nil {
			t.Fatalf("aster %s succeeded:\n%s", strings.Join(args, " "), out)
		}
		return string(out)
	}
	unwritable := func(t *testing.T, cache string) {
		t.Helper()
		for _, cmd := range []string{"run", "build"} {
			out := run(t, cache, cmd, "main.aster")
			if !strings.Contains(out, "the cache in "+cache) || !strings.Contains(out, "ASTER_CACHE_DIR") {
				t.Errorf("aster %s does not name the cache and ASTER_CACHE_DIR:\n%s", cmd, out)
			}
			if strings.Contains(out, "not found") {
				t.Errorf("aster %s reports a missing package:\n%s", cmd, out)
			}
		}
	}

	// Nobody can create a folder below a file, root included.
	t.Run("cache below a file", func(t *testing.T) {
		file := filepath.Join(t.TempDir(), "file")
		writeFile(t, file, "")
		unwritable(t, filepath.Join(file, "cache"))
	})
	t.Run("read-only cache", func(t *testing.T) {
		if runtime.GOOS == "windows" || os.Geteuid() == 0 {
			t.Skip("root, or Windows, can write to a read-only folder")
		}
		ro := t.TempDir()
		if err := os.Chmod(ro, 0555); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.Chmod(ro, 0755) })
		unwritable(t, ro)
	})
	t.Run("missing C compiler", func(t *testing.T) {
		install := "sudo apt install clang"
		if runtime.GOOS == "darwin" {
			install = "xcode-select --install"
		}
		out := run(t, t.TempDir(), "run", "--cc=aster-no-such-cc", "main.aster")
		for _, want := range []string{`"aster-no-such-cc" not found`, install, "--cc=", "$CC"} {
			if !strings.Contains(out, want) {
				t.Errorf("the error does not say %q:\n%s", want, out)
			}
		}
	})
}
