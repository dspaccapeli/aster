package driver_test

import "testing"

// channelProgram stresses the lock-free channels of slice 22: many senders and receivers on channels of capacity 1
// and 2, tasks and threads on both sides, streams that end while receivers wait, senders blocked on a full channel
// whose last receiver goes, and select over two busy channels.
const channelProgram = `
import "std/core"
import "std/io"
import "std/sync"
import "std/task"
import "std/thread"
import "std/vec"

fn main() -> i32 {
    // Capacity 1: 8 sender tasks and 4 sender threads, 4 receiver tasks.
    let ch = sync.Receiver<i64>.new(1)
    let sum = sync.Atomic.new(0)
    let count = sync.Atomic.new(0)
    var rs = vec.Vec<task.Task<i32>>.new()
    for r in 0..4 {
        let rx = ch.clone()
        let s = sum.clone()
        let n = count.clone()
        rs.push(task.spawn([sink rx, sink s, sink n] || {
            rx.each(|v| {
                s.add(v)
                n.add(1)
            })
            return 0
        }))
    }
    var hs = vec.Vec<thread.JoinHandle<i32>>.new()
    for k in 0..12 {
        let tx = ch.sender()
        if k < 8 {
            task.spawn([sink tx, k] || {
                for i in 0..2000 { tx.send((k * 2000 + i) as i64) }
                return 0
            })
        } else {
            hs.push(thread.spawn([sink tx, k] || {
                for i in 0..2000 { tx.send((k * 2000 + i) as i64) }
                return 0
            }))
        }
    }
    core.drop(sink ch)
    while hs.len() > 0 {
        match hs.pop() {
            Option.Some(h) => h.join()
            Option.None => {}
        }
    }
    while rs.len() > 0 {
        match rs.pop() {
            Option.Some(h) => h.join()
            Option.None => {}
        }
    }
    io.println(count.load())
    io.println(sum.load())

    // Capacity 2: 8 sender tasks, 4 receiver threads.
    let ch2 = sync.Receiver<i64>.new(2)
    let sum2 = sync.Atomic.new(0)
    for r in 0..4 {
        let rx = ch2.clone()
        let s = sum2.clone()
        hs.push(thread.spawn([sink rx, sink s] || {
            rx.each(|v| { s.add(v) })
            return 0
        }))
    }
    for k in 0..8 {
        let tx = ch2.sender()
        task.spawn([sink tx, k] || {
            for i in 0..1000 { tx.send((k * 1000 + i) as i64) }
            return 0
        })
    }
    core.drop(sink ch2)
    while hs.len() > 0 {
        match hs.pop() {
            Option.Some(h) => h.join()
            Option.None => {}
        }
    }
    io.println(sum2.load())

    // Receivers waiting on an empty channel all see the end when its only sender goes.
    let quiet = sync.Receiver<i64>.new(4)
    let tx = quiet.sender()
    let ended = sync.Atomic.new(0)
    for r in 0..5 {
        let rx = quiet.clone()
        let e = ended.clone()
        if r < 4 {
            rs.push(task.spawn([sink rx, sink e] || {
                match rx.recv() {
                    Option.Some(v) => return 1
                    Option.None => { e.add(1) }
                }
                return 0
            }))
        } else {
            hs.push(thread.spawn([sink rx, sink e] || {
                match rx.recv() {
                    Option.Some(v) => return 1
                    Option.None => { e.add(1) }
                }
                return 0
            }))
        }
    }
    core.drop(sink quiet)
    task.sleep(20)
    core.drop(sink tx)
    while hs.len() > 0 {
        match hs.pop() {
            Option.Some(h) => h.join()
            Option.None => {}
        }
    }
    while rs.len() > 0 {
        match rs.pop() {
            Option.Some(h) => h.join()
            Option.None => {}
        }
    }
    io.println(ended.load())

    // Senders waiting on a full channel get their values back when its last receiver goes; the queued value is
    // dropped with the channel.
    let full = sync.Receiver<vec.Vec<i64>>.new(1)
    let back = sync.Atomic.new(0)
    let first = full.sender()
    var one = vec.Vec<i64>.new()
    one.push(1)
    first.send(sink one)
    for k in 0..3 {
        let tx = full.sender()
        let b = back.clone()
        rs.push(task.spawn([sink tx, sink b] || {
            var v = vec.Vec<i64>.new()
            v.push(2)
            match tx.send(sink v) {
                Option.Some(w) => { b.add(w.len() as i64) }
                Option.None => return 1
            }
            return 0
        }))
    }
    task.sleep(20)
    core.drop(sink full)
    while rs.len() > 0 {
        match rs.pop() {
            Option.Some(h) => h.join()
            Option.None => {}
        }
    }
    io.println(back.load())

    // select over two channels of capacity 1, each fed by a task, until both end.
    let a = sync.Receiver<i64>.new(1)
    let b = sync.Receiver<i64>.new(1)
    let ta = a.sender()
    let tb = b.sender()
    task.spawn([sink ta] || {
        for i in 0..5000 { ta.send(i as i64) }
        return 0
    })
    task.spawn([sink tb] || {
        for i in 0..5000 { tb.send((i * 2) as i64) }
        return 0
    })
    var total: i64 = 0
    while sync.select(|s| {
        s.recv(a, |v| { total += v })
        s.recv(b, |v| { total += v })
    }) {}
    io.println(total)
    return 0
}
`

const channelWant = "24000\n287988000\n31996000\n5\n3\n37492500\n"

func TestChannels(t *testing.T) {
	code, out := buildAndRunProject(t, writeProject(t, map[string]string{"app/main.aster": channelProgram}), "app")
	if code != 0 || out != channelWant {
		t.Fatalf("exit %d, output %q, want %q", code, out, channelWant)
	}
}

func TestChannelsUnderSanitizers(t *testing.T) {
	for _, san := range requireSanitizers(t) {
		code, out := runSanitized(t, sanitizedProgram(t, channelProgram, san))
		if code != 0 || out != channelWant {
			t.Fatalf("%s: exit %d, output %q", san, code, out)
		}
	}
}
