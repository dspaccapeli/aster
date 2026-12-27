package tests

import (
	"errors"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"aster-lang/internal/driver"
)

// A library type implements core.Display and core.Ord; another package prints it, compares it, and calls a method
// with a type parameter of its own.
func TestDisplayAcrossPackages(t *testing.T) {
	t.Parallel()
	root := writeProject(t, map[string]string{
		"shape/shape.aster": `import "std/core"

@copy
pub struct Sq {
    pub side: i32,
}

impl core.Display for Sq {
    fn write(self, inout b: core.Builder) {
        b.push("Sq ")
        b.push(self.side)
    }
}

impl core.Ord for Sq {
    fn cmp(self, other: Sq) -> i32 {
        return self.side - other.side
    }
}

pub struct Log {
    b: core.Builder,
}

impl Log {
    pub fn new() -> Log {
        return Log { b: core.Builder.new() }
    }

    pub fn add<T: core.Display>(inout self, v: T) {
        self.b.push(v)
        self.b.push(";")
    }

    pub fn text(self) -> str {
        return self.b.to_str()
    }
}
`,
		"app/main.aster": `import "std/core"
import "std/io"
import "shape"

fn biggest<T: core.Ord>(sink a: T, sink b: T) -> T {
    return core.max(sink a, sink b)
}

fn main() -> i32 {
    let big = biggest(shape.Sq { side: 2 }, shape.Sq { side: 5 })
    var log = shape.Log.new()
    log.add(big)
    log.add(1.5)
    log.add(Option.Some("x"))
    io.println(log.text())
    return big.side
}
`,
	})
	code, out := buildAndRunProject(t, root, "app")
	if code != 5 || out != "Sq 5;1.5;Some(x);\n" {
		t.Fatalf("exit %d, output %q", code, out)
	}
}

func TestDisplayErrors(t *testing.T) {
	t.Parallel()
	cases := []struct{ name, src, want string }{
		{"a trait of another package for a built-in type", `import "std/core"
impl core.Display for i32 {
    fn write(self, inout b: core.Builder) {}
}`, `trait "Display" can be implemented for i32 only in its own package, std/core`},
		{"a trait that the package does not have", `import "std/core"
struct P {}
impl core.Show for P {}`, `unknown trait "core.Show"`},
		{"a method of a trait impl with type parameters", `import "std/core"
struct P {}
impl core.Display for P {
    fn write<T>(self, inout b: core.Builder) {}
}`, "a method of a trait impl cannot have type parameters of its own"},
		{"a method type parameter named like its type's", `struct Box<T> { v: T }
impl<T> Box<T> {
    fn put<T>(self, u: T) {}
}`, `duplicate type parameter "T"`},
		{"printing a type without Display", `import "std/io"
struct P { f: fn() }
fn show(p: P) { io.println(p) }`, `type P does not implement trait "Display" required by "println": its field "f" of type fn() -> unit does not implement Display`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := writeProject(t, map[string]string{"app/main.aster": tc.src + "\nfn main() -> i32 { return 0 }\n"})
			err := driver.CheckProject(root, "app", packageOptions(t))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want an error with %q", err, tc.want)
			}
		})
	}
}

// buildAndRunProject builds package app of the project at root and runs it, returning its exit code and output.
func buildAndRunProject(t *testing.T, root, app string) (int, string) {
	t.Helper()
	bin := filepath.Join(root, "bin")
	opts := packageOptions(t)
	opts.Output = bin
	if _, err := driver.BuildProject(root, app, opts); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(bin).Output()
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode(), string(out)
	} else if err != nil {
		t.Fatal(err)
	}
	return 0, string(out)
}
