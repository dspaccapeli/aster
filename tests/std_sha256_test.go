package tests

import (
	"crypto/sha256"
	"fmt"
	"strings"
	"testing"
)

// Texts of every length around the ends of a block, hashed at once and in parts, against Go's crypto/sha256.
func TestSHA256AgreesWithGo(t *testing.T) {
	t.Parallel()
	src := `import "std/core"
import "std/io"
import "std/sha256"

fn data(n: usize) -> str {
    var b = core.Builder.new()
    for i in 0..n { unsafe { b.push_byte((i * 7 % 251) as u8) } }
    return b.into_str()
}

fn main() -> i32 {
    for n in 0 as usize..200 { io.println(sha256.hex(data(n))) }
    io.println(sha256.hex(data(100000)))
    let all = data(1000)
    let whole = sha256.hex(all)
    io.println(whole)
    for step in 1 as usize..150 {
        var h = sha256.Hasher.new()
        var at: usize = 0
        while at < all.len() {
            let end = core.min(at + step, all.len())
            h.update(all[at..end])
            let _ = h.digest() // which changes nothing
            at = end
        }
        if h.hex() != whole || h.digest().len() != 32 { io.println(step) }
    }
    return 0
}
`
	var want strings.Builder
	for _, n := range append(countTo(200), 100000, 1000) {
		data := make([]byte, n)
		for i := range data {
			data[i] = byte(i * 7 % 251)
		}
		fmt.Fprintf(&want, "%x\n", sha256.Sum256(data))
	}
	runInEveryMode(t, map[string]string{"app/main.aster": src}, want.String())
}

func countTo(n int) []int {
	out := make([]int, n)
	for i := range out {
		out[i] = i
	}
	return out
}
