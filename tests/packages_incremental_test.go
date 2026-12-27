package tests

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"aster-lang/internal/driver"
)

func runBin(t *testing.T, binPath string) int {
	t.Helper()
	cmd := exec.Command(binPath)
	out, err := cmd.CombinedOutput()
	if err == nil {
		return 0
	}
	if exitErr, ok := err.(*exec.ExitError); ok {
		return exitErr.ExitCode()
	}
	t.Fatalf("failed running %s: %v\n%s", binPath, err, string(out))
	return -1
}

func TestSlice05MultiPackageAndIncrementalCache(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	rtDir, _ := filepath.Abs("../runtime")
	mathDir := filepath.Join(root, "math")
	appDir := filepath.Join(root, "app")
	_ = os.MkdirAll(mathDir, 0755)
	_ = os.MkdirAll(appDir, 0755)

	mathSrcV1 := `
pub trait Ord {
    fn cmp(self, other: Self) -> i32
}

@copy
pub struct Vec2 {
    pub x: i32,
    pub y: i32,
}

impl Ord for Vec2 {
    fn cmp(self, other: Vec2) -> i32 {
        return (self.x + self.y) - (other.x + other.y)
    }
}

fn helper(n: i32) -> i32 {
    return n
}

pub fn dot(a: Vec2, b: Vec2) -> i32 {
    return helper(a.x * b.x + a.y * b.y)
}

pub fn max<T: Ord>(sink a: T, sink b: T) -> T {
    if a.cmp(b) >= 0 {
        return a
    }
    return b
}
`
	appSrc := `
import "math"

fn main() -> i32 {
    let a = math.Vec2 { x: 2, y: 5 }
    let b = math.Vec2 { x: 6, y: 4 }
    let d = math.dot(a, b) // 12 + 20 = 32
    let best = math.max(a, b) // b (x=6, y=4 -> sum=10)
    return d + best.x + best.y // 32 + 10 = 42
}
`
	mathFile := filepath.Join(mathDir, "math.aster")
	appFile := filepath.Join(appDir, "main.aster")
	_ = os.WriteFile(mathFile, []byte(mathSrcV1), 0644)
	_ = os.WriteFile(appFile, []byte(appSrc), 0644)

	outBin := filepath.Join(root, "app_bin")
	opts := driver.Options{RuntimeDir: rtDir, GlobalCacheDir: t.TempDir(), Output: outBin}

	// Build 1: cold build compiles the prelude, std/core, then math and app.
	rep1, err := driver.BuildProject(root, "app", opts)
	if err != nil {
		t.Fatalf("Build 1 failed:\n%v", err)
	}
	if !reflect.DeepEqual(rep1.Recompiled, []string{"std/core", "math", "app"}) {
		t.Fatalf("Build 1 expected recompiled [std/core math app], got %v", rep1.Recompiled)
	}
	if code := runBin(t, outBin); code != 42 {
		t.Fatalf("Build 1 binary expected exit 42, got %d", code)
	}

	// Build 2: no changes -> both cached.
	rep2, err := driver.BuildProject(root, "app", opts)
	if err != nil {
		t.Fatalf("Build 2 failed:\n%v", err)
	}
	if len(rep2.Recompiled) != 0 || !reflect.DeepEqual(rep2.Cached, []string{"std/core", "math", "app"}) {
		t.Fatalf("Build 2 expected full cache hit, got recompiled=%v cached=%v", rep2.Recompiled, rep2.Cached)
	}

	// Build 3: edit ONLY function body in math/math.aster (interface unchanged!).
	// Expect: math recompiles, app is CACHED (not re-typechecked/recompiled), binary re-links!
	mathSrcV2 := strings.Replace(mathSrcV1, "return n", "return n + 10", 1)
	_ = os.WriteFile(mathFile, []byte(mathSrcV2), 0644)

	rep3, err := driver.BuildProject(root, "app", opts)
	if err != nil {
		t.Fatalf("Build 3 failed:\n%v", err)
	}
	if !reflect.DeepEqual(rep3.Recompiled, []string{"math"}) || !reflect.DeepEqual(rep3.Cached, []string{"std/core", "app"}) {
		t.Fatalf("Build 3 expected recompiled=[math] cached=[app], got recompiled=%v cached=%v", rep3.Recompiled, rep3.Cached)
	}
	if code := runBin(t, outBin); code != 52 {
		t.Fatalf("Build 3 binary expected exit 52, got %d", code)
	}
}

