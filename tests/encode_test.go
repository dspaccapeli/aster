package tests

import (
	"strings"
	"testing"

	"aster-lang/internal/driver"
)

const encodeLib = `import "std/core"
import "std/vec"
pub enum Shape { Dot, Circle(i32), Named(str) }
pub struct Pair<T> { pub a: T, pub b: T }
pub struct Conf { pub port: u16, pub host: str, pub tags: vec.Vec<str>, pub shape: Shape, pub pair: Pair<i32>, pub rate: Option<f64>, secret: bool }
impl core.Encode for Shape {}
impl<T: core.Encode> core.Encode for Pair<T> {}
impl core.Encode for Conf {}
pub fn conf() -> Conf {
    return Conf { port: 80, host: "a \"b\"", tags: vec.from(["x", "y"]), shape: Shape.Circle(3), pair: Pair<i32> { a: -1, b: 2 }, rate: Option.None, secret: true }
}
`

const encodeApp = `import "std/core"
import "std/io"
import "std/json"
import "std/map"
import "std/vec"
import "lib"

struct Mine { conf: lib.Conf, pair: lib.Pair<lib.Shape>, r: Result<i32, str> }
impl core.Encode for Mine {}

// A type may lead back to itself, and may have a Drop.
struct Node { id: i32, kids: vec.Vec<Node> }
impl core.Encode for Node {}
impl Drop for Node { fn drop(inout self) {} }

enum Tree<T> { Leaf, Fork(vec.Vec<Tree<T>>), Of(T) }
impl<T: core.Encode> core.Encode for Tree<T> {}

struct Empty {}
impl core.Encode for Empty {}

// One that is written leaves out what it wants.
struct User { name: str, password: str }
impl core.Encode for User {
    fn encode(self, out: inout fn(sink core.Event)) {
        out(core.Event.Begin("User"))
        out(core.Event.Field("name"))
        self.name.encode(inout out)
        out(core.Event.End)
    }
}
struct Group { users: vec.Vec<User> }
impl core.Encode for Group {}

fn show<T: core.Encode>(v: T) {
    v.encode(|e| {
        io.print(e)
        io.print(" ")
    })
    io.println("")
}

fn main() -> i32 {
    show(lib.conf())
    let both = lib.Pair<lib.Shape> { a: lib.Shape.Dot, b: lib.Shape.Named("n\n\0 and more than eight \\ bytes") }
    io.println(json.encode(Mine { conf: lib.conf(), pair: both, r: Result.Err("bad") }))
    let none = vec.Vec<Node>.new()
    io.println(json.encode(Node { id: 1, kids: none.with(Node { id: 2, kids: vec.Vec.new() }).with(Node { id: 3, kids: vec.Vec.new() }) }))
    let leaves = vec.Vec<Tree<u64>>.new().with(Tree<u64>.Leaf).with(Tree.Of(18446744073709551615 as u64))
    io.println(json.encode(Tree.Fork(leaves)))
    var m = map.Map<str, vec.Vec<f64>>.new()
    m.insert("a", vec.from([1.0, 2.5, 0.0 / 0.0]))
    m.insert("b\"", vec.Vec.new())
    io.println(json.encode(m))
    io.println(json.encode(Empty {}))
    io.println(json.encode(Group { users: vec.Vec<User>.new().with(User { name: "ada", password: "x" }) }))
    let text = "[1,{\"x\":null,\"y\":[]},2.0,\"é\"]"
    let v = json.parse(text).unwrap()
    io.println(json.encode(v) == text && core.to_str(v) == text)
    io.println(json.encode(3))
    return 0
}
`

