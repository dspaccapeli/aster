package tests

import (
	"fmt"
	"io/fs"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"

	"aster-lang/internal/driver"
)

const emittedCWarningsLib = `import "std/core"
import "std/vec"

pub struct Empty {}
impl core.Encode for Empty {}
impl core.Decode for Empty {}

pub struct Pair<T> {
    pub a: T,
    pub b: T,
}
impl<T: core.Encode> core.Encode for Pair<T> {}
impl<T: core.Decode> core.Decode for Pair<T> {}

pub enum Shape {
    Dot,
    Circle(i32),
    Named(str),
}
impl core.Encode for Shape {}
impl core.Decode for Shape {}

pub struct Boxed<T> {
    pub item: T,
    pub tag: i32,
}

impl<T> Drop for Boxed<T> {
    fn drop(inout self) {
        self.tag = 0
    }
}

pub trait Measurable {
    fn measure(self) -> i64
}

impl Measurable for Shape {
    fn measure(self) -> i64 {
        match self {
            Shape.Dot => { return 0 },
            Shape.Circle(r) => { return r as i64 },
            Shape.Named(s) => { return s.len() as i64 },
        }
    }
}

pub fn total_measure<T: Measurable>(items: Slice<T>) -> i64 {
    var acc: i64 = 0
    for item in items {
        acc += item.measure()
    }
    return acc
}

pub fn make_pair<T>(sink a: T, sink b: T) -> Pair<T> {
    return Pair<T> { a: a, b: b }
}

pub fn generic_try_opt<T>(sink x: Option<T>) -> Option<T> {
    let v = x?
    return Option.Some(v)
}

pub fn generic_try_res<T, E>(sink x: Result<T, E>) -> Result<T, E> {
    let v = x?
    return Result.Ok(v)
}

// A path that ends in a panic drops nothing, so C sees no use of what it owned.
pub fn value_or_panic<T>(sink x: Result<T, vec.Vec<str>>) -> T {
    match sink x {
        Result.Ok(v) => return v
        Result.Err(e) => panic("error")
    }
}

pub fn panics_with_values(sink shape: Shape, c: bool) {
    if c {
        panic("shapes")
    }
    match sink shape {
        Named(name) => panic("named")
        Dot | Circle(_) => panic("other")
    }
}

pub struct Diverging {}
impl Diverging {
    pub borrow by_panic(self) -> i32 {
        panic("no value")
        return 0
    }

    pub borrow by_loop(self) -> i32 {
        while true {}
        return 0
    }
}

pub fn panic_with_local() {
    let owned = Shape.Named("owned")
    panic("no drop")
}

pub fn diverging_closure(n: i32) -> fn() -> i32 {
    return [sink n] || {
        panic("no result")
        return n
    }
}

pub fn default_shapes() -> vec.Vec<Shape> {
    return vec.from([Shape.Dot, Shape.Circle(5), Shape.Named("poly")])
}
`

