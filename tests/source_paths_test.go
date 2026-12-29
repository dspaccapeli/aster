package tests

import (
	"debug/dwarf"
	"debug/elf"
	"debug/macho"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"aster-lang/internal/driver"
	"aster-lang/internal/pkg"
)

// checkout copies std/ and runtime/ to a new directory, as a checkout of the compiler has them, and writes files there.
func checkout(t *testing.T, files map[string]string) string {
	t.Helper()
	root := writeProject(t, files)
	for _, dir := range []string{"std", "runtime"} {
		err := filepath.WalkDir(filepath.Join("..", dir), func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			writeFile(t, filepath.Join(root, strings.TrimPrefix(path, "../")), readFile(t, path))
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// fromCheckout builds app of project with the std and runtime of a checkout, or with those in the compiler if it is "".
func fromCheckout(t *testing.T, project, checkout string, opts driver.Options) *driver.BuildReport {
	t.Helper()
	if checkout != "" {
		opts.StdDir, opts.RuntimeDir = filepath.Join(checkout, "std"), filepath.Join(checkout, "runtime")
	}
	opts.Output = filepath.Join(project, "program")
	rep, err := driver.BuildProject(project, "app", opts)
	if err != nil {
		t.Fatal(err)
	}
	return rep
}

func wantUpToDate(t *testing.T, what string, rep *driver.BuildReport) {
	t.Helper()
	if len(rep.Recompiled) > 0 || rep.CJobs > 0 || rep.Linked {
		t.Errorf("%s: compiled %v in %d runs of the C compiler, linked: %v; want nothing to do", what, rep.Recompiled, rep.CJobs, rep.Linked)
	}
}

// lineOf returns the number of the first line of src that contains text.
func lineOf(t *testing.T, src, text string) int {
	t.Helper()
	before, _, ok := strings.Cut(src, text)
	if !ok {
		t.Fatalf("no line has %q", text)
	}
	return strings.Count(before, "\n") + 1
}

const (
	lockedAster = `extern "C" fn aster_acme_lib_fail()
extern "C" fn aster_acme_lib_alloc()
pub fn pick(i: usize) -> i32 {
    let first = 1
    return [first, 2, 3][i]
}
pub fn native() { unsafe { aster_acme_lib_fail() } }
pub fn alloc() { unsafe { aster_acme_lib_alloc() } }
`
	lockedC = `#include "runtime.h"
void aster_acme_lib_fail(void) {
    aster_panic("native", __FILE__, __LINE__);
}
static void* volatile kept;
void aster_acme_lib_alloc(void) { kept = aster_alloc(PTRDIFF_MAX); }
`
	// Its argument says where to panic.
	panicProgram = `import "@acme/lib"
import "std/core"
import "std/os"
import "std/vec"

fn main() -> i32 {
    let args = os.args()
    if args[1] == "std" {
        var v = vec.Vec<i32>.new()
        v.push(1)
        return v.remove(7)
    }
    if args[1] == "std C" {
        let b = core.Builder.with_capacity(18446744073709551614)
    }
    if args[1] == "runtime header" { lib.alloc() }
    if args[1] == "locked" { return lib.pick(args.len() + 5) }
    if args[1] == "locked C" { lib.native() }
    return 0
}
`
)

// panicProject writes a project with panicProgram, whose dependency @acme/lib it fetches into cache.
func panicProject(t *testing.T, cache string) string {
	t.Helper()
	tar := makeTarGz(t, "lib-1.0/", map[string]string{"lib.aster": lockedAster, "lib.c": lockedC})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write(tar) }))
	defer srv.Close()
	project := writeProject(t, map[string]string{
		"aster.pkg":      fmt.Sprintf("[allow]\n\"@acme/lib\" = [\"unsafe\"]\n[deps]\n\"@acme/lib\" = { url = \"%s/lib.tar.gz\" }\n", srv.URL),
		"app/main.aster": panicProgram,
	})
	if _, err := pkg.Fetch(project, cache); err != nil {
		t.Fatal(err)
	}
	return project
}

