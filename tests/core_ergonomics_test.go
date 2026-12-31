package tests

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"aster-lang/internal/driver"
)

const coreErgonomicsProgram = `
import "std/core"
import "std/io"
import "std/vec"

struct Tracked {
    id: i32,
    tag: str,
}

impl Drop for Tracked {
    fn drop(inout self) {
        if self.id < 0 {
            panic("double drop or corrupted Tracked")
        }
        self.id = -1
    }
}

struct Pair {
    k: str,
    v: i32,
}

fn generic_get<T: Clone>(s: Slice<T>, i: usize) -> Option<T> {
    return s.get(i)
}

fn main() -> i32 {
    // 1. Generic swap<T> on primitives, str, and non-@copy Drop structs
    var a: i32 = 10
    var b: i32 = 20
    core.swap(inout a, inout b)
    if a != 20 || b != 10 { return 1 }

    var s1 = "hello"
    var s2 = "world"
    core.swap(inout s1, inout s2)
    if s1 != "world" || s2 != "hello" { return 2 }

    var t1 = Tracked { id: 1, tag: "first" }
    var t2 = Tracked { id: 2, tag: "second" }
    core.swap(inout t1, inout t2)
    if t1.id != 2 || t1.tag != "second" || t2.id != 1 || t2.tag != "first" { return 3 }

    // 2. Ord impls for primitives and str + core.min / core.max
    if core.min(5, 3) != 3 || core.max(5, 3) != 5 { return 4 }
    let x8: i8 = -5
    let y8: i8 = 4
    if x8.cmp(y8) >= 0 || y8.cmp(x8) <= 0 || x8.cmp(x8) != 0 { return 5 }
    let xu: u64 = 100
    let yu: u64 = 200
    if xu.cmp(yu) >= 0 { return 6 }
    if false.cmp(true) >= 0 || true.cmp(false) <= 0 || true.cmp(true) != 0 { return 7 }
    if "apple".cmp("banana") >= 0 || "banana".cmp("apple") <= 0 || "abc".cmp("abc") != 0 { return 8 }
    if "ab".cmp("abc") >= 0 || "abc".cmp("ab") <= 0 { return 9 }
    if core.min("zeta", "alpha") != "alpha" || core.max("zeta", "alpha") != "zeta" { return 10 }

    // 3. Option<T> helper methods (both @copy and Drop)
    let o1: Option<i32> = Option.Some(42)
    let o2: Option<i32> = Option.None
    if !o1.is_some() || o1.is_none() || o2.is_some() || !o2.is_none() { return 11 }
    if o1.unwrap() != 42 { return 12 }
    if o2.unwrap_or(99) != 99 { return 13 }
    let o3: Option<i32> = Option.None
    if o3.unwrap_or_else(|| 77) != 77 { return 14 }
    let o4: Option<i32> = Option.Some(21)
    if o4.map(|n| n * 2).unwrap() != 42 { return 15 }
    let o5: Option<i32> = Option.None
    if !o5.map(|n| n * 2).is_none() { return 16 }

    let ot: Option<Tracked> = Option.Some(Tracked { id: 7, tag: "ok" })
    let moved = ot.expect("should be Some")
    if moved.id != 7 || moved.tag != "ok" { return 17 }
    let ot2: Option<Tracked> = Option.Some(Tracked { id: 9, tag: "drop-fallback" })
    let kept = ot2.unwrap_or(Tracked { id: 8, tag: "unused" })
    if kept.id != 9 { return 18 }

    // 4. Result<T, E> helper methods (both @copy and Drop)
    let r1: Result<i32, str> = Result.Ok(10)
    let r2: Result<i32, str> = Result.Err("boom")
    if !r1.is_ok() || r1.is_err() || r2.is_ok() || !r2.is_err() { return 19 }
    if r1.unwrap() != 10 { return 20 }
    if r2.unwrap_or(55) != 55 { return 21 }
    let r3: Result<i32, str> = Result.Err("bad")
    if r3.unwrap_or_else(|e| e.len() as i32) != 3 { return 22 }
    let r4: Result<i32, str> = Result.Ok(6)
    if r4.map(|n| n * 7).unwrap() != 42 { return 23 }
    let r5: Result<i32, str> = Result.Ok(12)
    if r5.ok().unwrap() != 12 { return 24 }
    let r6: Result<i32, str> = Result.Err("nope")
    if r6.err().unwrap() != "nope" { return 25 }
    let r7: Result<i32, str> = Result.Err("four")
    if r7.map_err(|e| e.len()).err().unwrap() != 4 { return 33 }
    let r8: Result<Tracked, str> = Result.Ok(Tracked { id: 10, tag: "ok" })
    if r8.map_err(|e| e.len()).unwrap().id != 10 { return 34 }
    let r9: Result<str, Tracked> = Result.Err(Tracked { id: 11, tag: "err" })
    let wrapped = r9.map_err(|t| Option.Some(t)).err().unwrap()
    if wrapped.unwrap().id != 11 { return 35 }

    // 5. Slice<T>.get(i) -> Option<T>
    if [10, 20, 30].get(1).unwrap() != 20 { return 26 }
    if ![10, 20, 30].get(3).is_none() { return 27 }

    if ["aa", "bb"].get(0).unwrap() != "aa" { return 28 }
    if !["aa", "bb"].get(2).is_none() { return 29 }

    var pv = vec.Vec<Pair>.new()
    pv.push(Pair { k: "x", v: 1 })
    pv.push(Pair { k: "y", v: 2 })
    let p1 = pv.as_slice().get(1).unwrap()
    if p1.k != "y" || p1.v != 2 { return 30 }
    if !pv.as_slice().get(5).is_none() { return 31 }
    let p0 = generic_get(pv.as_slice(), 0).unwrap()
    if p0.k != "x" || p0.v != 1 { return 32 }

    io.println("core ergonomics ok")
    return 0
}
`

