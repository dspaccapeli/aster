package tests

import (
	"path/filepath"
	"strings"
	"testing"

	"aster-lang/internal/driver"
)

// Short text is kept in the str itself, and longer text in a block that is counted. Nothing but the time they take tells
// them apart: these programs go through every length around the limit, 15 bytes.
func TestShortAndLongText(t *testing.T) {
	t.Parallel()
	files := map[string]string{
		"c/c.h": "#include <stddef.h>\nsize_t c_length(const char* s);\nint c_same(const char* a, const char* b);\n",
		"c/c.c": "#include \"c.h\"\n#include <string.h>\nsize_t c_length(const char* s) { return strlen(s); }\nint c_same(const char* a, const char* b) { return strcmp(a, b) == 0; }\n",
		"c/c.aster": `extern "C" fn c_length(s: str) -> usize
extern "C" fn c_same(a: str, b: str) -> i32
pub fn length(s: str) -> usize { unsafe { return c_length(s) } }
pub fn same(a: str, b: str) -> bool { unsafe { return c_same(a, b) == 1 } }
pub fn length_of_part(s: str, a: usize, b: usize) -> usize { unsafe { return c_length(s[a..b]) } }
`,
		"app/main.aster": `import "c"
import "std/core"
import "std/io"
import "std/map"
import "std/thread"
import "std/vec"

const ALL: str = "abcdefghijklmnopqrstuvwxyz0123456789"

struct Row { name: str, n: usize }
enum Node { Leaf(str), Pair(Row), Empty }

// The first n bytes of ALL, put together byte by byte.
fn made(n: usize) -> str {
    var b = core.Builder.new()
    for i in 0..n { unsafe { b.push_byte(ALL[i]) } }
    return b.into_str()
}

fn check(ok: bool, what: str, n: usize) {
    if !ok {
        io.print(what)
        io.print(" at ")
        io.println(n)
    }
}

fn move_around(sink node: Node) -> str {
    match node {
        Node.Leaf(s) => return s
        Node.Pair(r) => return r.name
        Node.Empty => return ""
    }
}

fn lengths() {
    var seen = map.Map<str, usize>.new()
    var kept = vec.Vec<str>.new()
    for n in 0..37 {
        let m = n as usize
        let s = made(m)
        let part = ALL[0..m]
        check(s.len() == m && part.len() == m, "len", m)
        check(s == part && part == s, "==", m)
        check(s.hash() == part.hash(), "hash", m)
        check(s.cmp(part) == 0, "cmp", m)
        if m > 0 {
            check(s != ALL[0..m - 1] && s != ALL[1..m + 1 - 1], "!=", m)
            check(ALL[0..m - 1].cmp(s) < 0, "order", m)
            check(s[m - 1] == ALL[m - 1], "last byte", m)
            check(s[0..m - 1] == ALL[0..m - 1], "part", m)
        }
        check(c.length(s) == m && c.same(s, part), "C string", m)
        check(c.length_of_part(ALL, 0, m) == m, "part as a C string", m)
        check(move_around(Node.Leaf(s)) == s, "payload", m)
        check(move_around(Node.Pair(Row { name: part, n: m })) == s, "field of a payload", m)
        seen.insert(s, m)
        kept.push(s)
    }
    // The vector has moved its elements several times by now.
    for n in 0..37 {
        let m = n as usize
        check(kept[m] == ALL[0..m], "element", m)
        match seen.get(ALL[0..m]) {
            Option.Some(v) => check(v == m, "map value", m)
            Option.None => check(false, "map key", m)
        }
    }
    check(seen.len() == 37, "map size", seen.len())
}

fn literals() {
    check(made(3) == "abc" && "abc" == made(3), "short literal", 3)
    check(made(15) == "abcdefghijklmno", "literal", 15)
    check(made(16) == "abcdefghijklmnop", "literal", 16)
    check("abc".hash() == made(3).hash(), "hash of a literal", 3)
    check("a\0b" != "a\0c" && "a\0b".len() == 3, "zero byte", 3)
    var b = core.Builder.new()
    b.push("a\0b")
    check(b.to_str() == "a\0b" && b.to_str() != "a", "zero byte in a builder", 3)
    check(b.into_str() != "a\0b\0", "zero byte at the end", 4)
}

fn builders() {
    var b = core.Builder.new()
    for n in 0..37 {
        let m = n as usize
        check(b.len() == m && b.is_empty() == (m == 0), "builder len", m)
        let now = b.to_str()
        check(now == ALL[0..m], "to_str", m)
        if m < 36 { b.push(ALL[m..m + 1]) }
        check(now == ALL[0..m], "to_str after the builder went on", m)
    }
    b.clear()
    check(b.is_empty() && b.to_str() == "", "clear", 0)
    b.push(-42)
    b.push(true)
    b.push(1.5)
    check(b.to_str() == "-42true1.5", "after clear", 10)
    b.push(18446744073709551615 as u64)
    check(b.into_str() == "-42true1.518446744073709551615", "a number over the limit", 30)

    var short = core.Builder.with_capacity(100)
    check(short.is_empty() && short.to_str() == "", "with_capacity", 0)
    short.push("xy")
    check(short.into_str() == "xy", "short text from a long buffer", 2)
    var unused = core.Builder.with_capacity(100)
    var same = core.Builder.new()
    same.push(ALL[0..15])
    let text = same.to_str()
    same.push(text)
    same.push(text)
    check(same.into_str() == "abcdefghijklmnoabcdefghijklmnoabcdefghijklmno", "text pushed onto itself", 45)
}

fn threads() {
    var all = vec.Vec<thread.JoinHandle<usize>>.new()
    for n in 14..18 {
        let s = made(n as usize)
        all.push(thread.spawn([sink s] || {
            var total: usize = 0
            for _i in 0..1000 {
                let copy = s
                total += copy.len()
            }
            return total
        }))
    }
    var total: usize = 0
    while true {
        match all.pop() {
            Option.Some(t) => total += t.join()
            Option.None => break
        }
    }
    check(total == 62000, "threads", total)
}

fn main() -> i32 {
    lengths()
    literals()
    builders()
    threads()
    io.println("done")
    return 0
}
`,
	}
	for _, release := range []bool{false, true} {
		for _, san := range append([]string{""}, sanitizerModes()...) {
			if release && san != "" {
				continue
			}
			root := writeProject(t, files)
			opts := packageOptions(t)
			opts.Release, opts.Sanitizer = release, san
			opts.CacheDir, opts.Output = filepath.Join(root, "cache"), filepath.Join(root, "bin")
			if _, err := driver.BuildProject(root, "app", opts); err != nil {
				t.Fatalf("release %v, sanitizer %q: %v", release, san, err)
			}
			if code, out := runSanitized(t, opts.Output); code != 0 || out != "done\n" {
				t.Errorf("release %v, sanitizer %q: exit %d, output:\n%s", release, san, code, out)
			}
		}
	}
}

