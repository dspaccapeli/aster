package tests

import (
	"bufio"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const fileLockHelperProgram = `
import "std/core"
import "std/fs"
import "std/io"
import "std/os"

fn run(mode: str, path: str) -> Result<i32, fs.Error> {
    if mode == "hold" {
        var f = fs.open(path)?
        f.lock()?
        io.println("locked")
        io.flush()
        let _ = io.read_line()
        core.drop(sink f)
        io.println("dropped")
        io.flush()
        let _ = io.read_line()
        return Result.Ok(0)
    }
    if mode == "wait" {
        var f = fs.open(path)?
        f.lock()?
        io.println("acquired")
        io.flush()
        return Result.Ok(0)
    }
    if mode == "try" {
        var f = fs.open(path)?
        if f.try_lock()? {
            io.println("acquired")
        } else {
            io.println("busy")
        }
        io.flush()
        return Result.Ok(0)
    }
    return Result.Ok(2)
}

fn main() -> i32 {
    let argv = os.args()
    if argv.len() < 3 {
        return 1
    }
    match run(argv[1], argv[2]) {
        Result.Ok(code) => return code
        Result.Err(e) => {
            io.eprintln(e)
            return 3
        }
    }
}
`

func readLineWithTimeout(t *testing.T, r *bufio.Reader, timeout time.Duration) string {
	t.Helper()
	type res struct {
		line string
		err  error
	}
	ch := make(chan res, 1)
	go func() {
		line, err := r.ReadString('\n')
		ch <- res{line, err}
	}()
	select {
	case got := <-ch:
		if got.err != nil {
			t.Fatalf("read line: %v (partial: %q)", got.err, got.line)
		}
		return strings.TrimSpace(got.line)
	case <-time.After(timeout):
		t.Fatalf("timed out waiting for line after %v", timeout)
		return ""
	}
}

func TestFileLockAcrossProcesses(t *testing.T) {
	t.Parallel()

	bin := sanitizedProgram(t, fileLockHelperProgram, "")

	makeTarget := func(t *testing.T, isDir bool) string {
		t.Helper()
		tmp := t.TempDir()
		if isDir {
			dir := filepath.Join(tmp, "cache")
			if err := os.Mkdir(dir, 0755); err != nil {
				t.Fatal(err)
			}
			return dir
		}
		file := filepath.Join(tmp, "shared.lock")
		if err := os.WriteFile(file, []byte("data"), 0644); err != nil {
			t.Fatal(err)
		}
		return file
	}

	cases := []struct {
		name  string
		isDir bool
		kill  bool
	}{
		{name: "file/drop", isDir: false, kill: false},
		{name: "file/kill", isDir: false, kill: true},
		{name: "dir/drop", isDir: true, kill: false},
		{name: "dir/kill", isDir: true, kill: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			target := makeTarget(t, tc.isDir)

			// 1. Unlocked target can be acquired immediately with try_lock.
			out, err := exec.Command(bin, "try", target).CombinedOutput()
			if err != nil {
				t.Fatalf("try_lock on unlocked target failed (%v): %s", err, out)
			}
			if strings.TrimSpace(string(out)) != "acquired" {
				t.Fatalf("try_lock on unlocked target = %q, want %q", string(out), "acquired")
			}

			// 2. Process A acquires and holds the lock.
			holder := exec.Command(bin, "hold", target)
			holderIn, err := holder.StdinPipe()
			if err != nil {
				t.Fatal(err)
			}
			holderOut, err := holder.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			holder.Stderr = os.Stderr
			if err := holder.Start(); err != nil {
				t.Fatalf("start holder: %v", err)
			}
			defer func() {
				_ = holderIn.Close()
				if holder.Process != nil {
					_ = holder.Process.Kill()
				}
				_ = holder.Wait()
			}()

			holderReader := bufio.NewReader(holderOut)
			if got := readLineWithTimeout(t, holderReader, 5*time.Second); got != "locked" {
				t.Fatalf("holder printed %q, want %q", got, "locked")
			}

			// 3. Another process calling try_lock sees it is busy.
			out, err = exec.Command(bin, "try", target).CombinedOutput()
			if err != nil {
				t.Fatalf("try_lock while held failed (%v): %s", err, out)
			}
			if strings.TrimSpace(string(out)) != "busy" {
				t.Fatalf("try_lock while held = %q, want %q", string(out), "busy")
			}

			// 4. Process B calls blocking lock() and must wait while Process A holds it.
			waiter := exec.Command(bin, "wait", target)
			waiterOut, err := waiter.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			waiter.Stderr = os.Stderr
			if err := waiter.Start(); err != nil {
				t.Fatalf("start waiter: %v", err)
			}
			defer func() {
				if waiter.Process != nil {
					_ = waiter.Process.Kill()
				}
				_ = waiter.Wait()
			}()

			waiterCh := make(chan string, 1)
			go func() {
				b, _ := io.ReadAll(waiterOut)
				waiterCh <- strings.TrimSpace(string(b))
			}()

			select {
			case got := <-waiterCh:
				t.Fatalf("waiter acquired lock prematurely while holder still held it (output: %q)", got)
			case <-time.After(100 * time.Millisecond):
				// Still blocked, as expected.
			}

			// 5. Release the lock either by dropping File (while holder stays alive) or by SIGKILL.
			if tc.kill {
				if err := holder.Process.Kill(); err != nil {
					t.Fatalf("kill holder: %v", err)
				}
				_ = holder.Wait()
			} else {
				if _, err := io.WriteString(holderIn, "drop\n"); err != nil {
					t.Fatalf("signal holder to drop: %v", err)
				}
				if got := readLineWithTimeout(t, holderReader, 5*time.Second); got != "dropped" {
					t.Fatalf("holder printed %q, want %q", got, "dropped")
				}
			}

			// 6. Process B must now acquire the lock and exit cleanly.
			select {
			case got := <-waiterCh:
				if got != "acquired" {
					t.Fatalf("waiter printed %q, want %q", got, "acquired")
				}
			case <-time.After(5 * time.Second):
				t.Fatal("timed out waiting for waiter to acquire lock after release")
			}
			if err := waiter.Wait(); err != nil {
				t.Fatalf("waiter exited with error: %v", err)
			}

			if !tc.kill {
				_ = holderIn.Close()
				if err := holder.Wait(); err != nil {
					t.Fatalf("holder exited with error: %v", err)
				}
			}
		})
	}
}
