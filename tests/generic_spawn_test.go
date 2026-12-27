package tests

import (
	"strings"
	"testing"
)

const genericSpawnProgram = `
import "std/core"
import "std/io"
import "std/sync"
import "std/thread"
import "std/time"
import "std/vec"

struct DropCounter {
    id: i32,
    tag: str,
    drops: sync.Atomic,
}

impl Drop for DropCounter {
    fn drop(inout self) {
        self.drops.add(1)
    }
}

fn build_greeting(who: str) -> str {
    var b = core.Builder.new()
    b.push("hello ")
    b.push(who)
    return b.to_str()
}

fn main() -> i32 {
    // 1. thread.spawn returning str
    let th_str = thread.spawn(|| build_greeting("thread"))
    if th_str.join() != "hello thread" { return 1 }

    // 2. thread.spawn returning Vec<str>
    let th_vec = thread.spawn(|| {
        var v = vec.Vec<str>.new()
        v.push(build_greeting("a"))
        v.push(build_greeting("b"))
        return v
    })
    let got_v = th_vec.join()
    if got_v.len() != 2 || got_v[0] != "hello a" || got_v[1] != "hello b" { return 2 }

    // 3. thread.spawn returning a Drop struct (joined: dropped once by caller)
    let th_drops = sync.Atomic.new(0)
    let td1 = th_drops.clone()
    let th_dc = thread.spawn([sink td1] || DropCounter { id: 42, tag: build_greeting("dc"), drops: td1 })
    let dc = th_dc.join()
    if dc.id != 42 || dc.tag != "hello dc" || th_drops.load() != 0 { return 3 }
    core.drop(sink dc)
    if th_drops.load() != 1 { return 4 }

    // 4. Detached thread.JoinHandle<DropCounter>: result is dropped automatically on completion
    let det_drops = sync.Atomic.new(0)
    let dd1 = det_drops.clone()
    let _ = thread.spawn([sink dd1] || {
        time.sleep(time.Duration.from_millis(10))
        return DropCounter { id: 7, tag: build_greeting("detached-th"), drops: dd1 }
    })
    var spins: i32 = 0
    while det_drops.load() == 0 && spins < 200 {
        time.sleep(time.Duration.from_millis(5))
        spins += 1
    }
    if det_drops.load() != 1 { return 5 }

    io.println("generic spawn ok")
    return 0
}
`

func TestGenericJoinHandleAndTask(t *testing.T) {
	t.Parallel()
	for _, san := range append([]string{""}, sanitizerModes()...) {
		name := san
		if name == "" {
			name = "plain"
		}
		t.Run(name, func(t *testing.T) {
			code, out := runSanitized(t, sanitizedProgram(t, genericSpawnProgram, san))
			if code != 0 || !strings.Contains(out, "generic spawn ok") || (san != "" && hasSanitizerReport(out)) {
				t.Fatalf("exit %d, output:\n%s", code, out)
			}
		})
	}
}
