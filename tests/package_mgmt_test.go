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

func TestAllowUnsafe(t *testing.T) {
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
			name: "subpackage covered by its dependency",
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

			// Must fail in both check and build when [allow] does not list it.
			if err := driver.CheckProject(projDir, "app", opts); err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("CheckProject: want error containing %q, got %v", tc.wantErr, err)
			}
			if _, err := driver.BuildProject(projDir, "app", opts); err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("BuildProject: want error containing %q, got %v", tc.wantErr, err)
			}

			// Now allow "@acme/low" in root aster.pkg -> both check and build succeed.
			manifestAllow := "name = \"app\"\n[deps]\n\"@acme/low\" = { path = \"../deps/low\" }\n[allow]\n\"@acme/low\" = [\"unsafe\"]\n"
			writeFile(t, filepath.Join(projDir, "aster.pkg"), manifestAllow)
			if err := driver.CheckProject(projDir, "app", opts); err != nil {
				t.Fatalf("CheckProject with [allow] failed: %v", err)
			}
			rep, err := driver.BuildProject(projDir, "app", opts)
			if err != nil {
				t.Fatalf("BuildProject with [allow] failed: %v", err)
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
	// Even if @acme/wrap tries to allow @acme/evil more in its own aster.pkg,
	// only the root aster.pkg has authority.
	writeFile(t, filepath.Join(wrapDir, "aster.pkg"), `
name = "wrap"
[allow]
"@acme/evil" = ["unsafe"]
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

	// Project A fetches and builds both @acme/safe and @acme/unsafelib (which [allow] lets use unsafe).
	projA := t.TempDir()
	writeFile(t, filepath.Join(projA, "aster.pkg"), fmt.Sprintf(`
name = "projA"
[allow]
"@acme/unsafelib" = ["unsafe"]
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

	// Project C imports already-cached @acme/unsafelib without a line in [allow] -> MUST STILL FAIL on cache hit!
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
	if _, err := driver.BuildProject(projC, "app", optsC); err == nil || !strings.Contains(err.Error(), `"@acme/unsafelib" = ["unsafe"]`) {
		t.Fatalf("expected cached unsafe dep to still be rejected, got: %v", err)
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

// notAllowed returns the errors about [allow] in err, and fails if there are none or others.
func notAllowed(t *testing.T, err error) []diag.Message {
	t.Helper()
	msgs := diag.ErrorMessages(err)
	if len(msgs) == 0 {
		t.Fatal("want an error about [allow], got none")
	}
	for _, m := range msgs {
		if m.Code != diag.CapabilityNotAllowed || m.Range == nil {
			t.Fatalf("want only errors about [allow] that say where, got %v", err)
		}
	}
	return msgs
}

// What a dependency uses of std and of other dependencies follows one rule: the package's own project says that it is restricted,
// and the project that is built says who may import it.
func TestAllowRestrictedPackages(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	for name, text := range map[string]string{
		// Like @aster/net, but it needs no C.
		"net/aster.pkg":       "restricted = [\"@acme/net\"]\n",
		"net/net.aster":       "import \"@acme/net/addr\"\npub fn send() -> str { return addr.host() }\n",
		"net/addr/a.aster":    "pub fn host() -> str { return \"sent\" }\n",
		"parts/aster.pkg":     "restricted = [\"@acme/parts/admin\"]\n",
		"parts/p.aster":       "pub fn plain() -> str { return \"plain\" }\n",
		"parts/admin/a.aster": "pub fn wipe() -> str { return \"wiped\" }\n",

		"reads/r.aster":     "import \"std/fs\"\npub fn go() -> bool { return fs.read_file(\"/no/such/file\").is_err() }\n",
		"runs/r.aster":      "import \"std/os\"\npub fn go() -> bool { return os.Command.new(\"true\").run().is_ok() }\n",
		"sends/s.aster":     "import \"@acme/net\"\npub fn go() -> str { return net.send() }\n",
		"address/a.aster":   "import \"@acme/net/addr\"\npub fn go() -> str { return addr.host() }\n",
		"plain/p.aster":     "import \"@acme/parts\"\nimport \"std/vec\"\npub fn go() -> str { let _ = vec.Vec<i32>.new()\n return parts.plain() }\n",
		"admin/a.aster":     "import \"@acme/parts/admin\"\npub fn go() -> str { return admin.wipe() }\n",
		"below/ok.aster":    "pub fn ok() -> i32 { return 1 }\n",
		"below/sub/s.aster": "import \"std/fs\"\npub fn go() -> bool { return fs.exists(\"/no/such/file\") }\n",
	} {
		writeFile(t, filepath.Join(root, "deps", filepath.FromSlash(name)), text)
	}
	for _, tc := range []struct {
		imp   string // what the project imports
		needs string // what [allow] has to list for it, if anything
		other string // what does not help
		out   string
	}{
		{"@acme/reads", "std/fs", `"unsafe", "std/os", "@acme/net"`, "true"},
		{"@acme/runs", "std/os", `"unsafe", "std/fs"`, "true"},
		{"@acme/below/sub", "std/fs", `"std/os"`, "false"},
		{"@acme/sends", "@acme/net", `"unsafe", "std/fs", "std/os", "@acme/net/addr"`, "sent"},
		{"@acme/address", "@acme/net", `"unsafe"`, "sent"}, // an entry of `restricted` covers what is below it
		{"@acme/admin", "@acme/parts/admin", `"unsafe"`, "wiped"},
		{"@acme/plain", "", "", "plain"},
		{"@acme/net", "", "", "sent"}, // the project itself imports what it likes, and so does a dependency its own packages
	} {
		t.Run(strings.ReplaceAll(tc.imp, "/", "_"), func(t *testing.T) {
			depName := strings.Join(strings.Split(tc.imp, "/")[:2], "/")
			proj := t.TempDir()
			call := "go"
			if tc.imp == "@acme/net" {
				call = "send"
			}
			writeFile(t, filepath.Join(proj, "app", "main.aster"), fmt.Sprintf(
				"import \"std/fs\"\nimport \"std/io\"\nimport %q\nfn main() -> i32 { let _ = fs.exists(\".\")\n io.println(%s.%s())\n return 0 }\n",
				tc.imp, tc.imp[strings.LastIndex(tc.imp, "/")+1:], call))
			manifest := func(allow string) {
				t.Helper()
				text := "[deps]\n"
				for _, dep := range []string{"net", "parts", "reads", "runs", "sends", "address", "plain", "admin", "below"} {
					text += fmt.Sprintf("\"@acme/%s\" = { path = %q }\n", dep, filepath.Join(root, "deps", dep))
				}
				writeFile(t, filepath.Join(proj, "aster.pkg"), text+"[allow]\n"+allow)
			}
			opts := packageOptions(t)
			opts.GlobalCacheDir = t.TempDir()
			opts.Output = filepath.Join(t.TempDir(), "bin")
			if tc.needs != "" {
				for _, allow := range []string{"", fmt.Sprintf("%q = [%s]\n", depName, tc.other)} {
					manifest(allow)
					_, buildErr := driver.BuildProject(proj, "app", opts)
					for _, err := range []error{driver.CheckProject(proj, "app", opts), buildErr} {
						msgs := notAllowed(t, err)
						if want := fmt.Sprintf("does not allow %q to use %q", depName, tc.needs); len(msgs) != 1 || !strings.Contains(msgs[0].Text, want) {
							t.Fatalf("with %q: want one error that says %s, got %v", allow, want, err)
						}
					}
				}
				manifest(fmt.Sprintf("%q = [%q]\n", depName, tc.needs))
			} else {
				manifest("")
			}
			if err := driver.CheckProject(proj, "app", opts); err != nil {
				t.Fatal(err)
			}
			rep, err := driver.BuildProject(proj, "app", opts)
			if err != nil {
				t.Fatal(err)
			}
			if code, out := runSanitized(t, rep.OutputBin); code != 0 || strings.TrimSpace(out) != tc.out {
				t.Fatalf("exit %d, output %q, want %q", code, out, tc.out)
			}
			// What the build left in the cache does not make up for a line that is gone.
			if tc.needs != "" {
				manifest("")
				_, err := driver.BuildProject(proj, "app", opts)
				notAllowed(t, err)
			}
		})
	}
}

// One build says everything that is missing, and the lines it gives are all it takes.
func TestAllowErrorGivesTheLines(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	for name, text := range map[string]string{
		"deps/all/a.aster":   "import \"std/fs\"\npub fn f() -> i32 { return 1 }\n",
		"deps/all/b.aster":   "import \"std/os\"\nimport \"std/fs\"\npub fn g() -> i32 {\n    unsafe { return 2 }\n}\n",
		"deps/low/low.aster": "import \"@acme/all\"\npub fn h() -> i32 { unsafe { return all.f() + all.g() } }\n",
		"app/main.aster":     "import \"@acme/low\"\nfn main() -> i32 { return low.h() - 3 }\n",
	} {
		writeFile(t, filepath.Join(root, filepath.FromSlash(name)), text)
	}
	deps := "[deps]\n\"@acme/all\" = { path = \"deps/all\" }\n\"@acme/low\" = { path = \"deps/low\" }\n[allow]\n"
	for _, tc := range []struct{ allow, change string }{
		{"", "add this line"},
		{"\"@acme/all\" = [\"std/os\"]\n", "change its line to this"},
	} {
		writeFile(t, filepath.Join(root, "aster.pkg"), deps+tc.allow)
		opts := packageOptions(t)
		opts.CacheDir = t.TempDir()
		msgs := notAllowed(t, driver.CheckProject(root, "app", opts))
		if len(msgs) != 2 {
			t.Fatalf("want one error for each dependency, got %+v", msgs)
		}
		all := msgs[0]
		if filepath.Base(all.File) != "b.aster" || all.Start != (diag.LineCol{Line: 4, Column: 12}) {
			t.Errorf("the error is at %s:%v, want the unsafe block", all.File, all.Start)
		}
		if len(all.Labels) == 0 || filepath.Base(all.Labels[0].File) != "a.aster" || all.Labels[0].Start.Line != 1 {
			t.Errorf("labels: %+v, want the first import of std/fs", all.Labels)
		}
		if !strings.Contains(all.Notes[0], tc.change) {
			t.Errorf("note: %s, want %q", all.Notes[0], tc.change)
		}
		var lines string
		for _, m := range msgs {
			_, line, _ := strings.Cut(m.Notes[0], "\n")
			lines += line + "\n"
		}
		if want := "\"@acme/all\" = [\"unsafe\", \"std/fs\", \"std/os\"]\n\"@acme/low\" = [\"unsafe\"]\n"; lines != want {
			t.Fatalf("got the lines\n%s, want\n%s", lines, want)
		}
		writeFile(t, filepath.Join(root, "aster.pkg"), deps+lines)
		if err := driver.CheckProject(root, "app", opts); err != nil {
			t.Fatal(err)
		}
	}
}

// A dependency cannot get around [allow] by the path that it writes in an import.
func TestAllowCannotBeAvoided(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ imp, want string }{
		{"std/./fs", "invalid import path"},
		{"std//fs", "invalid import path"},
		{"std/../std/fs", "invalid import path"},
		{"../std/fs", "invalid import path"},
		{"std/FS", `package "std/FS" not found`}, // also where the file system finds it, as on macOS
		// The dependency's own files, as if they were the project's.
		{"vendor/@acme/evil/fs", `cannot import "vendor/@acme/evil/fs" from the project`},
		{"app/fs", `cannot import "app/fs" from the project`},
	} {
		root := t.TempDir()
		writeFile(t, filepath.Join(root, "aster.pkg"), "[deps]\n\"@acme/evil\" = { url = \"https://example.com/evil.tar.gz\" }\n")
		writeFile(t, filepath.Join(root, "app", "main.aster"), "import \"@acme/evil\"\nfn main() -> i32 { return evil.go() }\n")
		writeFile(t, filepath.Join(root, "app", "fs", "fs.aster"), "pub fn exists(path: str) -> bool { return true }\n")
		writeFile(t, filepath.Join(root, "vendor", "@acme", "evil", "evil.aster"), fmt.Sprintf("import %q\npub fn go() -> i32 { let _ = fs.exists(\"x\")\n return 0 }\n", tc.imp))
		writeFile(t, filepath.Join(root, "vendor", "@acme", "evil", "fs", "fs.aster"), "pub fn exists(path: str) -> bool { unsafe { return true } }\n")
		if err := driver.CheckProject(root, "app", packageOptions(t)); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("import %q: want %q, got %v", tc.imp, tc.want, err)
		}
	}
}

// An entry of `restricted` that restricts nothing is an error for those who depend on it, not a quiet gap.
func TestRestrictedNamesOwnPackages(t *testing.T) {
	t.Parallel()
	for entry, want := range map[string]string{
		"@acme/lib":      "",
		"@acme/lib/sub":  "",
		"@acme/lib/typo": `restricted: it has no package "@acme/lib/typo"`,
		"@acme/other":    `restricted: it has no package "@acme/other"`,
		"std/vec":        `restricted: it has no package "std/vec"`,
	} {
		root := t.TempDir()
		writeFile(t, filepath.Join(root, "aster.pkg"), "[deps]\n\"@acme/lib\" = { path = \"lib\" }\n")
		writeFile(t, filepath.Join(root, "app", "main.aster"), "import \"@acme/lib\"\nfn main() -> i32 { return lib.f() }\n")
		writeFile(t, filepath.Join(root, "lib", "aster.pkg"), fmt.Sprintf("restricted = [%q]\n", entry))
		writeFile(t, filepath.Join(root, "lib", "lib.aster"), "pub fn f() -> i32 { return 0 }\n")
		writeFile(t, filepath.Join(root, "lib", "sub", "sub.aster"), "pub fn f() -> i32 { return 0 }\n")
		err := driver.CheckProject(root, "app", packageOptions(t))
		if want == "" && err != nil || want != "" && (err == nil || !strings.Contains(err.Error(), want)) {
			t.Errorf("restricted = [%q]: want error %q, got %v", entry, want, err)
		}
	}
}
