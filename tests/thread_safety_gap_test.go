package tests

import (
	"strings"
	"testing"
)

// Known gap (SPEC §10.2, D12): Aster has no Send/Sync, so the types in std/sync accept any T. A library type that
// changes memory through Ptr inside a read-only method is shared safely only if its author makes it thread-safe.
// Nothing checks that. These tests pin the gap down so a fix (a marker trait that Shared, Mutex, Sender and
// thread.spawn captures require) has a failing-then-passing test to flip.
//
//	ASTER_TEST_SANITIZERS=1 go test ./tests -run ThreadSafetyGap

// racyTally is the whole bug in 12 lines: bump takes `self` (read-only), so safe code may call it from two threads at
// once, yet it changes the number behind a Ptr without any synchronisation.
const racyTally = `
import "std/io"
import "std/sync"
import "std/thread"

struct Tally {
    cell: Ptr<i64>,
}

fn new_tally() -> Tally {
    unsafe {
        let p: Ptr<i64> = ptr_alloc(1)
        p.write(0)
        return Tally { cell: p }
    }
}

impl Tally {
    fn bump(self) {
        unsafe {
            let p = self.cell
            p.write(p.read() + 1)
        }
    }
}

impl Drop for Tally {
    fn drop(inout self) {
        unsafe { self.cell.free() }
    }
}

fn main() -> i32 {
    // No unsafe in main: this is "safe-looking" client code.
    let shared = sync.Shared<Tally>.new(new_tally())
    let a = shared.clone()
    let b = shared.clone()
    let t1 = thread.spawn([sink a] || {
        for i in 0..100000 {
            a.read(|t| t.bump())
        }
        return 0
    })
    let t2 = thread.spawn([sink b] || {
        for i in 0..100000 {
            b.read(|t| t.bump())
        }
        return 0
    })
    t1.join()
    t2.join()
    io.println("done")
    return 0
}
`

// The control: the same program with a Mutex around a plain counter has no race. Without it, a toolchain whose
// ThreadSanitizer reported nothing at all would make the gap test below pass or fail for the wrong reason.
const safeCounter = `
import "std/io"
import "std/sync"
import "std/thread"

fn main() -> i32 {
    let m = sync.Mutex<i64>.new(0)
    let a = m.clone()
    let b = m.clone()
    let t1 = thread.spawn([sink a] || {
        for i in 0..100000 {
            a.lock(|n| { n += 1 })
        }
        return 0
    })
    let t2 = thread.spawn([sink b] || {
        for i in 0..100000 {
            b.lock(|n| { n += 1 })
        }
        return 0
    })
    t1.join()
    t2.join()
    io.println("done")
    return 0
}
`

func TestThreadSafetyGapControlHasNoRace(t *testing.T) {
	requireTSan(t)
	code, out := runSanitized(t, sanitizedProgram(t, safeCounter, "thread"))
	if code != 0 || hasSanitizerReport(out) {
		t.Fatalf("control program should be race-free: exit %d\n%s", code, out)
	}
}

// Passes today because the program compiles and ThreadSanitizer reports the race. When a marker trait lands the
// program should stop compiling (Tally is not shareable), and this test should become a rejection test instead.
func TestThreadSafetyGapSharedPtrTypeRaces(t *testing.T) {
	requireTSan(t)
	code, out := runSanitized(t, sanitizedProgram(t, racyTally, "thread"))
	if !strings.Contains(out, "data race") {
		t.Fatalf("expected ThreadSanitizer to report a data race (exit %d); the gap may be closed, or the toolchain misses it:\n%s", code, out)
	}
}

func requireTSan(t *testing.T) {
	t.Helper()
	for _, m := range requireSanitizers(t) {
		if m == "thread" {
			return
		}
	}
	t.Skip("needs ThreadSanitizer")
}
