package tests

import (
	"strings"
	"testing"
)

// Regression tests for Hardening Slice A: runtime/std safety, concurrency, and C11 UB fixes.

const hardeningSelectTempReceiverProgram = `
import "std/sync"
import "std/thread"
import "std/time"

fn make_rx() -> sync.Receiver<i32> {
    return sync.Receiver<i32>.new(1)
}

fn main() -> i32 {
    let real_rx = sync.Receiver<i32>.new(2)
    let tx = real_rx.sender()
    let t = thread.spawn([sink tx] || {
        time.sleep(time.Duration.from_millis(10))
        tx.send(77)
        return 0
    })

    // Passing a temporary Receiver<T> directly to s.recv drops the Receiver at the end of the statement.
    // Select must retain the channel block so aster_select_wait does not UAF, and saturating huge timeouts
    // must not wrap negative or fire prematurely.
    var got: i32 = 0
    var timed_out = false
    let ok = sync.select(inout [got, real_rx, timed_out] |s| {
        s.recv(make_rx(), inout [got] |v| { got = v })
        s.recv(real_rx, inout [got] |v| { got = v })
        s.timeout(18446744073709551615, inout [timed_out] || { timed_out = true })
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
    core.split_at(inout empty.as_slice(), 0, inout [split_ok] |a, b| {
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
