package tests

import (
	"strings"
	"testing"
)

const ioStreamingProgram = `
import "std/core"
import "std/fs"
import "std/io"
import "@aster/net"
import "@aster/task"

fn copy_all<R: io.Reader, W: io.Writer>(inout r: R, inout w: W) -> Result<usize, io.Error> {
    return io.copy(inout r, inout w)
}

fn open_io(path: str) -> Result<fs.File, io.Error> {
    let res = fs.open(path)
    match sink res {
        Result.Ok(f) => { return Result.Ok(f) }
        Result.Err(e) => { return Result.Err(io.Error.new(e.code(), "open failed")) }
    }
}

fn create_io(path: str) -> Result<fs.File, io.Error> {
    let res = fs.create(path)
    match sink res {
        Result.Ok(f) => { return Result.Ok(f) }
        Result.Err(e) => { return Result.Err(io.Error.new(e.code(), "create failed")) }
    }
}

fn run_file_streaming(dir: str) -> Result<bool, io.Error> {
    var src_path = core.Builder.new()
    src_path.push(dir)
    src_path.push("/src.txt")
    let sp = src_path.into_str()

    var dst_path = core.Builder.new()
    dst_path.push(dir)
    dst_path.push("/dst.txt")
    let dp = dst_path.into_str()

    // Write via io.Writer on fs.File.
    var wf = create_io(sp)?
    let payload: Slice<u8> = [104, 101, 108, 108, 111, 45, 115, 116, 114, 101, 97, 109]
    let _ = io.write_all(inout wf, payload)?

    // Stream fs.File -> fs.File via generic io.copy.
    var rf = open_io(sp)?
    var df = create_io(dp)?
    let n1 = copy_all(inout rf, inout df)?
    if n1 != 12 {
        return Result.Err(io.Error.new(0, "bad file copy len"))
    }

    // Stream fs.File -> core.Builder via generic io.copy.
    var rf2 = open_io(dp)?
    var out = core.Builder.new()
    let n2 = copy_all(inout rf2, inout out)?
    let out_str = out.into_str()
    if n2 != 12 || out_str != "hello-stream" {
        return Result.Err(io.Error.new(0, "bad builder copy"))
    }
    return Result.Ok(true)
}

fn listen_io() -> Result<net.Listener, io.Error> {
    let res = net.listen("127.0.0.1", 0)
    match sink res {
        Result.Ok(l) => { return Result.Ok(l) }
        Result.Err(e) => { return Result.Err(io.Error.new(e.code(), "listen failed")) }
    }
}

fn connect_io(port: u16) -> Result<net.Conn, io.Error> {
    let res = net.connect("127.0.0.1", port)
    match sink res {
        Result.Ok(c) => { return Result.Ok(c) }
        Result.Err(e) => { return Result.Err(io.Error.new(e.code(), "connect failed")) }
    }
}

fn run_net_streaming() -> Result<bool, io.Error> {
    let listener = listen_io()?
    let port = listener.port()

    let server = task.spawn([sink listener] || {
        let c_res = listener.accept()
        match sink c_res {
            Result.Ok(c) => {
                var conn = c
                let msg: Slice<u8> = [110, 101, 116, 45, 111, 107]
                let _ = io.write_all(inout conn, msg)
                let _ = conn.shutdown_write()
            }
            Result.Err(_) => {}
        }
        return 0
    })

    var client = connect_io(port)?
    var buf = core.Builder.new()
    let n = copy_all(inout client, inout buf)?
    let _ = server.join()
    let got = buf.into_str()
    if n != 6 || got != "net-ok" {
        return Result.Err(io.Error.new(0, "bad net copy"))
    }
    return Result.Ok(true)
}

fn main() -> i32 {
    let dir = "%DIR%"
    match run_file_streaming(dir) {
        Result.Ok(_) => {}
        Result.Err(e) => {
            io.eprintln(e)
            return 1
        }
    }
    match run_net_streaming() {
        Result.Ok(_) => {}
        Result.Err(e) => {
            io.eprintln(e)
            return 2
        }
    }
    io.println("io-stream-ok")
    return 0
}
`

func TestIOReaderWriterAndCopy(t *testing.T) {
	src := strings.ReplaceAll(ioStreamingProgram, "%DIR%", t.TempDir())
	code, out := buildAndRunProject(t, writeProject(t, map[string]string{"app/main.aster": src}), "app")
	if code != 0 || strings.TrimSpace(out) != "io-stream-ok" {
		t.Fatalf("exit %d, output %q", code, out)
	}
}

func TestIOReaderWriterUnderSanitizers(t *testing.T) {
	for _, san := range requireSanitizers(t) {
		src := strings.ReplaceAll(ioStreamingProgram, "%DIR%", t.TempDir())
		code, out := runSanitized(t, sanitizedProgram(t, src, san))
		if code != 0 || strings.TrimSpace(out) != "io-stream-ok" {
			t.Fatalf("%s: exit %d, output %q", san, code, out)
		}
	}
}
