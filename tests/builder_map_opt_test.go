package tests

import "testing"

const builderMapOptProgram = `
import "std/core"
import "std/io"
import "std/map"
import "std/vec"

fn main() -> i32 {
    // 1. Empty Builder.into_str (never allocated, and cleared after allocation)
    let b0 = core.Builder.new()
    let s0 = b0.into_str()
    if s0.len() != 0 { return 1 }

    var b1 = core.Builder.with_capacity(64)
    b1.push("abc")
    b1.clear()
    let s1 = b1.into_str()
    if s1.len() != 0 { return 2 }

    // 2. Integer formatting including i64 min/max, 0, and growth
    let min_i64: i64 = -9223372036854775807 - 1
    let max_i64: i64 = 9223372036854775807
    var b2 = core.Builder.new()
    b2.push(min_i64)
    b2.push(",")
    b2.push(0)
    b2.push(",")
    b2.push(max_i64)
    let s2 = b2.into_str()
    io.println(s2)

    // 3. Map.update with hit, miss, growth, and non-@copy keys & values (Vec<i32>)
    var groups = map.Map<str, vec.Vec<i32>>.new()
    for i in 0..200 {
        var kb = core.Builder.new()
        kb.push("k")
        kb.push(i % 25)
        let k = kb.into_str()
        groups.update(k, [i] || {
            var v = vec.Vec<i32>.new()
            v.push(i)
            return v
        }, [i] |v| {
            v.push(i)
        })
    }
    if groups.len() != 25 { return 3 }
    var total = 0
    for e in groups {
        total += e.value.len() as i32
    }
    io.println(total)
    return 0
}
`

const builderMapOptWant = "-9223372036854775808,0,9223372036854775807\n200\n"

func TestBuilderIntoStrAndMapUpdate(t *testing.T) {
	t.Parallel()
	code, out := buildAndRunProject(t, writeProject(t, map[string]string{"app/main.aster": builderMapOptProgram}), "app")
	if code != 0 || out != builderMapOptWant {
		t.Fatalf("exit %d, output %q, want %q", code, out, builderMapOptWant)
	}
}

func TestBuilderIntoStrAndMapUpdateUnderSanitizers(t *testing.T) {
	t.Parallel()
	for _, san := range requireSanitizers(t) {
		code, out := runSanitized(t, sanitizedProgram(t, builderMapOptProgram, san))
		if code != 0 || out != builderMapOptWant {
			t.Fatalf("%s: exit %d, output %q", san, code, out)
		}
	}
}
