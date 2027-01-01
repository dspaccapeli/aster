package tests

import (
	"fmt"
	"strings"
	"testing"

	"aster-lang/internal/driver"
)

// test.eq says which fields, elements and keys differ. Text that looks like the syntax around it is no part of that syntax.
func TestEqShowsDifferences(t *testing.T) {
	t.Parallel()
	const decls = `import "std/core"
import "std/map"
import "std/test"
import "std/vec"

struct Item { name: str, tags: vec.Vec<str> }
enum Shape { Dot, Circle(i32), Of(Item) }
struct Box<T> { arr: [T; 3], opt: Option<T> }
struct Empty {}
struct Opaque { v: vec.Vec<i32> }
impl core.Display for Opaque {
    fn write(self, inout b: core.Builder) {
        b.push("[")
        b.push(self.v)
        b.push("}")
    }
}
struct Shown { v: vec.Vec<i32> }
impl core.Display for Shown {
    fn write(self, inout b: core.Builder) { b.push(self.v) }
}
struct Broken { n: i32 }
impl core.Display for Broken {
    fn write(self, inout b: core.Builder) {
        core.push_syntax(inout b, "], {")
        b.push(self.n)
        core.push_syntax(inout b, ":")
    }
}
// Different keys may print alike.
struct Key { shown: i32, hidden: i32 }
impl core.Display for Key {
    fn write(self, inout b: core.Builder) { b.push(self.shown) }
}

fn item(name: str) -> Item { return Item { name: name, tags: vec.from(["a, b", "}", ""]) } }

fn ages(names: Slice<str>, ages: Slice<i32>) -> map.Map<str, i32> {
    var m = map.Map<str, i32>.new()
    for i in 0..names.len() { m.insert(names[i], ages[i]) }
    return m
}

fn keys(a: i32, b: i32) -> map.Map<Key, i32> {
    var m = map.Map<Key, i32>.new()
    m.insert(Key { shown: 1, hidden: 1 }, a)
    m.insert(Key { shown: 1, hidden: 2 }, b)
    return m
}

fn one_key(hidden: i32, value: i32) -> map.Map<Key, i32> {
    var m = map.Map<Key, i32>.new()
    m.insert(Key { shown: 1, hidden: hidden }, value)
    return m
}

fn int_key(value: i32) -> map.Map<i32, i32> {
    var m = map.Map<i32, i32>.new()
    m.insert(42, value)
    return m
}

fn count(from: i32, to: i32) -> vec.Vec<i32> {
    var v = vec.Vec<i32>.new()
    for i in from..to { v.push(i) }
    return v
}
`
	cases := []struct{ name, got, want, lines string }{
		{"a_number", `1`, `2`, ""},
		{"a_str", `"[1]"`, `"[2]"`, ""},
		{"a_struct", `item("x, tags: [")`, `item("}")`, ".name: got x, tags: [, want }"},
		{"in_a_list", `vec.from([item("a"), item("b")])`, `vec.from([item("a"), item("c")])`, "[1].name: got b, want c"},
		{"added_first", `vec.from([9, 1, 2])`, `vec.from([1, 2])`, "[0]: got 9, which should not be there"},
		{"lost", `vec.from([1, 3])`, `vec.from([1, 2, 3])`, "[1]: missing, want 2"},
		{"added_last", `vec.from([1, 1])`, `vec.from([1])`, "[1]: got 1, which should not be there"},
		{"changed_and_lost", `vec.from([7, 3])`, `vec.from([1, 2, 3])`, "[0]: got 7, want 1\n[1]: missing, want 2"},
		{"empty_text", `vec.from([""])`, `vec.Vec<str>.new()`, "[0]: got , which should not be there"},
		{"two_empty_texts", `vec.Vec<str>.new()`, `vec.from(["", ""])`, "[0]: missing, want \n[1]: missing, want "},
		{"many", `count(0, 12)`, `count(1, 13)`, strings.TrimSpace(manyDifferences(10)) + "\nand 2 more"},
		{"ten", `count(0, 10)`, `count(1, 11)`, strings.TrimSpace(manyDifferences(10))},
		{"a_map", `ages(["x: 1", "only", "same"], [1, 2, 3])`, `ages(["same", "gone", "x: 1"], [3, 4, 5])`,
			"[x: 1]: got 1, want 5\n[only]: got 2, which should not be there\n[gone]: missing, want 4"},
		{"an_empty_map", `ages([], [])`, `ages(["a"], [1])`, "[a]: missing, want 1"},
		{"same_rendered_list", `vec.from(["a, b", "c"])`, `vec.from(["a", "b, c"])`,
			"[0]: got a, b, want a\n[1]: got c, want b, c"},
		{"nested_empty_text", `Option.Some(vec.from([""]))`, `Option.Some(vec.Vec<str>.new())`,
			".Some[0]: got , which should not be there"},
		{"separate_keys_that_print_alike", `Option.Some(one_key(1, 10))`, `Option.Some(one_key(2, 20))`,
			".Some: got {1: 10}, want {1: 20}"},
		{"integer_key", `int_key(1)`, `int_key(2)`, "[42]: got 1, want 2"},
		{"reordered_map_suffix", `vec.from([ages(["new"], [3]), ages(["a", "b"], [1, 2])])`,
			`vec.from([ages(["b", "a"], [2, 1])])`, "[0]: got {new: 3}, which should not be there"},
		{"keys_that_print_alike", `keys(1, 2)`, `keys(1, 3)`, ""},
		{"a_payload", `Shape.Of(item("a"))`, `Shape.Of(item("b"))`, ".Of.name: got a, want b"},
		{"variants", `Shape.Dot`, `Shape.Circle(3)`, ""},
		{"a_generic_type", `Box<i32> { arr: [1, 2, 3], opt: Option.Some(1) }`, `Box<i32> { arr: [1, 5, 3], opt: Option.Some(2) }`,
			".arr[1]: got 2, want 5\n.opt.Some: got 1, want 2"},
		{"a_display_of_its_own", `vec.from([Opaque { v: count(0, 1) }])`, `vec.from([Opaque { v: count(1, 2) }])`, "[0]: got [[0]}, want [[1]}"},
		{"a_display_that_shows_a_part", `Shown { v: count(0, 1) }`, `Shown { v: count(1, 2) }`, "[0]: got 0, want 1"},
		{"broken_syntax", `Broken { n: 1 }`, `Broken { n: 2 }`, ""},
		{"not_a_number", `Option.Some(0.0 / 0.0)`, `Option.Some(0.0 / 0.0)`, "not equal, but every part prints the same"},
	}
	src := decls
	for _, tc := range cases {
		src += fmt.Sprintf("\n@test\nfn %s() { test.eq(%s, %s) }\n", tc.name, tc.got, tc.want)
	}
	src += "\n@test\nfn equal() { test.eq(Empty {}, Empty {}) test.eq(ages([\"a\", \"b\"], [1, 2]), ages([\"b\", \"a\"], [2, 1])) }\n"
	for _, san := range append([]string{""}, sanitizerModes()...) {
		results, _ := failuresOf(t, src, driver.TestOptions{Build: testBuildOpts(t, san)})
		if r := results["equal"]; !r.Passed {
			t.Errorf("sanitizer %q: equal: %+v", san, r)
		}
		for _, tc := range cases {
			out := results[tc.name].Output
			_, rest, ok := strings.Cut(out, "assertion failed: got ")
			_, rest, ok2 := strings.Cut(rest, "\n")
			lines, _, ok3 := strings.Cut(rest, "panic at ")
			want := ""
			if tc.lines != "" {
				want = "  " + strings.ReplaceAll(tc.lines, "\n", "\n  ") + "\n"
			}
			if !ok || !ok2 || !ok3 || lines != want {
				t.Errorf("sanitizer %q: %s: got\n%s\nwant the lines\n%s", san, tc.name, out, want)
			}
		}
		if a := results["many"].Assertion; a == nil || len(a.Differences) != 10 || a.MoreDifferences != 2 || a.Differences[9].Path != "[9]" || *a.Differences[9].Got != "9" || *a.Differences[9].Want != "10" {
			t.Errorf("sanitizer %q: many: %+v", san, a)
		}
		if a := results["lost"].Assertion; a == nil || a.Got != "[1, 3]" || a.Want != "[1, 2, 3]" || len(a.Differences) != 1 || a.Differences[0].Got != nil || *a.Differences[0].Want != "2" {
			t.Errorf("sanitizer %q: lost: %+v", san, a)
		}
	}
}

func manyDifferences(n int) string {
	var b strings.Builder
	for i := range n {
		fmt.Fprintf(&b, "[%d]: got %d, want %d\n", i, i, i+1)
	}
	return b.String()
}

func TestVecAndMapDisplay(t *testing.T) {
	t.Parallel()
	code, got := buildAndRunSrc(t, `import "std/core"
import "std/io"
import "std/map"
import "std/vec"

struct Node { name: str, sizes: vec.Vec<i32> }

fn main() {
    io.println(vec.from([3, 1, 2]))
    io.println(vec.Vec<str>.new())
    io.println(vec.from([Node { name: "a", sizes: vec.from([1, 2]) }]))
    var m = map.Map<str, Option<i32>>.new()
    io.println(m)
    m.insert("b", Option.Some(1))
    m.insert("a", Option.None)
    io.println(m)
    let marked = core.to_marked(m)
    io.println(marked.text == core.to_str(m) && marked.marks.len() == marked.text.len())
}
`)
	const want = "[3, 1, 2]\n[]\n[Node { name: a, sizes: [1, 2] }]\n{}\n{b: Some(1), a: None}\ntrue\n"
	if code != 0 || got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}
