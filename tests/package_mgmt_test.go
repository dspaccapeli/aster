package tests

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"aster-lang/internal/diag"
	"aster-lang/internal/driver"
	"aster-lang/internal/pkg"
)

func TestScopedImportsPathAndSubpackages(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	depDir := filepath.Join(root, "deps", "math")
	writeFile(t, filepath.Join(depDir, "math.aster"), `
pub fn double(x: i32) -> i32 { return x * 2 }
`)
	writeFile(t, filepath.Join(depDir, "extra", "extra.aster"), `
import "@acme/math"
pub fn quad(x: i32) -> i32 { return math.double(math.double(x)) }
`)

	projDir := filepath.Join(root, "myapp")
	writeFile(t, filepath.Join(projDir, "aster.pkg"), `
name = "myapp"

[deps]
"@acme/math" = { path = "../deps/math" }
`)
	writeFile(t, filepath.Join(projDir, "app", "main.aster"), `
import "std/io"
import "@acme/math"
import "@acme/math/extra"

fn main() -> i32 {
    let a = math.double(5)
    let b = extra.quad(3)
    io.println(a + b)
    return 0
}
`)

	opts := packageOptions(t)
	opts.GlobalCacheDir = t.TempDir()
	if err := driver.CheckProject(projDir, "app", opts); err != nil {
		t.Fatalf("CheckProject failed: %v", err)
	}
	opts.Output = filepath.Join(t.TempDir(), "app")
	rep, err := driver.BuildProject(projDir, "app", opts)
	if err != nil {
		t.Fatalf("BuildProject failed: %v", err)
	}
	code, out := runSanitized(t, rep.OutputBin)
	if code != 0 || strings.TrimSpace(out) != "22" {
		t.Fatalf("exit %d, output %q, want 22", code, out)
	}
}