// A Builder changes its block where it is, so two of them must never have the same one: it has no Clone, and neither has
// what holds one. It can still move, also to another thread.
func TestBuilderIsNotCopied(t *testing.T) {
	t.Parallel()
	const why = "it has a Drop of its own"
	for _, tc := range []struct{ name, use string }{
		{"clone", "let c = b.clone()"},
		{"clone of what holds one", "let l = Log { out: b }\n    let c = l.clone()"},
		{"equality", "let c = b == core.Builder.new()"},
		{"text", "io.println(b)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := writeProject(t, map[string]string{"app/main.aster": `import "std/core"
import "std/io"
struct Log { out: core.Builder }
fn main() -> i32 {
    var b = core.Builder.new()
    b.push("text that is longer than fifteen bytes")
    ` + tc.use + `
    return 0
}
`})
			opts := packageOptions(t)
			opts.CacheDir, opts.Output = filepath.Join(root, "cache"), filepath.Join(root, "bin")
			if _, err := driver.BuildProject(root, "app", opts); err == nil || !strings.Contains(err.Error(), why) {
				t.Errorf("error %v, want one with %q", err, why)
			}
		})
	}
	code, out := buildAndRun(t, `import "std/core"
import "std/io"
import "std/thread"
fn main() -> i32 {
    var b = core.Builder.new()
    b.push("text that is longer than fifteen bytes")
    let t = thread.spawn([sink b] || {
        var mine = b
        mine.push("!")
        return mine.into_str()
    })
    io.println(t.join())
    return 0
}
`)
	if code != 0 || out != "text that is longer than fifteen bytes!\n" {
		t.Errorf("exit %d, output %q", code, out)
	}
}
