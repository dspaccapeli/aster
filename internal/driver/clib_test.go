package driver_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"aster-lang/internal/driver"
)

// installCLib builds a static library and stubs pkg-config for "greet-1" and "libgreet" version 1.10.
// The returned function replaces greet_add's body, as upgrading the library would.
func installCLib(t *testing.T) (upgrade func(body string)) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "my libs")
	write := func(name, text string, perm os.FileMode) string {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), perm); err != nil {
			t.Fatal(err)
		}
		return path
	}
	write("greet.h", "#define GREET_BASE 40\nint greet_add(int a, int b);\n", 0644)
	write("greet-1.h", "#error explicit headers should disable guessing\n", 0644)
	write("other.h", "#define greet_base() 40\n", 0644)
	install := func(body string) {
		t.Helper()
		src := write("greet.c", "int greet_add(int a, int b) { "+body+" }\n", 0644)
		obj, lib := filepath.Join(dir, "greet.o"), filepath.Join(dir, "libgreet.a")
		if err := driver.CompileToObject(driver.ResolveCC(""), src, nil, nil, obj, false); err != nil {
			t.Fatal(err)
		}
		if out, err := exec.Command("ar", "rcs", lib, obj).CombinedOutput(); err != nil {
			t.Fatalf("ar: %v\n%s", err, out)
		}
	}
	install("return a + b;")
	escaped := strings.ReplaceAll(dir, " ", `\ `)
	write("bin/pkg-config", `#!/bin/sh
if [ -n "$ASTER_TEST_PKG_CONFIG_LOG" ]; then echo "$*" >> "$ASTER_TEST_PKG_CONFIG_LOG"; fi
case "$2" in
other) exit 0 ;; # header-only library in the same include directory
greet-1 | libgreet | "greet-1 >= 1.9" | "greet-1 < 2" | "greet-1 >= 1.9, greet-1 < 2") ;;
pthread) [ "$1" = --modversion ] || exit 1; echo 100; exit 0 ;; # broken dependencies
*) exit 1 ;;
esac
case "$1" in
--cflags) printf '%s %s %s\n' "${ASTER_TEST_INCLUDE_FLAG:--I}" '`+escaped+`' "${ASTER_TEST_CFLAGS:-}" ;;
--libs) echo '-L`+escaped+` -lgreet' ;;
--modversion) echo 1.10 ;;
*) exit 1 ;;
esac
`, 0755)
	t.Setenv("PATH", filepath.Join(dir, "bin")+string(os.PathListSeparator)+os.Getenv("PATH"))
	return install
}

// Both packages share a version constraint. The generated greet.h must not hide the installed one.
func TestLinkResolvesOncePerBuild(t *testing.T) {
	installCLib(t)
	log := filepath.Join(t.TempDir(), "queries")
	t.Setenv("ASTER_TEST_PKG_CONFIG_LOG", log)
	root := writeProject(t, map[string]string{
		"aster.pkg":       `link = [{ name = "greet-1 >= 1.9, < 2", headers = ["greet.h"] }]`,
		"greet/lib.aster": "pub extern \"C\" fn greet_add(a: i32, b: i32) -> i32\n",
		"app/main.aster":  "import \"greet\"\nfn main() -> i32 { unsafe { return greet.greet_add(1, -1) } }\n",
	})
	buildAndRunLinked(t, root)
	queries, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	const req = "greet-1 >= 1.9, greet-1 < 2\n"
	if string(queries) != "--cflags "+req+"--libs "+req {
		t.Fatalf("want one lookup with both version bounds for each flag set, got %s", queries)
	}
}

