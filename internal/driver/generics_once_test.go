package driver_test

import (
	"strings"
	"testing"

	"aster-lang/internal/driver"
)

// Slice 15: generic code compiled once. A type parameter brings its descriptor and one witness table per bound.

// A function may bound a type parameter by several traits, also across packages, and a generic function may pass
// its own type parameter on to another bounded generic function.
func TestSeveralBoundsAndGenericCalls(t *testing.T) {
	_, build := writePkgs(t, map[string]string{
		"lib": `pub fn same<K: Eq + Hash>(a: K, b: K) -> bool { return a.eq(b) && a.hash() == b.hash() }
pub fn twice<T: Eq + Hash>(a: T, b: T) -> i32 {
    if same(a, b) { return 2 }
    return 1
}
`,
		"app": `import "lib"
@derive(Eq, Hash)
struct P { x: i32, name: str }
fn local<T: Hash + Eq>(a: T, b: T) -> i32 { return lib.twice(a, b) }
fn main() -> i32 {
    let p = P { x: 1, name: "a" }
    let q = P { x: 1, name: "b" }
    return local(3, 3) * 64 + local("x", "y") * 16 + lib.twice(p, q) * 4 + local(true, true)
}
`,
	})
	code, _, err := build()
	if err != nil {
		t.Fatal(err)
	}
	if code != 150 {
		t.Fatalf("exit %d, want 150", code)
	}
}

func TestBoundErrors(t *testing.T) {
	cases := []struct{ name, src, want string }{
		{"missing one of two bounds", `fn f<T: Eq + Hash>(x: T) {}
fn main() -> i32 { f(1.5)
 return 0 }`, `type f64 does not implement trait "Hash"`},
		{"passing a type parameter that lacks a bound", `fn f<T: Eq + Hash>(x: T) {}
fn g<T: Eq>(x: T) { f(x) }
fn main() -> i32 { return 0 }`, `type T does not implement trait "Hash"`},
		{"a method no bound has", `fn f<T: Eq + Hash>(x: T) -> bool { return x.nope() }
fn main() -> i32 { return 0 }`, `none of the traits bounding T has a method "nope"`},
		{"a method in two bounds", `trait A { fn go(self) -> i32 }
trait B { fn go(self) -> i32 }
fn f<T: A + B>(x: T) -> i32 { return x.go() }
fn main() -> i32 { return 0 }`, `method "go" of T is in both A and B`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := writeProject(t, map[string]string{"app/main.aster": tc.src + "\n"})
			err := driver.CheckProject(root, "app", packageOptions(t))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want an error with %q", err, tc.want)
			}
		})
	}
}
