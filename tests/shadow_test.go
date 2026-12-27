package tests

import "testing"

// shadowProgram declares names that hide outer ones and read them in their own initializer: a let in a nested block, a
// parameter, a generic value, a str, a Vec, and a range for whose bound is the old variable. In C the new name is in
// scope in its own initializer, so each must be evaluated before it is declared.
const shadowProgram = `
import "std/io"
import "std/vec"

fn f(x: i32) -> i32 {
    let x = x + 1
    return x
}

fn g<T>(sink x: T) -> T {
    {
        let x = x
        return x
    }
}

fn main() -> i32 {
    let y = 5
    if true {
        let y = y * 2
        io.println(y)
    }
    io.println(f(41))
    let i = 3
    var n = 0
    for i in 0..i {
        n += i + 10
    }
    io.println(n)
    let s = "outer"
    if true {
        let s = s
        io.println(s)
    }
    io.println(g(7))
    var v = vec.Vec<i32>.new()
    v.push(4)
    {
        let v = v
        io.println(v.len())
    }
    return 0
}
`

func TestShadowingReadsTheOuterVariable(t *testing.T) {
	t.Parallel()
	code, out := buildAndRunProject(t, writeProject(t, map[string]string{"app/main.aster": shadowProgram}), "app")
	if want := "10\n42\n33\nouter\n7\n1\n"; code != 0 || out != want {
		t.Fatalf("exit %d, output %q, want %q", code, out, want)
	}
}
