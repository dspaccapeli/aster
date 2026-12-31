package tests

import (
	"path/filepath"
	"strings"
	"testing"

	"aster-lang/internal/driver"
)

// A package with a transaction that has to be ended, and a generic type that can hold one.
const linearDB = `
import "std/io"

@linear
pub struct Tx {
    pub id: i32,
    log: str,
}

pub fn begin(id: i32) -> Tx { return Tx { id: id, log: "log" } }

impl Tx {
    pub fn commit(sink self) {
        let Tx { id, log: _ } = sink self
        io.print("commit ")
        io.println(id)
    }

    pub fn rollback(sink self) -> str {
        let Tx { id: _, log } = sink self
        return log
    }

    fn internal(sink self) { self.commit() }
}

pub struct Box<@linear T> { v: T }

impl<@linear T> Box<T> {
    pub fn new(sink v: T) -> Box<T> { return Box<T> { v: v } }

    pub fn open(sink self) -> T {
        let Box { v } = sink self
        return v
    }
}

impl<T> Box<T> {
    pub fn discard(sink self) {}
}

@linear
pub enum Job { Run(Tx), Stop }

impl Job {
    pub fn finish(sink self) {
        match sink self {
            Job.Run(t) => t.commit()
            Job.Stop => io.println("stop")
        }
    }
}

pub fn run_all(sink jobs: [Job; 2]) {
    let [a, b] = sink jobs
    b.finish()
    a.finish()
}

pub fn must_call(sink f: @linear sink fn()) { f() }
`

const linearProgram = `
import "db"
import "std/io"
import "std/map"
import "std/sync"
import "std/thread"
import "std/vec"

struct D { n: i32 }
impl Drop for D { fn drop(inout self) { io.print("drop ") io.println(self.n) } }
struct Pair<A, B> { a: A, b: B, c: A }

fn split<A, B>(sink p: Pair<A, B>) -> B {
    let Pair { a: _, b, c: _ } = sink p
    io.println("split")
    return b
}

fn middle<T>(sink p: [T; 3]) -> T {
    let [_, x, _] = sink p
    return x
}

fn open(id: i32) -> Result<db.Tx, str> {
    if id < 0 { return Result.Err("negative") }
    return Result.Ok(db.begin(id))
}

fn two(a: i32, b: i32) -> Result<i32, str> {
    var r = open(a)
    r?.commit()
    r = open(b)
    let t = r?
    t.commit()
    return Result.Ok(a + b)
}

// A failure that has to be used up, though nothing in it needs a drop.
@linear
struct Failure { code: i32 }

fn half(n: i32) -> Result<i32, Failure> {
    if n % 2 == 1 { return Result.Err(Failure { code: n }) }
    return Result.Ok(n / 2)
}

fn quarter(n: i32) -> Result<i32, Failure> {
    io.println(half(n)?)
    let h = half(n)
    if h? > 4 {
        match sink h {
            Result.Ok(x) => return half(x)
            Result.Err(e) => return Result.Err(e)
        }
    }
    return Result.Ok(half(h?)? + 100) // h holds no Failure, or this would have returned
}

fn show(sink r: Result<i32, Failure>) {
    match sink r {
        Result.Ok(n) => io.println(n)
        Result.Err(e) => {
            let Failure { code } = sink e
            io.println(-code)
        }
    }
}

fn finish(sink o: Option<db.Tx>) {
    match sink o {
        Option.Some(t) => t.commit()
        Option.None => {}
    }
}

fn main() -> i32 {
    db.begin(1).commit()
    io.println(db.begin(2).rollback())
    io.println(two(3, 4).unwrap_or(-1))
    io.println(two(5, -1).unwrap_or(-1))
    io.println(two(-1, 5).unwrap_or(-1))
    db.Box<db.Tx>.new(db.begin(6)).open().commit()
    db.Box<str>.new("x").discard()
    let jobs: [db.Job; 2] = [db.Job.Run(db.begin(7)), db.Job.Stop]
    db.run_all(sink jobs)

    let captured = db.begin(8)
    db.must_call([sink captured] || captured.commit())

    var v = vec.Vec<db.Tx>.new()
    for i in 0..20 { v.push(db.begin(120 - i)) }
    v.sort_by(|a, b| a.id.cmp(b.id))
    while v.len() > 3 {
        let last = v.pop().unwrap()
        if last.id != 101 + v.len() as i32 { panic("not sorted") }
        _ = last.rollback()
    }
    v.remove(1).commit()
    io.println("drain")
    v.drain_with(|t| t.commit())

    var m = map.Map<str, db.Tx>.new()
    finish(m.replace("a", db.begin(20)))
    finish(m.replace("a", db.begin(21)))
    finish(m.replace("b", db.begin(22)))
    finish(m.replace("c", db.begin(23)))
    finish(m.take("a"))
    finish(m.take("zz"))
    m.drain_with(|k, t| {
        io.print(k)
        io.print(" ")
        t.commit()
    })

    let given = db.begin(30)
    thread.spawn([sink given] || {
        given.commit()
        return db.begin(31)
    }).join().commit()

    let rx = sync.Receiver<db.Tx>.new(2)
    let tx = rx.sender()
    let sender = thread.spawn([sink tx] || {
        for i in 40..45 { finish(tx.send(db.begin(i))) }
        tx.close()
    })
    rx.drain_with(|t| t.commit())
    sender.join()

    io.println(split(Pair<D, str> { a: D { n: 1 }, b: "b", c: D { n: 2 } }))
    let three: [D; 3] = [D { n: 3 }, D { n: 4 }, D { n: 5 }]
    let four = middle(sink three)
    io.println(four.n)
    show(quarter(8))
    show(quarter(20))
    show(quarter(6))
    show(quarter(5))
    return 0
}
`