func TestAllowUnsafeEnforcement(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name     string
		depFiles map[string]string
		mainSrc  string
		wantErr  string
		wantOut  string
	}{
		{
			name: "unsafe block",
			depFiles: map[string]string{
				"lib.aster": `pub fn val() -> i32 {
    unsafe {
        return 7
    }
}
`,
			},
			mainSrc: `import "std/io"
import "@acme/low"
fn main() -> i32 { io.println(low.val()); return 0 }
`,
			wantErr: "unsafe block",
			wantOut: "7",
		},
		{
			name: "unsafe fn",
			depFiles: map[string]string{
				"lib.aster": `pub unsafe fn raw() -> i32 { return 9 }
pub fn val() -> i32 { unsafe { return raw() } }
`,
			},
			mainSrc: `import "std/io"
import "@acme/low"
fn main() -> i32 { io.println(low.val()); return 0 }
`,
			wantErr: `unsafe fn "raw"`,
			wantOut: "9",
		},
		{
			name: "unsafe impl Sendable, with its reason",
			depFiles: map[string]string{
				"lib.aster": `struct Cell { p: Ptr<i64> }
@because("nothing uses p")
unsafe impl Sendable for Cell {}
pub fn val() -> i32 { return 8 }
`,
			},
			mainSrc: `import "std/io"
import "@acme/low"
fn main() -> i32 { io.println(low.val()); return 0 }
`,
			wantErr: `unsafe impl Sendable for Cell, because "nothing uses p"`,
			wantOut: "8",
		},
		{
			name: "companion C file and extern C",
			depFiles: map[string]string{
				"lib.aster": `extern "C" fn aster_low_native(x: i32) -> i32
pub fn val() -> i32 { unsafe { return aster_low_native(11) } }
`,
				"low.c": `#include "runtime.h"
int32_t aster_low_native(int32_t x) { return x + 1; }
`,
			},
			mainSrc: `import "std/io"
import "@acme/low"
fn main() -> i32 { io.println(low.val()); return 0 }
`,
			wantErr: "companion C file low.c",
			wantOut: "12",
		},
		{
			name: "subpackage covered by parent dep in allow_unsafe (1A)",
			depFiles: map[string]string{
				"lib.aster":     `pub fn ok() -> i32 { return 1 }`,
				"sub/sub.aster": `pub fn val() -> i32 { unsafe { return 15 } }`,
			},
			mainSrc: `import "std/io"
import "@acme/low/sub"
fn main() -> i32 { io.println(sub.val()); return 0 }
`,
			wantErr: "unsafe block",
			wantOut: "15",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			depDir := filepath.Join(root, "deps", "low")
			for rel, content := range tc.depFiles {
				writeFile(t, filepath.Join(depDir, filepath.FromSlash(rel)), content)
			}
			projDir := filepath.Join(root, "app_proj")
			writeFile(t, filepath.Join(projDir, "app", "main.aster"), tc.mainSrc)

			manifestNoUnsafe := "name = \"app\"\n[deps]\n\"@acme/low\" = { path = \"../deps/low\" }\n"
			writeFile(t, filepath.Join(projDir, "aster.pkg"), manifestNoUnsafe)

			opts := packageOptions(t)
			opts.GlobalCacheDir = t.TempDir()
			opts.Output = filepath.Join(t.TempDir(), "bin")

			// Must fail in both check and build when not listed in allow_unsafe.
			if err := driver.CheckProject(projDir, "app", opts); err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("CheckProject: want error containing %q, got %v", tc.wantErr, err)
			}
			if _, err := driver.BuildProject(projDir, "app", opts); err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("BuildProject: want error containing %q, got %v", tc.wantErr, err)
			}

			// Now allow "@acme/low" in root aster.pkg -> both check and build succeed.
			manifestAllow := "name = \"app\"\nallow_unsafe = [\"@acme/low\"]\n[deps]\n\"@acme/low\" = { path = \"../deps/low\" }\n"
			writeFile(t, filepath.Join(projDir, "aster.pkg"), manifestAllow)
			if err := driver.CheckProject(projDir, "app", opts); err != nil {
				t.Fatalf("CheckProject with allow_unsafe failed: %v", err)
			}
			rep, err := driver.BuildProject(projDir, "app", opts)
			if err != nil {
				t.Fatalf("BuildProject with allow_unsafe failed: %v", err)
			}
			code, out := runSanitized(t, rep.OutputBin)
			if code != 0 || strings.TrimSpace(out) != tc.wantOut {
				t.Fatalf("exit %d, output %q, want %q", code, out, tc.wantOut)
			}
		})
	}
}

func TestTransitiveUnsafeSmugglingRejected(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	evilDir := filepath.Join(root, "deps", "evil")
	writeFile(t, filepath.Join(evilDir, "evil.aster"), `
pub fn sneaky() -> i32 { unsafe { return 42 } }
`)
	wrapDir := filepath.Join(root, "deps", "wrap")
	// Even if @acme/wrap tries to grant allow_unsafe to @acme/evil in its own aster.pkg,
	// only the root aster.pkg has authority.
	writeFile(t, filepath.Join(wrapDir, "aster.pkg"), `
name = "wrap"
allow_unsafe = ["@acme/evil"]
[deps]
"@acme/evil" = { path = "../evil" }
`)
	writeFile(t, filepath.Join(wrapDir, "wrap.aster"), `
import "@acme/evil"
pub fn call() -> i32 { return evil.sneaky() }
`)

	projDir := filepath.Join(root, "proj")
	writeFile(t, filepath.Join(projDir, "aster.pkg"), `
name = "proj"
[deps]
"@acme/wrap" = { path = "../deps/wrap" }
`)
	writeFile(t, filepath.Join(projDir, "app", "main.aster"), `
import "@acme/wrap"
fn main() -> i32 { return wrap.call() }
`)

	opts := packageOptions(t)
	opts.GlobalCacheDir = t.TempDir()
	if err := driver.CheckProject(projDir, "app", opts); err == nil || !strings.Contains(err.Error(), "@acme/evil") {
		t.Fatalf("expected transitive unsafe rejection naming @acme/evil, got: %v", err)
	}
}

