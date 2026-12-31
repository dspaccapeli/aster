package tests

import (
	"strings"
	"testing"

	"aster-lang/internal/driver"
)

// syncProgram exercises std/sync from several threads: a Mutex counter, a worker pool sharing one channel, a stream
// that ends when its senders are gone, send with no receiver left, Shared, Atomic, and the values a channel still holds
// when it is freed.
const syncProgram = `
import "std/core"
import "std/io"
import "std/sync"
import "std/thread"
import "std/vec"

struct Job {
    n: i64,
}

impl Drop for Job {
    fn drop(inout self) {
        if self.n < 0 {
            io.println("dropped queued job")
        }
    }
}

fn join_all(sink hs: vec.Vec<thread.JoinHandle<i32>>) -> i32 {
    var all = hs
    var sum = 0
    while all.len() > 0 {
        match all.pop() {
            Option.Some(h) => sum += h.join()
            Option.None => {}
        }
    }
    return sum
}

fn main() -> i32 {
    // A counter changed by 8 threads.
    let count = sync.Mutex<i64>.new(0)
    var hs = vec.Vec<thread.JoinHandle<i32>>.new()
    for i in 0..8 {
        let c = count.clone()
        hs.push(thread.spawn([sink c] || {
            for k in 0..5000 {
                c.lock(|n| { n += 1 })
            }
            return 0
        }))
    }
    join_all(sink hs)
    io.println(count.lock(|n| n))

    // A worker pool: 4 receivers share one channel; the results come back on another.
    let jobs = sync.Receiver<Job>.new(8)
    let results = sync.Receiver<i64>.new(100) // room for every result: main reads them only after sending all jobs
    let submit = jobs.sender()
    var workers = vec.Vec<thread.JoinHandle<i32>>.new()
    for w in 0..4 {
        let rx = jobs.clone()
        let tx = results.sender()
        workers.push(thread.spawn([sink rx, sink tx] || {
            var handled = 0
            rx.each([tx, handled] |job| {
                _ = tx.send(job.n * job.n)
                handled += 1
            })
            return handled
        }))
    }
    core.drop(sink jobs)
    for n in 1..101 {
        _ = submit.send(Job { n: n as i64 })
    }
    core.drop(sink submit) // the workers' streams end, and so does results once they are gone
    var total: i64 = 0
    results.each([total] |sq| { total += sq })
    io.println(total)
    io.println(join_all(sink workers))

    // Sending when no receiver is left gives the value back.
    let gone = sync.Receiver<str>.new(1)
    let orphan = gone.sender()
    core.drop(sink gone)
    match orphan.send("kept") {
        Option.Some(s) => io.println(s)
        Option.None => io.println("sent?")
    }

    // Values still queued when the last handle goes are dropped.
    let pending = sync.Receiver<Job>.new(2)
    let p = pending.sender()
    _ = p.send(Job { n: -1 })
    core.drop(sink p)
    core.drop(sink pending)

    // Shared, read from threads; Atomic.
    let words = sync.Shared<vec.Vec<str>>.new(vec.Vec<str>.new())
    let hits = sync.Atomic.new(0)
    var readers = vec.Vec<thread.JoinHandle<i32>>.new()
    for i in 0..3 {
        let w = words.clone()
        let h = hits.clone()
        readers.push(thread.spawn([sink w, sink h] || {
            let n = w.read(|v| v.len())
            h.add(1)
            return n as i32
        }))
    }
    join_all(sink readers)
    let swapped = hits.compare_exchange(3, 30)
    io.println(hits.load())
    if !swapped {
        return 1
    }
    return 0
}
`

const syncWant = "40000\n338350\n100\nkept\ndropped queued job\n30\n"

func TestSync(t *testing.T) {
	t.Parallel()
	code, out := buildAndRunProject(t, writeProject(t, map[string]string{"app/main.aster": syncProgram}))
	if code != 0 || out != syncWant {
		t.Fatalf("exit %d, output %q, want %q", code, out, syncWant)
	}
}

func TestSyncUnderSanitizers(t *testing.T) {
	t.Parallel()
	for _, san := range requireSanitizers(t) {
		code, out := runSanitized(t, sanitizedProgram(t, syncProgram, san))
		if code != 0 || out != syncWant {
			t.Fatalf("%s: exit %d, output %q", san, code, out)
		}
	}
}

// Locking a mutex again inside its own lock call would deadlock; it panics instead.
func TestSyncRelockPanics(t *testing.T) {
	t.Parallel()
	root := writeProject(t, map[string]string{"app/main.aster": `
import "std/sync"
fn main() -> i32 {
    let m = sync.Mutex<i32>.new(1)
    return m.lock([m] |a| m.lock(|b| b))
}
`})
	bin := root + "/bin"
	opts := packageOptions(t)
	opts.Output = bin
	if _, err := driver.BuildProject(root, "app", opts); err != nil {
		t.Fatal(err)
	}
	code, out := runSanitized(t, bin)
	if code == 0 || !strings.Contains(out, "Mutex locked again by the thread that holds it") {
		t.Fatalf("exit %d, output %q", code, out)
	}
}

// A closure's return type can come from its body when the callee's is a type parameter.
func TestClosureReturnInference(t *testing.T) {
	t.Parallel()
	code, out := buildAndRun(t, `
struct Box<T> { v: T, }
impl<T> Box<T> {
    fn with<R>(inout self, f: fn(inout T) -> R) -> R {
        let r = f(inout self.v)
        return r
    }
}
fn apply<T, R>(inout x: T, f: fn(inout T) -> R) -> R { return f(inout x) }
fn inner<T>(inout b: Box<T>) -> i32 { return b.with(|v| 3) }
fn main() -> i32 {
    var b = Box<i32> { v: 1 }
    let n = b.with(|v| {
        v += 4
        return v * 2
    })
    b.with(|v| { v += 1 })
    var t = Box<str> { v: "a" }
    let s = t.with(|v| {
        if v == "a" { return "was a" }
        return "other"
    })
    var k = 5
    let doubled = apply(inout k, |x| x * 2)
    if s != "was a" { return 1 }
    return n + b.v + inner(inout t) + doubled
}
`)
	if code != 29 {
		t.Fatalf("exit %d, output %q", code, out)
	}
}

func TestClosureReturnInferenceErrors(t *testing.T) {
	t.Parallel()
	const pre = "fn apply<R>(x: i32, f: fn(i32) -> R) -> R { return f(x) }\n"
	cases := []struct{ name, src, want string }{
		{"returns that disagree", `fn main() -> i32 {
    let r = apply(1, |x| {
        if x > 0 { return 1 }
        return "no"
    })
    return 0
}`, "this return gives str, but an earlier one in the closure gives i32"},
		{"a missing return", `fn main() -> i32 {
    let r = apply(1, |x| {
        if x > 0 { return 1 }
    })
    return 0
}`, "can reach its end without returning"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := writeProject(t, map[string]string{"app/main.aster": pre + tc.src + "\n"})
			err := driver.CheckProject(root, "app", packageOptions(t))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want an error with %q", err, tc.want)
			}
		})
	}
}