const linearWant = `commit 1
log
commit 3
commit 4
7
commit 5
-1
-1
commit 6
stop
commit 7
commit 8
commit 102
drain
commit 101
commit 103
commit 20
commit 21
c commit 23
b commit 22
commit 30
commit 31
commit 40
commit 41
commit 42
commit 43
commit 44
drop 1
drop 2
split
b
drop 3
drop 5
4
4
102
10
5
3
-3
-5
drop 4
`

func TestLinear(t *testing.T) {
	t.Parallel()
	runInEveryMode(t, map[string]string{"db/db.aster": linearDB, "app/main.aster": linearProgram}, linearWant)
}

// What another package may do with a linear type, and what std does with one.
func TestLinearRejections(t *testing.T) {
	t.Parallel()
	cases := []struct{ name, src, want string }{
		{"not used up", `let t = db.begin(1)
    io.println(t.id)`, "\"t\" is not used up at the end of its scope: db.Tx is @linear; call commit() or rollback(), or pass it on"},
		{"taken apart elsewhere", `let db.Tx { id: _, log: _ } = db.begin(1)`, `only package "db" can take db.Tx apart, since it is @linear: call commit() or rollback(), or pass it on`},
		{"matched elsewhere", `match db.Job.Stop {
        db.Job.Run(t) => t.commit()
        db.Job.Stop => {}
    }`, `only package "db" can take db.Job apart, since it is @linear: call finish(), or pass it on`},
		{"a generic type of another package", `let b = db.Box<db.Tx>.new(db.begin(1))`, `db.Box<db.Tx> can hold db.Tx, and db.Tx is @linear; call open(), or pass it on`},
		{"a method for plain types", `db.Box<db.Tx>.new(db.begin(1)).discard()`, `has no method "discard" because db.Tx is @linear, and it may drop its T`},
		{"private fields", `let db.Box { v: _ } = db.Box<i32>.new(1)`, `field "v" of struct db.Box<i32> is private to package "db"`},
		{"a mutex", `let m = sync.Mutex<db.Tx>.new(db.begin(1))`, `db.Tx is @linear, but generic struct "Mutex" may drop its T`},
		{"core.drop", `core.drop(db.begin(1))`, `db.Tx is @linear, but "drop" may drop its T; call commit() or rollback(), or pass it on`},
		{"Vec.clear", `var v = vec.Vec<db.Tx>.new()
    v.clear()
    v.drain_with(|t| t.commit())`, `has no method "clear" because db.Tx is @linear, and it may drop its T`},
		{"Vec", `var v = vec.Vec<db.Tx>.new()
    v.push(db.begin(1))`, "std/vec.Vec<db.Tx> can hold db.Tx, and db.Tx is @linear; call drain_with() or with(), or pass it on"},
		{"Map.insert", `var m = map.Map<str, db.Tx>.new()
    m.insert("a", db.begin(1))
    m.drain_with(|k, t| t.commit())`, `has no method "insert" because db.Tx is @linear, and it may drop its V`},
		{"a key", `let m = map.Map<db.Tx, str>.new()`, `db.Tx is @linear, but generic struct "Map" may drop its K`},
		{"a thread that is not joined", `let h = thread.spawn(|| db.begin(1))
    io.println("on")`, "std/thread.JoinHandle<db.Tx> can hold db.Tx, and db.Tx is @linear; call join(), or pass it on"},
		{"a receiver", `let rx = sync.Receiver<db.Tx>.new(1)`, "call drain_with(), or pass it on"},
		{"a sender", `let rx = sync.Receiver<db.Tx>.new(1)
    let tx = rx.sender()
    rx.drain_with(|t| t.commit())`, `"tx" is not used up at the end of its scope: std/sync.Sender<db.Tx> can hold db.Tx, and db.Tx is @linear; call close(), or pass it on`},
		{"what send gives back", `let rx = sync.Receiver<db.Tx>.new(1)
    let tx = rx.sender()
    _ = tx.send(db.begin(1))
    tx.close()
    rx.drain_with(|t| t.commit())`, "`_ =` would drop the Option<db.Tx>"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			root := writeProject(t, map[string]string{"db/db.aster": linearDB, "app/main.aster": `
import "db"
import "std/core"
import "std/io"
import "std/map"
import "std/sync"
import "std/thread"
import "std/vec"

fn main() {
    ` + tc.src + `
}
`})
			opts := packageOptions(t)
			opts.Output = filepath.Join(root, "bin")
			_, err := driver.BuildProject(root, "app", opts)
			if err == nil || !strings.Contains(err.Error(), tc.want) || strings.Count(err.Error(), " error: ") != 1 {
				t.Fatalf("got %v\nwant one error: %q", err, tc.want)
			}
		})
	}
}
