package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"aster-lang/internal/pkg"
)

// Exercise the first five minutes outside the checkout, using only the standalone binary.
func TestInitProjectWorkflow(t *testing.T) {
	needCC(t)
	bin, work, cache := standaloneAster(t), t.TempDir(), t.TempDir()
	project := filepath.Join(work, "hello")
	out, err := asterCmd(bin, work, cache, "init", "hello").CombinedOutput()
	if err != nil {
		t.Fatalf("aster init: %v\n%s", err, out)
	}
	for _, want := range []string{"cd", "hello", "aster run", "aster test", "aster build"} {
		if !strings.Contains(string(out), want) {
			t.Errorf("init did not print %q:\n%s", want, out)
		}
	}
	manifest, err := pkg.LoadManifest(project)
	if err != nil || manifest.Name != "hello" {
		t.Fatalf("manifest: %+v, %v", manifest, err)
	}
	ignore, err := os.ReadFile(filepath.Join(project, ".gitignore"))
	if err != nil || string(ignore) != ".aster-cache/\n/hello\n" {
		t.Fatalf("gitignore: %q, %v", ignore, err)
	}
	for _, cmd := range []string{"run", "test", "check", "build"} {
		out, err := asterCmd(bin, project, cache, cmd).CombinedOutput()
		if err != nil {
			t.Fatalf("aster %s: %v\n%s", cmd, err, out)
		}
		switch cmd {
		case "run":
			if string(out) != "Hello from Aster!\n5\n" {
				t.Fatalf("unexpected run output: %q", out)
			}
		case "test":
			if !strings.Contains(string(out), ":: adds (") || !strings.Contains(string(out), "ok    1 passed (") {
				t.Fatalf("generated test did not pass:\n%s", out)
			}
		}
	}
	out, err = exec.Command(filepath.Join(project, "hello")).CombinedOutput()
	if err != nil || string(out) != "Hello from Aster!\n5\n" {
		t.Fatalf("built program: %v\n%s", err, out)
	}

	// Verify default-target argument passthrough with a local package import.
	writeFile(t, filepath.Join(project, "greet", "greet.aster"), `pub fn greeting() -> str { return "hi" }`)
	writeFile(t, filepath.Join(project, "main.aster"), `import "std/io"
import "std/os"
import "greet"

fn main() {
    let args = os.args()
    io.println(greet.greeting())
    io.println(args[1])
    io.println(args[2])
}
`)
	out, err = asterCmd(bin, project, cache, "run", "--", "--flag", "arg1").CombinedOutput()
	if err != nil || string(out) != "hi\n--flag\narg1\n" {
		t.Fatalf("aster run -- args: %v\n%s", err, out)
	}
}

func TestInitCurrentDirectory(t *testing.T) {
	bin, cache := standaloneAster(t), t.TempDir()
	work := filepath.Join(t.TempDir(), "my-app")
	writeFile(t, filepath.Join(work, "README.md"), "existing file")
	out, err := asterCmd(bin, work, cache, "init").CombinedOutput()
	if err != nil {
		t.Fatalf("aster init: %v\n%s", err, out)
	}
	manifest, err := pkg.LoadManifest(work)
	if err != nil || manifest.Name != "my-app" {
		t.Fatalf("manifest: %+v, %v", manifest, err)
	}
	for file, want := range map[string]string{"README.md": "existing file", ".gitignore": ".aster-cache/\n/my_x2dapp\n"} {
		data, err := os.ReadFile(filepath.Join(work, file))
		if err != nil || string(data) != want {
			t.Errorf("%s: got %q, err %v, want %q", file, data, err, want)
		}
	}
}

func TestInitRefusesExistingFiles(t *testing.T) {
	bin, cache := standaloneAster(t), t.TempDir()
	for _, file := range []string{"aster.pkg", "main.aster", "main_test.aster", ".gitignore"} {
		t.Run(file, func(t *testing.T) {
			work := t.TempDir()
			project := filepath.Join(work, "hello")
			path := filepath.Join(project, file)
			writeFile(t, path, "keep me")
			out, err := asterCmd(bin, work, cache, "init", "hello").CombinedOutput()
			if err == nil || !strings.Contains(string(out), file) {
				t.Fatalf("expected error naming %s: %v\n%s", file, err, out)
			}
			entries, err := os.ReadDir(project)
			if err != nil || len(entries) != 1 || entries[0].Name() != file {
				t.Fatalf("init changed directory contents: %v, %v", entries, err)
			}
			data, err := os.ReadFile(path)
			if err != nil || string(data) != "keep me" {
				t.Fatalf("init changed existing file: %q, %v", data, err)
			}
		})
	}
}

func TestInitRejectsInvalidArgs(t *testing.T) {
	bin, work, cache := standaloneAster(t), t.TempDir(), t.TempDir()
	for _, args := range [][]string{{"init", "--bogus"}, {"init", "hello", "world"}} {
		out, err := asterCmd(bin, work, cache, args...).CombinedOutput()
		if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != 2 {
			t.Fatalf("aster %v: expected exit 2, got %v\n%s", args, err, out)
		}
	}
	entries, err := os.ReadDir(work)
	if err != nil || len(entries) != 0 {
		t.Fatalf("init changed directory contents: %v, %v", entries, err)
	}
}