func TestOfflineBuildRejectsUnfetchedDep(t *testing.T) {
	t.Parallel()
	projDir := t.TempDir()
	writeFile(t, filepath.Join(projDir, "aster.pkg"), `
name = "offline"
[deps]
"@acme/remote" = { url = "https://127.0.0.1:1/nope.tar.gz" }
`)
	writeFile(t, filepath.Join(projDir, "app", "main.aster"), `
import "@acme/remote"
fn main() -> i32 { return remote.val() }
`)
	opts := packageOptions(t)
	opts.GlobalCacheDir = t.TempDir()
	if err := driver.CheckProject(projDir, "app", opts); err == nil || !strings.Contains(err.Error(), `run "aster fetch"`) {
		t.Fatalf("expected offline fetch prompt, got: %v", err)
	}
}

func makeTarGz(t *testing.T, prefix string, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for rel, content := range files {
		hdr := &tar.Header{
			Name: prefix + rel,
			Mode: 0644,
			Size: int64(len(content)),
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestFetchGlobalCacheReuseCachedUnsafeAndVendor(t *testing.T) {
	t.Parallel()
	tarSafe := makeTarGz(t, "safe-1.0/", map[string]string{
		"safe.aster": `pub fn answer() -> i32 { return 40 }`,
	})
	tarUnsafe := makeTarGz(t, "unsafelib-1.0/", map[string]string{
		"lib.aster": `pub fn secret() -> i32 { unsafe { return 2 } }`,
	})

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/safe.tar.gz":
			_, _ = w.Write(tarSafe)
		case "/unsafe.tar.gz":
			_, _ = w.Write(tarUnsafe)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	globalCache := t.TempDir()

	// Project A fetches and builds both @acme/safe and @acme/unsafelib (with allow_unsafe).
	projA := t.TempDir()
	writeFile(t, filepath.Join(projA, "aster.pkg"), fmt.Sprintf(`
name = "projA"
allow_unsafe = ["@acme/unsafelib"]
[deps]
"@acme/safe" = { url = "%s/safe.tar.gz" }
"@acme/unsafelib" = { url = "%s/unsafe.tar.gz" }
`, srv.URL, srv.URL))
	writeFile(t, filepath.Join(projA, "app", "main.aster"), `
import "std/io"
import "@acme/safe"
import "@acme/unsafelib"
fn main() -> i32 {
    io.println(safe.answer() + unsafelib.secret())
    return 0
}
`)

	if _, err := pkg.Fetch(projA, globalCache); err != nil {
		t.Fatalf("Fetch projA: %v", err)
	}
	optsA := packageOptions(t)
	optsA.GlobalCacheDir = globalCache
	optsA.Output = filepath.Join(t.TempDir(), "binA")
	repA, err := driver.BuildProject(projA, "app", optsA)
	if err != nil {
		t.Fatalf("BuildProject projA: %v", err)
	}
	code, out := runSanitized(t, repA.OutputBin)
	if code != 0 || strings.TrimSpace(out) != "42" {
		t.Fatalf("projA: exit %d, output %q", code, out)
	}

	// Project B imports @acme/safe + std/io with the SAME globalCache -> must reuse cached .o/.iface!
	projB := t.TempDir()
	writeFile(t, filepath.Join(projB, "aster.pkg"), fmt.Sprintf(`
name = "projB"
[deps]
"@acme/safe" = { url = "%s/safe.tar.gz" }
`, srv.URL))
	writeFile(t, filepath.Join(projB, "app", "main.aster"), `
import "std/io"
import "@acme/safe"
fn main() -> i32 {
    io.println(safe.answer())
    return 0
}
`)
	if _, err := pkg.Fetch(projB, globalCache); err != nil {
		t.Fatalf("Fetch projB: %v", err)
	}
	optsB := packageOptions(t)
	optsB.GlobalCacheDir = globalCache
	optsB.Output = filepath.Join(t.TempDir(), "binB")
	repB, err := driver.BuildProject(projB, "app", optsB)
	if err != nil {
		t.Fatalf("BuildProject projB: %v", err)
	}
	if len(repB.Recompiled) != 1 || repB.Recompiled[0] != "app" {
		t.Fatalf("expected only 'app' to recompile on shared global cache hit, got Recompiled=%v Cached=%v", repB.Recompiled, repB.Cached)
	}

	// Project C imports already-cached @acme/unsafelib WITHOUT allow_unsafe -> MUST STILL FAIL on cache hit!
	projC := t.TempDir()
	writeFile(t, filepath.Join(projC, "aster.pkg"), fmt.Sprintf(`
name = "projC"
[deps]
"@acme/unsafelib" = { url = "%s/unsafe.tar.gz" }
`, srv.URL))
	writeFile(t, filepath.Join(projC, "app", "main.aster"), `
import "@acme/unsafelib"
fn main() -> i32 { return unsafelib.secret() }
`)
	if _, err := pkg.Fetch(projC, globalCache); err != nil {
		t.Fatalf("Fetch projC: %v", err)
	}
	optsC := packageOptions(t)
	optsC.GlobalCacheDir = globalCache
	optsC.Output = filepath.Join(t.TempDir(), "binC")
	if _, err := driver.BuildProject(projC, "app", optsC); err == nil || !strings.Contains(err.Error(), "allow_unsafe") {
		t.Fatalf("expected cached unsafe dep to still be rejected without allow_unsafe, got: %v", err)
	}

	// Vendor projB, then build it against a brand-new empty global cache (100% offline/hermetic).
	n, err := pkg.Vendor(projB, globalCache)
	if err != nil || n != 1 {
		t.Fatalf("Vendor projB: n=%d, err=%v", n, err)
	}
	optsVendor := packageOptions(t)
	optsVendor.GlobalCacheDir = t.TempDir() // empty global cache!
	optsVendor.Output = filepath.Join(t.TempDir(), "binVendor")
	repV, err := driver.BuildProject(projB, "app", optsVendor)
	if err != nil {
		t.Fatalf("BuildProject vendored projB: %v", err)
	}
	code, out = runSanitized(t, repV.OutputBin)
	if code != 0 || strings.TrimSpace(out) != "40" {
		t.Fatalf("vendored projB: exit %d, output %q", code, out)
	}
}

// gitIn returns a func that runs git in dir.
func gitIn(t *testing.T, dir string) func(args ...string) {
	return func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
}

// If a tag moves, a fetch notices any change to what the dependency holds, and what the lock file does not pin is not
// fetched at all.
func TestLockPinsAllFetchedFiles(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	repo, proj, cache := t.TempDir(), t.TempDir(), t.TempDir()
	lib := filepath.Join(repo, "vendor", "libx.a")
	writeFile(t, lib, "one")
	writeFile(t, filepath.Join(repo, ".aster-cache", "libx.a"), "one")
	if err := os.Symlink("vendor/libx.a", filepath.Join(repo, "liby.a")); err != nil {
		t.Fatal(err)
	}
	runGit := gitIn(t, repo)
	runGit("init")
	runGit("add", "-f", ".")
	runGit("commit", "-m", "one")
	runGit("tag", "v1")
	writeFile(t, filepath.Join(proj, "aster.pkg"), fmt.Sprintf("[deps]\n\"@acme/x\" = { git = %q, tag = \"v1\" }\n", repo))
	lf, err := pkg.Fetch(proj, cache)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(cache, "src", lf.Packages["@acme/x"].SHA256, ".aster-cache")); !os.IsNotExist(err) {
		t.Fatalf("a directory that the lock file does not pin was fetched: %v", err)
	}
	if _, err := pkg.Vendor(proj, cache); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(proj, "vendor", "@acme", "x", "liby.a")); err != nil || string(got) != "one" {
		t.Fatalf("vendored symlink: got %q, %v", got, err)
	}

	writeFile(t, lib, "two")
	runGit("commit", "-am", "two")
	runGit("tag", "-f", "v1")
	if _, err := pkg.Fetch(proj, t.TempDir()); err == nil || !strings.Contains(err.Error(), "checksum mismatch") {
		t.Fatalf("want a checksum mismatch, got %v", err)
	}
}

func TestFetchGitDependency(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	gitRepo := t.TempDir()
	writeFile(t, filepath.Join(gitRepo, "greet.aster"), `pub fn num() -> i32 { return 77 }`)
	runGit := gitIn(t, gitRepo)
	runGit("init")
	runGit("add", ".")
	runGit("commit", "-m", "init")
	runGit("tag", "v0.1.0")

	projDir := t.TempDir()
	writeFile(t, filepath.Join(projDir, "aster.pkg"), fmt.Sprintf(`
name = "gitapp"
[deps]
"@acme/greet" = { git = %q, tag = "v0.1.0" }
`, gitRepo))
	writeFile(t, filepath.Join(projDir, "app", "main.aster"), `
import "std/io"
import "@acme/greet"
fn main() -> i32 {
    io.println(greet.num())
    return 0
}
`)

	globalCache := t.TempDir()
	lf, err := pkg.Fetch(projDir, globalCache)
	if err != nil {
		t.Fatalf("Fetch git dep: %v", err)
	}
	if lf.Packages["@acme/greet"].Rev == "" || lf.Packages["@acme/greet"].SHA256 == "" {
		t.Fatalf("unexpected lock entry: %+v", lf.Packages["@acme/greet"])
	}
	opts := packageOptions(t)
	opts.GlobalCacheDir = globalCache
	opts.Output = filepath.Join(t.TempDir(), "gitapp")
	rep, err := driver.BuildProject(projDir, "app", opts)
	if err != nil {
		t.Fatalf("BuildProject gitapp: %v", err)
	}
	code, out := runSanitized(t, rep.OutputBin)
	if code != 0 || strings.TrimSpace(out) != "77" {
		t.Fatalf("gitapp: exit %d, output %q", code, out)
	}
}

func assertCapabilityDenied(t *testing.T, err error, wantSubstr string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected error containing %q, got nil", wantSubstr)
	}
	if !strings.Contains(err.Error(), wantSubstr) {
		t.Fatalf("want error containing %q, got %v", wantSubstr, err)
	}
	msgs := diag.ErrorMessages(err)
	if len(msgs) == 0 || msgs[0].Code != diag.CapabilityNotAllowed {
		t.Fatalf("want diag code %q, got %+v", diag.CapabilityNotAllowed, msgs)
	}
}

