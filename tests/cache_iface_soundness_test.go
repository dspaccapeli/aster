package tests

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"aster-lang/internal/driver"
)

// Regression tests for Hardening Slice C: .iface transitive drops, build cache soundness,
// injective package mangling, and lexer-based multi-file import skipping.

func TestHardeningCPrivateFieldDropAcrossPackages(t *testing.T) {
	t.Parallel()
	root := writeProject(t, map[string]string{
		"lib/lib.aster": `
import "std/sync"

struct Secret {
    drops: sync.Atomic,
}

impl Drop for Secret {
    fn drop(inout self) {
        self.drops.add(1)
    }
}

// Outer has no Drop of its own, only a private droppable field.
pub struct Outer {
    inner: Secret,
}

pub fn make(sink a: sync.Atomic) -> Outer {
    return Outer { inner: Secret { drops: a } }
}
`,
		"app/main.aster": `
import "std/sync"
import "lib"

fn use_outer(sink a: sync.Atomic) {
    let o = lib.make(sink a)
}

fn main() -> i32 {
    let count = sync.Atomic.new(0)
    use_outer(count.clone())
    if count.load() == 1 {
        return 0
    }
    return 1
}
`,
	})
	for _, san := range append([]string{""}, sanitizerModes()...) {
		name := san
		if name == "" {
			name = "plain"
		}
		t.Run(name, func(t *testing.T) {
			code, out := runSanitized(t, sanitizedPackage(t, filepath.Join(root, "app"), san))
			if code != 0 || (san != "" && hasSanitizerReport(out)) {
				t.Fatalf("exit %d, output:\n%s", code, out)
			}
		})
	}
}

func TestHardeningCPrivateFieldLayoutChangeRecompilesDependents(t *testing.T) {
	t.Parallel()
	root := writeProject(t, map[string]string{
		"lib/lib.aster": `
struct Secret {
    a: i64,
}

pub struct Handle {
    s: Secret,
    pub tag: i64,
}

pub fn make(t: i64) -> Handle {
    return Handle { s: Secret { a: 1 }, tag: t }
}
`,
		"app/main.aster": `
import "lib"

fn main() -> i32 {
    let h = lib.make(42)
    if h.tag == 42 {
        return 0
    }
    return 1
}
`,
	})
	opts := packageOptions(t)
	opts.CacheDir = filepath.Join(t.TempDir(), "cache")
	opts.Output = filepath.Join(t.TempDir(), "app")

	if _, err := driver.BuildProject(root, "app", opts); err != nil {
		t.Fatalf("initial build: %v", err)
	}
	if code, out := runSanitized(t, opts.Output); code != 0 {
		t.Fatalf("initial run exit %d:\n%s", code, out)
	}

	// Expand private struct Secret: changes sizeof(Handle) and offsetof(Handle.tag) in lib.h
	// without changing lib.iface. Dependent `app` must recompile so it uses the new layout.
	updated := `
struct Secret {
    a: i64,
    b: i64,
    c: i64,
    d: i64,
}

pub struct Handle {
    s: Secret,
    pub tag: i64,
}

pub fn make(t: i64) -> Handle {
    return Handle { s: Secret { a: 1, b: 2, c: 3, d: 4 }, tag: t }
}
`
	if err := os.WriteFile(filepath.Join(root, "lib", "lib.aster"), []byte(updated), 0644); err != nil {
		t.Fatal(err)
	}
	rep, err := driver.BuildProject(root, "app", opts)
	if err != nil {
		t.Fatalf("rebuild after private layout edit: %v", err)
	}
	if !slices.Contains(rep.Recompiled, "app") {
		t.Fatalf("expected app to recompile after lib private struct layout change; recompiled=%v", rep.Recompiled)
	}
	if code, out := runSanitized(t, opts.Output); code != 0 {
		t.Fatalf("post-edit run exit %d:\n%s", code, out)
	}
}