// other.h must be discovered, while including the guessed greet-1.h would fail.
func TestLinkHeaderOverrideIsPerLibrary(t *testing.T) {
	installCLib(t)
	const manifest = `link = ["other", { name = "greet-1", headers = ["greet.h"] }]`
	root := writeProject(t, map[string]string{"aster.pkg": manifest, "app/main.aster": greetMain})
	opts := packageOptions(t)
	opts.Output = filepath.Join(t.TempDir(), "app")
	if _, err := driver.BuildProject(root, "app", opts); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(opts.Output).CombinedOutput(); err != nil || string(out) != "42\n" {
		t.Fatalf("got %q, %v, want 42", out, err)
	}
	// Adding a second required header must invalidate the cached object.
	changed := strings.Replace(manifest, `"greet.h"`, `"greet.h", "missing-greet.h"`, 1)
	if err := os.WriteFile(filepath.Join(root, "aster.pkg"), []byte(changed), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := driver.BuildProject(root, "app", opts); err == nil || !strings.Contains(err.Error(), "missing-greet.h") {
		t.Fatalf("want the changed override to be read, got %v", err)
	}
}

func buildAndRunLinked(t *testing.T, root string) string {
	t.Helper()
	opts := packageOptions(t)
	opts.GlobalCacheDir = t.TempDir()
	opts.Output = filepath.Join(t.TempDir(), "app")
	if _, err := driver.BuildProject(root, "app", opts); err != nil {
		t.Fatalf("build: %v", err)
	}
	out, err := exec.Command(opts.Output).CombinedOutput()
	if err != nil {
		t.Fatalf("run: %v\n%s", err, out)
	}
	return string(out)
}

const greetManifest = `link = [{ name = "greet-1", headers = ["greet.h"] }]`

func TestSystemHeaderRequiresPrototype(t *testing.T) {
	installCLib(t)
	t.Setenv("ASTER_TEST_INCLUDE_FLAG", "-isystem")
	header := filepath.Join(filepath.Dir(strings.Split(os.Getenv("PATH"), string(os.PathListSeparator))[0]), "greet.h")
	for _, cc := range []string{"", "gcc"} {
		name := cc
		if name == "" {
			name = "default"
		} else if _, err := exec.LookPath(cc); err != nil {
			continue
		}
		t.Run(name, func(t *testing.T) {
			for _, tc := range []struct {
				name, header, decl, wantErr string
			}{
				{"missing prototype", "int greet_add();", `extern "C" fn greet_add(x: i32) -> i32`, "prototype"},
				{"missing prototype with zero arguments", "int greet_add();", `extern "C" fn greet_add() -> i32`, "prototype"},
				{"missing prototype with qualified result", "const int greet_add();", `extern "C" fn greet_add(x: i32) -> i32`, "prototype"},
				{"missing prototype with attribute", "int greet_add() __attribute__((noreturn));", `extern "C" fn greet_add(x: i32) -> i32`, "prototype"},
				{"wrong argument count", "int greet_add(int a, int b);", `extern "C" fn greet_add(x: i32) -> i32`, "too few arguments"},
				{"valid prototype", "int greet_add(int a, int b);", `extern "C" fn greet_add(a: i32, b: i32) -> i32`, ""},
			} {
				t.Run(tc.name, func(t *testing.T) {
					if err := os.WriteFile(header, []byte(tc.header+"\n"), 0644); err != nil {
						t.Fatal(err)
					}
					root := writeProject(t, map[string]string{
						"aster.pkg":      greetManifest,
						"app/main.aster": tc.decl + "\nfn main() -> i32 { return 0 }\n",
					})
					opts := packageOptions(t)
					opts.CC = cc
					opts.Output = filepath.Join(root, "program")
					_, err := driver.BuildProject(root, "app", opts)
					if tc.wantErr == "" {
						if err != nil {
							t.Fatal(err)
						}
					} else if err == nil || !strings.Contains(err.Error(), tc.wantErr) || !strings.Contains(err.Error(), "main.aster:1:") {
						t.Fatalf("want %q at the extern declaration, got %v", tc.wantErr, err)
					}
				})
			}
		})
	}
}

const greetMain = `import "std/io"
extern "C" fn greet_add(a: i32, b: i32) -> i32
extern "C" fn greet_base() -> i32
fn main() -> i32 {
    unsafe { io.println(greet_add(greet_base(), 2)) }
    return 0
}
`

const greetShim = "#include <greet.h>\nint greet_base(void) { return GREET_BASE; }\n"

// The library's flags reach both the linker and the package's companion C files, which include its header.
func TestLinkThroughPkgConfig(t *testing.T) {
	installCLib(t)
	root := writeProject(t, map[string]string{
		"aster.pkg":      greetManifest,
		"app/main.aster": greetMain,
		"app/shim.c":     greetShim,
		"app/shim.h":     "int greet_base(void);\n",
	})
	if out := buildAndRunLinked(t, root); out != "42\n" {
		t.Fatalf("got %q, want 42", out)
	}
}

// A header named after its library needs no mention.
func TestLinkFindsHeader(t *testing.T) {
	installCLib(t)
	root := writeProject(t, map[string]string{
		"aster.pkg":      "link = [\"libgreet\"]\n",
		"app/main.aster": greetMain,
		"app/shim.c":     greetShim,
		"app/shim.h":     "int greet_base(void);\n",
	})
	if out := buildAndRunLinked(t, root); out != "42\n" {
		t.Fatalf("got %q, want 42", out)
	}
}

// libm has no pkg-config entry, so it is linked by name. (On macOS it is part of the system library.)
func TestLinkByNameWithoutPkgConfigEntry(t *testing.T) {
	installCLib(t)
	root := writeProject(t, map[string]string{
		"aster.pkg": "name = \"app\"\nlink = [\"m\"]\n",
		"app/main.aster": `import "std/io"
extern "C" fn cos(x: f64) -> f64
fn cosine(x: f64) -> f64 { unsafe { return cos(x) } }
fn main() -> i32 {
    io.println(cosine(0.0))
    return 0
}
`,
	})
	if out := buildAndRunLinked(t, root); out != "1\n" {
		t.Fatalf("got %q, want 1", out)
	}
}

// A dependency's own aster.pkg names what it links. The project only has to allow it.
func TestLinkFromDependencyNeedsAllowUnsafe(t *testing.T) {
	installCLib(t)
	project := func(allow string) string {
		return writeProject(t, map[string]string{
			"aster.pkg":            allow + "[deps]\n\"@acme/greet\" = { path = \"deps/greet\" }\n",
			"deps/greet/aster.pkg": greetManifest,
			"deps/greet/greet.aster": `extern "C" fn greet_add(a: i32, b: i32) -> i32
pub fn add(a: i32, b: i32) -> i32 { unsafe { return greet_add(a, b) } }
`,
			"app/main.aster": `import "std/io"
import "@acme/greet"
fn main() -> i32 {
    io.println(greet.add(40, 2))
    return 0
}
`,
		})
	}
	err := driver.CheckProject(project(""), "app", packageOptions(t))
	if err == nil || !strings.Contains(err.Error(), `links C library "greet-1"`) {
		t.Fatalf("want an allow_unsafe error naming the library, got %v", err)
	}
	if out := buildAndRunLinked(t, project("allow_unsafe = [\"@acme/greet\"]\n")); out != "42\n" {
		t.Fatalf("got %q, want 42", out)
	}
}

// Adding `link` after a build that failed for want of it is enough: nothing stale is kept.
func TestMissingLinkHintAndRebuild(t *testing.T) {
	installCLib(t)
	root := writeProject(t, map[string]string{
		"aster.pkg":      "name = \"app\"\n",
		"app/greet.h":    "int greet_add(int a, int b);\n",
		"app/main.aster": strings.NewReplacer("greet_base()", "40", "extern \"C\" fn greet_base() -> i32\n", "").Replace(greetMain),
	})
	opts := packageOptions(t)
	opts.GlobalCacheDir = t.TempDir()
	opts.Output = filepath.Join(t.TempDir(), "app")
	_, err := driver.BuildProject(root, "app", opts)
	if err == nil || !strings.Contains(err.Error(), "name the library in aster.pkg") {
		t.Fatalf("want a hint about link, got %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "aster.pkg"), []byte(greetManifest), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := driver.BuildProject(root, "app", opts); err != nil {
		t.Fatalf("build with link: %v", err)
	}
	if rep, err := driver.BuildProject(root, "app", opts); err != nil || len(rep.Recompiled) != 0 {
		t.Fatalf("want a cached build, got %+v, %v", rep, err)
	}
}

func TestLinkVersionLimits(t *testing.T) {
	installCLib(t)
	cases := []struct{ name, link, wantErr string }{
		{"recent enough", "greet-1 >= 1.9", ""},
		{"upper bound only", "greet-1 < 2", ""},
		{"within both limits", "greet-1 >= 1.9, < 2", ""},
		{"too old", "greet-1 >= 2.0, < 3", "greet-1 >= 2.0, < 3 is needed, found 1.10"},
		{"too new", "greet-1 < 1.9", "greet-1 < 1.9 is needed, found 1.10"},
		{"unknown version", "m >= 1.0", "pkg-config does not know m"},
		{"broken dependency cannot bypass upper bound", "pthread < 2", "pthread < 2 is needed, found 100"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := writeProject(t, map[string]string{
				"aster.pkg":      strings.Replace(greetManifest, "greet-1", tc.link, 1),
				"app/main.aster": greetMain,
				"app/shim.c":     greetShim,
				"app/shim.h":     "int greet_base(void);\n",
			})
			if tc.wantErr == "" {
				if out := buildAndRunLinked(t, root); out != "42\n" {
					t.Fatalf("got %q, want 42", out)
				}
				return
			}
			opts := packageOptions(t)
			opts.GlobalCacheDir = t.TempDir()
			opts.Output = filepath.Join(t.TempDir(), "app")
			if _, err := driver.BuildProject(root, "app", opts); err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("want error containing %q, got %v", tc.wantErr, err)
			}
		})
	}
}

