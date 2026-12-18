package driver_test

import (
	"strings"
	"testing"
)

const netSyncPolishProgram = `
import "std/core"
import "std/io"
import "std/net"
import "std/sync"
import "std/task"
import "std/thread"
import "std/vec"

struct Msg {
    id: i32,
    text: str,
}

fn fill_parallel(inout s: Slice<i32>, base: i32) {
    let n = s.len()
    if n <= 32 {
        for i in 0..n {
            s[i] = base + (i as i32)
        }
        return
    }
    let mid = n / 2
    core.split_at(inout s, mid, |a, b| {
        thread.join(|| fill_parallel(inout a, base), || fill_parallel(inout b, base + (mid as i32)))
    })
}

fn main() -> i32 {
    // 1. Listener.accept_timeout on plain OS thread & inside a task
    let l = net.listen("127.0.0.1", 0).unwrap()
    let port = l.port()
    match l.accept_timeout(20) {
        Result.Ok(_) => { return 1 }
        Result.Err(e) => {
            if !e.is_timeout() || !e.op().eq(net.Op.Accept) { return 2 }
        }
    }
    let l2 = net.listen("127.0.0.1", 0).unwrap()
    let t_acc = task.spawn([sink l2] || {
        match l2.accept_timeout(20) {
            Result.Ok(_) => { return 1 }
            Result.Err(e) => {
                if !e.is_timeout() || !e.op().eq(net.Op.Accept) { return 2 }
                return 0
            }
        }
    })
    if t_acc.join() != 0 { return 3 }

    // 2. Half-close shutdown_write + read_timeout in tasks
    let srv = task.spawn([sink l] || {
        var c = l.accept_timeout(2000).unwrap()
        // First read times out because client hasn't sent yet
        match c.read_timeout(64, 25) {
            Result.Ok(_) => { return 10 }
            Result.Err(e) => {
                if !e.is_timeout() || !e.op().eq(net.Op.Read) { return 11 }
            }
        }
        // Now read until client half-closes write side
        var total = core.Builder.new()
        while true {
            let chunk = c.read_timeout(64, 2000).unwrap()
            if chunk.len() == 0 {
                break
            }
            total.push(chunk)
        }
        if total.to_str() != "ping" { return 12 }
        // Server can still write back after client's shutdown_write
        let _ = c.write_timeout("pong", 2000).unwrap()
        return 0
    })

    var cli = net.connect_timeout("127.0.0.1", port, 2000).unwrap()
    task.sleep(45)
    let _ = cli.write_timeout("ping", 2000).unwrap()
    let _ = cli.shutdown_write().unwrap()
    let reply = cli.read_timeout(64, 2000).unwrap()
    if reply != "pong" { return 4 }
    if srv.join() != 0 { return 5 }

    // 3. sync.select send cases (with Option.take for non-@copy Msg)
    let rx = sync.Receiver<Msg>.new(1)
    let tx = rx.sender()
    // Fill capacity 1
    let _ = tx.send(Msg { id: 1, text: "first" })

    // Timeout fires when tx is full; closure for send does NOT run
    var pending: Option<Msg> = Option.Some(Msg { id: 2, text: "second" })
    var timed_out = false
    let ok1 = sync.select(|s| {
        s.send(tx, || pending.take().unwrap())
        s.timeout(20, || { timed_out = true })
    })
    if !ok1 || !timed_out || !pending.is_some() { return 6 }

    // Spawn a drainer task that frees the slot after 15ms; select.send wakes up and sends pending
    let drainer = task.spawn([sink rx] || {
        task.sleep(15)
        let m1 = rx.recv().unwrap()
        let m2 = rx.recv().unwrap()
        if m1.id != 1 || m1.text != "first" || m2.id != 2 || m2.text != "second" {
            return 1
        }
        return 0
    })
    var sent = false
    let ok2 = sync.select(|s| {
        s.send(tx, || {
            sent = true
            return pending.take().unwrap()
        })
        s.timeout(2000, || {})
    })
    if !ok2 || !sent || !pending.is_none() { return 7 }
    if drainer.join() != 0 { return 8 }

    // Receiver is gone: select with only send case returns false
    let ok3 = sync.select(|s| {
        s.send(tx, || Msg { id: 3, text: "dead" })
    })
    if ok3 { return 9 }

    // 4. Work-stealing thread.join from main thread and from inside a task
    var v = vec.Vec<i32>.with_capacity(512)
    for i in 0..512 {
        v.push(0)
    }
    fill_parallel(inout v.as_slice(), 100)
    for i in 0..v.len() {
        if v[i] != 100 + (i as i32) { return 13 }
    }
    let tk_join = task.spawn(|| {
        var tv = vec.Vec<i32>.with_capacity(256)
        for i in 0..256 {
            tv.push(0)
        }
        fill_parallel(inout tv.as_slice(), 10)
        for i in 0..tv.len() {
            if tv[i] != 10 + (i as i32) { return 1 }
        }
        return 0
    })
    if tk_join.join() != 0 { return 14 }

    io.println("net sync polish ok")
    return 0
}
`

func TestNetSyncPolish(t *testing.T) {
	for _, san := range append([]string{""}, sanitizerModes()...) {
		name := san
		if name == "" {
			name = "plain"
		}
		t.Run(name, func(t *testing.T) {
			code, out := runSanitized(t, sanitizedProgram(t, netSyncPolishProgram, san))
			if code != 0 || !strings.Contains(out, "net sync polish ok") || (san != "" && hasSanitizerReport(out)) {
				t.Fatalf("exit %d, output:\n%s", code, out)
			}
		})
	}
}
