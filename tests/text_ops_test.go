package tests

import (
	"strings"
	"testing"
)

// Tests for Slice D2: str sub-slicing s[a..b] and std/text operations & number parsing.

const textOpsProgram = `
import "std/core"
import "std/io"
import "std/text"
import "std/vec"

fn peek_len(s: str) -> usize {
    return s.len()
}

fn main() -> i32 {
    // 1. Sub-slicing s[a..b] on literals, runtime Builder strings, empty & full ranges, and temporaries
    let lit = "hello, aster"
    if lit[0..5] != "hello" { return 10 }
    if lit[7..12] != "aster" { return 11 }
    if lit[3..3] != "" { return 12 }
    if lit[0..lit.len()] != lit { return 13 }

    var b = core.Builder.new()
    b.push("alpha:")
    b.push("beta")
    let dyn = b.to_str()
    if dyn[0..5] != "alpha" || dyn[6..10] != "beta" { return 14 }
    // Temporary sub-slice passed to a read param must be dropped without leaking.
    if peek_len(dyn[1..9]) != 8 { return 15 }

    // 2. Non-panicking text.slice
    match text.slice(lit, 0, 5) {
        Option.Some(v) => { if v != "hello" { return 16 } }
        Option.None => { return 17 }
    }
    match text.slice(lit, 6, 5) {
        Option.Some(v) => { return 18 }
        Option.None => {}
    }
    match text.slice(lit, 0, 99) {
        Option.Some(v) => { return 19 }
        Option.None => {}
    }

    // 3. starts_with, ends_with, find, rfind, contains
    if !text.starts_with(lit, "hello") || text.starts_with(lit, "world") { return 20 }
    if !text.ends_with(lit, "aster") || text.ends_with(lit, "hello") { return 21 }
    if !text.contains(lit, ", a") || text.contains(lit, "xyz") { return 22 }
    match text.find("ababa", "ba") {
        Option.Some(i) => { if i != 1 { return 23 } }
        Option.None => { return 24 }
    }
    match text.rfind("ababa", "ba") {
        Option.Some(i) => { if i != 3 { return 25 } }
        Option.None => { return 26 }
    }
    match text.find("abc", "z") {
        Option.Some(i) => { return 27 }
        Option.None => {}
    }

    // 4. trim / trim_start / trim_end
    if text.trim(" \t\r\n hello world \n\t ") != "hello world" { return 28 }
    if text.trim_start("   hi  ") != "hi  " { return 29 }
    if text.trim_end("  hi   ") != "  hi" { return 30 }
    if text.trim("   ") != "" { return 31 }

    // 5. split, lines, join, replace
    let parts = text.split("a,b,,c,", ",")
    if parts.len() != 5 || parts[0] != "a" || parts[1] != "b" || parts[2] != "" || parts[3] != "c" || parts[4] != "" {
        return 32
    }
    let multi = text.split("one::two::three", "::")
    if multi.len() != 3 || multi[1] != "two" { return 33 }
    let chars = text.split("hi", "")
    if chars.len() != 2 || chars[0] != "h" || chars[1] != "i" { return 34 }

    let ls = text.lines("first\r\nsecond\nthird\n")
    if ls.len() != 3 || ls[0] != "first" || ls[1] != "second" || ls[2] != "third" { return 35 }
    if text.join(ls.as_slice(), "-") != "first-second-third" { return 36 }

    if text.replace("foo bar foo", "foo", "baz!") != "baz! bar baz!" { return 37 }
    if text.replace("aaa", "aa", "b") != "ba" { return 38 }

    // 6. parse_i64
    match text.parse_i64("0") {
        Option.Some(v) => { if v != 0 { return 40 } }
        Option.None => { return 41 }
    }
    match text.parse_i64("+42") {
        Option.Some(v) => { if v != 42 { return 42 } }
        Option.None => { return 43 }
    }
    match text.parse_i64("-9223372036854775808") {
        Option.Some(v) => { if v != (-9223372036854775807 - 1) { return 44 } }
        Option.None => { return 45 }
    }
    match text.parse_i64("9223372036854775807") {
        Option.Some(v) => { if v != 9223372036854775807 { return 46 } }
        Option.None => { return 47 }
    }
    match text.parse_i64("9223372036854775808") {
        Option.Some(v) => { return 48 }
        Option.None => {}
    }
    match text.parse_i64("-9223372036854775809") {
        Option.Some(v) => { return 49 }
        Option.None => {}
    }
    match text.parse_i64("12x") {
        Option.Some(v) => { return 50 }
        Option.None => {}
    }
    match text.parse_i64("") {
        Option.Some(v) => { return 51 }
        Option.None => {}
    }

    // 7. parse_u64
    match text.parse_u64("18446744073709551615") {
        Option.Some(v) => { if v != 18446744073709551615 { return 52 } }
        Option.None => { return 53 }
    }
    match text.parse_u64("18446744073709551616") {
        Option.Some(v) => { return 54 }
        Option.None => {}
    }
    match text.parse_u64("-1") {
        Option.Some(v) => { return 55 }
        Option.None => {}
    }

    // 8. parse_f64
    match text.parse_f64("-3.5") {
        Option.Some(v) => { if v != -3.5 { return 60 } }
        Option.None => { return 61 }
    }
    match text.parse_f64("1.25e2") {
        Option.Some(v) => { if v != 125.0 { return 62 } }
        Option.None => { return 63 }
    }
    match text.parse_f64(" 1.0") {
        Option.Some(v) => { return 64 }
        Option.None => {}
    }
    match text.parse_f64("0x1p2") {
        Option.Some(v) => { return 65 }
        Option.None => {}
    }
    match text.parse_f64("nan") {
        Option.Some(v) => { return 66 }
        Option.None => {}
    }
    match text.parse_f64("inf") {
        Option.Some(v) => { return 67 }
        Option.None => {}
    }
    match text.parse_f64("1.2abc") {
        Option.Some(v) => { return 68 }
        Option.None => {}
    }

    io.println("text ok")
    return 0
}
`

func TestStdTextAndStrSubSlicing(t *testing.T) {
	t.Parallel()
	for _, san := range append([]string{""}, sanitizerModes()...) {
		name := san
		if name == "" {
			name = "plain"
		}
		t.Run(name, func(t *testing.T) {
			code, out := runSanitized(t, sanitizedProgram(t, textOpsProgram, san))
			if code != 0 || !strings.Contains(out, "text ok") || (san != "" && hasSanitizerReport(out)) {
				t.Fatalf("exit %d, output:\n%s", code, out)
			}
		})
	}
}

func TestStrSubSliceOutOfBoundsPanics(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		body string
	}{
		{"end past length", `let s = "abc"[0..5]`},
		{"inverted bounds", `let s = "abc"[2..1]`},
		{"negative start", "let n: i32 = -1\n    let s = \"abc\"[n..2]"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			src := "fn main() -> i32 {\n    " + tc.body + "\n    return s.len() as i32\n}\n"
			code, out := runSanitized(t, sanitizedProgram(t, src, ""))
			if code == 0 || !strings.Contains(out, "string slice bounds") {
				t.Fatalf("expected bounds panic, got exit %d:\n%s", code, out)
			}
		})
	}
}
