package driver_test

import (
	"strings"
	"testing"
)

const genericSpawnProgram = `
import "std/core"
import "std/io"
import "std/sync"
import "std/task"
import "std/thread"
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
        task.sleep(10)
        return DropCounter { id: 7, tag: build_greeting("detached-th"), drops: dd1 }
    })
    var spins: i32 = 0
    while det_drops.load() == 0 && spins < 200 {
        task.sleep(5)
        spins += 1
    }
    if det_drops.load() != 1 { return 5 }

    // 5. task.spawn returning str, Option<str>, and Vec<i32>
    let tk_str = task.spawn(|| build_greeting("task"))
    if tk_str.join() != "hello task" { return 6 }

    let tk_opt = task.spawn(|| {
        let res: Option<str> = Option.Some(build_greeting("opt"))
        return res
    })
    if tk_opt.join().unwrap() != "hello opt" { return 7 }

    var tasks = vec.Vec<task.Task<str>>.new()
    for i in 0..4 {
        tasks.push(task.spawn([i] || {
            var b = core.Builder.new()
            b.push("t")
            b.push(i)
            return b.to_str()
        }))
    }
    var joined_count: i32 = 0
    while tasks.len() > 0 {
        match tasks.pop() {
            Option.Some(t) => {
                let s = t.join()
                if s.len() != 2 { return 8 }
                joined_count += 1
            }
            Option.None => {}
        }
    }
    if joined_count != 4 { return 9 }

    // 6. Detached task.Task<DropCounter>: dropped both before and after completion
    let tdet_drops = sync.Atomic.new(0)
    let td2 = tdet_drops.clone()
    let _ = task.spawn([sink td2] || {
        task.sleep(10)
        return DropCounter { id: 9, tag: build_greeting("detached-tk"), drops: td2 }
    })
    let td3 = tdet_drops.clone()
    let done_early = task.spawn([sink td3] || DropCounter { id: 10, tag: build_greeting("early-tk"), drops: td3 })
    task.sleep(15)
    core.drop(sink done_early)

    spins = 0
    while tdet_drops.load() < 2 && spins < 200 {
        task.sleep(5)
        spins += 1
    }
    if tdet_drops.load() != 2 { return 10 }

    io.println("generic spawn ok")
    return 0
}
`

func TestGenericJoinHandleAndTask(t *testing.T) {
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
