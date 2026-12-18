package tests

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"aster-lang/internal/driver"
)

// Regression tests for Hardening Slice A: runtime/std safety, concurrency, and C11 UB fixes.

const hardeningSelectTempReceiverProgram = `
import "std/sync"
import "@aster/task"

fn make_rx() -> sync.Receiver<i32> {
    return sync.Receiver<i32>.new(1)
}

fn main() -> i32 {
    let real_rx = sync.Receiver<i32>.new(2)
    let tx = real_rx.sender()
    let t = task.spawn([sink tx] || {
        task.sleep(10)
        tx.send(77)
        return 0
    })

    // Passing a temporary Receiver<T> directly to s.recv drops the Receiver at the end of the statement.
    // Select must retain the channel block so aster_select_wait does not UAF, and saturating huge timeouts
    // must not wrap negative or fire prematurely.
    var got: i32 = 0
    var timed_out = false
    let ok = sync.select(|s| {
        s.recv(make_rx(), |v| { got = v })
        s.recv(real_rx, |v| { got = v })
        s.timeout(18446744073709551615, || { timed_out = true })
    })
    let joined = t.join()
    if ok && !timed_out && got == 77 && joined == 0 {
        return 0
    }
    return 1
}
`

func TestHardeningSelectTempReceiverAndTimeoutOverflow(t *testing.T) {
	for _, san := range append([]string{""}, sanitizerModes()...) {
		name := san
		if name == "" {
			name = "plain"
		}
		t.Run(name, func(t *testing.T) {
			code, out := runSanitized(t, sanitizedProgram(t, hardeningSelectTempReceiverProgram, san))
			if code != 0 || (san != "" && hasSanitizerReport(out)) {
				t.Fatalf("exit %d, output:\n%s", code, out)
			}
		})
	}
}

const hardeningChannelOverflowProgram = `
import "std/sync"

fn main() -> i32 {
    let huge: usize = (1 as usize) << 61
    let rx = sync.Receiver<u8>.new(huge)
    return 0
}
`

func TestHardeningChannelHugeCapacityPanicsCleanly(t *testing.T) {
	for _, san := range append([]string{""}, sanitizerModes()...) {
		name := san
		if name == "" {
			name = "plain"
		}
		t.Run(name, func(t *testing.T) {
			code, out := runSanitized(t, sanitizedProgram(t, hardeningChannelOverflowProgram, san))
			if code == 0 {
				t.Fatalf("expected panic, exited 0:\n%s", out)
			}
			if !strings.Contains(out, "channel capacity too large") {
				t.Fatalf("expected capacity panic, got exit %d:\n%s", code, out)
			}
			if san != "" && hasSanitizerReport(out) {
				t.Fatalf("sanitizer report:\n%s", out)
			}
		})
	}
}

const hardeningUBAndStdSafetyProgram = `
import "std/core"
import "std/sync"
import "std/vec"

fn main() -> i32 {
    // 1. core.split_at on an empty Vec exercises Ptr.add(0) on NULL.
    var empty = vec.Vec<i64>.new()
    var split_ok = false
    core.split_at(inout empty.as_slice(), 0, |a, b| {
        if a.len() == 0 && b.len() == 0 {
            split_ok = true
        }
    })

    // 2. Vec.extend from an empty slice and insert at 0 exercise Ptr.copy_from(..., 0).
    var dst = vec.Vec<i64>.new()
    dst.extend(empty.as_slice())
    dst.insert(0, 10)
    dst.insert(1, 20)
    dst.swap(0, 0)

    // 3. Builder.with_capacity(n) must NUL-terminate its buffer so as_ptr() is safe to read as C text.
    let b = core.Builder.with_capacity(32)
    var nul_ok = false
    unsafe {
        let p = b.as_ptr()
        if !p.is_null() && p.read() == 0 {
            nul_ok = true
        }
    }

    // 4. Atomic.add wrapping past i64 max must not trigger signed-overflow UB.
    let a = sync.Atomic.new(9223372036854775807)
    let wrapped = a.add(1)
    let wrap_ok = wrapped < 0

    if split_ok && nul_ok && wrap_ok && dst.len() == 2 && dst[0] == 10 && dst[1] == 20 {
        return 0
    }
    return 1
}
`

func TestHardeningUBAndStdSafety(t *testing.T) {
	for _, san := range append([]string{""}, sanitizerModes()...) {
		name := san
		if name == "" {
			name = "plain"
		}
		t.Run(name, func(t *testing.T) {
			code, out := runSanitized(t, sanitizedProgram(t, hardeningUBAndStdSafetyProgram, san))
			if code != 0 || (san != "" && hasSanitizerReport(out)) {
				t.Fatalf("exit %d, output:\n%s", code, out)
			}
		})
	}
}

