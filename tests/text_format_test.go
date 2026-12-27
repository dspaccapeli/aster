package tests

import (
	"strings"
	"testing"
)

func TestTextFormat(t *testing.T) {
	t.Parallel()
	src := `import "std/core"
import "std/io"
import "std/text"

@copy struct P { x: i32 }

fn missing(template: str, parts: Slice<str>) { io.println(text.checked_format(template, parts).is_none()) }

fn main() -> i32 {
    let long = text.format("{} is {} years old, and this is longer than fifteen bytes", ["Ada", core.to_str(36)])
    io.println(long)
    io.println(text.format("{}{}{}", [long[0..3], "", core.to_str(true)]))
    io.println(text.format("(({}){ .tag = {} }) { } }{ {", ["Kind", core.to_str(-1.5)]))
    io.println(text.format("no places", []))
    io.println(text.format("{", []).len())
    // What is put in is not looked at for more places.
    io.println(text.format("{}, {}", ["{}", "{"]))
    io.println(core.to_str(P { x: 3 }))
    io.println(text.join([core.to_str(1), long[4..6], core.to_str('a')], "-"))
    missing("{}", [])
    missing("", ["a"])
    missing("{} {}", ["a", "b", "c"])
    return 0
}
`
	runInEveryMode(t, map[string]string{"app/main.aster": src}, `Ada is 36 years old, and this is longer than fifteen bytes
Adatrue
((Kind){ .tag = -1.5 }) { } }{ {
no places
1
{}, {
P { x: 3 }
1-is-97
true
true
true
`)
	code, out := buildAndRunSrc(t, "import \"std/text\"\nfn main() -> i32 { return text.format(\"{}\", []).len() as i32 }\n")
	if code == 0 || !strings.Contains(out, "as many parts") {
		t.Fatalf("want a panic for a missing part, got exit %d:\n%s", code, out)
	}
}

func buildAndRunSrc(t *testing.T, src string) (int, string) {
	t.Helper()
	return runSanitized(t, sanitizedProgram(t, src, ""))
}
