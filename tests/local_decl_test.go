package tests

import (
	"strings"
	"testing"

	"aster-lang/internal/driver"
)

func TestLocalStructEnumFnBasic(t *testing.T) {
	t.Parallel()
	src := `
fn apply(f: fn(i32) -> i32, x: i32) -> i32 {
    return f(x)
}

fn identity<T>(sink x: T) -> T {
    return x
}

fn test_basic() -> i32 {
    const BIAS = 10

    @copy
    struct Pair {
        a: i32,
        b: i32 = BIAS,
    }

    struct Owned {
        label: str,
        val: i32,
    }

    enum Action {
        Add(Pair),
        Set(Owned),
        Reset,
    }

    fn sum_pair(p: Pair) -> i32 {
        return p.a + p.b
    }

    fn fact(n: i32) -> i32 {
        if n <= 1 {
            return 1
        }
        return n * fact(n - 1)
    }

    fn add_bias(x: i32) -> i32 {
        return x + BIAS
    }

    fn wrap_id<T>(sink x: T) -> T {
        return x
    }

    let p1 = Pair { a: 5 }
    let p2 = Pair { a: 5, b: 10 }
    if p1 != p2 { return 1 }
    if sum_pair(p1) != 15 { return 2 }
    if fact(5) != 120 { return 3 }
    if apply(add_bias, 7) != 17 { return 4 }

    // Closure uses local fn and local struct without capturing them
    let via_closure = apply(|x: i32| add_bias(x) + 1, 3)
    if via_closure != 14 { return 5 }

    // Owned local struct with Drop (str field) + Option<LocalType> + generic fn
    let o = Owned { label: "ok", val: 42 }
    let o2 = o.clone()
    if o != o2 { return 6 }
    let opt: Option<Owned> = Option.Some(o2)
    let act = Action.Add(p1)
    var acc = 0
    match act {
        Action.Add(p) => acc = p.a + p.b,
        Action.Set(ov) => acc = ov.val,
        Action.Reset => acc = -1,
    }
    if acc != 15 { return 7 }

    let act2 = Action.Set(identity(wrap_id(sink o)))
    match act2 {
        Action.Set(ov) => {
            if ov.label != "ok" || ov.val != 42 { return 8 }
        },
        _ => return 9,
    }
    match opt {
        Option.Some(ov) => {
            if ov.val != 42 { return 10 }
        },
        Option.None => return 11,
    }

    // Generic local struct and enum
    struct Box<T> { val: T }
    enum Maybe<T> { Just(T), Nothing }

    let bx = Box<i32> { val: 99 }
    let mb: Maybe<i32> = Maybe.Just(bx.val)
    match mb {
        Maybe.Just(v) => {
            if v != 99 { return 12 }
        },
        Maybe.Nothing => return 13,
    }

    // Local unsafe fn
    unsafe fn secret(x: i32) -> i32 {
        return x * 2
    }
    var doubled = 0
    unsafe {
        doubled = secret(21)
    }
    if doubled != 42 { return 14 }

    return 0
}

fn main() -> i32 {
    return test_basic()
}
`
	code, out := runSanitized(t, sanitizedProgram(t, src, "undefined"))
	if code != 0 {
		t.Fatalf("exit %d, out:\n%s", code, out)
	}
}

func TestLocalDeclScopingAndShadowing(t *testing.T) {
	t.Parallel()
	src := `
struct Pair { x: i32 }
enum Mode { A, B }
fn helper() -> i32 { return 1 }

struct Boxed { val: i32 }
fn consume(sink b: Boxed) -> i32 { return b.val }

fn first() -> i32 {
    struct Pair { a: i32, b: i32, name: str }
    enum Mode { A(i32), B(str) }
    fn helper(p: Pair) -> i32 { return p.a + p.b }

    let p = Pair { a: 3, b: 4, name: "first" }
    let opt: Option<Pair> = Option.Some(p)
    var res = 0
    match opt {
        Option.Some(v) => res = helper(v),
        Option.None => {},
    }
    let m = Mode.A(10)
    match m {
        Mode.A(n) => res += n,
        Mode.B(_) => {},
    }
    return res
}

fn second() -> i32 {
    // Same names in a different function and in a nested block, with different layouts
    struct Pair { label: str }
    fn helper(p: Pair) -> i32 {
        if p.label == "hi" { return 20 }
        return 0
    }
    var total = helper(Pair { label: "hi" })
    {
        struct Pair { z: i32 }
        fn helper(p: Pair) -> i32 { return p.z * 3 }
        let opt: Option<Pair> = Option.Some(Pair { z: 5 })
        match opt {
            Option.Some(v) => total += helper(v),
            Option.None => {},
        }
    }
    // Outer local Pair and helper are restored
    total += helper(Pair { label: "hi" })

    // Local fn shadowing a moved variable
    let b = Boxed { val: 7 }
    total += consume(sink b)
    {
        fn b() -> i32 { return 11 }
        total += b()
    }
    return total
}

fn main() -> i32 {
    // Top-level declarations are untouched
    let top = Pair { x: 1 }
    let tm = Mode.A
    match tm {
        Mode.A => {},
        Mode.B => return 1,
    }
    if top.x != 1 || helper() != 1 { return 2 }
    if first() != 17 { return 3 }
    if second() != 73 { return 4 }
    return 0
}
`
	code, out := runSanitized(t, sanitizedProgram(t, src, "undefined"))
	if code != 0 {
		t.Fatalf("exit %d, out:\n%s", code, out)
	}
}

