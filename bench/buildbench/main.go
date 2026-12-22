// Command buildbench compares dev and release builds of one code base, and shows where each build's time goes:
// turning Aster into C, compiling C into objects, and linking (which, in release builds, is also where link-time
// optimization runs).
//
// Usage (from the repository root):
//
//	go run ./bench/buildbench                          # a synthetic project, 10 packages of 100 functions
//	go run ./bench/buildbench -pkgs 20 -fns 150         # a bigger one (about 57k lines)
//	go run ./bench/buildbench -closures                 # functions that use every kind of callable
//	go run ./bench/buildbench -project examples/parallel_workers -entry app
//
// For each profile it times these builds, each the median of -reps:
//
//	cold         nothing cached: std, dependencies and the project are all compiled
//	cold-std     std and dependencies compiled and cached (as after the first build on a machine), the project not
//	no-op        nothing changed
//	edit-entry   a comment added to the entry package: that package is compiled again
//	edit-leaf    a function body changed in the package everything depends on (synthetic project only): only that
//	             package is compiled again, since its interface does not change
//	edit-iface   a function added to that package's interface: what imports it is compiled again too
//
// After them come the time to only check the program, and the size of the C and objects made from the project's packages.
//
// The caches are private temporary directories; the machine-wide cache is not touched. Files the benchmark edits are
// put back when it ends, also when it fails or is interrupted.
package main

import (
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"aster-lang/internal/driver"
	"aster-lang/internal/pkg"
)

