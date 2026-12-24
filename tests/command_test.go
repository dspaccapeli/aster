package tests

import (
	"strings"
	"testing"
)

const commandPrelude = `import "std/core"
import "std/io"
import "std/os"
import "std/text"
import "std/thread"
import "std/time"
import "std/vec"

fn sh(script: str) -> os.Command {
    var c = os.Command.new("sh")
    c.args(["-c", script])
    return c
}
fn how(e: os.Exit) -> str {
    match e {
        os.Exit.Code(n) => return text.format("code {}", [core.to_str(n)])
        os.Exit.Signal(n) => return text.format("signal {}", [core.to_str(n)])
        os.Exit.TimedOut => return "timed out"
    }
}
fn show(r: Result<os.Output, os.Error>) {
    match r {
        Result.Ok(o) => io.println(text.format("{}, out [{}], err [{}]", [how(o.exit), o.stdout, o.stderr]))
        Result.Err(e) => io.println(e)
    }
}
fn lengths(r: Result<os.Output, os.Error>) {
    match r {
        Result.Ok(o) => io.println(text.format("{}, {} and {} bytes", [how(o.exit), core.to_str(o.stdout.len()), core.to_str(o.stderr.len())]))
        Result.Err(e) => io.println(e)
    }
}
fn twice(s: str) -> str { return text.format("{}{}", [s, s]) }
`

func TestRunningPrograms(t *testing.T) {
	src := commandPrelude + `
fn main() -> i32 {
    show(sh("echo out; echo err >&2; exit 3").output())
    show(sh("kill -9 $$").output())
    show(sh("exec 2>&1; echo together >&2").output())

    // Arguments are not split, expanded or quoted.
    var echo = os.Command.new("printf")
    echo.arg("%s|")
    echo.args(["a b", "*", "$HOME", "\"", "", "a much longer argument, of more than fifteen bytes"])
    show(echo.output())

    show(os.Command.new("aster-has-no-such-program").output())
    show(os.Command.new("./aster-has-no-such-program").output())
    show(os.Command.new("/etc/passwd").output())
    show(os.Command.new("").output())
    var nul = os.Command.new("echo")
    nul.arg("a\0b")
    show(nul.output())

    // More than a pipe holds, on both streams: reading one after the other would hang.
    lengths(sh("yes | head -c 300000; yes | head -c 200000 >&2").output())
    lengths(sh("yes | head -c 200000 >&2; yes | head -c 300000").output())

    var big = "0123456789abcdef"
    for i in 0..15 { big = twice(big) }
    var cat = os.Command.new("cat")
    cat.input(big)
    lengths(cat.output())
    lengths(cat.output()) // it can run again
    var unread = sh("exit 0")
    unread.input(big)
    lengths(unread.output())
    var closed = sh("exec 0<&-; echo done")
    closed.input(big)
    show(closed.output())
    show(sh("cat; echo end").output()) // nothing to read
    var nothing = os.Command.new("cat")
    nothing.input("")
    show(nothing.output())

    var c = sh("pwd; echo $ASTER_A; echo $ASTER_B; echo $ASTER_C")
    let _ = os.set_env("ASTER_B", "from the parent")
    let _ = os.set_env("ASTER_C", "from the parent")
    c.env("ASTER_A", "1")
    c.env("ASTER_B", "x=2")
    c.env("ASTER_A", "last")
    c.dir("/")
    show(c.output())
    io.println(os.env("ASTER_A").is_none())
    c.dir("/no/such/directory")
    show(c.output())

    var slow = sh("echo before; exec sleep 20")
    slow.timeout_ms(1000)
    show(slow.output())
    io.println(how(slow.run().unwrap_or(os.Exit.Code(9))))
    // What the program started holds the pipe, and goes on.
    var orphan = sh("sleep 6 & echo before; wait")
    orphan.timeout_ms(1000)
    let start = time.Instant.now()
    show(orphan.output())
    io.println(start.elapsed().as_millis() < 5000)
    var fast = sh("echo in time")
    fast.timeout_ms(60000)
    show(fast.output())

    io.println("shared:")
    match sh("cat; echo inherited; exit 4").run() {
        Result.Ok(e) => io.println(how(e))
        Result.Err(e) => io.println(e)
    }
    var given = sh("read x; echo got $x")
    given.input("this\n")
    match given.run() {
        Result.Ok(e) => io.println(e.is_ok())
        Result.Err(e) => io.println(e)
    }

    io.println(os.find_program("sh").is_some())
    io.println(os.find_program("aster-has-no-such-program").is_none())
    io.println(os.executable().is_ok())

    // Several at once. A program that held another's pipe would keep it from ending.
    var jobs = vec.Vec<thread.JoinHandle<bool>>.new()
    for i in 0..4 {
        jobs.push(thread.spawn([sink i] || {
            for k in 0..4 {
                let word = text.format("{}-{}", [core.to_str(i), core.to_str(k)])
                var c = os.Command.new("cat")
                c.input(word)
                match c.output() {
                    Result.Ok(o) => {
                        if o.stdout != word { return false }
                    }
                    Result.Err(_) => return false
                }
            }
            return true
        }))
    }
    var ok = true
    while true {
        match jobs.pop() {
            Option.Some(j) => ok = j.join() && ok
            Option.None => break
        }
    }
    io.println(ok)
    return 0
}
`
	runInEveryMode(t, map[string]string{"app/main.aster": src}, `code 3, out [out
], err [err
]
signal 9, out [], err []
code 0, out [together
], err []
code 0, out [a b|*|$HOME|"||a much longer argument, of more than fifteen bytes|], err []
run: No such file or directory
run: No such file or directory
run: Permission denied
run: No such file or directory
run: Invalid argument
code 0, 300000 and 200000 bytes
code 0, 300000 and 200000 bytes
code 0, 524288 and 0 bytes
code 0, 524288 and 0 bytes
code 0, 0 and 0 bytes
code 0, out [done
], err []
code 0, out [end
], err []
code 0, out [], err []
code 0, out [/
last
x=2
from the parent
], err []
true
run: No such file or directory
timed out, out [before
], err []
before
timed out
timed out, out [before
], err []
true
code 0, out [in time
], err []
shared:
inherited
code 4
got this
true
true
true
true
true
`)
}

// A program that is not told otherwise shares this one's streams, in order.
func TestProgramSharesTheStreams(t *testing.T) {
	src := commandPrelude + `
fn main() -> i32 {
    io.print("first ")
    let _ = sh("printf 'second '").run()
    io.println("third")
    return 0
}
`
	if code, out := buildAndRunSrc(t, src); code != 0 || strings.TrimSpace(out) != "first second third" {
		t.Fatalf("exit %d: %q", code, out)
	}
}
