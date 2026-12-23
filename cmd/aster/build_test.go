package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Without -o, a package's program goes in the package's own directory. It is named after that directory, so one level
// up its name would be taken by the directory itself.
func TestBuildDirectoryDefaultOutput(t *testing.T) {
	needCC(t)
	bin, cache := standaloneAster(t), t.TempDir()
	for _, tc := range []struct {
		name, manifest string
		dir, target    string // where aster runs, and what it builds, both under the project
	}{
		{"from the project", "", ".", "app"},
		{"from its parent", "", "..", "demo/app"},
		{"from the package", "", "app", "."},
		{"in a project with aster.pkg", "name = \"demo\"\n", ".", "app"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			project := filepath.Join(t.TempDir(), "demo")
			writeFile(t, filepath.Join(project, "greet", "greet.aster"), `pub fn greeting() -> str { return "hi" }`)
			writeFile(t, filepath.Join(project, "app", "main.aster"), `import "std/io"
import "greet"

fn main() { io.println(greet.greeting()) }
`)
			if tc.manifest != "" {
				writeFile(t, filepath.Join(project, "aster.pkg"), tc.manifest)
			}
			program := filepath.Join(project, "app", "app")
			// The second build finds its own program there and replaces or keeps it.
			for range 2 {
				out, err := asterCmd(bin, filepath.Join(project, tc.dir), cache, "build", tc.target).CombinedOutput()
				if err != nil {
					t.Fatalf("aster build %s: %v\n%s", tc.target, err, out)
				}
				if !strings.Contains(string(out), filepath.Join("demo", "app", "app")+" in ") {
					t.Errorf("build did not say where the program is:\n%s", out)
				}
				if out, err := exec.Command(program).CombinedOutput(); err != nil || string(out) != "hi\n" {
					t.Fatalf("built program: %v\n%s", err, out)
				}
			}
		})
	}
}

// A program cannot replace a directory, whether -o or a file's name asks for it. The error says so, not the linker.
func TestBuildOutputIsDirectory(t *testing.T) {
	needCC(t)
	bin, cache, work := standaloneAster(t), t.TempDir(), t.TempDir()
	writeFile(t, filepath.Join(work, "app.aster"), "fn main() {}\n")
	writeFile(t, filepath.Join(work, "app", "keep.txt"), "kept")
	for _, args := range [][]string{{"build", "app.aster"}, {"build", "app.aster", "-o", "app"}} {
		out, err := asterCmd(bin, work, cache, args...).CombinedOutput()
		if err == nil || !strings.Contains(string(out), "is a directory") || !strings.Contains(string(out), "-o") ||
			strings.Contains(string(out), "linking failed") {
			t.Errorf("aster %s: %v\n%s", strings.Join(args, " "), err, out)
		}
	}
	if kept, err := os.ReadFile(filepath.Join(work, "app", "keep.txt")); err != nil || string(kept) != "kept" {
		t.Errorf("the directory changed: %q, %v", kept, err)
	}
}