func main() {
	nPkgs := flag.Int("pkgs", 10, "synthetic project: library packages, each depending on the previous one")
	nFns := flag.Int("fns", 100, "synthetic project: functions per package")
	closures := flag.Bool("closures", false, "synthetic project: use functions that take, make and call closures")
	project := flag.String("project", "", "benchmark this project directory instead of a synthetic one")
	entry := flag.String("entry", "app", "with -project: the entry package (a directory of the project)")
	reps := flag.Int("reps", 3, "times each build is repeated; the median is reported")
	profiles := flag.String("profiles", "dev,release", "profiles to compare")
	flag.Parse()

	repo, err := os.Getwd()
	check(err)
	if _, err := os.Stat(filepath.Join(repo, "runtime", "runtime.h")); err != nil {
		fatal("run from the repository root")
	}
	defer runCleanups()
	interrupted := make(chan os.Signal, 1)
	signal.Notify(interrupted, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-interrupted
		runCleanups()
		os.Exit(130)
	}()
	tmp, err := os.MkdirTemp("", "aster-buildbench-*")
	check(err)
	atCleanup(func() { _ = os.RemoveAll(tmp) })

	root, leaf := *project, ""
	if root == "" {
		root = filepath.Join(tmp, "project")
		writeProject := writeSynthetic
		if *closures {
			writeProject = writeClosures
		}
		lines := writeProject(root, *nPkgs, *nFns)
		leaf = filepath.Join(root, "lib0", "lib0.aster")
		fmt.Printf("synthetic project: %d packages, %d lines of Aster\n", *nPkgs+1, lines)
	} else {
		root, err = filepath.Abs(root)
		check(err)
		fmt.Printf("project %s, entry package %s\n", root, *entry)
	}
	entryFile := firstAsterFile(filepath.Join(root, *entry))

	cfg := driver.ResolveCC("")
	fmt.Printf("C compiler: %s\n\n", cfg.Compiler)
	fmt.Printf("%-8s %-11s %10s %10s %10s %11s %10s   %s\n", "profile", "build", "total", "Aster->C", "C->obj", "(summed)", "link", "compiled")

	for _, profile := range strings.Split(*profiles, ",") {
		release := profile == "release"
		if !release && profile != "dev" {
			fatal("unknown profile %q", profile)
		}
		opts := driver.Options{
			RuntimeDir: filepath.Join(repo, "runtime"),
			StdDir:     filepath.Join(repo, "std"),
			Release:    release,
			Output:     filepath.Join(tmp, "bin-"+profile),
		}
		local := filepath.Join(tmp, "cache-"+profile)
		global := filepath.Join(tmp, "global-"+profile)
		opts.CacheDir, opts.GlobalCacheDir = local, global
		reset := func(all bool) {
			check(os.RemoveAll(local))
			// ThinLTO's cache holds code generated for this very program, which a project new to the machine would
			// not find.
			ltoCaches, _ := filepath.Glob(filepath.Join(global, "build", "*", "lto"))
			for _, dir := range ltoCaches {
				check(os.RemoveAll(dir))
			}
			if all {
				check(os.RemoveAll(global))
				check(os.MkdirAll(global, 0755))
				// Fetched dependencies keep coming from the machine-wide cache.
				if g, err := pkg.GlobalCacheDir(); err == nil {
					if _, err := os.Stat(filepath.Join(g, "src")); err == nil {
						check(os.Symlink(filepath.Join(g, "src"), filepath.Join(global, "src")))
					}
				}
			}
		}
		build := func() *driver.BuildReport {
			rep, err := driver.BuildProject(root, *entry, opts)
			if err != nil {
				fatal("%s build: %v", profile, err)
			}
			return rep
		}
		type scenario struct {
			name string
			prep func(i int) // runs before each timed build
			undo func()
		}
		var restore []func()
		edit := func(path string, change func(string, int) string) (func(int), func()) {
			orig, err := os.ReadFile(path)
			check(err)
			put := func() { _ = os.WriteFile(path, orig, 0644) }
			restore = append(restore, put)
			atCleanup(put)
			return func(i int) { check(os.WriteFile(path, []byte(change(string(orig), i)), 0644)) },
				func() { check(os.WriteFile(path, orig, 0644)) }
		}
		appendComment := func(s string, i int) string {
			return s + fmt.Sprintf("\n// buildbench edit %d %d\n", i, time.Now().UnixNano())
		}
		entryEdit, entryUndo := edit(entryFile, appendComment)
		scenarios := []scenario{
			{"cold", func(int) { reset(true) }, nil},
			{"cold-std", func(int) { build(); reset(false) }, nil},
			{"no-op", func(int) { build() }, nil},
			{"edit-entry", func(i int) { build(); entryEdit(i) }, entryUndo},
		}
		if leaf != "" {
			leafEdit, leafUndo := edit(leaf, func(s string, i int) string {
				return strings.Replace(s, "acc * 3 + jj", fmt.Sprintf("acc * 3 + jj + %d", i+1+int(time.Now().UnixNano()%1000)), 1)
			})
			ifaceEdit, ifaceUndo := edit(leaf, func(s string, i int) string {
				return s + fmt.Sprintf("\npub fn added_%d_%d() {}\n", i, time.Now().UnixNano())
			})
			scenarios = append(scenarios,
				scenario{"edit-leaf", func(i int) { build(); leafEdit(i) }, leafUndo},
				scenario{"edit-iface", func(i int) { build(); ifaceEdit(i) }, ifaceUndo})
		}
		reset(true)
		for _, sc := range scenarios {
			var reports []*driver.BuildReport
			for i := 0; i < *reps; i++ {
				sc.prep(i)
				reports = append(reports, build())
				if sc.undo != nil {
					sc.undo()
				}
			}
			sort.Slice(reports, func(a, b int) bool { return reports[a].Total < reports[b].Total })
			r := reports[len(reports)/2]
			fmt.Printf("%-8s %-11s %10s %10s %10s %11s %10s   %d of %d packages\n", profile, sc.name, ms(r.Total), ms(r.FrontEnd),
				ms(r.CCompile), "("+ms(r.CCompileSum)+")", linkCell(r), len(r.Recompiled), len(r.Recompiled)+len(r.Cached))
		}
		for _, f := range restore {
			f()
		}
		reset(false)
		rep := build()
		var checks []time.Duration
		for i := 0; i < *reps; i++ {
			start := time.Now()
			check(driver.CheckProject(root, *entry, opts))
			checks = append(checks, time.Since(start))
		}
		sort.Slice(checks, func(a, b int) bool { return checks[a] < checks[b] })
		fmt.Printf("%-8s %-11s %10s\n", profile, "check", ms(checks[len(checks)/2]))
		fmt.Printf("%-8s generated C %d KB, objects %d KB; %s\n\n", "", sizeKB(local, ".c"), sizeKB(local, ".o"), rep.Profile)
	}
	fmt.Println("Aster->C: finding, checking and emitting packages as C. C->obj: wall time of the C compiler runs, which run in")
	fmt.Println("parallel (summed: their times added up). link: in release builds this includes link-time optimization.")
}

