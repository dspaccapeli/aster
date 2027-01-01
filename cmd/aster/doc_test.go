package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func runDoc(name string) (out, errOut string, code int) {
	var o, e bytes.Buffer
	code = run([]string{"doc", name}, &o, &e)
	return o.String(), e.String(), code
}

const docShapes = `import "std/core"

trait Secret { fn s(self) -> i32 }
pub trait Area { fn area(self) -> i32 }
@copy pub enum Shade { Light, Dark(i32) }
pub const DARK: Shade = Shade.Dark(3)
pub const NAME: str = "a // b"
pub struct Point { pub x: i32 = 4, y: i32 }
impl Secret for Point { fn s(self) -> i32 { return 1 } }
impl Area for Point { fn area(self) -> i32 { return 2 } }
impl Point {
    pub fn double(self) -> i32 { return 2 }
    fn hidden(self) {}
}
pub struct Box<T> { pub v: T, pub at: Point = Point { y: 1 }, pub url: str = "http://x" }
impl<T> Drop for Box<T> { fn drop(inout self) {} }
impl<T: core.Ord> Box<T> {
    pub fn is_less(
        self, // the box {
        than: T,
    ) -> bool { return true }
    pub borrow [i: usize](self) -> T { return self.v }
    fn hidden(self) {}
}
@linear pub struct Token { id: i32 }
pub extern "C" fn abs(x: i32) -> i32
struct Hidden { a: i32 }
impl Area for i32 { fn area(self) -> i32 { return self } }
`

const docShapesText = `package libs/shapes

pub const DARK: Shade = Shade.Dark(3)
pub const NAME: str = "a // b"

pub struct Point {
    pub x: i32 = 4,
    // private fields
}
impl Point {
    pub fn double(self) -> i32
}
impl Area for Point
// has Eq, Hash, Clone, std/core.Display

@linear pub struct Token {
    // private fields
}

@copy pub enum Shade {
    Light,
    Dark(i32),
}
// has Eq, Hash, Clone, std/core.Display

pub struct Box<T> {
    pub v: T,
    pub at: Point, // has a default
    pub url: str = "http://x",
}
impl<T: core.Ord> Box<T> {
    pub fn is_less(self, than: T) -> bool
    pub borrow [i: usize](self) -> T
}

pub trait Area {
    fn area(self) -> i32
}

pub extern "C" fn abs(x: i32) -> i32

impl Area for i32
`

func TestDoc(t *testing.T) {
	root := jsonProject(t, map[string]string{
		"aster.pkg":                   "name = \"p\"\n[deps]\n\"@acme/math\" = { path = \"deps/math\" }\n",
		"libs/shapes/shapes.aster":    docShapes,
		"libs/shapes/more_test.aster": "pub fn only_in_tests() {}\n",
		"deps/math/math.aster":        "pub fn add(a: i32, b: i32) -> i32 { return a + b }\n",
		"app/main.aster":              "import \"libs/shapes\"\nfn main() { _ = shapes.NAME }\n",
		"bad/bad.aster":               "fn wrong() -> i32 { return \"\" }\n",
	})
	useRepositoryStd(t)
	t.Chdir(root)

	for _, c := range []struct{ name, want string }{
		{"libs/shapes", docShapesText},
		{"./libs/shapes", docShapesText},
		{filepath.Join(root, "libs", "shapes"), docShapesText},
		{"libs/shapes.Point", "pub struct Point {\n    pub x: i32 = 4,\n    // private fields\n}\nimpl Point {\n    pub fn double(self) -> i32\n}\n" +
			"impl Area for Point {\n    fn area(self) -> i32\n}\n// has Eq, Hash, Clone, std/core.Display\n"},
		{"./libs/shapes.Point.x", "pub x: i32 = 4\n"},
		{"libs/shapes.Shade.Dark", "Dark(i32)\n"},
		{"libs/shapes.Point.Area.area", "impl Area for Point {\n    fn area(self) -> i32\n}\n"},
		{"libs/shapes.Area", "pub trait Area {\n    fn area(self) -> i32\n}\nimpl Area for i32\n"},
		{"libs/shapes.Area.area", "pub trait Area {\n    fn area(self) -> i32\n}\n"},
		{"libs/shapes.i32.area", "impl Area for i32 {\n    fn area(self) -> i32\n}\n"},
		{"libs/shapes.NAME", "pub const NAME: str = \"a // b\"\n"},
		{"@acme/math", "package @acme/math\n\npub fn add(a: i32, b: i32) -> i32\n"},
		{"@acme/math.add()", "pub fn add(a: i32, b: i32) -> i32\n"},
		{"./app", "app exports nothing\n"},
		{"std/vec.Vec.push", "impl<@linear T> Vec<T> {\n    pub fn push(inout self, sink x: T)\n}\n"},
	} {
		if out, errOut, code := runDoc(c.name); code != 0 || out != c.want || errOut != "" {
			t.Errorf("%s: status %d, %s\ngot:\n%s\nwant:\n%s", c.name, code, errOut, out, c.want)
		}
	}

	for _, c := range []struct{ name, want string }{
		{"libs/shapes.Hidden", `libs/shapes has no public "Hidden", but these: Area, Box, DARK, NAME, Point, Shade, Token, abs`},
		{"libs/shapes.Hidden.a", `libs/shapes has no public "Hidden"`},
		{"libs/shapes.NAME.x", `libs/shapes.NAME has no public "x"`},
		{"libs/shapes.Point.y", `libs/shapes.Point has no public "y", but these: area, double, x`},
		{"libs/shapes.Point.s", `has no public "s"`},
		{"libs/shapes.Point.x()", `has no public "x()"`},
		{"libs/shapes.Box.hidden", `libs/shapes.Box has no public "hidden", but these: at, borrow[], is_less, url, v`},
		{"libs/shapes.only_in_tests", "has no public"},
		{"std/vec.Vec.append", "but these: as_ptr, "},
		{"vec.Vec", `package "vec" not found; did you mean std/vec?`},
		{"nope", `package "nope" not found`},
		{"@acme/none", "not declared in aster.pkg"},
		{"bad", "bad.aster:1:21: error: cannot return value of type str"},
	} {
		if out, errOut, code := runDoc(c.name); code != 1 || out != "" || !strings.Contains(errOut, c.want) {
			t.Errorf("%s: status %d, want an error with %q, got %s%s", c.name, code, c.want, errOut, out)
		}
	}

	// What belongs to the project is not cached, so nothing is written there.
	if _, err := os.Stat(filepath.Join(root, ".aster-cache")); err == nil {
		t.Error("aster doc made a cache in the project")
	}
}

