package driver_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"aster-lang/internal/driver"
)

func buildAndRun(t *testing.T, src string) (int, string) {
	t.Helper()
	tmpDir := t.TempDir()
	srcPath := filepath.Join(tmpDir, "test.aster")
	if err := os.WriteFile(srcPath, []byte(src), 0644); err != nil {
		t.Fatalf("write source: %v", err)
	}
	binPath := filepath.Join(tmpDir, "app")
	rtDir, err := filepath.Abs("../../runtime")
	if err != nil {
		t.Fatalf("abs runtime: %v", err)
	}
	if _, err := driver.BuildFile(srcPath, driver.Options{
		RuntimeDir: rtDir,
		Output:     binPath,
	}); err != nil {
		t.Fatalf("BuildFile failed:\n%v", err)
	}

	cmd := exec.Command(binPath)
	out, err := cmd.CombinedOutput()
	code := 0
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			code = exitErr.ExitCode()
		} else {
			t.Fatalf("run binary: %v", err)
		}
	}
	return code, string(out)
}

func TestExampleHello(t *testing.T) {
	for _, tc := range []struct {
		file string
		code int
	}{
		{"hello.aster", 0},
		{"c_interop/hello.aster", 42},
	} {
		t.Run(tc.file, func(t *testing.T) {
			rtDir, _ := filepath.Abs("../../runtime")
			helloPath, _ := filepath.Abs(filepath.Join("../../examples", tc.file))
			binPath := filepath.Join(t.TempDir(), "hello")
			if _, err := driver.BuildFile(helloPath, driver.Options{RuntimeDir: rtDir, Output: binPath}); err != nil {
				t.Fatalf("BuildFile(%s) failed:\n%v", tc.file, err)
			}
			cmd := exec.Command(binPath)
			out, err := cmd.CombinedOutput()
			if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != tc.code {
				t.Fatalf("expected exit code %d, got err=%v output=%q", tc.code, err, out)
			}
			if strings.TrimSpace(string(out)) != "Hello from Aster!" {
				t.Fatalf("unexpected stdout: %q", out)
			}
		})
	}
}

func TestFibonacciAndControlFlow(t *testing.T) {
	src := `
/* nested /* block */ comment */
fn fib(n: i32) -> i32 {
    if n <= 1 {
        return n
    } else if n == 2 {
        return 1
    } else {
        return fib(n - 1) + fib(n - 2)
    }
}

fn main() -> i32 {
    let ok = !(false) && (true || false)
    if ok {
        return fib(10)
    }
    return 0
}
`
	code, _ := buildAndRun(t, src)
	if code != 55 {
		t.Fatalf("expected fib(10) == 55, got %d", code)
	}
}