// sizeKB adds up the files under dir that end in ext.
func sizeKB(dir, ext string) int64 {
	var total int64
	check(filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() && filepath.Ext(path) == ext {
			total += info.Size()
		}
		return err
	}))
	return total / 1024
}

func linkCell(r *driver.BuildReport) string {
	if !r.Linked {
		return "skipped"
	}
	return ms(r.Link)
}

func ms(d time.Duration) string { return fmt.Sprintf("%.0f ms", float64(d.Microseconds())/1000) }

// writeSynthetic writes a chain of library packages, lib0 <- lib1 <- ... <- app, whose functions loop, branch and
// use Vec, and returns its number of lines.
func writeSynthetic(root string, nPkgs, nFns int) int {
	lines := 0
	write := func(path, text string) {
		writeSource(path, text)
		lines += strings.Count(text, "\n")
	}
	write(filepath.Join(root, "aster.pkg"), "name = \"buildbench\"\n")
	for k := 0; k < nPkgs; k++ {
		var b strings.Builder
		if k > 0 {
			fmt.Fprintf(&b, "import \"lib%d\"\n", k-1)
		}
		b.WriteString("import \"std/vec\"\n")
		for i := 0; i < nFns; i++ {
			prev := "x"
			if i > 0 {
				prev = fmt.Sprintf("f%d(x)", i-1)
			}
			fmt.Fprintf(&b, `
pub fn f%d(x: i64) -> i64 {
    var acc: i64 = %s
    var v = vec.Vec<i64>.with_capacity(8)
    for j in 0..%d {
        let jj: i64 = j as i64
        v.push(acc * %d + jj)
        if acc %% 3 == 0 {
            acc = acc / 2 + %d
        } else {
            acc = acc * 3 + 1
        }
    }
    var s: i64 = 0
    for j in 0..v.len() {
        s = s + v[j]
    }
    return acc + s %% 1000
}
`, i, prev, 4+i%7, i+3, k)
		}
		b.WriteString(topFn(k, nFns))
		write(filepath.Join(root, fmt.Sprintf("lib%d", k), fmt.Sprintf("lib%d.aster", k)), b.String())
	}
	write(filepath.Join(root, "app", "main.aster"), appMain(nPkgs))
	return lines
}

// topFn is the function of lib<k> that the next package calls.
func topFn(k, nFns int) string {
	top := fmt.Sprintf("f%d(x)", nFns-1)
	if k > 0 {
		top = fmt.Sprintf("lib%d.top(f%d(x))", k-1, nFns-1)
	}
	return fmt.Sprintf("\npub fn top(x: i64) -> i64 {\n    return %s\n}\n", top)
}

func appMain(nPkgs int) string {
	return fmt.Sprintf(
		"import \"lib%d\"\nimport \"std/io\"\n\nfn main() -> i32 {\n    io.println(lib%d.top(1))\n    return 0\n}\n", nPkgs-1, nPkgs-1)
}

func writeSource(path, text string) {
	check(os.MkdirAll(filepath.Dir(path), 0755))
	check(os.WriteFile(path, []byte(text), 0644))
}

func firstAsterFile(dir string) string {
	matches, _ := filepath.Glob(filepath.Join(dir, "*.aster"))
	for _, m := range matches {
		if !strings.HasSuffix(m, "_test.aster") {
			return m
		}
	}
	fatal("no .aster file in %s", dir)
	return ""
}

var (
	cleanupMu sync.Mutex
	cleanups  []func()
)

// atCleanup registers f to run when the benchmark ends, however it ends.
func atCleanup(f func()) {
	cleanupMu.Lock()
	defer cleanupMu.Unlock()
	cleanups = append(cleanups, f)
}

// runCleanups runs the registered cleanups, newest first, once.
func runCleanups() {
	cleanupMu.Lock()
	fs := cleanups
	cleanups = nil
	cleanupMu.Unlock()
	for i := len(fs) - 1; i >= 0; i-- {
		fs[i]()
	}
}

func check(err error) {
	if err != nil {
		fatal("%v", err)
	}
}

func fatal(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "error: "+format+"\n", args...)
	runCleanups()
	os.Exit(1)
}
