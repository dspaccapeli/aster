package tests

import (
	"strings"
	"testing"

	"aster-lang/internal/driver"
)

const decodeLib = `import "std/core"
import "std/vec"
const next: u16 = 81
pub enum Shape { Dot, Circle(i32), Named(str), Two([str; 2]) }
pub struct Pair<A, B> { pub a: A, pub b: vec.Vec<B> }
pub struct Conf { pub host: str, pub port: u16 = next, pub tags: vec.Vec<str>, pub shape: Shape, pub rate: Option<f64>, secret: bool = true }
impl core.Encode for Shape {}
impl core.Decode for Shape {}
impl<A: core.Encode, B: core.Encode> core.Encode for Pair<A, B> {}
// The impl may call the type's parameters something else.
impl<B: core.Decode, A: core.Decode> core.Decode for Pair<B, A> {}
impl core.Encode for Conf {}
impl core.Decode for Conf {}
`

const decodeApp = `import "std/core"
import "std/io"
import "std/json"
import "std/map"
import "std/vec"
import "lib"

struct Mine { conf: lib.Conf, pair: lib.Pair<str, [lib.Shape; 2]>, r: Result<i32, str>, m: map.Map<str, u64> }
impl core.Encode for Mine {}
impl core.Decode for Mine {}

// A type may lead back to itself, and may have a Drop.
struct Node { id: i32, kids: vec.Vec<Node> }
impl core.Encode for Node {}
impl core.Decode for Node {}
impl Drop for Node { fn drop(inout self) { io.print("-") } }

enum Tree<T> { Leaf, Fork(vec.Vec<Tree<T>>), Of(T) }
impl<T: core.Encode> core.Encode for Tree<T> {}
impl<T: core.Decode> core.Decode for Tree<T> {}

struct Empty {}
impl core.Encode for Empty {}
impl core.Decode for Empty {}

@copy
struct Nums { a: i8, b: u64, c: f32, d: bool, e: [i16; 0], f: Option<Option<i32>> }
impl core.Encode for Nums {}
impl core.Decode for Nums {}

struct User { name: str, password: str }
impl core.Decode for User {
    fn decode(sink first: core.Event, next: inout fn() -> Result<core.Event, core.DecodeError>) -> Result<User, core.DecodeError> {
        var fields = core.Fields.begin(sink first, "User")
        var name: Option<str> = Option.None
        while true {
            let Option.Some(field) = fields.next(inout next) else { break }
            match field {
                "name" => fields.read(inout name, inout next)
                _ => fields.skip(inout next)
            }
        }
        fields.need(name.is_some(), "name")
        fields.end()?
        return Result.Ok(User { name: name.unwrap(), password: "none" })
    }
}

fn show<T: core.Encode>(sink r: Result<T, json.Error>) {
    match r {
        Result.Ok(v) => io.println(json.encode(v))
        Result.Err(e) => io.println(e)
    }
}

fn main() -> i32 {
    // What encode writes comes back the same.
    let mine = "{\"conf\":{\"host\":\"a \\\"b\\\" that is not short\",\"port\":1,\"tags\":[\"x\",\"y\"],\"shape\":{\"Two\":[\"p\",\"q\"]},\"rate\":2.5,\"secret\":false},\"pair\":{\"a\":\"k\",\"b\":[[\"Dot\",{\"Circle\":3}]]},\"r\":{\"Err\":\"bad\"},\"m\":{\"max\":18446744073709551615}}"
    io.println(json.encode(json.Decoder<Mine>.decode(mine).unwrap()) == mine)
    show(json.Decoder<Tree<i32>>.decode("{\"Fork\":[\"Leaf\",{\"Of\":7}]}"))
    show(json.Decoder<Empty>.decode(" { } "))
    show(json.Decoder<Nums>.decode("{\"a\":-128,\"b\":0,\"c\":3,\"d\":true,\"e\":[]}"))
    show(json.Decoder<json.Value>.decode("[1,{\"x\":null,\"y\":[]},2.0,\"é\",1e2]"))
    // Any order, a default, an Option left out, fields nobody knows, and one that is there twice.
    show(json.Decoder<lib.Conf>.decode("{\"x\":[{\"y\":[1,{}]},null],\"shape\":\"Dot\",\"tags\":[],\"host\":\"one\",\"host\":\"two\"}"))
    io.println(json.Decoder<User>.decode("{\"password\":\"x\",\"name\":\"ada\"}"))

    // What was read before an error is dropped.
    show(json.Decoder<Node>.decode("{\"id\":1,\"kids\":[{\"id\":2,\"kids\":[]},{\"id\":3}]}"))
    show(json.Decoder<[Node; 2]>.decode("[{\"id\":2,\"kids\":[]}]"))
    show(json.Decoder<[Node; 1]>.decode("[{\"id\":2,\"kids\":[]},{\"id\":2,\"kids\":[]}]"))
    show(json.Decoder<lib.Pair<str, [str; 2]>>.decode("{\"a\":\"a text that is not short\",\"b\":[[\"another that is not short\",\"and one more of those\"],[\"yet another long one\",3]]}"))

    show(json.Decoder<lib.Conf>.decode("{\"tags\":[]}"))
    show(json.Decoder<lib.Conf>.decode("{\"tags\":[],\n \"port\":65536}"))
    show(json.Decoder<lib.Conf>.decode("{\"port\":null}"))
    show(json.Decoder<lib.Shape>.decode("\"Circle\""))
    show(json.Decoder<lib.Shape>.decode("{\"Dot\":1}"))
    show(json.Decoder<lib.Shape>.decode("{}"))
    show(json.Decoder<lib.Shape>.decode("{\"Circle\":1,\"Dot\":1}"))
    show(json.Decoder<u64>.decode("-1"))
    show(json.Decoder<i64>.decode("9223372036854775808"))
    show(json.Decoder<i32>.decode("1.5"))
    show(json.Decoder<f32>.decode("1e300"))
    show(json.Decoder<vec.Vec<i32>>.decode("{}"))

    // Text that is not JSON has the errors of json.parse.
    for bad in ["", "[1,]", "[1 2]", "[1", "{\"a\" 1}", "{\"a\":1,}", "{\"a\":1 2}", "[] x", "nul", "1e999", "[\"a"] {
        let parsed = json.parse(bad).err().unwrap()
        let read = json.Decoder<json.Value>.decode(bad).err().unwrap()
        if core.to_str(parsed) != core.to_str(read) {
            io.println(parsed)
            io.println(read)
        }
    }
    var deep = core.Builder.new()
    for i in 0..200 { deep.push("[") }
    show(json.Decoder<json.Value>.decode(deep.into_str()))
    return 0
}
`

