package tests

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"aster-lang/internal/driver"
)

func runFixedArrayProject(t *testing.T, files map[string]string, release bool) (int, string) {
	t.Helper()
	root := writeProject(t, files)
	opts := packageOptions(t)
	opts.Output = filepath.Join(t.TempDir(), "app")
	opts.Release = release
	if _, err := driver.BuildProject(root, "app", opts); err != nil {
		t.Fatalf("BuildProject(release=%v) failed:\n%v", release, err)
	}
	cmd := exec.Command(opts.Output)
	out, err := cmd.CombinedOutput()
	code := 0
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			code = exitErr.ExitCode()
		} else {
			t.Fatalf("run binary: %v", err)
		}
	}
	return code, string(out)
}

func expectFixedArrayErr(t *testing.T, files map[string]string, wantSubstr string) {
	t.Helper()
	root := writeProject(t, files)
	opts := packageOptions(t)
	opts.Output = filepath.Join(t.TempDir(), "app")
	_, err := driver.BuildProject(root, "app", opts)
	if err == nil {
		t.Fatalf("expected build error containing %q, but build succeeded", wantSubstr)
	}
	if !strings.Contains(err.Error(), wantSubstr) {
		t.Fatalf("expected error containing %q, got:\n%v", wantSubstr, err)
	}
}

func TestFixedArrayBasicsAndRelease(t *testing.T) {
	src := `import "std/io"
import "std/core"

const N: usize = 4
const M: usize = N + 1

fn sum_slice(s: Slice<i32>) -> i32 {
    var total: i32 = 0
    for x in s {
        total += x
    }
    return total
}

fn bump_first(inout s: Slice<i32>) {
    s[0] += 100
}

fn sum_arr(a: [i32; N]) -> i32 {
    var total: i32 = 0
    for x in a {
        total += x
    }
    return total
}

fn make_arr(v: i32) -> [i32; 3] {
    return [v, v + 1, v + 2]
}

fn main() {
    let a: [i32; N] = [1, 2, 3, 4]
    if a.len() != 4 { panic("len") }
    if sum_arr(a) != 10 { panic("sum_arr") }

    // Copy semantics for @copy element type
    let b = a
    if a[0] != 1 || b[3] != 4 { panic("copy") }

    // Repeat literal with const arithmetic length
    var rep: [i32; M] = [7; M]
    if rep.len() != 5 { panic("rep len") }
    if rep[0] != 7 || rep[4] != 7 { panic("rep elem") }
    rep[2] = 99
    if rep[2] != 99 { panic("rep write") }

    // as_slice (read-only and inout) and sub-slicing
    if sum_slice(rep.as_slice()) != 7 + 7 + 99 + 7 + 7 { panic("as_slice") }
    if sum_slice(rep[1..4]) != 7 + 99 + 7 { panic("subslice") }
    bump_first(inout rep.as_slice())
    if rep[0] != 107 { panic("inout as_slice") }

    // Nested arrays and return values
    let grid: [[i32; 2]; 2] = [[1, 2], [3, 4]]
    if grid[1][0] != 3 || grid[1][1] != 4 { panic("nested") }
    let made = make_arr(10)
    if made[0] != 10 || made[2] != 12 { panic("return arr") }

    // Zero-length arrays
    let empty: [i32; 0] = []
    if empty.len() != 0 { panic("empty len") }
    if empty.as_slice().len() != 0 { panic("empty slice") }
    if empty[0..0].len() != 0 { panic("empty subslice") }
    let empty_rep: [i32; 0] = [42; 0]
    if empty_rep.len() != 0 { panic("empty rep") }
    for _ in empty {
        panic("should not run")
    }

    io.println("ok")
}
`
	files := map[string]string{
		"aster.pkg":      "name = \"app\"\n",
		"app/main.aster": src,
	}
	for _, rel := range []bool{false, true} {
		code, out := runFixedArrayProject(t, files, rel)
		if code != 0 || strings.TrimSpace(out) != "ok" {
			t.Fatalf("release=%v: exit=%d out=%q", rel, code, out)
		}
	}
}