const emittedCWarningsApp = `import "std/core"
import "std/fs"
import "std/io"
import "std/json"
import "std/map"
import "std/mem"
import "std/os"
import "std/sha256"
import "std/sync"
import "std/text"
import "std/thread"
import "std/time"
import "std/vec"
import "lib"

extern "C" fn aster_str_cmp(a: str, b: str) -> i32

struct Config {
    port: u16,
    host: str,
    tags: vec.Vec<str>,
    shape: lib.Shape,
    pair: lib.Pair<i32>,
    rate: Option<f64>,
    empty: lib.Empty,
}
impl core.Encode for Config {}
impl core.Decode for Config {}

@copy
struct Key {
    a: i32,
    b: u64,
}
impl Display for Key {
    fn write(self, inout b: core.Builder) {
        b.push(self.a)
        b.push(":")
        b.push(self.b)
    }
}

struct Resource {
    id: i32,
    label: str,
}
impl Drop for Resource {
    fn drop(inout self) {
        self.id = -1
    }
}

enum OwnedMsg {
    Empty,
    Payload(Resource),
    Text(str),
}

enum Tree<T> {
    Leaf,
    Fork(vec.Vec<Tree<T>>),
    Of(T),
}
impl<T: core.Encode> core.Encode for Tree<T> {}
impl<T: core.Decode> core.Decode for Tree<T> {}

fn concrete_try_opt(x: Option<i32>) -> Option<i32> {
    let v = x?
    return Option.Some(v + 1)
}

fn concrete_try_res(sink x: Result<i32, str>) -> Result<i32, str> {
    let v = x?
    return Result.Ok(v * 2)
}

fn match_kinds(s: str, n: i32, sink msg: OwnedMsg) -> i32 {
    var score = 0
    match s {
        "alpha" => { score += 1 },
        "beta" => { score += 2 },
        _ => { score += 3 },
    }
    match n {
        0 => { score += 10 },
        1 => { score += 20 },
        _ => { score += 30 },
    }
    match msg {
        OwnedMsg.Empty => { score += 100 },
        OwnedMsg.Payload(res) => { score += res.id },
        OwnedMsg.Text(t) => { score += t.len() as i32 },
    }
    return score
}

fn add_one(x: i32) -> i32 {
    return x + 1
}

fn apply_lent(x: i32, f: fn(i32) -> i32) -> i32 {
    return f(x)
}

fn apply_inout(inout x: i32, f: fn(inout i32)) {
    f(inout x)
}

fn apply_owned(x: i32, sink f: sink fn(i32) -> i32) -> i32 {
    return f(x)
}

fn make_adder(n: i32) -> fn(i32) -> i32 {
    return [sink n] |x| x + n
}

fn map_generic<T, U>(x: T, f: fn(T) -> U) -> U {
    return f(x)
}

fn exercise_closures() -> i32 {
    var acc = 10
    let r1 = apply_lent(5, add_one)
    let r2 = apply_lent(5, [acc] |x| x + acc)
    apply_inout(inout acc, |v| { v += 7 })
    let owned_res = Resource { id: 4, label: "cap" }
    let f: sink fn(i32) -> i32 = [sink owned_res] |x| x + owned_res.id
    let r3 = apply_owned(3, sink f)
    let add5 = make_adder(5)
    let r4 = map_generic(r1 + r2 + r3 + add5(2), |v| v * 2)
    return acc + r4
}

fn exercise_ints_and_ptrs() -> i32 {
    let a: i32 = 100
    let b: i32 = 25
    let w1 = a.wrapping_add(b)
    let w2 = a.wrapping_sub(b)
    let w3 = a.wrapping_mul(b)
    _ = a.checked_add(b)
    _ = a.checked_sub(b)
    _ = a.checked_mul(b)

    let ua: u64 = 42
    let ub: u64 = 7
    let uw = ua.wrapping_add(ub).wrapping_sub(1).wrapping_mul(2)
    _ = ua.checked_add(ub)

    var p = Ptr<i32>.null()
    var first: i32 = 0
    unsafe {
        p = Ptr<i32>.alloc(4)
        p.add(0).write(w1)
        p.add(1).write(w2)
        p.add(2).write(w3)
        p = p.realloc(8)
        first = p.add(0).read()
        p.free()
    }
    let buf = mem.new_buffer(16)
    let b0 = buf.len() as i32
    return first + (uw as i32) + b0
}

fn exercise_stdlib() -> i32 {
    // std/vec & Slice
    var v = lib.default_shapes()
    let m = lib.total_measure(v.as_slice())
    var nums = vec.from([1, 2, 3, 4, 5])
    var sum = 0
    for x in nums.as_slice()[1..4] {
        sum += x
    }
    for i in 0..5 {
        if i == 3 {
            continue
        }
        sum += i
    }

    // std/map & Hash/Eq/Display
    var mp = map.Map<Key, str>.new()
    let k = Key { a: 1, b: 2 }
    mp.insert(k, "hello")
    var b = core.Builder.new()
    b.push(k)
    let key_str = b.into_str()

    // std/text
    let joined = text.join(["a", "b", "c"], ",")
    let trimmed = text.trim("  hi  ")

    // std/fs path helpers
    let cleaned = fs.clean("a/b/../c")
    let joined_path = fs.join([fs.dir("a/b/c.txt"), fs.base("a/b/c.txt")])
    _ = fs.ext("archive.tar.gz")
    _ = fs.rel("/a/b", "/a/c")

    // std/json
    let cfg = Config {
        port: 8080,
        host: "localhost",
        tags: vec.from([joined, trimmed, cleaned, joined_path]),
        shape: lib.Shape.Circle(9),
        pair: lib.make_pair(1, 2),
        rate: Option.Some(0.5),
        empty: lib.Empty {},
    }
    let cfg2 = cfg.clone()
    let eq_ok = cfg == cfg2
    let encoded = json.encode(cfg)
    _ = json.parse(encoded)

    // Recursive generic Tree + Encode
    let tree = Tree<i32>.Fork(vec.Vec<Tree<i32>>.new().with(Tree<i32>.Leaf).with(Tree<i32>.Of(1)))
    _ = json.encode(tree)

    // std/sha256
    let digest = sha256.hex(key_str)

    // std/time
    let dur = time.Duration.from_millis(10)
    _ = dur.as_nanos()

    // std/sync & std/thread (Mutex + Channel)
    let mu = sync.Mutex<i32>.new(0)
    let mu2 = mu.clone()
    let rx = sync.Receiver<i32>.new(4)
    let tx = rx.sender()
    let h = thread.spawn([sink mu2, sink tx] || {
        mu2.lock(|n| { n += 1 })
        _ = tx.send(42)
        return 1
    })
    var received = 0
    while true {
        match rx.recv() {
            Option.Some(val) => {
                received = val
                break
            },
            Option.None => { break },
        }
    }
    let th_res = h.join() + received

    // std/os
    _ = os.args()

    // extern "C"
    var cmp: i32 = 0
    unsafe { cmp = aster_str_cmp("a", "b") }

    // std/io
    if eq_ok && digest.len() == 64 && cmp < 0 {
        io.println("ok")
    }

    // Generic Drop + ?
    _ = lib.Boxed<Resource> { item: Resource { id: 7, label: "b" }, tag: 1 }
    _ = concrete_try_opt(Option.Some(1))
    _ = concrete_try_res(Result.Ok(2))
    _ = lib.generic_try_opt(Option.Some(3))
    _ = lib.generic_try_res(Result<i32, str>.Ok(4))

    return (m as i32) + sum + th_res
}

fn main() -> i32 {
    let a = match_kinds("alpha", 1, OwnedMsg.Payload(Resource { id: 5, label: "m" }))
    let b = exercise_closures()
    let c = exercise_ints_and_ptrs()
    let d = exercise_stdlib()
    if a + b + c + d == 0 {
        return 1
    }
    return 0
}
`