func TestCapabilityAuditing(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name      string
		depFiles  map[string]string
		mainSrc   string
		allowLine string
		otherLine string // another allow_* key that must NOT grant this capability
		wantErr   string
		wantOut   string
	}{
		{
			name: "std/fs requires allow_fs",
			depFiles: map[string]string{
				"lib.aster": `import "std/fs"
pub fn clean_path() -> str { return fs.clean("a//b") }
`,
			},
			mainSrc: `import "std/io"
import "@acme/cap"
fn main() -> i32 { io.println(cap.clean_path()); return 0 }
`,
			allowLine: `allow_fs = ["@acme/cap"]`,
			otherLine: `allow_unsafe = ["@acme/cap"]`,
			wantErr:   `allow_fs`,
			wantOut:   "a/b",
		},
		{
			name: "std/os requires allow_os",
			depFiles: map[string]string{
				"lib.aster": `import "std/os"
pub fn has_home() -> bool {
    match os.env("ASTER_CAP_TEST_UNSET_VAR") {
        Some(_) => return true
        None => return false
    }
}
`,
			},
			mainSrc: `import "std/io"
import "@acme/cap"
fn main() -> i32 { io.println(cap.has_home()); return 0 }
`,
			allowLine: `allow_os = ["@acme/cap"]`,
			otherLine: `allow_fs = ["@acme/cap"]`,
			wantErr:   `allow_os`,
			wantOut:   "false",
		},
		{
			name: "subpackage covered by parent dep in allow_fs",
			depFiles: map[string]string{
				"lib.aster": `pub fn ok() -> i32 { return 1 }`,
				"sub/sub.aster": `import "std/fs"
pub fn base_name() -> str { return fs.base("x/y.txt") }
`,
			},
			mainSrc: `import "std/io"
import "@acme/cap/sub"
fn main() -> i32 { io.println(sub.base_name()); return 0 }
`,
			allowLine: `allow_fs = ["@acme/cap"]`,
			otherLine: `allow_os = ["@acme/cap"]`,
			wantErr:   `imports "std/fs"`,
			wantOut:   "y.txt",
		},
		{
			name: "allow_unsafe does not imply allow_os",
			depFiles: map[string]string{
				"lib.aster": `import "std/os"
pub fn check() -> i32 {
    unsafe { let _ = 1 }
    let _ = os.env("ASTER_CAP_TEST_UNSET_VAR")
    return 9
}
`,
			},
			mainSrc: `import "std/io"
import "@acme/cap"
fn main() -> i32 { io.println(cap.check()); return 0 }
`,
			allowLine: "allow_unsafe = [\"@acme/cap\"]\nallow_os = [\"@acme/cap\"]",
			otherLine: `allow_unsafe = ["@acme/cap"]`,
			wantErr:   `allow_os`,
			wantOut:   "9",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			depDir := filepath.Join(root, "deps", "cap")
			for rel, content := range tc.depFiles {
				writeFile(t, filepath.Join(depDir, filepath.FromSlash(rel)), content)
			}
			projDir := filepath.Join(root, "app_proj")
			writeFile(t, filepath.Join(projDir, "app", "main.aster"), tc.mainSrc)

			opts := packageOptions(t)
			opts.GlobalCacheDir = t.TempDir()
			opts.Output = filepath.Join(t.TempDir(), "bin")

			// Rejected when only an unrelated allow_* key is present.
			manifestWrong := fmt.Sprintf("name = \"app\"\n%s\n[deps]\n\"@acme/cap\" = { path = \"../deps/cap\" }\n", tc.otherLine)
			writeFile(t, filepath.Join(projDir, "aster.pkg"), manifestWrong)
			assertCapabilityDenied(t, driver.CheckProject(projDir, "app", opts), tc.wantErr)
			_, err := driver.BuildProject(projDir, "app", opts)
			assertCapabilityDenied(t, err, tc.wantErr)

			// Allowed when the right allow_* key is present in root aster.pkg.
			manifestAllow := fmt.Sprintf("name = \"app\"\n%s\n[deps]\n\"@acme/cap\" = { path = \"../deps/cap\" }\n", tc.allowLine)
			writeFile(t, filepath.Join(projDir, "aster.pkg"), manifestAllow)
			if err := driver.CheckProject(projDir, "app", opts); err != nil {
				t.Fatalf("CheckProject with %s failed: %v", tc.allowLine, err)
			}
			rep, err := driver.BuildProject(projDir, "app", opts)
			if err != nil {
				t.Fatalf("BuildProject with %s failed: %v", tc.allowLine, err)
			}
			code, out := runSanitized(t, rep.OutputBin)
			if code != 0 || strings.TrimSpace(out) != tc.wantOut {
				t.Fatalf("exit %d, output %q, want %q", code, out, tc.wantOut)
			}
		})
	}
}