func TestDocPackagePaths(t *testing.T) {
	root := jsonProject(t, map[string]string{
		"aster.pkg":         "name = \"p\"\n",
		"util/util.aster":   "pub const VALUE: i32 = 1\n",
		"libs/util/u.aster": "pub const VALUE: i32 = 2\n",
		"libs/api/a.aster":  "import \"util\"\npub const N: i32 = util.VALUE\n",
		"v1/a.aster":        "pub fn f() {}\n",
		"v1.2/a.aster":      "pub fn f() -> i32 { return 2 }\n",
		"v1.broken/a.aster": "import \"does_not_exist\"\n",
	})
	useRepositoryStd(t)
	t.Chdir(root)

	for _, tc := range []struct{ name, want string }{
		{"libs/api", "package libs/api\n\npub const N: i32 = 1\n"},
		{"./libs/api", "package libs/api\n\npub const N: i32 = 1\n"},
		{filepath.Join(root, "libs", "api") + ".N", "pub const N: i32 = 1\n"},
		{"v1.2", "package v1.2\n\npub fn f() -> i32\n"},
		{"v1.2.f", "pub fn f() -> i32\n"},
		{"./v1.2.f", "pub fn f() -> i32\n"},
		{filepath.Join(root, "v1.2") + ".f", "pub fn f() -> i32\n"},
	} {
		if out, errOut, code := runDoc(tc.name); code != 0 || out != tc.want || errOut != "" {
			t.Errorf("%s: status %d, got %q with stderr %q, want %q", tc.name, code, out, errOut, tc.want)
		}
	}
	if out, errOut, code := runDoc("v1.broken.f"); code != 1 || out != "" || !strings.Contains(errOut, "does_not_exist") {
		t.Errorf("v1.broken.f: status %d, got %q with stderr %q", code, out, errOut)
	}
}

func TestDocGenericSignatures(t *testing.T) {
	root := jsonProject(t, map[string]string{
		"geometry/shapes.aster": `pub struct Box<T> { pub value: T }
pub trait Size { fn size(self) -> i32 }
impl <T> Size for Box<T> { fn size(self) -> i32 { return 7 } }
impl<T> Box<T> {
    pub fn get(/* { /* nested */ } */ self) -> i32 { return 7 }
}
`,
	})
	useRepositoryStd(t)
	t.Chdir(root)
	for _, tc := range []struct{ name, want string }{
		{"geometry.Box.Size.size", "impl<T> Size for Box<T> {\n    fn size(self) -> i32\n}\n"},
		{"geometry.Box.get", "impl<T> Box<T> {\n    pub fn get(self) -> i32\n}\n"},
	} {
		if out, errOut, code := runDoc(tc.name); code != 0 || out != tc.want || errOut != "" {
			t.Errorf("%s: status %d, got %q with stderr %q, want %q", tc.name, code, out, errOut, tc.want)
		}
	}
}

func TestDocArgs(t *testing.T) {
	for _, args := range [][]string{{"doc"}, {"doc", ""}, {"doc", "--json", "std/vec"}, {"doc", "std/vec", "std/map"}} {
		var out, errOut bytes.Buffer
		if code := run(args, &out, &errOut); code != 2 || out.Len() > 0 || !strings.HasPrefix(errOut.String(), "error: ") {
			t.Errorf("%v: status %d, %s%s", args, code, &errOut, &out)
		}
	}
}