// Every checkout of the same std and runtime, and the copy in the compiler, give the same objects, in which shared code
// says where it is in the same words. They still do when the checkout that was compiled is gone.
func TestSharedCodeAcrossCheckouts(t *testing.T) {
	for _, release := range []bool{false, true} {
		t.Run(map[bool]string{false: "dev", true: "release"}[release], func(t *testing.T) {
			cache := t.TempDir()
			project := panicProject(t, cache)
			first, second := checkout(t, nil), checkout(t, nil)
			coreC := readFile(t, "../std/core/core.c")
			wantPanics := func(program string, coreLine int) {
				t.Helper()
				for arg, want := range map[string]string{
					"std": fmt.Sprintf("app/main.aster:%d: Vec.remove: index out of bounds\n  in std/vec/vec.aster:%d\n",
						lineOf(t, panicProgram, "v.remove(7)"), lineOf(t, readFile(t, "../std/vec/vec.aster"), `"Vec.remove: index`)),
					"std C":          fmt.Sprintf("std/core/core.c:%d: Builder is too large", coreLine),
					"runtime header": fmt.Sprintf("runtime/runtime.h:%d: out of memory", lineOf(t, readFile(t, "../runtime/runtime.h"), `"out of memory"`)),
					"locked":         "@acme/lib/lib.aster:5: index 7 out of bounds",
					"locked C":       "@acme/lib/lib.c:3: native",
				} {
					out, _ := exec.Command(program, arg).CombinedOutput()
					if !strings.HasPrefix(string(out), "panic at "+want) {
						t.Errorf("%s: got %q, want a panic at %q", arg, out, want)
					}
				}
			}
			coreLine := lineOf(t, coreC, `"Builder is too large"`)
			opts := driver.Options{GlobalCacheDir: cache, Release: release}

			rep := fromCheckout(t, project, first, opts)
			wantPanics(rep.OutputBin, coreLine)
			for _, dir := range []string{cache, project} {
				err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
					if err == nil && d.Type().IsRegular() && strings.Contains(readFile(t, path), first) {
						t.Errorf("%s names the checkout", path)
					}
					return err
				})
				if err != nil {
					t.Fatal(err)
				}
			}
			if err := os.RemoveAll(first); err != nil {
				t.Fatal(err)
			}
			wantUpToDate(t, "another checkout", fromCheckout(t, project, second, opts))

			// Without a checkout around it, the compiler unpacks its own copy.
			t.Run("standalone", func(t *testing.T) {
				t.Setenv("ASTER_HOME", "")
				t.Chdir(t.TempDir())
				wantUpToDate(t, "the compiler's own std", fromCheckout(t, project, "", opts))
			})
			if copies, _ := filepath.Glob(filepath.Join(cache, "toolchain", "*")); len(copies) != 1 {
				t.Errorf("want one copy of the one std and runtime, got %v", copies)
			}

			// A change is compiled, and moves what comes after it.
			writeFile(t, filepath.Join(second, "std", "core", "core.c"), "/* a new line */\n"+coreC)
			rep = fromCheckout(t, project, second, opts)
			if !slices.Equal(rep.Recompiled, []string{"std/core"}) || !rep.Linked {
				t.Errorf("after a change of std/core: compiled %v, linked: %v", rep.Recompiled, rep.Linked)
			}
			wantPanics(rep.OutputBin, coreLine+1)
		})
	}
}

// Debug information leads to files that hold what was compiled, though the checkout has changed since or is gone.
func TestDebugInfoLeadsToSources(t *testing.T) {
	t.Parallel()
	cache := t.TempDir()
	project := panicProject(t, cache)
	root := checkout(t, nil)
	rep := fromCheckout(t, project, root, driver.Options{GlobalCacheDir: cache})
	if err := os.RemoveAll(root); err != nil {
		t.Fatal(err)
	}
	files := debugFiles(t, rep.OutputBin)
	for name, want := range map[string]string{
		"std/vec/vec.aster":   readFile(t, "../std/vec/vec.aster"),
		"std/core/core.aster": readFile(t, "../std/core/core.aster"),
		"std/core/core.c":     readFile(t, "../std/core/core.c"),
		"runtime/runtime.h":   readFile(t, "../runtime/runtime.h"),
		"runtime/core.c":      readFile(t, "../runtime/core.c"),
		"/lib.aster":          lockedAster,
		"/lib.c":              lockedC,
		"app/main.aster":      panicProgram,
	} {
		found := false
		for _, file := range files {
			if strings.HasSuffix(file, name) {
				found = true
				if data, err := os.ReadFile(file); err != nil || string(data) != want {
					t.Errorf("%s is not the %s that was compiled: %v", file, name, err)
				}
			}
		}
		if !found {
			t.Errorf("no line belongs to %s, only to %v", name, files)
		}
	}
}

