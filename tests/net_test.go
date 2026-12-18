package tests

import "testing"

// netProgram runs @aster/net over loopback: a refused connection, 100 client tasks at once against a server that gives
// every connection a task, a thread as a client, end of stream, and a 4 MB write that waits for room many times.
const netProgram = `
import "std/core"
import "std/io"
import "@aster/net"
import "std/sync"
import "@aster/task"
import "std/thread"

// Reads until n bytes have come, or the peer closes.
fn read_n(inout c: net.Conn, n: usize) -> Result<str, net.Error> {
    var b = core.Builder.new()
    while b.len() < n {
        let part = c.read(n - b.len())?
        if part.len() == 0 {
            break
        }
        b.push(part)
    }
    return Result.Ok(b.to_str())
}

// Echoes until the peer closes; returns the bytes echoed.
fn echo(sink conn: net.Conn) -> Result<i32, net.Error> {
    var c = conn
    var total = 0
    while true {
        let data = c.read(4096)?
        if data.len() == 0 {
            return Result.Ok(total)
        }
        total += data.len() as i32
        c.write(data)?
    }
    return Result.Ok(total)
}

fn or_report(r: Result<i32, net.Error>) -> i32 {
    match r {
        Result.Ok(n) => return n
        Result.Err(e) => {
            io.println(e)
            return -1
        }
    }
}

// Accepts n connections, each echoed by a task of its own; sends each one's byte count on done.
fn serve(sink l: net.Listener, n: i32, sink done: sync.Sender<i32>) -> Result<i32, net.Error> {
    for i in 0..n {
        let c = l.accept()?
        let d = done.clone()
        task.spawn([sink c, sink d] || {
            d.send(or_report(echo(sink c)))
            return 0
        })
    }
    return Result.Ok(0)
}

// Sends rounds numbered lines and checks each comes back.
fn client(port: u16, id: i32, rounds: i32) -> Result<i32, net.Error> {
    var c = net.connect("127.0.0.1", port)?
    var ok = 0
    for r in 0..rounds {
        var b = core.Builder.new()
        b.push("client ")
        b.push(id)
        b.push(" round ")
        b.push(r)
        let msg = b.to_str()
        c.write(msg)?
        let back = read_n(inout c, msg.len())?
        if back == msg {
            ok += 1
        }
    }
    return Result.Ok(ok)
}

// Reads exactly n bytes from one connection and answers with how many it got.
fn sink_bytes(sink l: net.Listener, n: usize) -> Result<i32, net.Error> {
    var c = l.accept()?
    let got = read_n(inout c, n)?
    var b = core.Builder.new()
    b.push(got.len())
    c.write(b.to_str())?
    return Result.Ok(0)
}

fn run() -> Result<i32, net.Error> {
    // Refused: nothing listens on a port that was just freed.
    let gone = net.listen("127.0.0.1", 0)?
    let free_port = gone.port()
    core.drop(sink gone)
    match net.connect("127.0.0.1", free_port) {
        Result.Ok(c) => io.println("connected to nothing")
        Result.Err(e) => io.println(e)
    }

    // 100 client tasks at once against one server task that gives every connection a task.
    let l = net.listen("127.0.0.1", 0)?
    let port = l.port()
    let done = sync.Receiver<i32>.new(200)
    let to_done = done.sender()
    let server = task.spawn([sink l, sink to_done] || or_report(serve(sink l, 101, sink to_done)))
    let oks = sync.Receiver<i32>.new(200)
    for id in 0..100 {
        let tx = oks.sender()
        task.spawn([sink tx, port, id] || {
            tx.send(or_report(client(port, id, 20)))
            return 0
        })
    }
    var ok = 0
    for i in 0..100 {
        match oks.recv() {
            Option.Some(n) => ok += n
            Option.None => {}
        }
    }
    io.println(ok)

    // A thread as the client, against the same server.
    let th = thread.spawn([port] || or_report(client(port, 1000, 50)))
    io.println(th.join())
    server.join()
    var echoed = 0
    for i in 0..101 {
        match done.recv() {
            Option.Some(n) => echoed += n
            Option.None => {}
        }
    }
    io.println(echoed > 0)

    // End of stream: the client closes at once, and the server's read gives "".
    let l2 = net.listen("127.0.0.1", 0)?
    let port2 = l2.port()
    let eos = task.spawn([sink l2] || {
        match l2.accept() {
            Result.Ok(c) => {
                var c = c
                match c.read(100) {
                    Result.Ok(s) => return s.len() as i32
                    Result.Err(e) => return -1
                }
            }
            Result.Err(e) => return -2
        }
    })
    let quick = net.connect("127.0.0.1", port2)?
    core.drop(sink quick)
    io.println(eos.join())

    // 4 MB in one write: far more than a socket holds, so the writer waits for room many times.
    let l3 = net.listen("127.0.0.1", 0)?
    let port3 = l3.port()
    let big = 4194304 as usize
    let reader = task.spawn([sink l3, big] || or_report(sink_bytes(sink l3, big)))
    var data = core.Builder.new()
    while data.len() < big {
        data.push("0123456789abcdef")
    }
    var c = net.connect("127.0.0.1", port3)?
    io.println(c.write(data.to_str())?)
    io.println(read_n(inout c, 7)?)
    reader.join()
    return Result.Ok(0)
}

fn main() -> i32 {
    return or_report(run())
}
`