func TestFixedArrayDropOrderAndStr(t *testing.T) {
	src := `import "std/io"

struct Item {
    id: i32,
}

impl Drop for Item {
    fn drop(inout self) {
        io.println("drop")
    }
}

fn take_items(sink arr: [Item; 2]) {
    if arr[0].id != 1 || arr[1].id != 2 { panic("ids") }
}

fn main() {
    {
        let arr: [Item; 2] = [Item { id: 1 }, Item { id: 2 }]
        for x in arr {
            if x.id < 1 { panic("loop") }
        }
        take_items(sink arr)
    }
    {
        // Repeat length 1 allowed for move-only Drop type
        let one = [Item { id: 9 }; 1]
        if one[0].id != 9 { panic("one") }
    }
    {
        // Repeat length 0 evaluates and drops temporary
        let zero = [Item { id: 8 }; 0]
        if zero.len() != 0 { panic("zero") }
    }
    {
        // str repeat (refcounted CopyOnUse)
        let long_s = "a long string that is heap allocated in aster"
        let strs = [long_s; 3]
        if strs[0] != long_s || strs[2] != long_s { panic("str rep") }
        let strs2 = strs.clone()
        if strs2 != strs { panic("str clone eq") }
    }
    io.println("done")
}
`
	files := map[string]string{
		"aster.pkg":      "name = \"app\"\n",
		"app/main.aster": src,
	}
	code, out := runFixedArrayProject(t, files, false)
	if code != 0 {
		t.Fatalf("exit=%d out=%q", code, out)
	}
	// 2 drops from take_items, 1 from one, 1 from zero's temporary = 4 drops
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 5 || lines[4] != "done" {
		t.Fatalf("unexpected output (%d lines):\n%s", len(lines), out)
	}
	for i := 0; i < 4; i++ {
		if lines[i] != "drop" {
			t.Fatalf("line %d = %q, want drop", i, lines[i])
		}
	}
}

func TestFixedArrayTraitsGenericsAndEncode(t *testing.T) {
	src := `import "std/io"
import "std/core"
import "std/json"

struct Holder {
    vals: [i32; 3],
}

impl core.Encode for Holder {}

fn check_all<T: Eq + Clone + Hash + core.Display + Sendable>(x: T, y: T) -> str {
    let c = x.clone()
    if c != x { panic("clone != self") }
    if x == y { panic("x == y") }
    if c.hash() != x.hash() { panic("hash mismatch") }
    var b = core.Builder.new()
    x.write(inout b)
    return b.to_str()
}

fn first_of_three<T: Clone>(a: [T; 3]) -> T {
    return a[0].clone()
}

fn main() {
    let a: [i32; 3] = [1, 2, 3]
    let b: [i32; 3] = [1, 2, 4]
    let disp = check_all(a, b)
    if disp != "[1, 2, 3]" {
        panic(disp)
    }

    let empty: [i32; 0] = []
    var eb = core.Builder.new()
    empty.write(inout eb)
    if eb.to_str() != "[]" { panic("empty display") }

    if first_of_three(a) != 1 { panic("first_of_three") }

    let h1 = Holder { vals: [10, 20, 30] }
    let h2 = h1.clone()
    if h1 != h2 { panic("holder eq") }
    let encoded = json.encode(h1)
    if encoded != "{\"vals\":[10,20,30]}" {
        panic(encoded)
    }
    io.println("ok")
}
`
	files := map[string]string{
		"aster.pkg":      "name = \"app\"\n",
		"app/main.aster": src,
	}
	for _, rel := range []bool{false, true} {
		code, out := runFixedArrayProject(t, files, rel)
		if code != 0 || strings.TrimSpace(out) != "ok" {
			t.Fatalf("release=%v: exit=%d out=%q", rel, code, out)
		}
	}
}

func TestFixedArrayGenericEquality(t *testing.T) {
	files := map[string]string{
		"aster.pkg": "name = \"app\"\n",
		"lib/lib.aster": `pub fn same<T: Eq>(a: [T; 2], b: [T; 2]) -> bool {
    return a == b
}

pub fn different<T: Eq>(a: [T; 2], b: [T; 2]) -> bool {
    return a != b
}

pub fn empty<T: Eq>(a: [T; 0], b: [T; 0]) -> bool {
    return a.eq(b)
}

fn equal<T: Eq>(a: T, b: T) -> bool { return a == b }

pub fn nested<T: Eq>(a: [[T; 2]; 1], b: [[T; 2]; 1]) -> bool {
    return equal(a, b)
}
`,
		"app/main.aster": `import "lib"

struct Near { value: i32 }
impl Eq for Near {
    fn eq(self, other: Near) -> bool { return self.value / 10 == other.value / 10 }
}

fn main() {
    let a: [Near; 2] = [Near { value: 11 }, Near { value: 22 }]
    let b: [Near; 2] = [Near { value: 19 }, Near { value: 24 }]
    let c: [Near; 2] = [Near { value: 19 }, Near { value: 34 }]
    if !lib.same(a, b) || lib.different(a, b) { panic("custom equality") }
    if lib.same(a, c) || !lib.different(a, c) { panic("second element") }
    let left = [a; 1]
    if !lib.nested(left, [b; 1]) { panic("nested equality") }
    if lib.nested(left, [c; 1]) { panic("nested inequality") }
    let empty: [str; 0] = []
    if !lib.empty(empty, empty) { panic("empty equality") }
}
`,
	}
	for _, rel := range []bool{false, true} {
		if code, out := runFixedArrayProject(t, files, rel); code != 0 {
			t.Fatalf("release=%v: exit=%d out=%q", rel, code, out)
		}
	}
}