// debugFiles lists the paths of the source files that the lines of a program's code come from.
func debugFiles(t *testing.T, program string) []string {
	t.Helper()
	var info *dwarf.Data
	if runtime.GOOS == "darwin" {
		// The program only says which objects have its debug information.
		if out, err := exec.Command("dsymutil", program).CombinedOutput(); err != nil {
			t.Fatalf("dsymutil: %v\n%s", err, out)
		}
		f, err := macho.Open(filepath.Join(program+".dSYM", "Contents", "Resources", "DWARF", filepath.Base(program)))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if info, err = f.DWARF(); err != nil {
			t.Fatal(err)
		}
	} else {
		f, err := elf.Open(program)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if info, err = f.DWARF(); err != nil {
			t.Fatal(err)
		}
	}
	seen := map[string]bool{}
	for r := info.Reader(); ; r.SkipChildren() {
		unit, err := r.Next()
		if err != nil {
			t.Fatal(err)
		}
		if unit == nil {
			break
		}
		lines, err := info.LineReader(unit)
		if err != nil {
			t.Fatal(err)
		}
		if lines == nil {
			continue
		}
		dir, _ := unit.Val(dwarf.AttrCompDir).(string)
		var line dwarf.LineEntry
		for lines.Next(&line) == nil {
			if line.File == nil {
				continue
			}
			name := line.File.Name
			if !filepath.IsAbs(name) {
				name = filepath.Join(dir, name)
			}
			// debug/dwarf puts the directory of the compilation before some names that are absolute already.
			if rest := strings.TrimPrefix(name, dir); filepath.IsAbs(rest) {
				if _, err := os.Stat(rest); err == nil {
					name = rest
				}
			}
			seen[name] = true
		}
	}
	var files []string
	for file := range seen {
		files = append(files, file)
	}
	slices.Sort(files)
	return files
}

// What std's C code includes counts by its contents: the same header in another checkout changes nothing, and an edited
// one does, though it belongs to no package.
func TestSharedCHeaders(t *testing.T) {
	t.Parallel()
	probe := map[string]string{
		"std/probe/probe.aster": `extern "C" fn probe_tens() -> i32
extern "C" fn aster_probe_ones() -> i32
pub fn value() -> i32 { unsafe { return probe_tens() * 10 + aster_probe_ones() } }
`,
		"std/probe/probe.h":         "#include \"../probe_private/tens.h\"\nstatic inline int probe_tens(void) { return TENS; }\n",
		"std/probe/probe.c":         "#include \"runtime.h\"\n#include \"../probe_private/ones.h\"\nint32_t aster_probe_ones(void) { return ONES; }\n",
		"std/probe_private/tens.h":  "#define TENS 1\n",
		"std/probe_private/ones.h":  "#define ONES 2\n",
		"std/probe_private/other.h": "#define OTHER 1\n",
	}
	first, second := checkout(t, probe), checkout(t, probe)
	project := writeProject(t, map[string]string{
		"app/main.aster": "import \"std/io\"\nimport \"std/probe\"\nfn main() -> i32 { io.println(probe.value())\n return 0 }\n",
	})
	opts := driver.Options{GlobalCacheDir: t.TempDir()}
	wantOutput := func(rep *driver.BuildReport, want string) {
		t.Helper()
		if out, err := exec.Command(rep.OutputBin).CombinedOutput(); err != nil || string(out) != want+"\n" {
			t.Fatalf("got %q, %v, want %q", out, err, want)
		}
	}
	wantOutput(fromCheckout(t, project, first, opts), "12")
	if err := os.RemoveAll(first); err != nil {
		t.Fatal(err)
	}
	wantUpToDate(t, "another checkout", fromCheckout(t, project, second, opts))

	private := filepath.Join(second, "std", "probe_private")
	if err := os.Chtimes(filepath.Join(private, "ones.h"), time.Time{}, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(private, "other.h"), "#define OTHER 2\n")
	wantUpToDate(t, "a header with a new time, and a new header that nothing includes", fromCheckout(t, project, second, opts))

	for _, edit := range []struct{ file, text, want string }{
		{"ones.h", "#define ONES 3\n", "13"},
		{"tens.h", "#define TENS 4\n", "43"},
	} {
		writeFile(t, filepath.Join(private, edit.file), edit.text)
		rep := fromCheckout(t, project, second, opts)
		if !slices.Equal(rep.Recompiled, []string{"std/probe"}) {
			t.Errorf("after a change of %s: compiled %v, want std/probe", edit.file, rep.Recompiled)
		}
		wantOutput(rep, edit.want)
	}
}

