package borrow_test

import (
	"regexp"
	"strings"
	"testing"
)

// TestConditionalMoveErrorsFollowDeclarationOrder checks each program many times, because errors that follow Go's
// random map order come out right now and then.
func TestConditionalMoveErrorsFollowDeclarationOrder(t *testing.T) {
	cases := []struct{ name, body string }{
		{"if", `if q { take3(sink b, sink a, sink c) }`},
		{"match arms", `match n { 0 => { take3(sink b, sink a, sink c) } _ => {} }`},
		{"loop with two exits", `take3(sink b, sink a, sink c)
    while q {
        if n == 0 {
            b = mk(4)
            break
        }
        a = mk(5)
        c = mk(6)
    }`},
		{"right side of &&", `let r = q && take3(sink b, sink a, sink c)`},
	}
	variable := regexp.MustCompile(`conditional move: variable "(\w+)"`)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			src := prelude + `
fn take3(sink x: R, sink y: R, sink z: R) -> bool { return true }
fn t(q: bool, n: i32) {
    var c = mk(1)
    var a = mk(2)
    var b = mk(3)
    ` + tc.body + `
}
`
			_, first := checkBorrow(t, src)
			var names []string
			for _, m := range variable.FindAllStringSubmatch(first, -1) {
				names = append(names, m[1])
			}
			if got := strings.Join(names, " "); got != "c a b" {
				t.Fatalf("errors name %q, want \"c a b\":\n%s", got, first)
			}
			for range 30 {
				if _, next := checkBorrow(t, src); next != first {
					t.Fatalf("the same source gave different errors:\n%s\nand:\n%s", first, next)
				}
			}
		})
	}
}