func TestFixedArrayCrossPackageIface(t *testing.T) {
	files := map[string]string{
		"aster.pkg": "name = \"app\"\n",
		"lib/lib.aster": `pub const LEN: usize = 3

pub struct Vec3 {
    pub coords: [i32; LEN],
}

pub fn make_vec3(x: i32, y: i32, z: i32) -> [i32; LEN] {
    return [x, y, z]
}

pub fn dot(a: [i32; LEN], b: [i32; LEN]) -> i32 {
    return a[0] * b[0] + a[1] * b[1] + a[2] * b[2]
}
`,
		"app/main.aster": `import "std/io"
import "lib"

fn main() {
    let a: [i32; lib.LEN] = lib.make_vec3(1, 2, 3)
    let v = lib.Vec3 { coords: [4, 5, 6] }
    if lib.dot(a, v.coords) != 32 { panic("dot") }
    if a == v.coords { panic("eq") }
    io.println("ok")
}
`,
	}
	for _, rel := range []bool{false, true} {
		code, out := runFixedArrayProject(t, files, rel)
		if code != 0 || strings.TrimSpace(out) != "ok" {
			t.Fatalf("release=%v: exit=%d out=%q", rel, code, out)
		}
	}
}

func TestFixedArrayBoundsPanic(t *testing.T) {
	cases := []struct {
		name string
		src  string
		want string
	}{
		{
			name: "index_oob",
			src: `fn main() {
    let a: [i32; 3] = [1, 2, 3]
    var i: usize = 3
    let _ = a[i]
}
`,
			want: "index 3 out of bounds (len 3)",
		},
		{
			name: "zero_len_index_oob",
			src: `fn main() {
    let a: [i32; 0] = []
    var i: usize = 0
    let _ = a[i]
}
`,
			want: "index 0 out of bounds (len 0)",
		},
		{
			name: "zero_len_write_oob",
			src: `fn main() {
    var a: [i32; 0] = []
    a[0] = 1
}
`,
			want: "index 0 out of bounds (len 0)",
		},
		{
			name: "subslice_oob",
			src: `fn main() {
    let a: [i32; 3] = [1, 2, 3]
    var hi: usize = 4
    let _ = a[1..hi].len()
}
`,
			want: "slice bounds 1..4 out of range for length 3",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			code, out := runFixedArrayProject(t, map[string]string{
				"aster.pkg":      "name = \"app\"\n",
				"app/main.aster": tc.src,
			}, false)
			if code == 0 {
				t.Fatalf("expected non-zero exit (panic), got 0; out=%q", out)
			}
			if !strings.Contains(out, tc.want) {
				t.Fatalf("expected panic %q, got:\n%s", tc.want, out)
			}
		})
	}
}

func TestFixedArrayDiagnostics(t *testing.T) {
	cases := []struct {
		name string
		src  string
		want string
	}{
		{
			name: "untyped_slice_still_borrowed_D4",
			src: `fn main() {
    let a = [1, 2, 3]
}
`,
			want: "a slice literal cannot be kept in a variable",
		},
		{
			name: "literal_length_mismatch",
			src: `fn main() {
    let a: [i32; 3] = [1, 2]
}
`,
			want: "array literal has 2 element(s), expected 3 for [i32; 3]",
		},
		{
			name: "repeat_non_copy_len_gt_1",
			src: `struct Box { x: i32 }
fn main() {
    let a = [Box { x: 1 }; 2]
}
`,
			want: "requires a @copy or str element type when length > 1",
		},
		{
			name: "non_const_length",
			src: `fn main() {
    let n: usize = 3
    let a: [i32; n] = [0, 0, 0]
}
`,
			want: "can only use literals, operators, casts and other constants",
		},
		{
			name: "generic_equality_requires_eq",
			src: `fn same<T>(a: [T; 2], b: [T; 2]) -> bool { return a == b }
fn main() {}
`,
			want: "its element type T does not implement Eq",
		},
		{
			name: "no_partial_move_out_of_array",
			src: `struct Box { x: i32 }
fn main() {
    let a: [Box; 2] = [Box { x: 1 }, Box { x: 2 }]
    let b = a[0]
}
`,
			want: "cannot move non-@copy value out of array index",
		},
		{
			name: "aliasing_inout_elements",
			src: `fn swap(inout a: i32, inout b: i32) {
    let t = a
    a = b
    b = t
}
fn main() {
    var a: [i32; 2] = [1, 2]
    swap(inout a[0], inout a[1])
}
`,
			want: "aliasing violation",
		},
		{
			name: "immutable_as_slice_mutation",
			src: `fn bump(inout s: Slice<i32>) { s[0] = 1 }
fn main() {
    let a: [i32; 2] = [0, 0]
    bump(inout a.as_slice())
}
`,
			want: "cannot assign to immutable variable",
		},
		{
			name: "recursive_array_cycle",
			src: `struct Bad {
    xs: [Bad; 1],
}
fn main() {}
`,
			want: "contains itself",
		},
		{
			name: "private_const_in_pub_generic_array",
			src: `const SECRET: usize = 4
pub struct Buf<T> {
    pub data: [T; SECRET],
}
fn main() {}
`,
			want: "cannot use the private constant \"SECRET\"",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			expectFixedArrayErr(t, map[string]string{
				"aster.pkg":      "name = \"app\"\n",
				"app/main.aster": tc.src,
			}, tc.want)
		})
	}
}