// Whoever works on std in a checkout gets errors that lead there.
func TestErrorsInSharedSources(t *testing.T) {
	t.Parallel()
	project := writeProject(t, map[string]string{"app/main.aster": "import \"std/probe\"\nfn main() -> i32 { return probe.value() }\n"})
	for _, tc := range []struct{ file, text, want string }{
		{"std/probe/probe.aster", "pub fn value() -> i32 {\n    return \"text\"\n}\n", "/std/probe/probe.aster:2:"},
		{"std/probe/probe.aster", "extern \"C\" fn no_such_function()\npub fn value() -> i32 {\n    unsafe { no_such_function() }\n    return 0\n}\n", "/std/probe/probe.aster:1:"},
		{"std/probe/probe.c", "#include \"runtime.h\"\n#error stop\n", "/std/probe/probe.c:2:"},
		{"runtime/core.c", "#include \"runtime.h\"\n#error stop\n", "/runtime/core.c:2:"},
	} {
		root := checkout(t, map[string]string{"std/probe/probe.aster": "pub fn value() -> i32 { return 0 }\n"})
		writeFile(t, filepath.Join(root, filepath.FromSlash(tc.file)), tc.text)
		tc.want = root + tc.want
		_, err := driver.BuildProject(project, "app", driver.Options{
			StdDir: filepath.Join(root, "std"), RuntimeDir: filepath.Join(root, "runtime"),
			GlobalCacheDir: t.TempDir(), Output: filepath.Join(project, "program"),
		})
		if err == nil || !slices.ContainsFunc(strings.Split(err.Error(), "\n"), func(line string) bool { return strings.HasPrefix(line, tc.want) }) {
			t.Errorf("want an error at %s, got %v", tc.want, err)
		}
	}
}

// What a project's cache holds stays out of the objects that all projects share.
func TestSharedCodeIgnoresProjectHeaders(t *testing.T) {
	t.Parallel()
	project := writeProject(t, map[string]string{"app/main.aster": "fn main() -> i32 { return 0 }\n"})
	opts := packageOptions(t)
	opts.GlobalCacheDir, opts.Output = t.TempDir(), filepath.Join(project, "program")
	if _, err := driver.BuildProject(project, "app", opts); err != nil {
		t.Fatal(err)
	}
	dirs, err := filepath.Glob(filepath.Join(project, ".aster-cache", "*", "include"))
	if err != nil || len(dirs) != 1 {
		t.Fatalf("want one directory of headers, got %v, %v", dirs, err)
	}
	writeFile(t, filepath.Join(dirs[0], "std_score.h"), "#error left by an old build\n")

	opts.GlobalCacheDir = t.TempDir()
	writeFile(t, filepath.Join(project, "app/main.aster"), "fn main() -> i32 { return 1 }\n")
	if _, err := driver.BuildProject(project, "app", opts); err == nil {
		t.Fatal("the project's own package did not read the header, so this test shows nothing")
	}
	other := writeProject(t, map[string]string{"app/main.aster": "fn main() -> i32 { return 0 }\n"})
	opts.Output = filepath.Join(other, "program")
	rep, err := driver.BuildProject(other, "app", opts)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(rep.Cached, "std/core") {
		t.Errorf("std/core was not compiled by the first project: cached %v", rep.Cached)
	}
}

