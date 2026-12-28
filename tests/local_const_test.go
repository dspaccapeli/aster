package tests

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"aster-lang/internal/driver"
)

func TestLocalConstBasicAndMatch(t *testing.T) {
	t.Parallel()
	src := `
enum Color { Red, Green, Blue }

fn describe(code: i32) -> str {
    const NOT_FOUND = 404
    const OK = 200
    match code {
        NOT_FOUND => return "not found",
        OK => return "ok",
        _ => return "something else",
    }
}

fn nested_and_types() -> i32 {
    const BASE = 10
    const OFFSET: i32 = BASE * 2 + (Color.Blue as i32)
    const FLAG: bool = OFFSET == 22
    const LABEL = "yes"
    var sum = 0
    if FLAG {
        const INNER = 5
        sum += OFFSET + INNER
    }
    match LABEL {
        "yes" => sum += 1,
        _ => {},
    }
    return sum
}

fn main() -> i32 {
    if describe(404) != "not found" { return 1 }
    if describe(200) != "ok" { return 2 }
    if describe(500) != "something else" { return 3 }
    if nested_and_types() != 28 { return 4 }
    return 0
}
`
	code, out := runSanitized(t, sanitizedProgram(t, src, "undefined"))
	if code != 0 {
		t.Fatalf("exit %d, out:\n%s", code, out)
	}
}

func TestLocalConstShadowing(t *testing.T) {
	t.Parallel()
	src := `
const TOP = 100

struct Boxed { val: i32 }
fn consume(sink b: Boxed) -> i32 { return b.val }

fn shadow_param(x: i32) -> i32 {
    let before = x
    const x = 42
    return before + x
}

fn shadow_outer_const() -> i32 {
    const TOP = TOP + 1
    var total = TOP
    {
        const TOP = 7
        total += TOP
    }
    // outer local TOP (101) is restored
    total += TOP
    return total
}

fn shadow_let_and_moved() -> i32 {
    let v = 10
    var sum = v
    {
        const v = 50
        sum += v
    }
    sum += v

    let b = Boxed { val: 3 }
    sum += consume(sink b)
    {
        // b was moved, but local const b shadows it without touching the moved slot
        const b = 9
        sum += b
    }
    return sum
}

fn main() -> i32 {
    if TOP != 100 { return 1 }
    if shadow_param(8) != 50 { return 2 }
    if shadow_outer_const() != 209 { return 3 }
    if shadow_let_and_moved() != 82 { return 4 }
    return 0
}
`
	code, out := runSanitized(t, sanitizedProgram(t, src, "undefined"))
	if code != 0 {
		t.Fatalf("exit %d, out:\n%s", code, out)
	}
}

func TestLocalConstInClosures(t *testing.T) {
	t.Parallel()
	src := `
fn apply(f: fn(i32) -> i32, x: i32) -> i32 {
    return f(x)
}

fn make_adder() -> sink fn(i32) -> i32 {
    const STEP = 10
    const TAG = "ok"
    return |x| {
        if TAG == "ok" {
            return x + STEP
        }
        return x
    }
}

fn main() -> i32 {
    const FACTOR = 3
    let a = apply(|x| x * FACTOR, 7)
    if a != 21 { return 1 }

    let base = 5
    let b = apply([base] |x| x + base + FACTOR, 2)
    if b != 10 { return 2 }

    let owned = make_adder()
    if owned(4) != 14 { return 3 }
    return 0
}
`
	code, out := runSanitized(t, sanitizedProgram(t, src, "undefined"))
	if code != 0 {
		t.Fatalf("exit %d, out:\n%s", code, out)
	}
}

