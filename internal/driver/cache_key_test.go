package driver_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"aster-lang/internal/driver"
)

// A cached object is reused only if the compiler, C compiler, flags and runtime that made it are unchanged.
func TestCacheNoticesToolchainChanges(t *testing.T) {
	root := t.TempDir()
	rt := t.TempDir()
	header, err := os.ReadFile("../../runtime/runtime.h")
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