func TestEmittedCStrictWarnings(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name    string
		release bool
	}{
		{name: "debug_d3", release: false},
		{name: "release_pertype", release: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			root := writeProject(t, map[string]string{
				"lib/lib.aster":  emittedCWarningsLib,
				"app/main.aster": emittedCWarningsApp,
			})
			cacheDir := t.TempDir()
			outBin := filepath.Join(t.TempDir(), "app")

			opts := packageOptions(t)
			opts.CacheDir = cacheDir
			opts.GlobalCacheDir = cacheDir
			opts.Output = outBin
			opts.Release = tc.release

			if _, err := driver.BuildProject(root, "app", opts); err != nil {
				t.Fatalf("BuildProject (%s) failed:\n%v", tc.name, err)
			}
			if out, err := exec.Command(outBin).CombinedOutput(); err != nil {
				t.Fatalf("running built binary (%s) failed: %v\n%s", tc.name, err, out)
			}

			var cFiles []string
			var incDirs []string
			incSeen := make(map[string]bool)
			addInc := func(dir string) {
				if !incSeen[dir] {
					incSeen[dir] = true
					incDirs = append(incDirs, dir)
				}
			}
			addInc(opts.RuntimeDir)

			err := filepath.WalkDir(cacheDir, func(path string, d fs.DirEntry, err error) error {
				if err != nil {
					return err
				}
				if d.IsDir() {
					if d.Name() == "include" {
						addInc(path)
					}
					return nil
				}
				if strings.HasSuffix(d.Name(), ".c") {
					// Skip copied runtime/std hand-written C sources under src/ if any; check emitted package .c files.
					rel, _ := filepath.Rel(cacheDir, path)
					if strings.HasPrefix(rel, "src"+string(filepath.Separator)) {
						return nil
					}
					cFiles = append(cFiles, path)
				}
				return nil
			})
			if err != nil {
				t.Fatalf("walk cache dir: %v", err)
			}
			sort.Strings(cFiles)
			if len(cFiles) < 5 {
				t.Fatalf("expected at least 5 emitted .c files in %s, found %d: %v", cacheDir, len(cFiles), cFiles)
			}

			ccCfg := driver.ResolveCC("")
			baseArgs := []string{"-std=c11", "-Wall", "-Wextra", "-Werror", "-fsyntax-only"}
			if ccCfg.Sysroot != "" {
				baseArgs = append(baseArgs, "-isysroot", ccCfg.Sysroot)
			}
			for _, inc := range incDirs {
				baseArgs = append(baseArgs, "-iquote", inc)
			}

			type failure struct {
				file string
				out  string
			}
			var mu sync.Mutex
			var failures []failure
			var wg sync.WaitGroup
			sem := make(chan struct{}, 4)

			for _, cf := range cFiles {
				wg.Add(1)
				go func(cf string) {
					defer wg.Done()
					sem <- struct{}{}
					defer func() { <-sem }()

					args := append(append([]string(nil), baseArgs...), cf)
					out, err := exec.Command(ccCfg.Compiler, args...).CombinedOutput()
					if err != nil {
						mu.Lock()
						failures = append(failures, failure{
							file: filepath.Base(cf),
							out:  strings.TrimSpace(string(out)),
						})
						mu.Unlock()
					}
				}(cf)
			}
			wg.Wait()

			if len(failures) > 0 {
				sort.Slice(failures, func(i, j int) bool { return failures[i].file < failures[j].file })
				var sb strings.Builder
				fmt.Fprintf(&sb, "%d/%d emitted C files failed strict warning check (%s %s):\n",
					len(failures), len(cFiles), ccCfg.Compiler, strings.Join(baseArgs, " "))
				for _, f := range failures {
					fmt.Fprintf(&sb, "\n--- %s ---\n%s\n", f.file, f.out)
				}
				t.Fatal(sb.String())
			}
			t.Logf("verified %d emitted .c files cleanly with %s %s", len(cFiles), ccCfg.Compiler, strings.Join(baseArgs, " "))
		})
	}
}
