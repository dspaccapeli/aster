package tests

import (
	"bufio"
	"io"
	"os/exec"
	"strings"
	"testing"
	"time"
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
	t.Parallel()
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
	t.Parallel()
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

func TestBackgroundPrograms(t *testing.T) {
	t.Parallel()
	src := commandPrelude + `
fn ended(r: Result<os.Exit, os.Error>) -> str {
    match r {
        Result.Ok(e) => return how(e)
        Result.Err(e) => return core.to_str(e)
    }
}
fn so_far(r: Result<Option<os.Exit>, os.Error>) -> str {
    match r {
        Result.Ok(o) => {
            match o {
                Option.Some(e) => return how(e)
                Option.None => return "runs"
            }
        }
        Result.Err(e) => return core.to_str(e)
    }
}
fn began(c: os.Command, piped: Slice<os.Stream>) -> os.Child { return c.start(piped).unwrap() }

// Reads until the program has written all of want, which may come in parts.
fn await(inout p: os.Pipe, want: str) -> bool {
    var got = ""
    while got.len() < want.len() {
        let part = p.read(100).unwrap()
        if part == "" { break }
        got = text.format("{}{}", [got, part])
    }
    return got == want
}

fn main() -> i32 {
    // It writes and answers while both run.
    var talk = began(sh("while read x; do echo \"<$x>\"; done; echo bye; exit 5"), [os.Stream.Stdin, os.Stream.Stdout])
    io.println(talk.stderr.is_none())
    io.println(talk.id() > 1)
    var to = talk.stdin.take().unwrap()
    var from = talk.stdout.take().unwrap()
    for word in ["one", "two"] {
        io.println(to.write(text.format("{}\n", [word])).is_ok())
        io.println(await(inout from, text.format("<{}>\n", [word])))
    }
    io.println(so_far(talk.wait_ms(0)))
    io.println(so_far(talk.wait_ms(30)))
    core.drop(sink to) // the end of its input
    io.println(from.read_all().unwrap())
    io.println(from.read(10).unwrap() == "")
    io.println(ended(talk.wait()))
    io.println(ended(talk.wait())) // and again
    io.println(so_far(talk.wait_ms(0)))
    io.println(talk.kill().is_ok())
    io.println(talk.terminate().is_ok())

    // Ending it.
    var a = began(sh("exec sleep 30"), [])
    io.println(a.terminate().is_ok())
    io.println(ended(a.wait()))
    var b = began(sh("trap 'echo cleaning; exit 7' TERM; echo ready; while :; do sleep 0.05; done"), [os.Stream.Stdout])
    var words = b.stdout.take().unwrap()
    io.println(await(inout words, "ready\n"))
    io.println(b.terminate().is_ok())
    io.println(await(inout words, "cleaning\n"))
    io.println(ended(b.wait()))
    var c = began(sh("trap '' TERM; echo ready; exec sleep 30"), [os.Stream.Stdout])
    var deaf = c.stdout.take().unwrap()
    io.println(await(inout deaf, "ready\n"))
    io.println(c.terminate().is_ok())
    io.println(so_far(c.wait_ms(100)))
    io.println(c.kill().is_ok())
    io.println(so_far(c.wait_ms(20000)))

    // A program that ended before anybody asked.
    var early = began(sh("exit 6"), [])
    for i in 0..1000 {
        if so_far(early.wait_ms(0)) != "runs" { break }
        time.sleep(time.Duration.from_millis(20))
    }
    io.println(so_far(early.wait_ms(0)))

    // The time limit counts from the start.
    var limited = sh("exec sleep 30")
    limited.timeout_ms(1000)
    var late = began(limited, [])
    io.println(so_far(late.wait_ms(10)))
    io.println(so_far(late.wait_ms(20000)))
    io.println(ended(late.wait()))
    var parent = sh("sleep 4 & echo before; exit 8") // what it started holds the pipe
    parent.timeout_ms(1000)
    var outlived = began(parent, [os.Stream.Stdout])
    io.println(ended(outlived.wait()))
    show(outlived.output())
    var ample = sh("exit 3")
    ample.timeout_ms(18446744073709551615)
    io.println(ended(ample.run()))

    // Its input is that of the Command, or a pipe instead. More than a pipe holds must not wait for the program.
    var big = "0123456789abcdef"
    for i in 0..15 { big = twice(big) }
    var count = sh("sleep 0.1; wc -c | tr -d ' '")
    count.input(big)
    var counted = began(count, [os.Stream.Stdout])
    show(counted.output())
    var instead = began(count, [os.Stream.Stdin, os.Stream.Stdout])
    var by_hand = instead.stdin.take().unwrap()
    io.println(by_hand.write("12345").is_ok())
    core.drop(sink by_hand)
    show(instead.output())
    var ignored = sh("exit 0")
    ignored.input(big)
    io.println(ended(ignored.run()))

    // Writing to a program that has ended is an error, and does not end this one.
    var gone = began(sh("exit 0"), [os.Stream.Stdin])
    var nobody = gone.stdin.take().unwrap()
    io.println(ended(gone.wait()))
    match nobody.write("anyone?") {
        Result.Ok(_) => io.println("written")
        Result.Err(e) => io.println(e)
    }

    // wait ends its input, so that it can end.
    var cat = began(os.Command.new("cat"), [os.Stream.Stdin, os.Stream.Stdout])
    show(cat.output())

    // All six must reach the read before any can write more than a pipe holds on both streams.
    var all = vec.Vec<os.Child>.new()
    for i in 0..6 {
        let c = sh("echo ready; read go || exit 1; yes | head -c 100000; yes | head -c 90000 >&2")
        all.push(began(c, [os.Stream.Stdin, os.Stream.Stdout, os.Stream.Stderr]))
    }
    for i in 0..all.len() {
        var out = all[i].stdout.take().unwrap()
        if !await(inout out, "ready\n") { return 1 }
        all[i].stdout = Option.Some(out)
    }
    for i in 0..all.len() {
        var gate = all[i].stdin.take().unwrap()
        let _ = gate.write("go\n").unwrap()
    }
    for i in 0..all.len() { lengths(all[i].output()) }

    // Reading in another thread, and one in the way of nothing: a program started meanwhile.
    var ticking = began(sh("for i in 1 2 3 4 5; do echo $i; sleep 0.05; done"), [os.Stream.Stdout])
    var ticks = ticking.stdout.take().unwrap()
    let reader = thread.spawn([sink ticks] || {
        var total = core.Builder.new()
        match io.copy(inout ticks, inout total) {
            Result.Ok(_) => {}
            Result.Err(e) => return e.message()
        }
        return total.to_str()
    })
    show(sh("echo meanwhile").output())
    io.println(ended(ticking.wait()))
    io.println(reader.join())
    var sink_cat = began(os.Command.new("cat"), [os.Stream.Stdin, os.Stream.Stdout])
    var into = sink_cat.stdin.take().unwrap()
    io.println(io.write_all(inout into, [104, 105]).unwrap())
    core.drop(sink into)
    show(sink_cat.output())

    match os.Command.new("aster-has-no-such-program").start([os.Stream.Stdin, os.Stream.Stdout]) {
        Result.Ok(_) => io.println("started")
        Result.Err(e) => io.println(e)
    }

    // One that is dropped goes on. It makes a file once there is another.
    let go = text.format("{}.go", [os.executable().unwrap()])
    let made = text.format("{}.made", [os.executable().unwrap()])
    var maker = sh("for i in $(seq 1000); do test -e \"$GO\" && echo > \"$MADE\" && exit; sleep 0.02; done")
    maker.env("GO", go)
    maker.env("MADE", made)
    core.drop(began(maker, []))
    var check = sh("test -e \"$MADE\" && exit 9; echo > \"$GO\"; for i in $(seq 1000); do test -e \"$MADE\" && exit 0; sleep 0.02; done; exit 1")
    check.env("GO", go)
    check.env("MADE", made)
    io.println(ended(check.run()))

    // And none that has ended is left behind, but for the last.
    for i in 0..20 { core.drop(began(sh("exit 0"), [])) }
    let count_dead = sh("ps -A -o ppid= -o stat= | awk -v p=$PPID '$1 == p && $2 ~ /^Z/' | wc -l | tr -d ' '")
    var dead = ""
    for i in 0..200 {
        dead = count_dead.output().unwrap().stdout
        if dead == "0\n" || dead == "1\n" { break }
        time.sleep(time.Duration.from_millis(20))
    }
    io.println(dead == "0\n" || dead == "1\n")
    return 0
}
`
	runInEveryMode(t, map[string]string{"app/main.aster": src}, `true
true
true
true
true
true
runs
runs
bye

true
code 5
code 5
code 5
true
true
true
signal 15
true
true
true
code 7
true
true
runs
true
signal 9
code 6
runs
timed out
timed out
code 8
code 8, out [before
], err []
code 3
code 0, out [524288
], err []
true
code 0, out [5
], err []
code 0
code 0
write: Broken pipe
code 0, out [], err []
code 0, 100000 and 90000 bytes
code 0, 100000 and 90000 bytes
code 0, 100000 and 90000 bytes
code 0, 100000 and 90000 bytes
code 0, 100000 and 90000 bytes
code 0, 100000 and 90000 bytes
code 0, out [meanwhile
], err []
code 0
1
2
3
4
5

2
code 0, out [hi], err []
run: No such file or directory
code 0
true
`)
}

// A thread that waits for standard input holds its lock, which must not keep a program from starting.
func TestStartWhileAnotherThreadReadsInput(t *testing.T) {
	t.Parallel()
	src := commandPrelude + `
fn main() -> i32 {
    let reader = thread.spawn([] || { return io.read_line().unwrap_or("none") })
    time.sleep(time.Duration.from_millis(200))
    var c = sh("echo started")
    c.input("")
    let _ = c.run()
    io.flush()
    io.println(reader.join())
    return 0
}
`
	bin := sanitizedProgram(t, src, "")
	cmd := exec.Command(bin)
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	stop := time.AfterFunc(20*time.Second, func() { cmd.Process.Kill() })
	defer stop.Stop()
	lines := bufio.NewReader(out)
	if line, _ := lines.ReadString('\n'); line != "started\n" {
		t.Errorf("got %q before the input", line)
	}
	io.WriteString(in, "typed\n")
	rest, _ := io.ReadAll(lines)
	if err := cmd.Wait(); err != nil || string(rest) != "typed\n" {
		t.Fatalf("%v: %q", err, rest)
	}
}

// Where SIGCHLD is ignored, the system does not keep how a program ended. That must not pass for success.
func TestUnknownExitIsAnError(t *testing.T) {
	t.Parallel()
	src := commandPrelude + `
extern "C" fn ignore_children()
extern "C" fn heed_children()

fn main() -> i32 {
    unsafe { ignore_children() }
    match sh("exit 3").run() {
        Result.Ok(e) => io.println(how(e))
        Result.Err(e) => io.println(e)
    }
    var c = sh("exit 3").start([]).unwrap()
    io.println(c.wait().is_err())
    io.println(c.wait().is_err())
    io.println(c.kill().is_ok())
    unsafe { heed_children() }   // LeakSanitizer waits for a child of its own at exit
    return 0
}
`
	files := map[string]string{"app/main.aster": src, "app/signals.h": "void ignore_children(void);\nvoid heed_children(void);\n", "app/signals.c": `#include "signals.h"
#include <signal.h>
void ignore_children(void) { signal(SIGCHLD, SIG_IGN); }
void heed_children(void) { signal(SIGCHLD, SIG_DFL); }
`}
	runInEveryMode(t, files, "wait: No child processes\ntrue\ntrue\ntrue\n")
}