const decodeWant = `true
{"Fork":["Leaf",{"Of":7}]}
{}
{"a":-128,"b":0,"c":3.0,"d":true,"e":[],"f":null}
[1,{"x":null,"y":[]},2.0,"é",100.0]
{"host":"two","port":81,"tags":[],"shape":"Dot","rate":null,"secret":true}
Ok(User { name: ada, password: none })
-line 1, column 43: Node needs the field "kids"
-line 1, column 20: expected a list of 2 values, found fewer
-line 1, column 21: expected a list of 1 values, found more
line 1, column 116: expected text, found 3
line 1, column 11: Conf needs the field "host"
line 2, column 9: expected an integer from 0 to 65535, found 65536
line 1, column 9: expected an integer from 0 to 65535, found no value
line 1, column 1: Shape has no variant "Circle" without a value
line 1, column 2: Shape has no variant "Dot" with a value
line 1, column 2: expected the name of a variant, found a value without fields
line 1, column 13: expected the end of a value, found the field "Dot"
line 1, column 1: expected an integer from 0 to 18446744073709551615, found -1
line 1, column 1: expected an integer from -9223372036854775808 to 9223372036854775807, found 9223372036854775808
line 1, column 1: expected an integer from -2147483648 to 2147483647, found the float 1.5
line 1, column 1: expected a number that fits an f32, found the float 1e+300
line 1, column 1: expected a list, found a value with fields
line 1, column 130: arrays and objects are nested too deep
`

