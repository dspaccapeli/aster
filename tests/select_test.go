package tests

import "testing"

// selectProgram covers sync.select: two channels of different types until both end, fairness between two channels
// that always have values, a timeout, timeout(0) as a default, false once every channel ended, and four threads
// selecting on one channel.
const selectProgram = `
import "std/core"
import "std/io"
import "std/sync"
import "std/thread"
import "std/vec"

fn main() -> i32 {
    // Two channels of different types, read until both streams end.
    let nums = sync.Receiver<i64>.new(4)
    let words = sync.Receiver<str>.new(4)
    let tn = nums.sender()
    let tw = words.sender()
    let h = thread.spawn([sink tn, sink tw] || {
        for i in 0..200 {
            _ = tn.send(i as i64)
            _ = tw.send("ab")
        }
        return 0
    })
    var total: i64 = 0
    var letters = 0
    var rounds = 0
    while sync.select([nums, total, words, letters] |s| {
        s.recv(nums, [total] |n| { total += n })
        s.recv(words, [letters] |w| { letters += w.len() as i32 })
    }) {
        rounds += 1
    }
    h.join()
    io.println(total)
    io.println(letters)
    io.println(rounds)

    // Neither of two channels that always have a value is starved.
    let a = sync.Receiver<i32>.new(1)
    let b = sync.Receiver<i32>.new(1)
    let ta = a.sender()
    let tb = b.sender()
    var from_a = 0
    var from_b = 0
    for i in 0..1000 {
        _ = ta.send(1)
        _ = tb.send(2)
        sync.select([a, from_a, b, from_b] |s| {
            s.recv(a, [from_a] |v| { from_a += 1 })
            s.recv(b, [from_b] |v| { from_b += 1 })
        })
        // Empty whichever is still full.
        sync.select([a, from_a, b, from_b] |s| {
            s.recv(a, [from_a] |v| { from_a += 0 })
            s.recv(b, [from_b] |v| { from_b += 0 })
        })
    }
    io.println(from_a > 300 && from_b > 300)

    // Nothing arrives: the earliest timeout runs.
    let idle = sync.Receiver<i32>.new(1)
    let keep = idle.sender()
    var which = 0
    sync.select([idle, which] |s| {
        s.recv(idle, [which] |v| { which = 1 })
        s.timeout(500, [which] || { which = 2 })
        s.timeout(20, [which] || { which = 3 })
    })
    io.println(which)

    // timeout(0) is a default: it runs only when nothing is ready.
    var dflt = 0
    sync.select([idle, dflt] |s| {
        s.recv(idle, [dflt] |v| { dflt = 1 })
        s.timeout(0, [dflt] || { dflt = 2 })
    })
    _ = keep.send(7)
    sync.select([idle, dflt] |s| {
        s.recv(idle, [dflt] |v| { dflt += v })
        s.timeout(0, [dflt] || { dflt = 100 })
    })
    io.println(dflt)

    // Once every stream has ended, select is false.
    core.drop(sink keep)
    io.println(sync.select([idle] |s| { s.recv(idle, |v| {}) }))

    // Four threads select on one channel; each value goes to one of them.
    let jobs = sync.Receiver<i64>.new(8)
    let submit = jobs.sender()
    let sum = sync.Atomic.new(0)
    var workers = vec.Vec<thread.JoinHandle<i32>>.new()
    for w in 0..4 {
        let rx = jobs.clone()
        let acc = sum.clone()
        workers.push(thread.spawn([sink rx, sink acc] || {
            var n = 0
            while sync.select([rx, acc, n] |s| {
                s.recv(rx, [acc, n] |j| {
                    acc.add(j)
                    n += 1
                })
            }) {}
            return n
        }))
    }
    core.drop(sink jobs)
    for j in 1..1001 {
        _ = submit.send(j as i64)
    }
    core.drop(sink submit)
    var handled = 0
    while workers.len() > 0 {
        match workers.pop() {
            Option.Some(t) => handled += t.join()
            Option.None => {}
        }
    }
    io.println(sum.load())
    io.println(handled)
    return 0
}
`

const selectWant = "19900\n400\n400\ntrue\n3\n9\nfalse\n500500\n1000\n"

func TestSelect(t *testing.T) {
	t.Parallel()
	code, out := buildAndRunProject(t, writeProject(t, map[string]string{"app/main.aster": selectProgram}))
	if code != 0 || out != selectWant {
		t.Fatalf("exit %d, output %q, want %q", code, out, selectWant)
	}
}

func TestSelectUnderSanitizers(t *testing.T) {
	t.Parallel()
	for _, san := range requireSanitizers(t) {
		code, out := runSanitized(t, sanitizedProgram(t, selectProgram, san))
		if code != 0 || out != selectWant {
			t.Fatalf("%s: exit %d, output %q", san, code, out)
		}
	}
}
