package tests

import "testing"

// Vec.sort and sort_by, on sizes around those where the algorithm changes and on orders that are hard for some algorithms.
// Every element counts itself, so that one that is lost or dropped twice shows.
func TestSort(t *testing.T) {
	t.Parallel()
	src := `import "std/core"
import "std/io"
import "std/sync"
import "std/vec"

struct E { key: i64, at: usize, name: str, live: sync.Atomic }
impl Drop for E { fn drop(inout self) { self.live.add(-1) } }
impl core.Ord for E { fn cmp(self, other: Self) -> i32 { return self.key.cmp(other.key) } }

fn key(shape: usize, i: usize, n: usize, inout seed: i64) -> i64 {
    match shape {
        0 => {
            seed = (seed * 1103515245 + 12345) % 2147483648
            return seed / 65536 % 50 // so that many are equal
        }
        1 => return i as i64
        2 => return (n - i) as i64
        3 => return 7
        4 => return (i % 2) as i64
        _ => return core.min(i, n - i) as i64 // up and down again
    }
}

fn check(shape: usize, n: usize, live: sync.Atomic) {
    var v = vec.Vec<E>.new()
    var seed: i64 = 1
    var sum: i64 = 0
    for i in 0..n {
        let k = key(shape, i, n, inout seed)
        sum += k
        live.add(1)
        v.push(E { key: k, at: i, name: core.to_str(k), live: live.clone() })
    }
    v.sort()
    if v.len() != n || live.load() != n as i64 { panic("lost or doubled") }
    for i in 0..n {
        sum -= v[i].key
        if v[i].name != core.to_str(v[i].key) { panic("mixed up") }
        if i > 0 && v[i - 1].key > v[i].key { panic("not sorted") }
        if i > 0 && v[i - 1].key == v[i].key && v[i - 1].at > v[i].at { panic("not stable") }
    }
    if sum != 0 { panic("not the same elements") }
    var calls = 0
    v.sort_by([calls] |a, b| {
        calls += 1
        return b.key.cmp(a.key)
    })
    for i in 1..core.max(n, 1) {
        if v[i - 1].key < v[i].key { panic("not reversed") }
        if v[i - 1].key == v[i].key && v[i - 1].at > v[i].at { panic("not stable in reverse") }
    }
    if n > 1 && calls == 0 { panic("never asked") }
}

fn main() -> i32 {
    let live = sync.Atomic.new(0)
    for shape in 0 as usize..6 {
        for n in 0 as usize..70 { check(shape, n, live) }
        check(shape, 257, live)
        check(shape, 1000, live)
    }
    if live.load() != 0 { panic("not dropped") }

    var words = vec.Vec<str>.new()
    words.extend(["pear", "fig", "a fruit with a name of more than fifteen bytes", "apple", "fig", ""])
    words.sort()
    for w in words { io.println(w) }

    // A sorted vector costs one comparison for each element, not n * log n.
    var calls: usize = 0
    var ordered = vec.Vec<i32>.new()
    for i in 0..10000 { ordered.push(i) }
    ordered.sort_by([calls] |a, b| {
        calls += 1
        return a.cmp(b)
    })
    io.println(calls < 12000)
    return 0
}
`
	runInEveryMode(t, map[string]string{"app/main.aster": src}, `
a fruit with a name of more than fifteen bytes
apple
fig
fig
pear
true
`)
}