func TestLocalConstInGenericAcrossPackages(t *testing.T) {
	t.Parallel()
	libSrc := `
pub fn check_code<T>(x: T, code: i32) -> i32 {
    const NOT_FOUND = 404
    const SCALE = 2
    match code {
        NOT_FOUND => return NOT_FOUND * SCALE,
        _ => return SCALE,
    }
}

pub struct Box<T> {
    pub item: T,
}

impl<T> Box<T> {
    pub fn bonus(self, code: i32) -> i32 {
        const MAGIC = 7
        match code {
            MAGIC => return MAGIC + 1,
            _ => return MAGIC,
        }
    }
}
`
	appSrc := `import "lib"

fn main() -> i32 {
    if lib.check_code(1, 404) != 808 { return 1 }
    if lib.check_code("hi", 200) != 2 { return 2 }
    let b = lib.Box<i32> { item: 99 }
    if b.bonus(7) != 8 { return 3 }
    if b.bonus(0) != 7 { return 4 }
    return 0
}
`
	for _, release := range []bool{false, true} {
		mode := "dev"
		if release {
			mode = "release"
		}
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			root := writeProject(t, map[string]string{
				"lib/lib.aster":  libSrc,
				"app/main.aster": appSrc,
			})
			opts := packageOptions(t)
			opts.Release = release
			opts.Output = filepath.Join(root, "bin")
			rep, err := driver.BuildProject(root, "app", opts)
			if err != nil {
				t.Fatalf("build (%s) failed:\n%v", mode, err)
			}
			if code, out := runSanitized(t, rep.OutputBin); code != 0 {
				t.Fatalf("exit %d (%s), out:\n%s", code, mode, out)
			}
		})
	}
}

func TestLocalConstErrors(t *testing.T) {
	t.Parallel()
	stmt := func(s string) string { return fmt.Sprintf("fn main() -> i32 {\n%s\nreturn 0\n}", s) }
	cases := []struct{ name, src, want string }{
		{
			"init_from_let",
			stmt("let a = 1\nconst B = a"),
			"the value of a constant can only use literals, operators, casts and other constants",
		},
		{
			"init_from_var",
			stmt("var a = 1\nconst B = a + 2"),
			"the value of a constant can only use literals, operators, casts and other constants",
		},
		{
			"init_from_param",
			"fn f(a: i32) { const B = a }\nfn main() -> i32 { return 0 }",
			"the value of a constant can only use literals, operators, casts and other constants",
		},
		{
			"init_from_call",
			"fn one() -> i32 { return 1 }\n" + stmt("const B = one()"),
			"the value of a constant can only use literals, operators, casts and other constants",
		},
		{
			"init_from_struct_field",
			"struct S { x: i32 }\n" + stmt("let s = S { x: 1 }\nconst B = s.x"),
			"the value of a constant can only use literals, operators, casts and other constants",
		},
		{
			"use_before_decl",
			stmt("let x = LATE\nconst LATE = 5"),
			`undefined identifier "LATE"`,
		},
		{
			"out_of_block_scope",
			stmt("{\nconst INNER = 5\n}\nlet x = INNER"),
			`undefined identifier "INNER"`,
		},
		{
			"redefine_in_same_scope",
			stmt("const X = 1\nconst X = 2"),
			`redefinition of variable "X"`,
		},
		{
			"assign_local_const",
			stmt("const X = 1\nX = 2"),
			`cannot change constant "X"`,
		},
		{
			"inout_local_const",
			"fn inc(inout x: i32) { x += 1 }\n" + stmt("const X = 1\ninc(inout X)"),
			`cannot change constant "X"`,
		},
		{
			"capture_local_const_in_closure",
			"fn apply(f: fn(i32) -> i32, x: i32) -> i32 { return f(x) }\n" + stmt("const K = 5\nlet _ = apply([K] |x| x + K, 1)"),
			`is not a variable, so a closure uses it without capturing it`,
		},
		{
			"let_shadows_outer_const_in_match",
			"const K = 1\n" + stmt("let K = 2\nmatch 1 { K => {}, _ => {} }"),
			`"K" is not a constant`,
		},
		{
			"pub_const_in_fn",
			stmt("pub const X = 1"),
			"'pub' is not allowed on local declarations",
		},
		{
			"attr_const_in_fn",
			stmt("@copy const X = 1"),
			"expected",
		},
		{
			"overflow_in_local_const",
			stmt("const X: u8 = 255 + 1"),
			"constant 256 does not fit in u8",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, text, err := driver.CheckSource("local_const_err.aster", []byte(tc.src))
			if err == nil || !strings.Contains(text, tc.want) {
				t.Fatalf("want error containing %q, got err=%v:\n%s", tc.want, err, text)
			}
		})
	}
}