func TestGenericDeclUsesDeclarationScope(t *testing.T) {
	t.Parallel()
	src := `
const SIZE: usize = 2
struct Item { val: i32 }
struct Global<T> { item: Item, values: [T; SIZE] }

fn make_item() -> Item { return Item { val: 7 } }

fn main() -> i32 {
    const SIZE: usize = 3
    struct Local<T> { item: Item, values: [T; SIZE] }
    struct Item { val: bool }
    {
        const SIZE: usize = 4
        let a = Global<i32> { item: make_item(), values: [1, 2] }
        let b = Local<i32> { item: make_item(), values: [1, 2, 3] }
        if a.item.val != b.item.val || b.values[2] != 3 { return 1 }
    }
    return 0
}
`
	code, out := runSanitized(t, sanitizedProgram(t, src, "undefined"))
	if code != 0 {
		t.Fatalf("exit %d, out:\n%s", code, out)
	}
}

func TestLocalDeclTypeIdentityInDevAndRelease(t *testing.T) {
	t.Parallel()
	runInEveryMode(t, map[string]string{
		"lib/lib.aster": `
@copy
struct Item { val: i32 }
@copy
struct Item_L0_1 { val: i32 }
struct Pair<A, B> { first: A, second: B }
struct Box<T> { val: T }

fn global_item() -> Item { return Item { val: 7 } }
fn pair<A, B>(sink first: A, sink second: B) -> Pair<A, B> {
    return Pair<A, B> { first: first, second: second }
}

pub fn shadowed_types() -> i32 {
    @copy
    struct Item { val: bool }
    let named = Item_L0_1 { val: 8 }
    let local = Item { val: true }
    let global = global_item()
    let a = pair(global, local)
    let b = pair(local, global)
    if !a.second.val || !b.first.val || a.first.val != 7 || b.second.val != 7 { return 1 }
    if named != named || local != local { return 2 }
    return 0
}

pub fn generic_layout<T: Clone>(sink first: T, sink second: T) -> i32 {
    let a = Box<T> { val: first }
    struct Box<T> { marker: i32, val: T }
    fn pass<U>(sink x: U) -> U { return x }
    let b = Box<T> { marker: 13, val: pass(sink second) }
    let _ = a
    let copy = b.clone()
    if b.marker != 13 || copy.marker != 13 { return 3 }
    return 0
}
`,
		"app/main.aster": `
import "lib"

fn main() -> i32 {
    let first = lib.shadowed_types()
    if first != 0 { return first }
    return lib.generic_layout("first", "second")
}
`,
	}, "")
}

