// Command buildbench compares dev and release builds of one code base, and shows where each build's time goes:
// turning Aster into C, compiling C into objects, and linking.
//
// Usage (from the repository root):
//
//	go run ./bench/buildbench                          # a synthetic project, 10 packages of 100 functions
//	go run ./bench/buildbench -pkgs 20 -fns 150         # a bigger one (about 57k lines)
//	go run ./bench/buildbench -chain                    # each function called once, by the next one: the worst case for LTO
//	go run ./bench/buildbench -closures                 # functions that use every kind of callable
//	go run ./bench/buildbench -types 60                 # packages of 60 structs and enums that only store data
//	go run ./bench/buildbench -types 60 -encode         # the same, each with an impl core.Encode for the compiler to write
//	go run ./bench/buildbench -types 60 -decode         # the same with core.Decode
//	go run ./bench/buildbench -types 60 -traits         # the same, each compared, hashed, cloned and printed
//	go run ./bench/buildbench -project examples/parallel_workers -entry app
//	go run ./bench/buildbench -pkgs 20 -fns 150 -against  # the same project in Go and Rust too, with their own build commands
//
// For each profile it times these builds, each the median of -reps, with the fastest and the slowest:
//
//	cold         nothing cached: std, dependencies and the project are all compiled
//	cold-std     std and dependencies compiled and cached (as after the first build on a machine), the project not
//	no-op        nothing changed
//	edit-entry   a comment added to the entry package: that package is compiled again
//	edit-leaf    a function body changed in the package everything depends on (synthetic project only): only that
//	             package is compiled again, since its interface does not change
//	edit-iface   a function added to that package's interface: what imports it is compiled again too
//
// After them come the time to only check the program, the size of the program, and that of the C and objects made from the
// project's packages.
//
// The caches are private temporary directories; the machine-wide cache is not touched. Files the benchmark edits are
// put back when it ends, also when it fails or is interrupted.
package main

import (
	"bytes"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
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
	chain := flag.Bool("chain", false, "synthetic project: call each function once, from the next one, instead of from two others")
	closures := flag.Bool("closures", false, "synthetic project: use functions that take, make and call closures")
	nTypes := flag.Int("types", 0, "synthetic project: instead of functions, structs and enums per package")
	traits := flag.Bool("traits", false, "with -types: compare, hash, clone and print each type")
	encode := flag.Bool("encode", false, "with -types: ask for core.Encode for each type, without using it")
	decode := flag.Bool("decode", false, "with -types: ask for core.Decode for each type, without using it")
	derive := flag.Bool("derive", false, "with -types -traits: write @derive and debug_print(), for a compiler up to b599657")
	project := flag.String("project", "", "benchmark this project directory instead of a synthetic one")
	entry := flag.String("entry", "app", "with -project: the entry package (a directory of the project)")
	rivals := flag.Bool("against", false, "synthetic project: time the build commands of Aster, Go and Rust on it instead")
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

	if *rivals {
		against(repo, tmp, *nPkgs, *nFns, *reps)
		return
	}

	root, leaf := *project, ""
	if root == "" {
		root = filepath.Join(tmp, "project")
		lines := 0
		switch {
		case *nTypes > 0:
			lines = writeTypes(root, *nPkgs, *nTypes, *traits, *derive, asked(*encode, *decode))
		case *closures:
			lines = writeClosures(root, *nPkgs, *nFns)
		default:
			lines = writeSynthetic(root, *nPkgs, *nFns, *chain)
		}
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
	fmt.Printf("%-8s %-11s %10s %10s %10s %11s %10s   %-26s\n", "profile", "build", "total", "Aster->C", "C->obj", "(summed)", "link", "total, fastest - slowest")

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
			fmt.Printf("%-8s %-11s %10s %10s %10s %11s %10s   %-26s %d of %d packages\n", profile, sc.name, ms(r.Total), ms(r.FrontEnd),
				ms(r.CCompile), "("+ms(r.CCompileSum)+")", linkCell(r), ms(reports[0].Total)+" - "+ms(reports[len(reports)-1].Total), len(r.Recompiled), len(r.Recompiled)+len(r.Cached))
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
		fmt.Printf("%-8s %s\n", "", rep.Profile)
		cBytes, cFns := measure(local, ".c")
		oBytes, _ := measure(local, ".o")
		program, err := os.Stat(opts.Output)
		check(err)
		fmt.Printf("%-8s the program: %d KB; the project's packages: %d KB of C with %d functions, %d KB of objects; peak memory: compiler %d MB, C compiler %d MB\n\n", "",
			program.Size()/1000, cBytes/1000, cFns, oBytes/1000, peakMB(syscall.RUSAGE_SELF), peakMB(syscall.RUSAGE_CHILDREN))
	}
	fmt.Println("Aster->C: finding, checking and emitting packages as C. C->obj: wall time of the C compiler runs, which run in")
	fmt.Println("parallel (summed: their times added up). link: time spent linking the objects into a program.")
}

