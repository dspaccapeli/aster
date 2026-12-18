package driver_test

import "testing"

// schedulerProgram stresses the per-worker run queues of slice 21: a tree of tasks spawning tasks (work spreads by
// stealing), tasks that yield, threads waking tasks, and a task that blocks its worker in thread.join while the task
// it needs waits in that worker's own queue.
const schedulerProgram = `
import "std/core"
import "std/io"
import "std/sync"
import "std/task"
import "std/thread"
import "std/vec"

// Counts the leaves of a tree of tasks of the given depth.
fn tree(depth: i32) -> i32 {
    if depth == 0 {
        return 1
    }
    let left = task.spawn([depth] || tree(depth - 1))
    let right = task.spawn([depth] || tree(depth - 1))
    return left.join() + right.join()
}

fn main() -> i32 {
    io.println(tree(12))

    // 100 tasks, each yielding 1,000 times.
    let count = sync.Atomic.new(0)
    let finished = sync.Receiver<i32>.new(100)
    for i in 0..100 {
        let c = count.clone()
        let tx = finished.sender()
        task.spawn([sink c, sink tx] || {
            for k in 0..1000 {
                c.add(1)
                task.yield()
            }
            tx.send(1)
            return 0
        })
    }
    for i in 0..100 {
        finished.recv()
    }
    io.println(count.load())

    // 8 threads feed 50 tasks, which pass every value on to main.
    let work = sync.Receiver<i64>.new(64)
    let out = sync.Receiver<i64>.new(64)
    for t in 0..50 {
        let rx = work.clone()
        let tx = out.sender()
        task.spawn([sink rx, sink tx] || {
            rx.each(|v| { tx.send(v) })
            return 0
        })
    }
    var feeders = vec.Vec<thread.JoinHandle<i32>>.new()
    for t in 0..8 {
        let tx = work.sender()
        feeders.push(thread.spawn([sink tx] || {
            for v in 1..10001 {
                tx.send(v as i64)
            }
            return 0
        }))
    }
    core.drop(sink work)
    var sum: i64 = 0
    for i in 0..80000 {
        match out.recv() {
            Option.Some(v) => sum += v
            Option.None => {}
        }
    }
    io.println(sum)
    while feeders.len() > 0 {
        match feeders.pop() {
            Option.Some(h) => h.join()
            Option.None => {}
        }
    }

    // A task blocks its worker in thread.join; the thread waits for a task that went into that worker's queue.
    var total = 0
    for round in 0..20 {
        let blocker = task.spawn([round] || {
            let mine = round
            let ch = sync.Receiver<i32>.new(1)
            let tx = ch.sender()
            let helper = task.spawn([sink tx, mine] || {
                tx.send(mine)
                return 0
            })
            let th = thread.spawn([sink ch] || {
                match ch.recv() {
                    Option.Some(v) => return v
                    Option.None => return -1
                }
            })
            let r = th.join()
            helper.join()
            return r
        })
        total += blocker.join()
    }
    io.println(total)
    return 0
}
`

const schedulerWant = "4096\n100000\n400040000\n190\n"

func TestTaskScheduler(t *testing.T) {
	code, out := buildAndRunProject(t, writeProject(t, map[string]string{"app/main.aster": schedulerProgram}), "app")
	if code != 0 || out != schedulerWant {
		t.Fatalf("exit %d, output %q, want %q", code, out, schedulerWant)
	}
}

func TestTaskSchedulerUnderSanitizers(t *testing.T) {
	for _, san := range requireSanitizers(t) {
		code, out := runSanitized(t, sanitizedProgram(t, schedulerProgram, san))
		if code != 0 || out != schedulerWant {
			t.Fatalf("%s: exit %d, output %q", san, code, out)
		}
	}
}