func TestFixedArrayGenericTraitsAndEdgeCases(t *testing.T) {
	files := map[string]string{
		"aster.pkg": "name = \"app\"\n",
		"lib/lib.aster": `import "std/core"
import "std/json"

pub trait Pairable {
    fn pair(self) -> [Self; 2]
}

pub fn make_pair<T: Pairable>(x: T) -> [T; 2] {
    return x.pair()
}

fn via_clone<U: Clone>(x: U) -> U { return x.clone() }
fn via_hash<U: Hash>(x: U) -> u64 { return x.hash() }
fn via_display<U: core.Display>(x: U) -> str {
    var b = core.Builder.new()
    x.write(inout b)
    return b.to_str()
}
fn via_encode<U: core.Encode>(x: U) -> str { return json.encode(x) }

pub fn check_generic_traits<T: Eq + Clone + Hash + core.Display + core.Encode>(a: [T; 2]) -> str {
    let c1 = a.clone()
    let c2 = via_clone(a)
    if c1 != a || c2 != a { panic("generic clone") }
    if a.hash() != via_hash(c1) { panic("generic hash") }
    var b = core.Builder.new()
    a.write(inout b)
    let d1 = b.to_str()
    let d2 = via_display(a)
    if d1 != d2 { panic("generic display") }
    if d1 != "[10, 20]" { panic(d1) }
    return via_encode(a)
}

pub fn check_empty_generic_traits<T: Eq + Clone + Hash + core.Display + core.Encode>(a: [T; 0]) -> str {
    let c = via_clone(a)
    if c != a { panic("empty clone") }
    if via_hash(c) != via_hash(a) { panic("empty hash") }
    if via_display(a) != "[]" { panic("empty display") }
    return via_encode(a)
}

pub fn ptr_array_ops<T>(p1: Ptr<T>, p2: Ptr<T>) -> bool {
    var rep: [Ptr<T>; 3] = [p1; 3]
    if rep[0] != p1 || rep[1] != p1 || rep[2] != p1 { return false }
    rep[1] = p2
    if rep[1] != p2 { return false }
    let lit: [Ptr<T>; 2] = [p1, p2]
    var count: i32 = 0
    for p in lit {
        if count == 0 && p != p1 { return false }
        if count == 1 && p != p2 { return false }
        count += 1
    }
    return count == 2
}
`,
		"app/main.aster": `import "std/io"
import "lib"

struct Num {
    v: i32,
}

impl lib.Pairable for Num {
    fn pair(self) -> [Num; 2] {
        return [Num { v: self.v }, Num { v: self.v + 1 }]
    }
}

struct Node {
    val: i32,
    next: Ptr<[Node; 2]>,
}

fn main() {
    let a: [i32; 2] = [10, 20]
    let out = lib.check_generic_traits(a)
    if out != "[10,20]" && out != "[10, 20]" { panic(out) }

    let empty: [i32; 0] = []
    if lib.check_empty_generic_traits(empty) != "[]" { panic("empty encode") }

    let pair = lib.make_pair(Num { v: 7 })
    if pair[0].v != 7 || pair[1].v != 8 { panic("pairable") }

    let p1: Ptr<i32> = Ptr.null()
    unsafe {
        let p2: Ptr<i32> = a.as_slice().as_ptr()
        if !lib.ptr_array_ops(p1, p2) { panic("ptr array ops") }
    }

    let n = Node { val: 1, next: Ptr.null() }
    if n.val != 1 { panic("node") }

    io.println("ok")
}
`,
	}
	for _, rel := range []bool{false, true} {
		code, out := runFixedArrayProject(t, files, rel)
		if code != 0 || strings.TrimSpace(out) != "ok" {
			t.Fatalf("release=%v: exit=%d out=%q", rel, code, out)
		}
	}
}