func TestDecode(t *testing.T) {
	t.Parallel()
	root := writeProject(t, map[string]string{"lib/lib.aster": decodeLib, "app/main.aster": decodeApp})
	for _, san := range append([]string{""}, sanitizerModes()...) {
		if code, out := runSanitized(t, sanitizedPackage(t, root+"/app", san)); code != 0 || out != decodeWant {
			t.Fatalf("%s: exit %d, output:\n%s", san, code, out)
		}
	}
	opts := packageOptions(t)
	opts.Release, opts.Output = true, root+"/bin"
	if _, err := driver.BuildProject(root, "app", opts); err != nil {
		t.Fatal(err)
	}
	if code, out := runSanitized(t, opts.Output); code != 0 || out != decodeWant {
		t.Fatalf("release: exit %d, output:\n%s", code, out)
	}
}

func TestDecodeErrors(t *testing.T) {
	t.Parallel()
	const see = "fn see<T: core.Decode>(v: vec.Vec<T>) {}\n"
	cases := []struct{ name, src, want string }{
		{"not asked for", see + "struct S { x: i32 }\nfn f() { see(vec.Vec<S>.new()) }", `type S does not implement trait "Decode"`},
		{"a pointer", "struct S { p: Ptr<i32> }\nimpl core.Decode for S {}", `cannot write Decode for S: its field "p" of type Ptr<i32> does not implement Decode`},
		{"a part that did not ask", "struct P { x: i32 }\nenum E { A, B(P) }\nimpl core.Decode for E {}", `cannot write Decode for E: its variant "B" of type P does not implement Decode`},
		{"elements that did not ask", "struct P { x: i32 }\nstruct S { v: vec.Vec<P> }\nimpl core.Decode for S {}", `its field "v" of type std/vec.Vec<P> does not implement Decode: P does not implement Decode`},
		{"a type parameter without the bound", "struct S<T> { x: T }\nimpl<T> core.Decode for S<T> {}", `its field "x" of type T does not implement Decode`},
		{"an unknown type", "struct S { x: Nope }\nimpl core.Decode for S {}", `unknown type "Nope"`},
		{"twice", "struct S { x: i32 }\nimpl core.Decode for S {}\nimpl core.Decode for S {}", `duplicate impl of trait "Decode" for "S"`},
		{"a linear type", "@linear\nstruct S { x: i32 }\nimpl core.Decode for S {}", `cannot write Decode for S: S is @linear, and an error would drop what was read of it`},
		{"a type of another package", "impl core.Decode for vec.Vec<i32> {}", "coherence violation"},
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

// The methods of Option return Options, so the types that the signatures of its trait methods mention would have no end.
func TestTraitMethodReturnsLargerTypeOfItsOwnKind(t *testing.T) {
	t.Parallel()
	root := writeProject(t, map[string]string{"app/main.aster": `import "std/io"
trait Make { fn make(n: i32) -> Option<Self> }
struct Box<T> { x: T }
impl Make for i32 { fn make(n: i32) -> Option<i32> { return Option.Some(n) } }
impl<T: Make> Make for Box<T> { fn make(n: i32) -> Option<Box<T>> { return Option.Some(Box<T> { x: T.make(n)? }) } }
struct Other<T> { b: T }
impl<T: Make> Make for Other<T> { fn make(n: i32) -> Option<Other<T>> { return Option.Some(Other<T> { b: T.make(n)? }) } }
impl<T> Box<T> { fn wrap(sink self) -> Option<T> {
    let Box { x } = sink self
    return Option.Some(x)
} }
fn main() -> i32 {
    io.println(Box<Box<i32>>.make(3))
    io.println(Other<Box<i32>>.make(4))
    return 0
}
`})
	if code, out := runSanitized(t, sanitizedPackage(t, root+"/app", "")); code != 0 || out != "Some(Box { x: Box { x: 3 } })\nSome(Other { b: Box { x: 4 } })\n" {
		t.Fatalf("exit %d, output:\n%s", code, out)
	}
}
