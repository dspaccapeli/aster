package driver_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"

	"aster-lang/internal/driver"
)

func TestMissingCDependencyFileDoesNotCache(t *testing.T) {
	root := writeProject(t, map[string]string{
		"app/api.h":      "static inline int value(void) { return 0; }\n",
		"app/main.aster": "extern \"C\" fn value() -> i32\nfn main() -> i32 { unsafe { return value() } }\n",
	})
	cfg := driver.ResolveCC("")
	real, err := exec.LookPath(cfg.Compiler)
	if err != nil {
		t.Skip("no C compiler")
	}
	t.Setenv("ASTER_TEST_REAL_CC", real)
	t.Setenv("ASTER_TEST_SYSROOT", cfg.Sysroot)
	t.Setenv("ASTER_TEST_NO_DEPFILE", "0")
	cc := filepath.Join(t.TempDir(), "cc")
	if err := os.WriteFile(cc, []byte(`#!/bin/sh
if [ "$ASTER_TEST_NO_DEPFILE" = "1" ]; then
    for arg do
        if [ "$arg" = "-MF" ]; then
            set -- "$@" -MF /dev/null
            break
        fi
    done
fi
if [ -n "$ASTER_TEST_SYSROOT" ]; then set -- -isysroot "$ASTER_TEST_SYSROOT" "$@"; fi
exec "$ASTER_TEST_REAL_CC" "$@"
`), 0755); err != nil {
		t.Fatal(err)
	}
	opts := packageOptions(t)
	opts.CC, opts.GlobalCacheDir, opts.Output = cc, t.TempDir(), filepath.Join(root, "program")
	build := func(wantRebuild bool) {
		t.Helper()
		rep, err := driver.BuildProject(root, "app", opts)
		if err != nil {
			t.Fatal(err)
		}
		if slices.Contains(rep.Recompiled, "app") != wantRebuild {
			t.Fatalf("want rebuild=%v, got %v", wantRebuild, rep.Recompiled)
		}
	}
	build(true)
	build(false)
	// Recompile with an old dependency file present, but no new dependency file.
	t.Setenv("ASTER_TEST_NO_DEPFILE", "1")
	if err := os.WriteFile(filepath.Join(root, "app/api.h"), []byte("static inline int value(void) { return 1; }\n"), 0644); err != nil {
		t.Fatal(err)
	}
	build(true)
	build(true) // the successful compile without fresh dependency data cannot be cached
}

// A cached object is reused only if the compiler, C compiler, flags and runtime that made it are unchanged.
func TestCacheNoticesToolchainChanges(t *testing.T) {
	root := t.TempDir()
	rt := t.TempDir()
	header, err := os.ReadFile("../../runtime/runtime.h")
	if err != nil {
		t.Fatal(err)
	}
	core, err := os.ReadFile("../../runtime/core.c")
	if err != nil {
		t.Fatal(err)
	}
	write := func(path, text string, mode os.FileMode) {
		t.Helper()
		_ = os.MkdirAll(filepath.Dir(path), 0755)
		if err := os.WriteFile(path, []byte(text), mode); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(rt, "runtime.h"), string(header), 0644)
	write(filepath.Join(rt, "core.c"), string(core), 0644)
	main := filepath.Join(root, "app", "main.aster")
	write(main, "fn main() -> i32 { return 3 }", 0644)

	cfg := driver.ResolveCC("")
	real, err := exec.LookPath(cfg.Compiler)
	if err != nil {
		t.Skip("no C compiler")
	}
	command := "exec '" + real + "'"
	if cfg.Sysroot != "" {
		command += " -isysroot '" + cfg.Sysroot + "'"
	}
	command += " \"$@\"\n"
	cc := filepath.Join(t.TempDir(), "mycc")
	write(cc, "#!/bin/sh\n"+command, 0755)

	globalCache := t.TempDir()
	opts := driver.Options{RuntimeDir: rt, GlobalCacheDir: globalCache, Output: filepath.Join(root, "bin")}
	build := func(step string, wantRebuild bool) {
		t.Helper()
		rep, err := driver.BuildProject(root, "app", opts)
		if err != nil {
			t.Fatalf("%s: %v", step, err)
		}
		if got := len(rep.Recompiled) > 0; got != wantRebuild {
			t.Fatalf("%s: rebuilt = %v, want %v", step, got, wantRebuild)
		}
	}
	build("first build", true)
	build("nothing changed", false)
	opts.CC = cc
	build("another C compiler", true)
	build("same C compiler", false)
	write(cc, "#!/bin/sh\n# upgraded\n"+command, 0755)
	build("C compiler upgraded in place", true)
	write(filepath.Join(rt, "runtime.h"), string(header)+"\n/* changed */\n", 0644)
	build("runtime header changed", true)
	opts.Release = true
	build("release", true)
	build("release again", false)
	// Toggling back to dev with the same runtime and sources reuses the dev toolchain's cache.
	opts.Release = false
	build("toggle back to dev reuses cache", false)
	opts.Release = true
	build("toggle back to release reuses cache", false)

	// A build that fails in the C compiler must not leave the previous record in place. The first package to fail is
	// the prelude, std/core, which every package depends on.
	write(main, "fn main() -> i32 { return 4 }", 0644)
	write(cc, "#!/bin/sh\nexit 1\n", 0755)
	if _, err := driver.BuildProject(root, "app", opts); err == nil {
		t.Fatal("the broken C compiler was not used")
	}
	matches, _ := filepath.Glob(filepath.Join(globalCache, "build", "*", "std_score.meta.json"))
	if len(matches) == 0 {
		t.Fatal("expected prior toolchain cache entries for std/core to exist in global cache")
	}
	appMatches, _ := filepath.Glob(filepath.Join(root, ".aster-cache", "*", "app.meta.json"))
	if len(appMatches) == 0 {
		t.Fatal("expected prior toolchain cache entries for app to exist in project cache")
	}
}
