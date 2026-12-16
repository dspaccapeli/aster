package driver_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"aster-lang/internal/driver"
)

func TestSlice06ThreadSpawnJoin(t *testing.T) {
	root := t.TempDir()
	rtDir, _ := filepath.Abs("../../runtime")
	stdDir, _ := filepath.Abs("../../std")
	appDir := filepath.Join(root, "app")
	_ = os.MkdirAll(appDir, 0755)

	appSrc := `
import "std/core"
import "std/thread"

struct Job {
    value: i32,
}

fn worker(sink job: Job) -> i32 {
    return job.value * 2
}

fn main() -> i32 {
    let h1 = thread.spawn(|| worker(sink Job { value: 10 }))
    let h2 = thread.spawn(|| worker(sink Job { value: 11 }))
    let sum = h1.join() + h2.join() // 20 + 22 = 42
    return core.max_i32(sum, 0)
}
`
	_ = os.WriteFile(filepath.Join(appDir, "main.aster"), []byte(appSrc), 0644)
	outBin := filepath.Join(root, "app_bin")

	if _, err := driver.BuildProject(root, "app", driver.Options{
		RuntimeDir: rtDir,
		StdDir:     stdDir,
		Output:     outBin,
	}); err != nil {
		t.Fatalf("BuildProject failed:\n%v", err)
	}
	if code := runBin(t, outBin); code != 42 {
		t.Fatalf("expected exit 42, got %d", code)
	}
}

func TestSlice06ChannelMutexAtomicSanitizers(t *testing.T) {
	appSrc := `
import "std/thread"

struct Work {
    ch: rawptr,
    mu: rawptr,
    atom: rawptr,
    count: i32,
}

fn producer(sink w: Work) -> i32 {
    for i in 0..w.count {
        unsafe { thread.chan_i32_send(w.ch, 1) }
        unsafe { thread.mutex_i32_add(w.mu, 1) }
        unsafe { thread.atomic_i64_add(w.atom, 1) }
    }
    return 0
}

fn main() -> i32 {
    let ch = thread.new_channel_i32(8)
    let mu = thread.new_mutex_i32(0)
    let atom = thread.new_atomic_i64(0)

    let w1 = Work { ch: ch.raw_handle(), mu: mu.raw_handle(), atom: atom.raw_handle(), count: 10 }
    let w2 = Work { ch: ch.raw_handle(), mu: mu.raw_handle(), atom: atom.raw_handle(), count: 11 }
    let h1 = thread.spawn([sink w1] || producer(sink w1))
    let h2 = thread.spawn([sink w2] || producer(sink w2))

    var recv_sum = 0
    for i in 0..21 {
        recv_sum += ch.recv()
    }

    let _ = h1.join()
    let _ = h2.join()

    let mu_val = mu.get()
    let atom_val = atom.load() as i32
    // recv_sum == 21, mu_val == 21, atom_val == 21 -> 21 + 21 = 42
    if recv_sum == 21 && mu_val == 21 && atom_val == 21 {
        return recv_sum + mu_val
    }
    return 1
}
`
	rtDir, _ := filepath.Abs("../../runtime")
	stdDir, _ := filepath.Abs("../../std")

	sanitizers := append([]string{""}, sanitizerModes()...)

	for _, san := range sanitizers {
		name := "default"
		if san != "" {
			name = "sanitize_" + san
		}
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			appDir := filepath.Join(root, "app")
			_ = os.MkdirAll(appDir, 0755)
			_ = os.WriteFile(filepath.Join(appDir, "main.aster"), []byte(appSrc), 0644)
			outBin := filepath.Join(root, "app_bin")

			if _, err := driver.BuildProject(root, "app", driver.Options{
				RuntimeDir: rtDir,
				StdDir:     stdDir,
				Output:     outBin,
				Sanitizer:  san,
			}); err != nil {
				t.Fatalf("BuildProject(san=%q) failed:\n%v", san, err)
			}
			if code := runBin(t, outBin); code != 42 {
				t.Fatalf("expected exit 42 under sanitizer=%q, got %d", san, code)
			}
		})
	}
}

func TestSlice06OwnershipPreventsUseAfterSpawn(t *testing.T) {
	root := t.TempDir()
	rtDir, _ := filepath.Abs("../../runtime")
	stdDir, _ := filepath.Abs("../../std")
	appDir := filepath.Join(root, "app")
	_ = os.MkdirAll(appDir, 0755)

	appSrc := `
import "std/thread"

struct Job {
    value: i32,
}

fn worker(sink job: Job) -> i32 {
    return job.value
}

fn main() -> i32 {
    let j = Job { value: 10 }
    let h = thread.spawn([sink j] || worker(sink j))
    let bad = j.value // must fail: j was moved into the worker thread!
    return h.join() + bad
}
`
	_ = os.WriteFile(filepath.Join(appDir, "main.aster"), []byte(appSrc), 0644)
	_, err := driver.BuildProject(root, "app", driver.Options{
		RuntimeDir: rtDir,
		StdDir:     stdDir,
	})
	if err == nil || !strings.Contains(err.Error(), "use of moved value") {
		t.Fatalf("expected use-after-move error when touching job after thread.spawn, got: %v", err)
	}
}