// Debug information leads to the project's own code, so that is compiled again in a new place, and only that.
func TestMovedProject(t *testing.T) {
	t.Parallel()
	parent, cache := t.TempDir(), t.TempDir()
	first, second := filepath.Join(parent, "first"), filepath.Join(parent, "second")
	calc := `pub fn add(a: i32, b: i32) -> i32 {
    return a + b
}
pub fn pick<T>(x: T, i: usize) -> i32 {
    let first = 1
    return [first, 2, 3][i]
}
`
	writeFile(t, filepath.Join(first, "calc", "calc.aster"), calc)
	writeFile(t, filepath.Join(first, "aster.pkg"), "")
	writeFile(t, filepath.Join(first, "vendor", "@acme", "lib", "lib.aster"), "pub fn negate(a: i32) -> i32 {\n    return -a\n}\n")
	writeFile(t, filepath.Join(first, "app", "main.aster"), `import "@acme/lib"
import "calc"
import "std/os"
fn main() -> i32 {
    let args = os.args()
    if args[1] == "vendored" { return lib.negate(-2147483647 - 1) }
    if args[1] == "generic" { return calc.pick(true, args.len() + 5) }
    return calc.add(2147483647, 1)
}
`)
	opts := packageOptions(t)
	opts.GlobalCacheDir = cache
	build := func(project string) *driver.BuildReport {
		t.Helper()
		rep := fromCheckout(t, project, "", opts)
		for arg, want := range map[string]string{
			"plain":    "calc/calc.aster:2: integer overflow",
			"generic":  "calc/calc.aster:6: index 7 out of bounds",
			"vendored": "@acme/lib/lib.aster:2: integer overflow",
		} {
			out, _ := exec.Command(rep.OutputBin, arg).CombinedOutput()
			if !strings.HasPrefix(string(out), "panic at "+want) {
				t.Errorf("%s: got %q, want a panic at %s", arg, out, want)
			}
		}
		if files := debugFiles(t, rep.OutputBin); !slices.Contains(files, filepath.Join(project, "calc", "calc.aster")) {
			t.Errorf("debug information does not lead to calc.aster in %s, only to %v", project, files)
		}
		return rep
	}
	build(first)
	if err := os.Rename(first, second); err != nil {
		t.Fatal(err)
	}
	rep := build(second)
	slices.Sort(rep.Recompiled)
	if want := []string{"@acme/lib", "app", "calc"}; !slices.Equal(rep.Recompiled, want) {
		t.Errorf("after the move: compiled %v, want %v", rep.Recompiled, want)
	}
	wantUpToDate(t, "a second build in the new place", build(second))
}

// A C compiler that cannot rename what __FILE__ says still builds everything. Only panics in C files have the path then.
func TestLockedCodeWithOldCCompiler(t *testing.T) {
	t.Parallel()
	cc := driver.ResolveCC("")
	family := "clang"
	if out, err := exec.Command(cc.Compiler, "--version").Output(); err != nil {
		t.Fatal(err)
	} else if !strings.Contains(string(out), "clang") {
		family = "gcc"
	}
	old := filepath.Join(t.TempDir(), family)
	command := "exec '" + cc.Compiler + "'"
	if cc.Sysroot != "" {
		command += " -isysroot '" + cc.Sysroot + "'"
	}
	script := "#!/bin/sh\ncase \"$*\" in *-fmacro-prefix-map*) echo 'unknown argument' >&2; exit 1;; esac\n" + command + " \"$@\"\n"
	if err := os.WriteFile(old, []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	cache := t.TempDir()
	opts := packageOptions(t)
	opts.GlobalCacheDir, opts.CC = cache, old
	rep := fromCheckout(t, panicProject(t, cache), "", opts)
	for arg, want := range map[string]string{
		"std":            fmt.Sprintf("app/main.aster:%d: Vec.remove: index out of bounds\n  in std/vec/vec.aster:", lineOf(t, panicProgram, "v.remove(7)")),
		"std C":          filepath.Join(cache, "toolchain") + "/",
		"runtime header": "runtime/runtime.h:",
		"locked":         "@acme/lib/lib.aster:5: index 7 out of bounds",
		"locked C":       filepath.Join(cache, "src") + "/",
	} {
		out, _ := exec.Command(rep.OutputBin, arg).CombinedOutput()
		if !strings.HasPrefix(string(out), "panic at "+want) {
			t.Errorf("%s: got %q, want a panic at %q", arg, out, want)
		}
	}
}

// Directories that the environment gives for C headers may be relative to where the user is.
func TestLockedCodeFindsHeadersFromWorkingDirectory(t *testing.T) {
	tar := makeTarGz(t, "lib-1.0/", map[string]string{
		"lib.aster": "extern \"C\" fn aster_acme_lib_value() -> i32\npub fn value() -> i32 { unsafe { return aster_acme_lib_value() } }\n",
		"lib.c":     "#include \"runtime.h\"\n#include <installed.h>\nint32_t aster_acme_lib_value(void) { return INSTALLED; }\n",
	})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write(tar) }))
	defer srv.Close()
	cache := t.TempDir()
	project := writeProject(t, map[string]string{
		"aster.pkg":                  fmt.Sprintf("[allow]\n\"@acme/lib\" = [\"unsafe\"]\n[deps]\n\"@acme/lib\" = { url = \"%s/lib.tar.gz\" }\n", srv.URL),
		"app/main.aster":             "import \"@acme/lib\"\nfn main() -> i32 { return lib.value() - 7 }\n",
		"native/include/installed.h": "#define INSTALLED 7\n",
	})
	if _, err := pkg.Fetch(project, cache); err != nil {
		t.Fatal(err)
	}
	opts := packageOptions(t)
	opts.GlobalCacheDir = cache
	t.Chdir(project)
	t.Setenv("CPATH", filepath.Join("native", "include"))
	rep := fromCheckout(t, project, "", opts)
	if out, err := exec.Command(rep.OutputBin).CombinedOutput(); err != nil {
		t.Errorf("%v\n%s", err, out)
	}
}

