package driver_test

import "testing"

// taskProgram runs std/task: 10,000 tasks sending on one channel, a Mutex contended by tasks that yield, select with a
// timeout inside a task, sleep, a task and a thread on one channel, two tasks passing a value back and forth, and join
// results.
const taskProgram = `
import "std/core"
import "std/io"
import "std/sync"
import "std/task"
import "std/thread"
import "std/vec"

fn join_all(sink ts: vec.Vec<task.Task<i32>>) -> i32 {
    var all = ts
    var sum = 0
    while all.len() > 0 {
        match all.pop() {
            Option.Some(t) => sum += t.join()
            Option.None => {}
        }
    }
    return sum
}

fn main() -> i32 {
    // Many tasks, one small channel: most of them wait on send at some point.
    let results = sync.Receiver<i64>.new(16)
    for i in 0..10000 {
        let tx = results.sender()
        task.spawn([sink tx, i] || {
            tx.send(i as i64)
            return 0
        })
    }
    var total: i64 = 0
    results.each(|v| { total += v })
    io.println(total)

    // A Mutex contended by tasks that yield while others wait for it.
    let counter = sync.Mutex<i64>.new(0)
    var ts = vec.Vec<task.Task<i32>>.new()
    for i in 0..100 {
        let c = counter.clone()
        ts.push(task.spawn([sink c] || {
            for k in 0..100 {
                c.lock(|x| {
                    x += 1
                    task.yield()
                })
            }
            return 1
        }))
    }
    io.println(join_all(sink ts))
    io.println(counter.lock(|x| x))

    // select in a task: a value, then a timeout.
    let ping = sync.Receiver<str>.new(1)
    let tx = ping.sender()
    let watcher = task.spawn([sink ping] || {
        var got = 0
        var timeouts = 0
        while got + timeouts < 2 {
            sync.select(|s| {
                s.recv(ping, |v| { got += 1 })
                s.timeout(30, || { timeouts += 1 })
            })
        }
        return got * 10 + timeouts
    })
    tx.send("hi")
    io.println(watcher.join())

    // A sleeping task, and tasks that sleep while others run.
    let sleepers = sync.Atomic.new(0)
    var ss = vec.Vec<task.Task<i32>>.new()
    for i in 0..50 {
        let a = sleepers.clone()
        ss.push(task.spawn([sink a] || {
            task.sleep(10)
            a.add(1)
            return 0
        }))
    }
    join_all(sink ss)
    io.println(sleepers.load())

    // A thread and a task on one channel, both ways.
    let to_task = sync.Receiver<i32>.new(1)
    let to_thread = sync.Receiver<i32>.new(1)
    let a = to_task.sender()
    let b = to_thread.sender()
    let echo = task.spawn([sink to_task, sink b] || {
        to_task.each(|v| { b.send(v * 2) })
        return 0
    })
    let th = thread.spawn([sink a, sink to_thread] || {
        var sum = 0
        for i in 1..5001 {
            a.send(i)
            match to_thread.recv() {
                Option.Some(v) => sum += v
                Option.None => {}
            }
        }
        return sum
    })
    io.println(th.join())
    echo.join()

    // Two tasks passing a value back and forth: every hop parks one and wakes the other, often before the first has
    // finished switching out.
    let up = sync.Receiver<i32>.new(1)
    let down = sync.Receiver<i32>.new(1)
    let to_up = up.sender()
    let to_down = down.sender()
    let bouncer = task.spawn([sink up, sink to_down] || {
        up.each(|v| { to_down.send(v + 1) })
        return 0
    })
    let player = task.spawn([sink to_up, sink down] || {
        var x = 0
        for i in 0..20000 {
            to_up.send(x)
            match down.recv() {
                Option.Some(v) => x = v
                Option.None => {}
            }
        }
        return x
    })
    io.println(player.join())
    bouncer.join()
    return 0
}
`

const taskWant = "49995000\n100\n10000\n11\n50\n25005000\n20000\n"

func TestTasks(t *testing.T) {
	code, out := buildAndRunProject(t, writeProject(t, map[string]string{"app/main.aster": taskProgram}), "app")
	if code != 0 || out != taskWant {
		t.Fatalf("exit %d, output %q, want %q", code, out, taskWant)
	}
}

func TestTasksUnderSanitizers(t *testing.T) {
	for _, san := range requireSanitizers(t) {
		code, out := runSanitized(t, sanitizedProgram(t, taskProgram, san))
		if code != 0 || out != taskWant {
			t.Fatalf("%s: exit %d, output %q", san, code, out)
		}
	}
}