const netWant = "connect: Connection refused\n2000\n50\ntrue\n0\n4194304\n4194304\n"

func TestNet(t *testing.T) {
	code, out := buildAndRunProject(t, writeProject(t, map[string]string{"app/main.aster": netProgram}), "app")
	if code != 0 || out != netWant {
		t.Fatalf("exit %d, output %q, want %q", code, out, netWant)
	}
}

func TestNetUnderSanitizers(t *testing.T) {
	for _, san := range requireSanitizers(t) {
		code, out := runSanitized(t, sanitizedProgram(t, netProgram, san))
		if code != 0 || out != netWant {
			t.Fatalf("%s: exit %d, output %q", san, code, out)
		}
	}
}

// manyAcceptorsProgram has far more tasks waiting on one listener than there are workers. If waiting held a worker, as
// it once did for all but one of them, the clients would never run. Tasks whose timeout passes leave the others waiting.
const manyAcceptorsProgram = `
import "std/core"
import "std/io"
import "std/sync"
import "std/vec"
import "@aster/net"
import "@aster/task"

fn serve(l: net.Listener) -> i32 {
    match l.accept() {
        Result.Ok(conn) => {
            var c = conn
            match c.write("ok") {
                Result.Ok(n) => return n as i32
                Result.Err(e) => return -1
            }
        }
        Result.Err(e) => return -2
    }
}

fn gives_up(l: net.Listener) -> i32 {
    match l.accept_timeout(20) {
        Result.Ok(conn) => return -100
        Result.Err(e) => {
            if e.is_timeout() { return 1 }
            return -200
        }
    }
}

fn ask(port: u16) -> i32 {
    match net.connect("127.0.0.1", port) {
        Result.Ok(conn) => {
            var c = conn
            match c.read(16) {
                Result.Ok(s) => return s.len() as i32
                Result.Err(e) => return -3
            }
        }
        Result.Err(e) => return -4
    }
}

fn join_all(inout ts: vec.Vec<task.Task<i32>>) -> i32 {
    var sum = 0
    while true {
        match ts.pop() {
            Option.Some(t) => { sum += t.join() }
            Option.None => { break }
        }
    }
    return sum
}

fn run() -> Result<i32, net.Error> {
    let l = net.listen("127.0.0.1", 0)?
    let port = l.port()
    let shared = sync.Shared<net.Listener>.new(sink l)
    var servers = vec.Vec<task.Task<i32>>.new()
    var impatient = vec.Vec<task.Task<i32>>.new()
    for i in 0..300 {
        let a = shared.clone()
        servers.push(task.spawn([sink a] || a.read(|l| serve(l))))
        let b = shared.clone()
        impatient.push(task.spawn([sink b] || b.read(|l| gives_up(l))))
    }
    io.println(join_all(inout impatient))
    var clients = vec.Vec<task.Task<i32>>.new()
    for i in 0..300 {
        clients.push(task.spawn([port] || ask(port)))
    }
    io.println(join_all(inout clients))
    io.println(join_all(inout servers))
    return Result.Ok(0)
}

fn main() -> i32 {
    match run() {
        Result.Ok(n) => return n
        Result.Err(e) => {
            io.println(e)
            return 1
        }
    }
}
`

func TestManyTasksAcceptOnOneListener(t *testing.T) {
	const want = "300\n600\n600\n"
	for _, san := range append([]string{""}, sanitizerModes()...) {
		code, out := runSanitized(t, sanitizedProgram(t, manyAcceptorsProgram, san))
		if code != 0 || out != want {
			t.Fatalf("sanitizer %q: exit %d, output %q, want %q", san, code, out, want)
		}
	}
}
