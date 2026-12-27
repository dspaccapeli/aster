package tests

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"aster-lang/internal/driver"
)

func TestSlice07ReleaseModeLTO(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	rtDir, _ := filepath.Abs("../runtime")
	stdDir, _ := filepath.Abs("../std")
	appDir := filepath.Join(root, "app")
	_ = os.MkdirAll(appDir, 0755)

	appSrc := `
import "std/core"

@copy
struct Box {
    v: i32,
}

impl Ord for Box {
    fn cmp(self, other: Box) -> i32 {
        return self.v - other.v
    }
}

fn main() -> i32 {
    let best = core.max(Box { v: 12 }, Box { v: 42 })
    return best.v
}
`
	_ = os.WriteFile(filepath.Join(appDir, "main.aster"), []byte(appSrc), 0644)
	outBin := filepath.Join(root, "release_bin")

	if _, err := driver.BuildProject(root, "app", driver.Options{
		RuntimeDir: rtDir,
		StdDir:     stdDir,
		Output:     outBin,
		Release:    true,
		LTO:        true,
	}); err != nil {
		t.Fatalf("Release BuildProject failed:\n%v", err)
	}
	if code := runBin(t, outBin); code != 42 {
		t.Fatalf("expected release binary exit 42, got %d", code)
	}
}

func TestReleaseStdHeaderFunctions(t *testing.T) {
	t.Parallel()
	std := checkout(t, map[string]string{
		"std/probe/probe.aster": `pub fn twice(x: i32) -> i32 { return x * 2 }
pub fn checked(x: i64) -> i32 {
    if x < 0 { panic("negative") }
    return 42
}
pub fn via_pointer() -> Option<i32> {
    let f: extern "C" fn(i32) -> i32 = twice
    unsafe { return Option.Some(f(21)) }
}
pub fn apply(f: extern "C" fn(i64) -> i32) -> Option<i32> {
    unsafe { return Option.Some(f(1)) }
}
pub fn via_wrapper() -> Option<i32> { return apply(checked) }
pub fn compare(x: i32) -> Option<bool> { return Option.Some(x.eq(x)) }
`,
	})
	project := writeProject(t, map[string]string{
		"lib/lib.aster": `import "std/probe"
pub fn pointer() -> extern "C" fn(i32) -> i32 { return probe.twice }
`,
		"app/main.aster": `import "std/probe"
import "lib"
fn same(a: extern "C" fn(i32) -> i32, b: extern "C" fn(i32) -> i32) -> bool { return a == b }
fn main() -> i32 {
    if !same(probe.twice, lib.pointer()) { return 1 }
    if probe.via_pointer().unwrap() != 42 { return 2 }
    if probe.via_wrapper().unwrap() != 42 { return 3 }
    if !probe.compare(1).unwrap() { return 4 }
    return 0
}
`,
	})
	cache := t.TempDir()
	for _, lto := range []bool{false, true} {
		t.Run(map[bool]string{false: "release", true: "release_lto"}[lto], func(t *testing.T) {
			rep := fromCheckout(t, project, std, driver.Options{Release: true, LTO: lto, GlobalCacheDir: cache})
			if strings.Contains(rep.Profile, "LTO") != lto {
				t.Fatalf("unexpected profile %q", rep.Profile)
			}
			if code := runBin(t, rep.OutputBin); code != 0 {
				t.Fatalf("exit %d", code)
			}
		})
	}
}

func TestSlice07LineDirectivesInPanic(t *testing.T) {
	t.Parallel()
	tmpDir := t.TempDir()
	rtDir, _ := filepath.Abs("../runtime")
	srcPath := filepath.Join(tmpDir, "boom.aster")
	src := "fn main() -> i32 {\n    let x = 1\n    let y = x + 1\n    panic(\"kaboom\")\n    return y\n}\n"
	_ = os.WriteFile(srcPath, []byte(src), 0644)
	binPath := filepath.Join(tmpDir, "boom")

	if _, err := driver.BuildFile(srcPath, driver.Options{
		RuntimeDir: rtDir,
		Output:     binPath,
	}); err != nil {
		t.Fatalf("BuildFile failed:\n%v", err)
	}

	cmd := exec.Command(binPath)
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("expected panic abort, but exited 0")
	}
	outStr := string(out)
	if !strings.Contains(outStr, "boom.aster:4:") || !strings.Contains(outStr, "kaboom") {
		t.Fatalf("expected #line-mapped panic at boom.aster:4, got:\n%s", outStr)
	}
}

func TestSlice07DiagnosticSnippets(t *testing.T) {
	t.Parallel()
	src := "fn main() -> i32 {\n    let x = 1\n    x = 2\n    return x\n}\n"
	_, diagText, err := driver.CheckSource("sample.aster", []byte(src))
	if err == nil {
		t.Fatalf("expected type error")
	}
	if !strings.Contains(diagText, "3 |     x = 2") || !strings.Contains(diagText, "^") {
		t.Fatalf("expected formatted source snippet with caret underline, got:\n%s", diagText)
	}
}