func TestHardeningCIsMainToggleInSharedCache(t *testing.T) {
	t.Parallel()
	root := writeProject(t, map[string]string{
		"a/a.aster": `
pub fn val() -> i32 { return 7 }
fn main() -> i32 { return val() }
`,
		"b/b.aster": `
import "a"
fn main() -> i32 { return a.val() + 1 }
`,
	})
	cacheDir := filepath.Join(t.TempDir(), "cache")
	binB := filepath.Join(t.TempDir(), "bin_b")
	binA := filepath.Join(t.TempDir(), "bin_a")

	opts := packageOptions(t)
	opts.CacheDir = cacheDir

	// Build b first (compiles `a` as a library, isMain=false).
	opts.Output = binB
	if _, err := driver.BuildProject(root, "b", opts); err != nil {
		t.Fatalf("build b: %v", err)
	}
	if code, out := runSanitized(t, binB); code != 8 {
		t.Fatalf("binB exit %d, want 8:\n%s", code, out)
	}

	// Build a as entry binary sharing the same cache (must recompile `a` with isMain=true).
	opts.Output = binA
	if _, err := driver.BuildProject(root, "a", opts); err != nil {
		t.Fatalf("build a: %v", err)
	}
	if code, out := runSanitized(t, binA); code != 7 {
		t.Fatalf("binA exit %d, want 7:\n%s", code, out)
	}

	// Build b again sharing the same cache (must recompile `a` with isMain=false, no duplicate _main).
	opts.Output = binB
	if _, err := driver.BuildProject(root, "b", opts); err != nil {
		t.Fatalf("rebuild b: %v", err)
	}
	if code, out := runSanitized(t, binB); code != 8 {
		t.Fatalf("binB second run exit %d, want 8:\n%s", code, out)
	}
}

func TestHardeningCSiblingStandaloneFilesDoNotCollide(t *testing.T) {
	t.Parallel()
	root := writeProject(t, map[string]string{
		"prog/a.aster": `import "std/io"
fn main() -> i32 { return 11 }
`,
		"prog/b.aster": `import "std/io"
fn main() -> i32 { return 22 }
`,
	})
	opts := packageOptions(t)
	opts.CacheDir = filepath.Join(t.TempDir(), "cache")

	codeA, err := driver.RunFile(filepath.Join(root, "prog", "a.aster"), opts)
	if err != nil || codeA != 11 {
		t.Fatalf("a.aster: code=%d err=%v, want 11", codeA, err)
	}
	codeB, err := driver.RunFile(filepath.Join(root, "prog", "b.aster"), opts)
	if err != nil || codeB != 22 {
		t.Fatalf("b.aster: code=%d err=%v, want 22", codeB, err)
	}
	// Running a.aster again must still produce 11 (not overwritten by b.aster).
	codeA2, err := driver.RunFile(filepath.Join(root, "prog", "a.aster"), opts)
	if err != nil || codeA2 != 11 {
		t.Fatalf("a.aster rerun: code=%d err=%v, want 11", codeA2, err)
	}
}

func TestHardeningCPackagePathSlashVsUnderscoreNoCollision(t *testing.T) {
	t.Parallel()
	root := writeProject(t, map[string]string{
		"a/b/b.aster":   `pub fn num() -> i32 { return 10 }`,
		"a_b/a_b.aster": `pub fn num() -> i32 { return 32 }`,
		"app/main.aster": `
import "a/b"
import "a_b"
fn main() -> i32 {
    if b.num() + a_b.num() == 42 {
        return 0
    }
    return 1
}
`,
	})
	code, out := runSanitized(t, sanitizedPackage(t, filepath.Join(root, "app"), ""))
	if code != 0 {
		t.Fatalf("exit %d, output:\n%s", code, out)
	}
}

func TestHardeningCMultiFileLexerImportSkipping(t *testing.T) {
	t.Parallel()
	root := writeProject(t, map[string]string{
		"lib/lib.aster": `pub fn two() -> i32 { return 2 }`,
		"app/a.aster": `import "lib"
fn main() -> i32 {
    return helper() + lib.two()
}
`,
		// Secondary file has a block comment before import and a comment/string containing "import ".
		"app/b.aster": `/* leading comment */ import "lib"
fn helper() -> i32 {
    /*
    import "not_a_real_import"
    */
    let s = "import \"also_not_an_import\""
    if s.len() > 0 {
        return lib.two() + 38
    }
    return 0
}
`,
	})
	code, out := runSanitized(t, sanitizedPackage(t, filepath.Join(root, "app"), ""))
	if code != 42 {
		t.Fatalf("exit %d, want 42, output:\n%s", code, out)
	}
}