func TestSlice05CyclicImportRejected(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	rtDir, _ := filepath.Abs("../runtime")
	_ = os.MkdirAll(filepath.Join(root, "a"), 0755)
	_ = os.MkdirAll(filepath.Join(root, "b"), 0755)
	_ = os.WriteFile(filepath.Join(root, "a", "a.aster"), []byte("import \"b\"\nfn main() -> i32 { return 0 }\n"), 0644)
	_ = os.WriteFile(filepath.Join(root, "b", "b.aster"), []byte("import \"a\"\npub fn f() -> i32 { return 1 }\n"), 0644)

	_, err := driver.BuildProject(root, "a", driver.Options{RuntimeDir: rtDir})
	if err == nil || !strings.Contains(err.Error(), "import cycle detected") {
		t.Fatalf("expected import cycle error, got: %v", err)
	}
}

func TestSlice05VisibilityAndCoherenceRejected(t *testing.T) {
	t.Parallel()
	rtDir, _ := filepath.Abs("../runtime")

	t.Run("private function rejected", func(t *testing.T) {
		root := t.TempDir()
		_ = os.MkdirAll(filepath.Join(root, "lib"), 0755)
		_ = os.MkdirAll(filepath.Join(root, "app"), 0755)
		_ = os.WriteFile(filepath.Join(root, "lib", "lib.aster"), []byte("fn secret() -> i32 { return 1 }\n"), 0644)
		_ = os.WriteFile(filepath.Join(root, "app", "main.aster"), []byte("import \"lib\"\nfn main() -> i32 { return lib.secret() }\n"), 0644)

		_, err := driver.BuildProject(root, "app", driver.Options{RuntimeDir: rtDir})
		if err == nil || !strings.Contains(err.Error(), "not exported") {
			t.Fatalf("expected not-exported error, got: %v", err)
		}
	})

	t.Run("private struct field rejected", func(t *testing.T) {
		root := t.TempDir()
		_ = os.MkdirAll(filepath.Join(root, "lib"), 0755)
		_ = os.MkdirAll(filepath.Join(root, "app"), 0755)
		_ = os.WriteFile(filepath.Join(root, "lib", "lib.aster"), []byte("pub struct Box { hidden: i32 }\npub fn make() -> Box { return Box { hidden: 7 } }\n"), 0644)
		_ = os.WriteFile(filepath.Join(root, "app", "main.aster"), []byte("import \"lib\"\nfn main() -> i32 { let b = lib.make(); return b.hidden }\n"), 0644)

		_, err := driver.BuildProject(root, "app", driver.Options{RuntimeDir: rtDir})
		if err == nil || !strings.Contains(err.Error(), "is private") {
			t.Fatalf("expected private-field error, got: %v", err)
		}
	})

	t.Run("orphan trait impl rejected (coherence)", func(t *testing.T) {
		root := t.TempDir()
		_ = os.MkdirAll(filepath.Join(root, "lib"), 0755)
		_ = os.MkdirAll(filepath.Join(root, "iface"), 0755)
		_ = os.MkdirAll(filepath.Join(root, "app"), 0755)
		_ = os.WriteFile(filepath.Join(root, "lib", "lib.aster"), []byte("pub struct Item { pub v: i32 }\n"), 0644)
		_ = os.WriteFile(filepath.Join(root, "iface", "iface.aster"), []byte("pub trait Show { fn show(self) -> i32 }\n"), 0644)
		_ = os.WriteFile(filepath.Join(root, "app", "main.aster"), []byte(`
import "lib"
import "iface"
impl iface.Show for lib.Item {
    fn show(self) -> i32 { return self.v }
}
fn main() -> i32 { return 0 }
`), 0644)

		_, err := driver.BuildProject(root, "app", driver.Options{RuntimeDir: rtDir})
		if err == nil || !strings.Contains(err.Error(), "coherence violation") {
			t.Fatalf("expected coherence violation error, got: %v", err)
		}
	})
}