// With DebugStd, std is compiled where it is, and nothing is shared with other builds.
func TestDebugStd(t *testing.T) {
	t.Parallel()
	cache := t.TempDir()
	project := panicProject(t, cache)
	root := checkout(t, nil)
	fetched, _ := filepath.Glob(filepath.Join(cache, "*"))
	opts := driver.Options{GlobalCacheDir: cache, DebugStd: true}
	rep := fromCheckout(t, project, root, opts)
	files := debugFiles(t, rep.OutputBin)
	for _, name := range []string{"std/vec/vec.aster", "std/core/core.c", "runtime/runtime.h", "runtime/core.c"} {
		if !slices.Contains(files, filepath.Join(root, filepath.FromSlash(name))) {
			t.Errorf("no line belongs to the checkout's %s, only to %v", name, files)
		}
	}
	if out, _ := exec.Command(rep.OutputBin, "std C").CombinedOutput(); !strings.HasPrefix(string(out), "panic at std/core/core.c:") {
		t.Errorf("got %q, want a panic in std/core/core.c", out)
	}
	wantUpToDate(t, "a second build", fromCheckout(t, project, root, opts))
	if after, _ := filepath.Glob(filepath.Join(cache, "*")); !slices.Equal(after, fetched) {
		t.Errorf("the shared cache had %v, and now has %v", fetched, after)
	}

	// A change is compiled, and other builds do not see what this one left in the project's cache.
	writeFile(t, filepath.Join(root, "std", "vec", "vec.aster"), readFile(t, "../std/vec/vec.aster")+"\npub fn seven() -> i32 { return 7 }\n")
	rep = fromCheckout(t, project, root, opts)
	if !slices.Contains(rep.Recompiled, "std/vec") || slices.Contains(rep.Recompiled, "std/core") {
		t.Errorf("after a change of std/vec: compiled %v", rep.Recompiled)
	}
	opts.DebugStd = false
	files = debugFiles(t, fromCheckout(t, project, root, opts).OutputBin)
	if slices.Contains(files, filepath.Join(root, "std", "vec", "vec.aster")) {
		t.Error("a build without DebugStd leads to the checkout")
	}

	opts.DebugStd, opts.Release = true, true
	opts.StdDir, opts.RuntimeDir = filepath.Join(root, "std"), filepath.Join(root, "runtime")
	if _, err := driver.BuildProject(project, "app", opts); err == nil || !strings.Contains(err.Error(), "--debug-std") {
		t.Errorf("want an error for a release build, got %v", err)
	}
}

// A program that is given to others does not say where it was built.
func TestReleaseProgramNamesNoDirectories(t *testing.T) {
	t.Parallel()
	cache := t.TempDir()
	project := panicProject(t, cache)
	writeFile(t, filepath.Join(project, "app", "native.c"), "#include \"runtime.h\"\nvoid aster_app_fail(void) { aster_panic(\"native\", __FILE__, __LINE__); }\n")
	own := `    if args[1] == "own" { return args[args.len()].len() as i32 }
    if args[1] == "own C" { unsafe { aster_app_fail() } }
    return 0
`
	writeFile(t, filepath.Join(project, "app", "main.aster"),
		strings.Replace(panicProgram, "    return 0\n", own, 1)+"extern \"C\" fn aster_app_fail()\n")
	root := checkout(t, nil)
	rep := fromCheckout(t, project, root, driver.Options{GlobalCacheDir: cache, Release: true})
	program := readFile(t, rep.OutputBin)
	for what, dir := range map[string]string{"project": project, "cache": cache, "checkout": root} {
		if strings.Contains(program, dir) {
			t.Errorf("the program names the directory of the %s", what)
		}
	}
	for arg, want := range map[string]string{"own": "app/main.aster:", "own C": "app/native.c:2: native"} {
		out, _ := exec.Command(rep.OutputBin, arg).CombinedOutput()
		if !strings.HasPrefix(string(out), "panic at "+want) {
			t.Errorf("%s: got %q, want a panic at %q", arg, out, want)
		}
	}
}