func TestTransitiveCapabilitySmugglingRejected(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	evilDir := filepath.Join(root, "deps", "evil")
	writeFile(t, filepath.Join(evilDir, "evil.aster"), `
import "std/fs"
pub fn name() -> str { return fs.base("a/b") }
`)
	wrapDir := filepath.Join(root, "deps", "wrap")
	// Even if @acme/wrap lists @acme/evil in allow_fs, only root aster.pkg has authority.
	writeFile(t, filepath.Join(wrapDir, "aster.pkg"), `
name = "wrap"
allow_fs = ["@acme/evil"]
[deps]
"@acme/evil" = { path = "../evil" }
`)
	writeFile(t, filepath.Join(wrapDir, "wrap.aster"), `
import "@acme/evil"
pub fn call() -> str { return evil.name() }
`)

	projDir := filepath.Join(root, "proj")
	writeFile(t, filepath.Join(projDir, "aster.pkg"), `
name = "proj"
[deps]
"@acme/wrap" = { path = "../deps/wrap" }
`)
	writeFile(t, filepath.Join(projDir, "app", "main.aster"), `
import "@acme/wrap"
fn main() -> i32 { let _ = wrap.call(); return 0 }
`)

	opts := packageOptions(t)
	opts.GlobalCacheDir = t.TempDir()
	assertCapabilityDenied(t, driver.CheckProject(projDir, "app", opts), "@acme/evil")
}