// measure adds up the sizes of the files under dir with an extension, and counts the C functions defined in them.
func measure(dir, ext string) (size, fns int) {
	check(filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || filepath.Ext(path) != ext {
			return err
		}
		data, err := os.ReadFile(path)
		size += len(data)
		for line := range bytes.Lines(data) {
			if line[0] != ' ' && bytes.HasSuffix(line, []byte(") {\n")) {
				fns++
			}
		}
		return err
	}))
	return size, fns
}

// peakMB returns the peak memory of this process, which runs the Aster compiler, or of the largest process it ran.
func peakMB(who int) int64 {
	var u syscall.Rusage
	check(syscall.Getrusage(who, &u))
	if runtime.GOOS == "darwin" {
		return int64(u.Maxrss) >> 20 // bytes; elsewhere it is in KB
	}
	return int64(u.Maxrss) >> 10
}

func linkCell(r *driver.BuildReport) string {
	if !r.Linked {
		return "skipped"
	}
	return ms(r.Link)
}

func ms(d time.Duration) string { return fmt.Sprintf("%.0f ms", float64(d.Microseconds())/1000) }

// writeSynthetic writes a chain of library packages, lib0 <- lib1 <- ... <- app, whose functions loop, branch and
// use Vec, and returns its number of lines. Function i calls function (i-1)/2, so that most of those that are called have
// two callers. If chain, it calls function i-1: each has one caller, and link-time optimization makes a package one huge
// function.
func writeSynthetic(root string, nPkgs, nFns int, chain bool) int {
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
			if i > 0 && chain {
				prev = fmt.Sprintf("f%d(x)", i-1)
			} else if i > 0 {
				prev = fmt.Sprintf("f%d(x)", (i-1)/2)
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
		first := nFns / 2 // of those that no other function calls
		if chain {
			first = nFns - 1
		}
		b.WriteString(topFn(k, first, nFns))
		write(filepath.Join(root, fmt.Sprintf("lib%d", k), fmt.Sprintf("lib%d.aster", k)), b.String())
	}
	write(filepath.Join(root, "app", "main.aster"), appMain(nPkgs))
	return lines
}

// topFn is the function of lib<k> that the next package calls. It calls the functions from number first on.
func topFn(k, first, nFns int) string {
	top := callsFrom(first, nFns)
	if k > 0 {
		top = fmt.Sprintf("lib%d.top(%s)", k-1, top)
	}
	return fmt.Sprintf("\npub fn top(x: i64) -> i64 {\n    return %s\n}\n", top)
}

func callsFrom(first, nFns int) string {
	var calls []string
	for i := first; i < nFns; i++ {
		calls = append(calls, fmt.Sprintf("f%d(x)", i))
	}
	return strings.Join(calls, " + ")
}

func appMain(nPkgs int) string {
	return fmt.Sprintf(
		"import \"lib%d\"\nimport \"std/io\"\n\nfn main() -> i32 {\n    io.println(lib%d.top(1))\n    return 0\n}\n", nPkgs-1, nPkgs-1)
}

func writeSource(path, text string) {
	check(os.MkdirAll(filepath.Dir(path), 0755))
	check(os.WriteFile(path, []byte(text), 0644))
}

// asked are the traits of std/core that each type asks for with an impl without methods.
func asked(encode, decode bool) []string {
	var traits []string
	if encode {
		traits = append(traits, "Encode")
	}
	if decode {
		traits = append(traits, "Decode")
	}
	return traits
}

