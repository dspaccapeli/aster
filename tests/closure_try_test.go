package tests

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"aster-lang/internal/driver"
)

const closureTryPrelude = `
import "std/thread"
fn good() -> Result<i32, str> { return Result.Ok(4) }
fn bad() -> Result<i32, str> { return Result.Err("bad") }
fn some() -> Option<i32> { return Option.Some(5) }
fn run<T>(f: inout fn() -> Result<T, str>) -> Result<T, str> { return f() }
fn pass<R>(f: inout fn() -> R) -> R { return f() }
`

// `?` in a closure whose return type its body decides: the closure returns the None or Err before the type is known.
func TestTryInClosureWithInferredReturn(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, body string
		want       int
	}{
		{"part of the type is known", `
    let r = run(|| {
        let n = good()?
        return Result.Ok(n * 2)
    })
    return r.unwrap_or(99)`, 8},
		{"an error leaves", `
    let r = run(|| {
        bad()?
        return Result.Ok(unit)
    })
    match r { Result.Ok(_) => { return 1 }, Result.Err(e) => { return e.len() as i32 } }`, 3},
		{"nothing of the type is known", `
    let r = pass(|| {
        let n = good()?
        return Result.Ok(n + 1)
    })
    return r.unwrap_or(99)`, 5},
		{"in the returned value itself", `return pass(|| Result.Ok(good()? + 2)).unwrap_or(99)`, 6},
		{"Option", `return pass(|| Option.Some(some()? + 2)).unwrap_or(99)`, 7},
		{"an owned closure", `
    let t = thread.spawn(|| {
        let n = good()?
        if n == 4 { return Result.Ok(n + 5) }
        return Result.Err("not 4")
    })
    return t.join().unwrap_or(99)`, 9},
		{"nested closures", `
    let r = run(|| {
        let n = pass(|| Option.Some(some()?)).unwrap_or(0)
        return Result.Ok(good()? + n)
    })
    return r.unwrap_or(99)`, 9},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if code, out := buildAndRun(t, closureTryPrelude+"fn main() -> i32 {"+tc.body+"\n}\n"); code != tc.want {
				t.Fatalf("exit code %d, want %d\n%s", code, tc.want, out)
			}
		})
	}
}

func TestTryInClosureRejections(t *testing.T) {
	t.Parallel()
	cases := []struct{ name, body, want string }{
		{"no return", `pass(|| { good()? })`, "requires enclosing function to return Result<..., str>, got unit"},
		{"expression body", `_ = run(|| good()?)`, "requires enclosing function to return Result<..., str>, got i32"},
		{"Option in a Result", `_ = run(|| { some()?
        return Result.Ok(1) })`, "requires enclosing function to return Option<...>, got Result<i32, str>"},
		{"another error type", `_ = pass(|| { good()?
        return Result<i32, i32>.Ok(1) })`, "requires enclosing function to return Result<..., str>, got Result<i32, i32>"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(t.TempDir(), "main.aster")
			if err := os.WriteFile(path, []byte(closureTryPrelude+"fn main() {\n    "+tc.body+"\n}\n"), 0644); err != nil {
				t.Fatal(err)
			}
			_, err := driver.BuildFile(path, driver.Options{RuntimeDir: "../runtime", Output: filepath.Join(t.TempDir(), "app")})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v\nwant %q", err, tc.want)
			}
		})
	}
}
