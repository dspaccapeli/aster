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
            tn.send(i as i64)
            tw.send("ab")
        }
        return 0
    })
    var total: i64 = 0
    var letters = 0
    var rounds = 0
    while sync.select(inout [nums, total, words, letters] |s| {
        s.recv(nums, inout [total] |n| { total += n })
        s.recv(words, inout [letters] |w| { letters += w.len() as i32 })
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
        ta.send(1)
        tb.send(2)
        sync.select(inout [a, from_a, b, from_b] |s| {
            s.recv(a, inout [from_a] |v| { from_a += 1 })
            s.recv(b, inout [from_b] |v| { from_b += 1 })
        })
        // Empty whichever is still full.
        sync.select(inout [a, from_a, b, from_b] |s| {
            s.recv(a, inout [from_a] |v| { from_a += 0 })
            s.recv(b, inout [from_b] |v| { from_b += 0 })
        })
    }
    io.println(from_a > 300 && from_b > 300)

    // Nothing arrives: the earliest timeout runs.
    let idle = sync.Receiver<i32>.new(1)
    let keep = idle.sender()
    var which = 0
    sync.select(inout [idle, which] |s| {
        s.recv(idle, inout [which] |v| { which = 1 })
        s.timeout(500, inout [which] || { which = 2 })
        s.timeout(20, inout [which] || { which = 3 })
    })
    io.println(which)

    // timeout(0) is a default: it runs only when nothing is ready.
    var dflt = 0
    sync.select(inout [idle, dflt] |s| {
        s.recv(idle, inout [dflt] |v| { dflt = 1 })
        s.timeout(0, inout [dflt] || { dflt = 2 })
    })
    keep.send(7)
    sync.select(inout [idle, dflt] |s| {
        s.recv(idle, inout [dflt] |v| { dflt += v })
        s.timeout(0, inout [dflt] || { dflt = 100 })
    })
    io.println(dflt)

    // Once every stream has ended, select is false.
    core.drop(keep)
    io.println(sync.select(inout [idle] |s| { s.recv(idle, inout |v| {}) }))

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
            while sync.select(inout [rx, acc, n] |s| {
                s.recv(rx, inout [acc, n] |j| {
                    acc.add(j)
                    n += 1
                })
            }) {}
            return n
        }))
    }
    core.drop(jobs)
    for j in 1..1001 {
        submit.send(j as i64)
    }
    core.drop(submit)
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
	code, out := buildAndRunProject(t, writeProject(t, map[string]string{"app/main.aster": selectProgram}), "app")
	if code != 0 || out != selectWant {
		t.Fatalf("exit %d, output %q, want %q", code, out, selectWant)
	}
}

func TestSelectUnderSanitizers(t *testing.T) {
	for _, san := range requireSanitizers(t) {
		code, out := runSanitized(t, sanitizedProgram(t, selectProgram, san))
		if code != 0 || out != selectWant {
			t.Fatalf("%s: exit %d, output %q", san, code, out)
		}
	}
}