// The build cannot see that an installed library changed, so it must not take the program for up to date.
func TestUpgradedLibraryIsLinkedAgain(t *testing.T) {
	upgrade := installCLib(t)
	root := writeProject(t, map[string]string{
		"aster.pkg":      greetManifest,
		"app/main.aster": greetMain,
		"app/shim.c":     greetShim,
		"app/shim.h":     "int greet_base(void);\n",
	})
	opts := packageOptions(t)
	opts.GlobalCacheDir = t.TempDir()
	opts.Output = filepath.Join(t.TempDir(), "app")
	for _, step := range []struct{ body, want string }{{"return a + b;", "42\n"}, {"return a - b;", "38\n"}} {
		upgrade(step.body)
		if _, err := driver.BuildProject(root, "app", opts); err != nil {
			t.Fatal(err)
		}
		if out, err := exec.Command(opts.Output).CombinedOutput(); err != nil || string(out) != step.want {
			t.Fatalf("after %q: got %q, %v, want %q", step.body, out, err, step.want)
		}
	}
}

// Without pkg-config, the library's own .pc file says where it is and which version.
func TestLinkWithoutPkgConfig(t *testing.T) {
	installCLib(t)
	t.Cleanup(driver.HidePkgConfig())
	dir := filepath.Dir(strings.Split(os.Getenv("PATH"), string(os.PathListSeparator))[0])
	pcDir := t.TempDir()
	t.Setenv("PKG_CONFIG_PATH", "")
	t.Setenv("PKG_CONFIG_LIBDIR", pcDir)
	text := "dir=" + dir + "\nVersion: 1.10\nCflags: \"-I${dir}\"\nLibs: \"-L${dir}\" -lgreet\n"
	if err := os.WriteFile(filepath.Join(pcDir, "greet-1.pc"), []byte(text), 0644); err != nil {
		t.Fatal(err)
	}
	cases := []struct{ link, wantErr string }{
		{"greet-1", ""},
		{"greet-1 >= 1.9, < 2", ""},
		{"greet-1 >= 1.11", "greet-1 >= 1.11 is needed, found 1.10"},
		{"nosuchlib >= 1", "pkg-config is not installed, and there is no nosuchlib.pc in " + pcDir},
	}
	for _, tc := range cases {
		root := writeProject(t, map[string]string{
			"aster.pkg":      strings.Replace(greetManifest, "greet-1", tc.link, 1),
			"app/main.aster": greetMain,
			"app/shim.c":     greetShim,
			"app/shim.h":     "int greet_base(void);\n",
		})
		if tc.wantErr == "" {
			if out := buildAndRunLinked(t, root); out != "42\n" {
				t.Fatalf("%s: got %q, want 42", tc.link, out)
			}
			continue
		}
		opts := packageOptions(t)
		opts.GlobalCacheDir = t.TempDir()
		opts.Output = filepath.Join(t.TempDir(), "app")
		if _, err := driver.BuildProject(root, "app", opts); err == nil || !strings.Contains(err.Error(), tc.wantErr) {
			t.Fatalf("%s: want error containing %q, got %v", tc.link, tc.wantErr, err)
		}
	}
}