const hardeningNetSafetyProgram = `
import "std/core"
import "@aster/net"
import "std/sync"
import "@aster/task"
import "std/vec"

fn main() -> i32 {
    // 1. Embedded NUL byte in host must be rejected instead of silently truncating.
    var b = core.Builder.with_capacity(16)
    b.push("127.0.0.1")
    unsafe { b.push_byte(0) }
    b.push("extra")
    let bad_host = b.to_str()
    var nul_rejected = false
    match net.connect(bad_host, 80) {
        Result.Ok(c) => { return 2 }
        Result.Err(e) => { nul_rejected = true }
    }

    // 2. Non-NUL-terminated str from Ptr<u8>.as_str(len) passed to net.listen/connect must not over-read.
    var bytes = vec.Vec<u8>.new()
    bytes.push(49) // '1'
    bytes.push(50) // '2'
    bytes.push(55) // '7'
    bytes.push(46) // '.'
    bytes.push(48) // '0'
    bytes.push(46) // '.'
    bytes.push(48) // '0'
    bytes.push(46) // '.'
    bytes.push(49) // '1'
    bytes.push(88) // 'X' (deliberately not NUL after the 9-byte host)

    var listener_ok = false
    var port: u16 = 0
    var l_opt: Option<net.Listener> = Option.None
    unsafe {
        let host = bytes.as_ptr().as_str(9)
        match net.listen(host, 0) {
            Result.Ok(l) => {
                port = l.port()
                listener_ok = port > 0
                l_opt = Option.Some(l)
            }
            Result.Err(e) => { return 3 }
        }
    }

    // 3. Concurrent accept on a Shared<Listener> from multiple tasks + async connect handshake.
    var shared_ok = false
    match sink l_opt {
        Option.Some(l) => {
            let sl = sync.Shared<net.Listener>.new(sink l)
            let accepted = sync.Atomic.new(0)
            var acceptors = vec.Vec<task.Task<i32>>.new()
            for i in 0..4 {
                let s = sl.clone()
                let cnt = accepted.clone()
                acceptors.push(task.spawn([sink s, sink cnt] || {
                    var ok: i32 = 0
                    s.read(|lst| {
                        match lst.accept() {
                            Result.Ok(conn) => {
                                var c = conn
                                match c.read(16) {
                                    Result.Ok(msg) => {
                                        if msg == "hi" {
                                            let _ = c.write("ok")
                                            cnt.add(1)
                                            ok = 1
                                        }
                                    }
                                    Result.Err(e) => {}
                                }
                            }
                            Result.Err(e) => {}
                        }
                    })
                    return ok
                }))
            }
            var clients = vec.Vec<task.Task<i32>>.new()
            for i in 0..4 {
                clients.push(task.spawn([port] || {
                    match net.connect("127.0.0.1", port) {
                        Result.Ok(conn) => {
                            var c = conn
                            let _ = c.write("hi")
                            match c.read(16) {
                                Result.Ok(reply) => {
                                    if reply == "ok" {
                                        return 1
                                    }
                                }
                                Result.Err(e) => {}
                            }
                        }
                        Result.Err(e) => {}
                    }
                    return 0
                }))
            }
            var sum: i32 = 0
            while true {
                match acceptors.pop() {
                    Option.Some(tk) => { sum += tk.join() }
                    Option.None => { break }
                }
            }
            while true {
                match clients.pop() {
                    Option.Some(tk) => { sum += tk.join() }
                    Option.None => { break }
                }
            }
            shared_ok = sum == 8 && accepted.load() == 4
        }
        Option.None => { return 4 }
    }

    if nul_rejected && listener_ok && shared_ok {
        return 0
    }
    return 1
}
`

func TestHardeningNetSafetyAndConcurrentAccept(t *testing.T) {
	for _, san := range append([]string{""}, sanitizerModes()...) {
		name := san
		if name == "" {
			name = "plain"
		}
		t.Run(name, func(t *testing.T) {
			code, out := runSanitized(t, sanitizedProgram(t, hardeningNetSafetyProgram, san))
			if code != 0 || (san != "" && hasSanitizerReport(out)) {
				t.Fatalf("exit %d, output:\n%s", code, out)
			}
		})
	}
}

const hardeningTaskStackReuseProgram = `
import "@aster/task"

fn touch_stack(n: i32) -> i32 {
    let a = n + 1
    let b = a * 2
    let c = b + 3
    if n > 0 {
        return touch_stack(n - 1) + 1
    }
    return c
}

fn main() -> i32 {
    var total: i32 = 0
    // Many sequential spawns force heavy stack_pool reuse; under ASan recycled stacks must be unpoisoned.
    for i in 0..300 {
        let depth = (i % 12) + 1
        let t = task.spawn([depth] || touch_stack(depth))
        total += t.join()
    }
    task.sleep(0)
    task.sleep(-5)
    if total > 0 {
        return 0
    }
    return 1
}
`

func TestHardeningTaskStackReuseAndReleaseLTO(t *testing.T) {
	for _, san := range append([]string{""}, sanitizerModes()...) {
		name := san
		if name == "" {
			name = "plain"
		}
		t.Run(name, func(t *testing.T) {
			code, out := runSanitized(t, sanitizedProgram(t, hardeningTaskStackReuseProgram, san))
			if code != 0 || (san != "" && hasSanitizerReport(out)) {
				t.Fatalf("exit %d, output:\n%s", code, out)
			}
		})
	}

	// Also verify --release (-O2 -flto) preserves aster_task_main referenced from inline assembly.
	t.Run("release-lto", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "app")
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "main.aster"), []byte(hardeningTaskStackReuseProgram), 0644); err != nil {
			t.Fatal(err)
		}
		ensureOfficialManifest(t, filepath.Dir(dir), hardeningTaskStackReuseProgram)
		rt, _ := filepath.Abs("../runtime")
		std, _ := filepath.Abs("../std")
		bin := filepath.Join(t.TempDir(), "app")
		if _, err := driver.BuildProject(filepath.Dir(dir), "app", driver.Options{
			RuntimeDir: rt,
			StdDir:     std,
			CacheDir:   filepath.Join(t.TempDir(), "cache"),
			Output:     bin,
			Release:    true,
		}); err != nil {
			t.Fatalf("release LTO build failed:\n%v", err)
		}
		code, out := runSanitized(t, bin)
		if code != 0 {
			t.Fatalf("release LTO exit %d:\n%s", code, out)
		}
	})
}
