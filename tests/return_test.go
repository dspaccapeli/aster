package tests

import (
	"strings"
	"testing"

	"aster-lang/internal/driver"
)

func TestMissingReturnIsRejected(t *testing.T) {
	t.Parallel()
	const want = "can reach its end without returning"
	cases := []struct{ name, src string }{
		{"empty body", `fn f() -> i32 {}`},
		{"if without else", `fn f(b: bool) -> i32 {
    if b { return 1 }
}`},
		{"one branch falls through", `fn f(b: bool) -> i32 {
    if b { return 1 } else { let x: i32 = 2 }
}`},
		{"else if chain without a final else", `fn f(n: i32) -> i32 {
    if n == 0 { return 1 } else if n == 1 { return 2 }
}`},
		{"one match arm falls through", `fn f(b: bool) -> i32 {
    match b {
        true => return 1,
        false => {},
    }
}`},
		{"while with a condition", `fn f(b: bool) -> i32 {
    while b { return 1 }
}`},
		{"for over a range", `fn f() -> i32 {
    for i in 0..3 { return i }
}`},
		{"while true with a break", `fn f(b: bool) -> i32 {
    while true {
        if b { break }
    }
}`},
		{"while true with a break in a match arm", `fn f(b: bool) -> i32 {
    while true {
        match b {
            true => break,
            false => return 1,
        }
    }
}`},
		{"main", `fn main() -> i32 {}`},
		{"method", `struct S { v: i32 }
impl S {
    fn get(self) -> i32 {}
}`},
		{"generic function", `fn id<T>(sink x: T) -> T {}`},
		{"block closure", `fn run(f: fn(i32) -> i32) -> i32 { return f(1) }
fn g() -> i32 {
    return run(|x| { if x > 0 { return x } })
}`},
		{"return inside a closure does not return from the function", `fn run(f: fn() -> i32) -> i32 { return f() }
fn g() -> i32 {
    let x: i32 = run(|| { return 1 })
}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			src := tc.src
			if !strings.Contains(src, "fn main") {
				src += "\nfn main() -> i32 { return 0 }"
			}
			_, diagText, err := driver.CheckSource("neg.aster", []byte(src))
			if err == nil {
				t.Fatalf("expected compile error containing %q, but it compiled", want)
			}
			if !strings.Contains(diagText, want) {
				t.Fatalf("expected error containing %q, got:\n%s", want, diagText)
			}
		})
	}
}

func TestEveryPathReturns(t *testing.T) {
	t.Parallel()
	src := `
fn by_if(n: i32) -> i32 {
    if n == 0 { return 1 } else if n == 1 { return 2 } else { return 3 }
}

fn by_match(b: bool) -> i32 {
    match b {
        true => return 4,
        false => { return 5 },
    }
}

fn by_panic(b: bool) -> i32 {
    if b { return 6 }
    panic("unreachable")
}

fn by_loop() -> i32 {
    var i: i32 = 0
    while true {
        while true { break }
        for j in 0..3 {
            if j == 1 { break }
        }
        if i == 7 { return i }
        i += 1
    }
}

fn by_block() -> i32 {
    unsafe { return 8 }
}

fn run(f: fn(i32) -> i32) -> i32 { return f(9) }

fn main() -> i32 {
    let total: i32 = by_if(2) + by_match(false) + by_panic(true) + by_loop() + by_block()
    return total + run(|x| { if x > 0 { return x } else { return 0 } })
}
`
	code, out := buildAndRun(t, src)
	if code != 38 {
		t.Fatalf("exit code = %d, want 38\n%s", code, out)
	}
}