// writeTypes writes a chain of library packages that declare nTypes types each, and returns its number of lines. Out of
// every 4 types, two are structs that hold others, one is an enum and one is a generic struct used with 3 type arguments.
// Half of them are pub. Without traits the program only builds and reads values; with traits it also compares, hashes,
// clones and prints one value of each type and instance.
func writeTypes(root string, nPkgs, nTypes int, traits, derive bool, asked []string) int {
	lines := 0
	write := func(path, text string) {
		writeSource(path, text)
		lines += strings.Count(text, "\n")
	}
	attr, print := "", "    io.println(q)\n"
	if derive {
		attr, print = "@derive(Eq, Clone, Hash, Debug)\n", "    q.debug_print()\n"
	}
	write(filepath.Join(root, "aster.pkg"), "name = \"buildbench\"\n")
	for k := 0; k < nPkgs; k++ {
		var b strings.Builder
		if k > 0 {
			fmt.Fprintf(&b, "import \"lib%d\"\n", k-1)
		}
		b.WriteString("import \"std/io\"\n")
		if len(asked) > 0 {
			b.WriteString("import \"std/core\"\n")
		}
		var calls []string
		for i := 0; i < nTypes; i += 4 {
			pub := ""
			if i%8 == 0 {
				pub = "pub "
			}
			fmt.Fprintf(&b, `
%[2]s%[3]sstruct Point%[1]d { %[3]sx: i32, %[3]sy: i32, %[3]stag: u8 }
%[2]s%[3]sstruct Line%[1]d { %[3]sfrom: Point%[1]d, %[3]sto: Point%[1]d, %[3]sname: str }
%[2]s%[3]senum Shape%[1]d { Dot, Circle(i32), Named(str), Path(Line%[1]d) }
%[2]s%[3]sstruct Pair%[1]d<T> { %[3]sa: T, %[3]sb: T, %[3]sn: i32 }

%[3]sfn line%[1]d(x: i32) -> Line%[1]d {
    return Line%[1]d { from: Point%[1]d { x: x, y: %[1]d, tag: 1 }, to: Point%[1]d { x: %[1]d, y: x, tag: 2 }, name: "l" }
}
`, i, attr, pub)
			for _, trait := range asked {
				fmt.Fprintf(&b, "impl core.%[2]s for Point%[1]d {}\nimpl core.%[2]s for Line%[1]d {}\nimpl core.%[2]s for Shape%[1]d {}\n"+
					"impl<T: core.%[2]s> core.%[2]s for Pair%[1]d<T> {}\n", i, trait)
			}
			// One function per type or instance.
			use := func(name, value, read string) {
				fmt.Fprintf(&b, "\nfn %s%d(x: i32) -> i32 {\n    let p = %s\n", name, i, value)
				if traits {
					fmt.Fprintf(&b, "    let q = p.clone()\n%s    if q != p || q.hash() != p.hash() { return 0 }\n", print)
				}
				fmt.Fprintf(&b, "    return %s\n}\n", read)
				calls = append(calls, fmt.Sprintf("%s%d(x)", name, i))
			}
			pair := func(arg, v string) string { return fmt.Sprintf("Pair%d<%s> { a: %s, b: %s, n: x }", i, arg, v, v) }
			line, shape := fmt.Sprintf("line%d(x)", i), fmt.Sprintf("Shape%d", i)
			use("use_point", fmt.Sprintf("Point%d { x: x, y: 2, tag: 3 }", i), "p.x + p.y")
			use("use_line", line, "p.from.x + p.to.y")
			use("use_shape", shape+".Path("+line+")", "x")
			use("use_ints", pair("i32", "x"), "p.a + p.n")
			use("use_lines", pair(fmt.Sprintf("Line%d", i), line), "p.a.from.x + p.n")
			use("use_shapes", pair(shape, shape+".Circle(x)"), "p.n")
		}
		fmt.Fprintf(&b, "\npub fn top(x: i32) -> i32 {\n    var n = 0\n")
		for _, call := range calls {
			fmt.Fprintf(&b, "    n += %s\n", call)
		}
		if k > 0 {
			fmt.Fprintf(&b, "    n += lib%d.top(x)\n", k-1)
		}
		b.WriteString("    return n\n}\n\n// The body that edit-leaf changes.\npub fn mix(acc: i32, jj: i32) -> i32 {\n    return acc * 3 + jj\n}\n")
		write(filepath.Join(root, fmt.Sprintf("lib%d", k), fmt.Sprintf("lib%d.aster", k)), b.String())
	}
	write(filepath.Join(root, "app", "main.aster"), appMain(nPkgs))
	return lines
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
