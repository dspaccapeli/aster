package driver_test

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"aster-lang/internal/driver"
)

// Synthetic multi-package project used by the build-time benchmarks.
//
// The project is a chain `lib0 <- lib1 <- ... <- lib{n-1} <- app`. Every library package has `fns`
// small functions that call each other, plus a `top` function that calls into the previous package.
// That makes a change in lib0 the worst case for dependents, which is what the incremental
// benchmarks exercise.

const (
	benchPkgs = 8
	benchFns  = 40
)

func libSource(k, fns int, bodyDelta int) string {
	var b strings.Builder
	if k > 0 {
		fmt.Fprintf(&b, "import \"lib%d\"\n\n", k-1)
	}
	fmt.Fprintf(&b, "pub fn f0(x: i32) -> i32 {\n    return x + %d\n}\n\n", k+1+bodyDelta)
	for i := 1; i < fns; i++ {
		fmt.Fprintf(&b, "pub fn f%d(x: i32) -> i32 {\n    return f%d(x) + %d\n}\n\n", i, i-1, i)
	}
	if k == 0 {
		fmt.Fprintf(&b, "pub fn top(x: i32) -> i32 {\n    return f%d(x)\n}\n", fns-1)
	} else {
		fmt.Fprintf(&b, "pub fn top(x: i32) -> i32 {\n    return lib%d.top(f%d(x))\n}\n", k-1, fns-1)
	}
	return b.String()
}

func writeBenchProject(tb testing.TB, root string, n, fns int) {
	tb.Helper()
	for k := 0; k < n; k++ {
		dir := filepath.Join(root, fmt.Sprintf("lib%d", k))
		if err := os.MkdirAll(dir, 0755); err != nil {
			tb.Fatal(err)
		}
		writeFile(tb, filepath.Join(dir, fmt.Sprintf("lib%d.aster", k)), libSource(k, fns, 0))
	}
	appDir := filepath.Join(root, "app")
	if err := os.MkdirAll(appDir, 0755); err != nil {
		tb.Fatal(err)
	}
	app := fmt.Sprintf("import \"lib%d\"\n\nfn main() -> i32 {\n    let r = lib%d.top(1)\n    if r > 0 {\n        return 0\n    }\n    return 1\n}\n", n-1, n-1)
	writeFile(tb, filepath.Join(appDir, "main.aster"), app)
}

func writeFile(tb testing.TB, path, content string) {
	tb.Helper()
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		tb.Fatal(err)
	}
}

func benchOpts(tb testing.TB, root string, release bool) driver.Options {
	tb.Helper()
	rtDir, err := filepath.Abs("../../runtime")
	if err != nil {
		tb.Fatal(err)
	}
	stdDir, err := filepath.Abs("../../std")
	if err != nil {
		tb.Fatal(err)
	}
	return driver.Options{
		RuntimeDir: rtDir,
		StdDir:     stdDir,
		CacheDir:   filepath.Join(root, ".aster-cache"),
		Output:     filepath.Join(root, "app_bin"),
		Release:    release,
	}
}

func benchColdBuild(b *testing.B, release bool) {
	for i := 0; i < b.N; i++ {
		b.StopTimer()
		root := b.TempDir()
		writeBenchProject(b, root, benchPkgs, benchFns)
		opts := benchOpts(b, root, release)
		b.StartTimer()
		rep, err := driver.BuildProject(root, "app", opts)
		b.StopTimer()
		if err != nil {
			b.Fatalf("build failed:\n%v", err)
		}
		if got, want := len(rep.Recompiled), benchPkgs+2; got != want { // the libraries, the app and std/core, the prelude
			b.Fatalf("cold build recompiled %d packages, want %d", got, want)
		}
	}
}

// BenchmarkColdBuildDev measures a from-scratch dev build (clang -O0) of the synthetic project.
func BenchmarkColdBuildDev(b *testing.B) { benchColdBuild(b, false) }

// BenchmarkColdBuildRelease measures a from-scratch `--release` build (-O2 per package).
func BenchmarkColdBuildRelease(b *testing.B) { benchColdBuild(b, true) }

// BenchmarkNoopRebuild measures a rebuild with nothing changed (all packages cached, nothing linked).
func BenchmarkNoopRebuild(b *testing.B) {
	root := b.TempDir()
	writeBenchProject(b, root, benchPkgs, benchFns)
	opts := benchOpts(b, root, false)
	if _, err := driver.BuildProject(root, "app", opts); err != nil {
		b.Fatalf("warm-up build failed:\n%v", err)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rep, err := driver.BuildProject(root, "app", opts)
		if err != nil {
			b.Fatalf("build failed:\n%v", err)
		}
		if len(rep.Recompiled) != 0 {
			b.Fatalf("no-op rebuild recompiled %v", rep.Recompiled)
		}
	}
}

// BenchmarkIncrementalBodyEdit measures the headline claim: a one-line function-body edit in the
// bottom-most package recompiles only that package; its dependents are not re-parsed or re-checked.
func BenchmarkIncrementalBodyEdit(b *testing.B) {
	root := b.TempDir()
	writeBenchProject(b, root, benchPkgs, benchFns)
	opts := benchOpts(b, root, false)
	if _, err := driver.BuildProject(root, "app", opts); err != nil {
		b.Fatalf("warm-up build failed:\n%v", err)
	}
	lib0 := filepath.Join(root, "lib0", "lib0.aster")
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		b.StopTimer()
		writeFile(b, lib0, libSource(0, benchFns, i+1))
		b.StartTimer()
		rep, err := driver.BuildProject(root, "app", opts)
		b.StopTimer()
		if err != nil {
			b.Fatalf("build failed:\n%v", err)
		}
		if len(rep.Recompiled) != 1 || rep.Recompiled[0] != "lib0" {
			b.Fatalf("body edit recompiled %v, want only [lib0]", rep.Recompiled)
		}
	}
}

// BenchmarkIncrementalInterfaceEdit measures the next step up: adding a pub function to lib0 changes its interface, so
// the package that imports it is re-checked and recompiled too. Those above do not see lib0, which no interface mentions.
func BenchmarkIncrementalInterfaceEdit(b *testing.B) {
	root := b.TempDir()
	writeBenchProject(b, root, benchPkgs, benchFns)
	opts := benchOpts(b, root, false)
	if _, err := driver.BuildProject(root, "app", opts); err != nil {
		b.Fatalf("warm-up build failed:\n%v", err)
	}
	lib0 := filepath.Join(root, "lib0", "lib0.aster")
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		b.StopTimer()
		extra := fmt.Sprintf("\npub fn extra%d(x: i32) -> i32 {\n    return x\n}\n", i)
		writeFile(b, lib0, libSource(0, benchFns, 0)+extra)
		b.StartTimer()
		rep, err := driver.BuildProject(root, "app", opts)
		b.StopTimer()
		if err != nil {
			b.Fatalf("build failed:\n%v", err)
		}
		if !slices.Equal(rep.Recompiled, []string{"lib0", "lib1"}) {
			b.Fatalf("interface edit recompiled %v, want [lib0 lib1]", rep.Recompiled)
		}
	}
}

// BenchmarkCheckOnly measures the front end alone (lex, parse, type-check, borrow-check) on one package,
// i.e. the `aster check` feedback loop with no C compiler involved.
func BenchmarkCheckOnly(b *testing.B) {
	src := []byte(libSource(0, benchFns*5, 0))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, diagText, err := driver.CheckSource("lib0.aster", src); err != nil {
			b.Fatalf("check failed:\n%s", diagText)
		}
	}
}