func TestCoreErgonomics(t *testing.T) {
	t.Parallel()
	for _, san := range append([]string{""}, sanitizerModes()...) {
		name := san
		if name == "" {
			name = "plain"
		}
		t.Run(name, func(t *testing.T) {
			code, out := runSanitized(t, sanitizedProgram(t, coreErgonomicsProgram, san))
			if code != 0 || !strings.Contains(out, "core ergonomics ok") || (san != "" && hasSanitizerReport(out)) {
				t.Fatalf("exit %d, output:\n%s", code, out)
			}
		})
	}
}

func TestCoreErgonomicsPanics(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		body string
		want string
	}{
		{
			"Option.unwrap on None",
			"let o: Option<i32> = Option.None\n    return o.unwrap()",
			"Option.unwrap: called on None",
		},
		{
			"Result.expect on Err",
			"let r: Result<i32, str> = Result.Err(\"e\")\n    return r.expect(\"custom err msg\")",
			"custom err msg",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			src := "fn main() -> i32 {\n    " + tc.body + "\n}\n"
			code, out := runSanitized(t, sanitizedProgram(t, src, ""))
			if code == 0 || !strings.Contains(out, tc.want) {
				t.Fatalf("expected panic %q, got exit %d:\n%s", tc.want, code, out)
			}
		})
	}
}

func TestCoreErgonomicsRejections(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		src  string
		want string
	}{
		{
			"swap aliasing",
			"import \"std/core\"\nfn main() -> i32 { var x = 1; core.swap(inout x, inout x); return x }\n",
			"cannot pass",
		},
		{
			"ptr_mut outside unsafe",
			"fn main() -> i32 { var x = 1; let p = ptr_mut(inout x); return 0 }\n",
			"ptr_mut is unsafe",
		},
		{
			"Slice.get without Clone",
			"struct NoClone { f: fn() }\nfn nop() {}\nfn main() -> i32 { _ = [NoClone { f: nop }].get(0); return 0 }\n",
			`does not implement trait "Clone"`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), "main.aster")
			if err := os.WriteFile(p, []byte(tc.src), 0o644); err != nil {
				t.Fatal(err)
			}
			stdDir, err := filepath.Abs(filepath.Join("..", "std"))
			if err != nil {
				t.Fatal(err)
			}
			err = driver.CheckFile(p, driver.Options{StdDir: stdDir})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected error containing %q, got: %v", tc.want, err)
			}
		})
	}
}

func TestCoreIntegerLimitsAndIOFromErrno(t *testing.T) {
	t.Parallel()
	src := `
import "std/core"
import "std/io"

fn main() -> i32 {
    if core.I8_MIN != -128 || core.I8_MAX != 127 { return 1 }
    if core.I16_MIN != -32768 || core.I16_MAX != 32767 { return 2 }
    if core.I32_MIN != -2147483648 || core.I32_MAX != 2147483647 { return 3 }
    if core.I64_MAX != 9223372036854775807 || core.I64_MIN.wrapping_sub(1) != core.I64_MAX { return 4 }
    if core.U8_MAX != 255 || core.U16_MAX != 65535 || core.U32_MAX != 4294967295 { return 5 }
    if core.U64_MAX != 18446744073709551615 { return 6 }
    if core.ISIZE_MAX != 9223372036854775807 || core.ISIZE_MIN.wrapping_sub(1) != core.ISIZE_MAX { return 7 }
    if core.USIZE_MAX != 18446744073709551615 { return 8 }
    let err = io.Error.from_errno(2)
    if err.code() != 2 || err.message().len() == 0 { return 9 }
    return 0
}
`
	code, out := buildAndRun(t, src)
	if code != 0 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
}