func TestLocalDeclRejections(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		src  string
		want string
	}{
		{
			name: "pub_fn_disallowed",
			src: `
fn main() -> i32 {
    pub fn f() -> i32 { return 1 }
    return f()
}
`,
			want: "'pub' is not allowed on local declarations",
		},
		{
			name: "pub_struct_disallowed",
			src: `
fn main() -> i32 {
    pub struct S { x: i32 }
    return 0
}
`,
			want: "'pub' is not allowed on local declarations",
		},
		{
			name: "pub_enum_disallowed",
			src: `
fn main() -> i32 {
    pub enum E { A }
    return 0
}
`,
			want: "'pub' is not allowed on local declarations",
		},
		{
			name: "pub_field_on_local_struct",
			src: `
fn main() -> i32 {
    struct S { pub x: i32 }
    return 0
}
`,
			want: "'pub' is not allowed on fields of local struct",
		},
		{
			name: "test_attr_on_local_fn",
			src: `
fn main() -> i32 {
    @test
    fn t() {}
    return 0
}
`,
			want: "@test is only allowed on top-level functions",
		},
		{
			name: "local_fn_cannot_capture_let",
			src: `
fn main() -> i32 {
    let x = 10
    fn f() -> i32 { return x }
    return f()
}
`,
			want: `local function "f" cannot capture outer variable "x"`,
		},
		{
			name: "local_fn_cannot_capture_param",
			src: `
fn outer(n: i32) -> i32 {
    fn f() -> i32 { return n }
    return f()
}
fn main() -> i32 { return outer(1) }
`,
			want: `local function "f" cannot capture outer variable "n"`,
		},
		{
			name: "local_fn_cannot_assign_outer_var",
			src: `
fn main() -> i32 {
    var x = 1
    fn f() { x = 2 }
    f()
    return x
}
`,
			want: `local function "f" cannot capture outer variable "x"`,
		},
		{
			name: "closure_in_local_fn_cannot_capture_outer_fn_var",
			src: `
fn apply(f: fn() -> i32) -> i32 { return f() }
fn main() -> i32 {
    let x = 5
    fn f() -> i32 {
        return apply([x] || x)
    }
    return f()
}
`,
			want: `local function "f" cannot capture outer variable "x"`,
		},
		{
			name: "closure_cannot_list_local_fn_in_captures",
			src: `
fn apply(f: fn(i32) -> i32, x: i32) -> i32 { return f(x) }
fn main() -> i32 {
    fn inc(n: i32) -> i32 { return n + 1 }
    return apply([inc] |x: i32| inc(x), 1)
}
`,
			want: "not a variable",
		},
		{
			name: "duplicate_local_struct",
			src: `
fn main() -> i32 {
    struct S { a: i32 }
    struct S { b: i32 }
    return 0
}
`,
			want: `duplicate type "S"`,
		},
		{
			name: "duplicate_local_fn",
			src: `
fn main() -> i32 {
    fn f() -> i32 { return 1 }
    fn f() -> i32 { return 2 }
    return f()
}
`,
			want: `redefinition of variable "f"`,
		},
		{
			name: "local_struct_out_of_scope",
			src: `
fn main() -> i32 {
    {
        struct Hidden { x: i32 }
        let _ = Hidden { x: 1 }
    }
    let h = Hidden { x: 2 }
    return h.x
}
`,
			want: `unknown struct "Hidden"`,
		},
		{
			name: "local_fn_out_of_scope",
			src: `
fn main() -> i32 {
    {
        fn hidden() -> i32 { return 1 }
        let _ = hidden()
    }
    return hidden()
}
`,
			want: `undefined function "hidden"`,
		},
		{
			name: "shadowed_generic_type_does_not_unify",
			src: `
struct Box<T> { val: T }
fn take<T>(value: Box<T>) -> i32 { return 0 }
fn main() -> i32 {
    struct Box<T> { val: T }
    return take(Box<i32> { val: 0 })
}
`,
			want: `argument 1 to "take" has type`,
		},
		{
			name: "local_struct_cannot_escape_closure_inferred_return",
			src: `
fn call<R>(f: fn() -> R) -> R { return f() }
fn main() -> i32 {
    let _ = call(|| {
        struct Secret { x: i32 }
        return Secret { x: 1 }
    })
    return 0
}
`,
			want: "cannot escape its enclosing scope",
		},
		{
			name: "local_struct_cannot_use_outer_type_param",
			src: `
fn outer<T>(sink x: T) -> i32 {
    struct Wrap { v: T }
    let _ = x
    return 0
}
fn main() -> i32 { return outer(1) }
`,
			want: `unknown type "T"`,
		},
		{
			name: "local_fn_does_not_inherit_loop",
			src: `
fn main() -> i32 {
    var i = 0
    while i < 1 {
        fn f() { break }
        f()
        i += 1
    }
    return 0
}
`,
			want: "break outside of loop",
		},
		{
			name: "local_fn_does_not_inherit_unsafe_block",
			src: `
unsafe fn danger() -> i32 { return 1 }
fn main() -> i32 {
    unsafe {
        fn f() -> i32 { return danger() }
        return f()
    }
}
`,
			want: "unsafe",
		},
		{
			name: "cannot_assign_to_local_fn",
			src: `
fn main() -> i32 {
    fn f() -> i32 { return 1 }
    f = 2
    return 0
}
`,
			want: "cannot assign",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, text, err := driver.CheckSource("local_decl_err.aster", []byte(tc.src))
			if err == nil || !strings.Contains(text, tc.want) {
				t.Fatalf("expected error containing %q, got err=%v:\n%s", tc.want, err, text)
			}
		})
	}
}