const encodeWant = `Event.Begin(Conf) Event.Field(port) Event.Uint(80) Event.Field(host) Event.Text(a "b") Event.Field(tags) Event.List(2) Event.Text(x) Event.Text(y) Event.EndList Event.Field(shape) Event.Begin(Shape) Event.Field(Circle) Event.Int(3) Event.End Event.Field(pair) Event.Begin(Pair) Event.Field(a) Event.Int(-1) Event.Field(b) Event.Int(2) Event.End Event.Field(rate) Event.None Event.Field(secret) Event.Bool(true) Event.End 
{"conf":{"port":80,"host":"a \"b\"","tags":["x","y"],"shape":{"Circle":3},"pair":{"a":-1,"b":2},"rate":null,"secret":true},"pair":{"a":"Dot","b":{"Named":"n\n\u0000 and more than eight \\ bytes"}},"r":{"Err":"bad"}}
{"id":1,"kids":[{"id":2,"kids":[]},{"id":3,"kids":[]}]}
{"Fork":["Leaf",{"Of":18446744073709551615}]}
{"a":[1.0,2.5,null],"b\"":[]}
{}
{"users":[{"name":"ada"}]}
true
3
`

func TestEncode(t *testing.T) {
	t.Parallel()
	root := writeProject(t, map[string]string{"lib/lib.aster": encodeLib, "app/main.aster": encodeApp})
	for _, san := range append([]string{""}, sanitizerModes()...) {
		if code, out := runSanitized(t, sanitizedPackage(t, root+"/app", san)); code != 0 || out != encodeWant {
			t.Fatalf("%s: exit %d, output:\n%s", san, code, out)
		}
	}
	opts := packageOptions(t)
	opts.Release, opts.Output = true, root+"/bin"
	if _, err := driver.BuildProject(root, "app", opts); err != nil {
		t.Fatal(err)
	}
	if code, out := runSanitized(t, opts.Output); code != 0 || out != encodeWant {
		t.Fatalf("release: exit %d, output:\n%s", code, out)
	}
}

func TestEncodeErrors(t *testing.T) {
	t.Parallel()
	const see = "fn see<T: core.Encode>(v: T) {}\n"
	cases := []struct{ name, src, want string }{
		{"not asked for", see + "struct S { x: i32 }\nfn f() { see(S { x: 1 }) }", `type S does not implement trait "Encode"`},
		{"a pointer", "struct S { p: Ptr<i32> }\nimpl core.Encode for S {}", `cannot write Encode for S: its field "p" of type Ptr<i32> does not implement Encode`},
		{"a callable", "struct S { f: fn() }\nimpl core.Encode for S {}", `cannot write Encode for S: its field "f"`},
		{"a part that did not ask", "struct P { x: i32 }\nenum E { A, B(P) }\nimpl core.Encode for E {}", `cannot write Encode for E: its variant "B" of type P does not implement Encode`},
		{"elements that did not ask", "struct P { x: i32 }\nstruct S { v: vec.Vec<P> }\nimpl core.Encode for S {}", "its field \"v\" of type std/vec.Vec<P> does not implement Encode: P does not implement Encode"},
		{"a type parameter without the bound", "struct S<T> { x: T }\nimpl<T> core.Encode for S<T> {}", `its field "x" of type T does not implement Encode`},
		{"an instance without it", see + "struct P { x: i32 }\nstruct S<T> { x: T }\nimpl<T: core.Encode> core.Encode for S<T> {}\nfn f() { see(S<P> { x: P { x: 1 } }) }", "P does not implement Encode"},
		{"twice", "struct S { x: i32 }\nimpl core.Encode for S {}\nimpl core.Encode for S {}", `duplicate impl of trait "Encode" for "S"`},
		{"another trait", "struct S { x: i32 }\nimpl core.Ord for S {}", `missing method "cmp" in impl Ord for S`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := writeProject(t, map[string]string{"app/main.aster": "import \"std/core\"\nimport \"std/vec\"\n" + tc.src + "\nfn main() -> i32 { return 0 }\n"})
			err := driver.CheckProject(root, "app", packageOptions(t))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("want an error containing %q, got: %v", tc.want, err)
			}
			if n := strings.Count(err.Error(), "error:"); n != 1 {
				t.Errorf("want one error, got:\n%v", err)
			}
		})
	}
}
