package driver_test

import (
	"debug/elf"
	"debug/macho"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"aster-lang/internal/driver"
)

func binarySymbols(t *testing.T, binPath string) []string {
	t.Helper()
	var names []string
	if runtime.GOOS == "darwin" {
		f, err := macho.Open(binPath)
		if err != nil {
			t.Fatalf("macho.Open(%s): %v", binPath, err)
		}
		defer f.Close()
		if f.Symtab != nil {
			for _, sym := range f.Symtab.Syms {
				names = append(names, sym.Name)
			}
		}
		return names
	}
	f, err := elf.Open(binPath)
	if err != nil {
		t.Fatalf("elf.Open(%s): %v", binPath, err)
	}
	defer f.Close()
	if syms, err := f.Symbols(); err == nil {
		for _, sym := range syms {
			names = append(names, sym.Name)
		}
	}
	if syms, err := f.DynamicSymbols(); err == nil {
		for _, sym := range syms {
			names = append(names, sym.Name)
		}
	}
	return names
}

// TestMinimalBinaryExcludesTaskAndNet verifies Option 1's core modularity guarantee:
// a program that only uses std/io or std/thread+std/sync never compiles or links @aster/task or @aster/net.
func TestMinimalBinaryExcludesTaskAndNet(t *testing.T) {
	cases := []struct {
		name      string
		src       string
		wantOut   string
		forbidSym []string
	}{
		{
			name: "io only",
			src: `import "std/io"
fn main() -> i32 {
    io.println("hello")
    return 0
}
`,
			wantOut:   "hello\n",
			forbidSym: []string{"aster_task_spawn_any", "aster_net_listen", "aster_mutex_new", "aster_thread_spawn_any"},
		},
		{
			name: "thread and sync without task",
			src: `import "std/io"
import "std/sync"
import "std/thread"
fn main() -> i32 {
    let m = sync.Mutex<i32>.new(10)
    let m2 = m.clone()
    let h = thread.spawn([sink m2] || {
        m2.lock(|v| { v += 32 })
        return 0
    })
    let _ = h.join()
    let ans = m.lock(|v| v)
    io.println(ans)
    return 0
}
`,
			wantOut:   "42\n",
			forbidSym: []string{"aster_task_spawn_any", "aster_net_listen"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := writeProject(t, map[string]string{"app/main.aster": tc.src})
			opts := packageOptions(t)
			opts.Output = filepath.Join(root, "app_bin")
			if _, err := driver.BuildProject(root, "app", opts); err != nil {
				t.Fatalf("build failed: %v", err)
			}
			out, err := exec.Command(opts.Output).CombinedOutput()
			if err != nil || string(out) != tc.wantOut {
				t.Fatalf("run: err=%v out=%q want=%q", err, string(out), tc.wantOut)
			}
			symText := strings.Join(binarySymbols(t, opts.Output), "\n")
			for _, forbid := range tc.forbidSym {
				if strings.Contains(symText, forbid) {
					t.Errorf("binary unexpectedly contains symbol %q", forbid)
				}
			}
		})
	}
}

// An Aster function's name in C is its own, whatever its package and the C code around it are called.
func TestFunctionNamesInCDoNotClash(t *testing.T) {
	for _, tc := range []struct {
		name  string
		files map[string]string
	}{
		{"the package's own C file", map[string]string{
			"task/task.aster": "extern \"C\" fn aster_task_yield() -> i32\npub fn yield() -> i32 { unsafe { return aster_task_yield() } }\n",
			"task/task.c":     "#include <runtime.h>\nint32_t aster_task_yield(void) { return 0; }\n",
			"app/main.aster":  "import \"task\"\nfn main() -> i32 { return task.yield() }\n",
		}},
		{"the runtime", map[string]string{
			"str/str.aster":  "pub fn retain(x: i32) -> i32 { return x }\n",
			"app/main.aster": "import \"str\"\nfn main() -> i32 { return str.retain(0) }\n",
		}},
		{"a package inside another", map[string]string{
			"a/a.aster":      "pub fn sb_c() -> i32 { return 1 }\n",
			"a/b/b.aster":    "pub fn c() -> i32 { return 2 }\n",
			"app/main.aster": "import \"a\"\nimport \"a/b\"\nfn main() -> i32 { return a.sb_c() + b.c() - 3 }\n",
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := writeProject(t, tc.files)
			opts := packageOptions(t)
			opts.Output = filepath.Join(root, "app_bin")
			if _, err := driver.BuildProject(root, "app", opts); err != nil {
				t.Fatalf("build: %v", err)
			}
			if out, err := exec.Command(opts.Output).CombinedOutput(); err != nil {
				t.Fatalf("run: %v\n%s", err, out)
			}
		})
	}
}

// TestPackageCompanionCFileAndIncrementalCache verifies that any package (not just std/*) can ship
// companion .c/.h files, and editing a package's .c file rebuilds only that package.
func TestPackageCompanionCFileAndIncrementalCache(t *testing.T) {
	root := writeProject(t, map[string]string{
		"cwrap/cwrap.aster": `extern "C" fn aster_cwrap_native_add(inout a: i32, b: i32)
pub fn add(a: i32, b: i32) -> i32 {
    var result = a
    unsafe { aster_cwrap_native_add(inout result, b) }
    return result
}
`,
		"cwrap/cwrap.c": `#include <runtime.h>
void aster_cwrap_native_add(int32_t* a, int32_t b) { *a += b; }
`,
		"app/main.aster": `import "cwrap"
import "std/io"
extern "C" fn abs(n: i32) -> i32
fn main() -> i32 {
    unsafe { io.println(abs(cwrap.add(20, 22))) }
    return 0
}
`,
	})

	opts := packageOptions(t)
	opts.Output = filepath.Join(root, "app_bin")
	rep1, err := driver.BuildProject(root, "app", opts)
	if err != nil {
		t.Fatalf("first build: %v", err)
	}
	if len(rep1.Recompiled) == 0 {
		t.Fatal("expected first build to compile packages")
	}
	out, err := exec.Command(opts.Output).CombinedOutput()
	if err != nil || string(out) != "42\n" {
		t.Fatalf("first run: err=%v out=%q want 42", err, string(out))
	}

	// Second build with nothing changed must be fully cached.
	rep2, err := driver.BuildProject(root, "app", opts)
	if err != nil {
		t.Fatalf("second build: %v", err)
	}
	if len(rep2.Recompiled) != 0 {
		t.Fatalf("expected second build to be cached, recompiled: %v", rep2.Recompiled)
	}

	// Editing cwrap/cwrap.c must recompile ONLY cwrap (not app or std/*).
	if err := os.WriteFile(filepath.Join(root, "cwrap", "cwrap.c"), []byte(`#include <runtime.h>
void aster_cwrap_native_add(int32_t* a, int32_t b) { *a += b + 100; }
`), 0644); err != nil {
		t.Fatal(err)
	}
	rep3, err := driver.BuildProject(root, "app", opts)
	if err != nil {
		t.Fatalf("third build: %v", err)
	}
	if len(rep3.Recompiled) != 1 || rep3.Recompiled[0] != "cwrap" {
		t.Fatalf("expected only cwrap to recompile, got %v", rep3.Recompiled)
	}
	out, err = exec.Command(opts.Output).CombinedOutput()
	if err != nil || string(out) != "142\n" {
		t.Fatalf("third run: err=%v out=%q want 142", err, string(out))
	}
}
