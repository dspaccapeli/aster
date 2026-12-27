package tests

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"aster-lang/internal/driver"
)

// buildProjectAndRun writes appSrc as package `app`, builds it against the repo's std/ and
// runtime/, runs it, and returns the exit code with stdout and stderr captured separately.
func buildProjectAndRun(t *testing.T, appSrc string) (int, string, string) {
	t.Helper()
	root := t.TempDir()
	rtDir, _ := filepath.Abs("../runtime")
	stdDir, _ := filepath.Abs("../std")
	appDir := filepath.Join(root, "app")
	if err := os.MkdirAll(appDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(appDir, "main.aster"), []byte(appSrc), 0644); err != nil {
		t.Fatal(err)
	}
	outBin := filepath.Join(root, "app_bin")
	if _, err := driver.BuildProject(root, "app", driver.Options{
		RuntimeDir: rtDir,
		StdDir:     stdDir,
		Output:     outBin,
	}); err != nil {
		t.Fatalf("BuildProject failed:\n%v", err)
	}

	cmd := exec.Command(outBin)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	code := 0
	if err := cmd.Run(); err != nil {
		exitErr, ok := err.(*exec.ExitError)
		if !ok {
			t.Fatalf("run failed: %v", err)
		}
		code = exitErr.ExitCode()
	}
	return code, stdout.String(), stderr.String()
}

func TestStdIoPrintFunctions(t *testing.T) {
	t.Parallel()
	src := `
import "std/core"
import "std/io"

@copy
struct Point {
    x: i32,
    y: f64,
}

impl core.Display for Point {
    fn write(self, inout b: core.Builder) {
        b.push("(")
        b.push(self.x)
        b.push(", ")
        b.push(self.y)
        b.push(")")
    }
}

fn main() -> i32 {
    io.println("hello, héllo")
    io.print("a")
    io.print("b")
    io.println("")
    io.println(-42)
    io.print(9000000000 as i64)
    io.println("")
    io.println(7)
    io.print(true)
    io.print(" ")
    io.println(false)
    io.println(Point { x: -3, y: 0.25 })
    io.println(Option.Some(Point { x: 1, y: 2.0 }))
    let none: Option<i32> = Option.None
    io.println(none)
    io.println(18446744073709551615 as u64)
    io.println(0.1 as f32)
    io.eprintln("to stderr")
    io.flush()
    return 0
}
`
	code, stdout, stderr := buildProjectAndRun(t, src)
	if code != 0 {
		t.Fatalf("expected exit 0, got %d (stderr=%q)", code, stderr)
	}
	want := "hello, héllo\nab\n-42\n9000000000\n7\ntrue false\n(-3, 0.25)\nSome((1, 2))\nNone\n18446744073709551615\n0.1\n"
	if stdout != want {
		t.Fatalf("stdout mismatch:\n got: %q\nwant: %q", stdout, want)
	}
	if stderr != "to stderr\n" {
		t.Fatalf("expected stderr %q, got %q", "to stderr\n", stderr)
	}
}

func TestStdIoLinesNotInterleavedAcrossThreads(t *testing.T) {
	t.Parallel()
	src := `
import "std/io"
import "std/thread"

struct Tag {
    which: i32,
}

fn worker(sink t: Tag) -> i32 {
    for i in 0..200 {
        if t.which == 0 {
            io.println("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
        } else {
            io.println("bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb")
        }
    }
    return 0
}

fn main() -> i32 {
    let h1 = thread.spawn(|| worker(Tag { which: 0 }))
    let h2 = thread.spawn(|| worker(Tag { which: 1 }))
    let _ = h1.join()
    let _ = h2.join()
    return 0
}
`
	code, stdout, stderr := buildProjectAndRun(t, src)
	if code != 0 {
		t.Fatalf("expected exit 0, got %d (stderr=%q)", code, stderr)
	}
	lines := strings.Split(strings.TrimSuffix(stdout, "\n"), "\n")
	if len(lines) != 400 {
		t.Fatalf("expected 400 lines, got %d", len(lines))
	}
	a := strings.Repeat("a", 40)
	b := strings.Repeat("b", 40)
	for i, l := range lines {
		if l != a && l != b {
			t.Fatalf("line %d is interleaved or corrupt: %q", i, l)
		}
	}
}

func TestStdMemBufferAndRawAlloc(t *testing.T) {
	t.Parallel()
	src := `
import "std/mem"

fn main() -> i32 {
    // Raw layer: allocate, fill, read back, free.
    unsafe {
        let p = mem.alloc_zeroed(16)
        mem.fill(p, 3, 16)
        mem.free(p)
    }

    // Owned layer: Buffer is zero-initialized, bounds-checked, and freed by Drop.
    var b = mem.new_buffer(4)
    b.set(0, 10)
    b.set(1, 20)
    b.set(3, 5)
    b.resize(8)          // keeps the first 4 bytes, zero-fills the rest
    b.set(7, 7)

    var other = mem.new_buffer(2)
    other.fill(1)
    b.copy_from(other)   // b[0] and b[1] become 1

    // 1 + 1 + 5 + 7 + 0 (zero-filled b[5]) = 14, plus len() == 8 -> 22
    let sum = (b.get(0) as i32) + (b.get(1) as i32) + (b.get(3) as i32) + (b.get(7) as i32) + (b.get(5) as i32)
    return sum + (b.len() as i32) + 20
}
`
	code, _, stderr := buildProjectAndRun(t, src)
	if code != 42 {
		t.Fatalf("expected exit 42, got %d (stderr=%q)", code, stderr)
	}
}

func TestStdMemBufferBoundsPanic(t *testing.T) {
	t.Parallel()
	src := `
import "std/mem"

fn main() -> i32 {
    let b = mem.new_buffer(4)
    return b.get(100) as i32
}
`
	code, _, stderr := buildProjectAndRun(t, src)
	if code == 0 {
		t.Fatalf("expected abort on out-of-bounds Buffer.get, got exit 0")
	}
	if !strings.Contains(stderr, "Buffer index out of bounds") {
		t.Fatalf("expected bounds panic message, got stderr=%q", stderr)
	}
}