// A library that is missing altogether is named, with a way to install it. One that the linker finds by name is not.
func TestLibraryNotInstalled(t *testing.T) {
	installCLib(t)
	t.Setenv("PKG_CONFIG_PATH", "")
	t.Setenv("PKG_CONFIG_LIBDIR", t.TempDir())
	for _, hide := range []bool{false, true} {
		if hide {
			t.Cleanup(driver.HidePkgConfig())
		}
		for _, header := range []string{"", "int nosuch(int x);\n"} { // not even the header, and then only the header
			root := writeProject(t, map[string]string{
				"aster.pkg":      `link = ["m", "nosuchlib"]`,
				"app/main.aster": "extern \"C\" fn nosuch(x: i32) -> i32\nfn main() -> i32 { unsafe { return nosuch(1) } }\n",
				"app/nosuch.h":   header,
			})
			opts := packageOptions(t)
			opts.GlobalCacheDir = t.TempDir()
			opts.Output = filepath.Join(t.TempDir(), "app")
			_, err := driver.BuildProject(root, "app", opts)
			if err == nil || !strings.Contains(err.Error(), "the C library nosuchlib was not found on this machine") ||
				strings.Contains(err.Error(), "install pkg-config too") != hide {
				t.Fatalf("pkg-config hidden: %v, header %q: got %v", hide, header, err)
			}
		}
	}
}