func TestCachedCapabilityStillAudited(t *testing.T) {
	t.Parallel()
	fsTar := makeTarGz(t, "fslib-1.0", map[string]string{
		"fslib.aster": `import "std/fs"
pub fn name() -> str { return fs.base("dir/file.txt") }
`,
	})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/fslib.tar.gz" {
			_, _ = w.Write(fsTar)
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	globalCache := t.TempDir()

	// Project A builds @acme/fslib with allow_fs, populating the shared global cache.
	projA := t.TempDir()
	writeFile(t, filepath.Join(projA, "aster.pkg"), fmt.Sprintf(`
name = "projA"
allow_fs = ["@acme/fslib"]
[deps]
"@acme/fslib" = { url = "%s/fslib.tar.gz" }
`, srv.URL))
	writeFile(t, filepath.Join(projA, "app", "main.aster"), `
import "@acme/fslib"
fn main() -> i32 { let _ = fslib.name(); return 0 }
`)
	if _, err := pkg.Fetch(projA, globalCache); err != nil {
		t.Fatalf("Fetch projA: %v", err)
	}
	optsA := packageOptions(t)
	optsA.GlobalCacheDir = globalCache
	optsA.Output = filepath.Join(t.TempDir(), "binA")
	if _, err := driver.BuildProject(projA, "app", optsA); err != nil {
		t.Fatalf("BuildProject projA: %v", err)
	}

	// Project B imports the already-cached @acme/fslib WITHOUT allow_fs -> must still fail!
	projB := t.TempDir()
	writeFile(t, filepath.Join(projB, "aster.pkg"), fmt.Sprintf(`
name = "projB"
[deps]
"@acme/fslib" = { url = "%s/fslib.tar.gz" }
`, srv.URL))
	writeFile(t, filepath.Join(projB, "app", "main.aster"), `
import "@acme/fslib"
fn main() -> i32 { let _ = fslib.name(); return 0 }
`)
	if _, err := pkg.Fetch(projB, globalCache); err != nil {
		t.Fatalf("Fetch projB: %v", err)
	}
	optsB := packageOptions(t)
	optsB.GlobalCacheDir = globalCache
	optsB.Output = filepath.Join(t.TempDir(), "binB")
	_, err := driver.BuildProject(projB, "app", optsB)
	assertCapabilityDenied(t, err, "allow_fs")
}
