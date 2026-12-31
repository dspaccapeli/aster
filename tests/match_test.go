package tests

import (
	"strings"
	"testing"

	"aster-lang/internal/driver"
)

// Patterns besides one variant or number: text, constants, characters, and several in one arm (SPEC §5.1).
func TestMatchPatterns(t *testing.T) {
	t.Parallel()
	files := map[string]string{
		"lib/lib.aster": "pub const STAR: u8 = '*'\npub const NAME: str = \"lib\"\npub enum Color { Red, Green, Blue }\npub fn green() -> Color { return Color.Green }\n",
		"app/main.aster": `import "lib"
import "std/core"
import "std/io"
import "std/vec"

const PLUS: u8 = '+'
const LIMIT: i64 = -5
const EMPTY: str = ""
const YES: bool = true
const BLUE: i32 = lib.Color.Blue as i32
const LAST: i32 = Kind.End as i32

@copy enum Kind { Ident, Int, Plus, Minus, Star, End }
struct R { id: i32 }
impl Drop for R { fn drop(inout self) { io.print("drop ")
    io.println(self.id) } }
enum Node { Leaf, Empty, One(R), Two(R), Text(str) }
enum Tree<T> { Nil, Gone, Node(T), Twin(T) }

fn operator(c: u8) -> str {
    match c {
        PLUS | '-' => return "sum"
        lib.STAR | '/' | '%' => return "product"
        '0' | '1' | '2' => return "digit"
        ' ' | '\n' | '\t' => return "space"
        _ => return "other"
    }
}

fn keyword(s: str) -> i32 {
    match s {
        "fn" => return 1
        "let" | "var" => return 2
        "if" | "else" | "while" => return 3
        EMPTY => return 4
        lib.NAME => return 5
        "a text that is longer than fifteen bytes" => return 6
        "100%s \"quoted\" \\ \0?" => return 7
        "é" => return 8
        _ => return 0
    }
}

fn color(c: lib.Color) -> str {
    match c {
        lib.Color.Red | lib.Color.Green => return "warm"
        Color.Blue => return "cold"
    }
}

fn number(n: i64) -> str {
    match n {
        LIMIT => return "limit"
        -1 | 0 | 1 => return "small"
        _ => return "large"
    }
}

fn yes(b: bool) -> i32 {
    match b {
        YES => return 1
        false => return 0
    }
}

fn starts(k: Kind) -> bool {
    match k {
        Kind.Ident | Kind.Int => return true
        Kind.Plus | Kind.Minus | Kind.Star => return false
        Kind.End => return false
    }
}

// Every arm owns what it matched, and an arm with several patterns drops it whole.
fn consume(sink n: Node) -> str {
    match sink n {
        Node.Leaf | Node.Empty => return "none"
        Node.One(_) | Node.Two(_) => {
            io.println("one or two")
            return "some"
        }
        Node.Text(s) => return s
    }
}

fn mixed(sink n: Node) {
    match sink n {
        Node.Leaf | Node.One(_) => io.println("leaf or one")
        _ => io.println("the rest")
    }
}

fn filled<T>(t: Tree<T>) -> bool {
    match t {
        Tree.Node(_) | Tree.Twin(_) => return true
        Tree.Nil | Tree.Gone => return false
    }
}

fn made(n: i32) -> str {
    var b = core.Builder.new()
    for i in 0..n { b.push("ab") }
    return b.into_str()
}

struct State { name: str, rounds: i32 }
impl State {
    fn step(inout self) {
        match self.name {
            "start" => self.name = made(20)
            "" => return
            _ => self.name = "start"
        }
        self.rounds += 1
    }
}

fn main() -> i32 {
    for i in 0.."+-*/%2 \nx".len() { io.print(operator("+-*/%2 \nx"[i]))
        io.print(" ") }
    io.println("")
    for w in ["fn", "let", "var", "while", "", "lib", "a text that is longer than fifteen bytes",
        "a text that is longer than fifteen bytez", "100%s \"quoted\" \\ \0?", "100%s \"quoted\" \\ \0!", "é", "fm", "f"] { io.print(keyword(w))
        io.print(" ") }
    io.println(keyword(made(1)[1..2]))
    io.println(number(-5))
    io.println(number(1))
    io.println(number(5))
    io.println(yes(true) * 10 + yes(1 > 2))
    io.println(starts(Kind.Int))
    io.println(starts(Kind.Star))
    io.println(consume(Node.One(R { id: 1 })))
    io.println(consume(Node.Text(made(12))))
    io.println(consume(Node.Empty))
    mixed(Node.One(R { id: 2 }))
    mixed(Node.Two(R { id: 3 }))
    mixed(Node.Text(made(12)))
    io.println(filled(Tree.Node(R { id: 4 })))
    io.println(filled(Tree<str>.Gone))
    // The matched text is a temporary, which the match owns.
    match made(10) {
        "abab" => io.println("two")
        "abababababababababab" => io.println("ten")
        _ => io.println("neither")
    }
    var s = State { name: "start", rounds: 0 }
    for i in 0..3 { s.step() }
    io.println(s.name)
    io.println(s.rounds)
    // The position of a variant, counted from 0.
    io.println(Kind.Ident as i32)
    io.println(Kind.End as u8 + '0')
    io.println(lib.green() as usize)
    let c = lib.Color.Blue
    io.println(c as i64 * 100)
    io.println(color(lib.green()))
    io.println(BLUE + LAST)
    return 0
}
`,
	}
	want := `sum sum product product product digit space space other 
1 2 2 3 4 5 6 0 7 0 8 0 0 0
limit
small
large
10
true
false
one or two
drop 1
some
abababababababababababab
none
leaf or one
drop 2
the rest
drop 3
the rest
true
drop 4
false
ten
abababababababababababababababababababab
3
0
53
1
200
warm
7
`
	runInEveryMode(t, files, want)
}

func TestMatchPatternErrors(t *testing.T) {
	t.Parallel()
	const decls = `
const TEN: i32 = 10
const NAME: str = "x"
@copy enum K { A, B, C }
enum P { None, Some(i32) }
fn f(n: i32, b: bool, s: str, k: K, p: P, x: f64) {
`
	cases := []struct{ name, want, body string }{
		{"text without _", "non-exhaustive match on str: wildcard '_' arm required", `match s { "a" => {} }`},
		{"text twice", `duplicate pattern "a"`, `match s { "a" => {}
  "b" | "a" => {}
  _ => {} }`},
		{"text and a constant that is the same", `duplicate pattern "x"`, `match s { NAME | "x" => {}
  _ => {} }`},
		{"a number and a constant that is the same", "duplicate pattern 10", `match n { 10 => {}
  TEN => {}
  _ => {} }`},
		{"a variant twice", "duplicate pattern A", `match k { K.A | K.B => {}
  K.A => {}
  K.C => {} }`},
		{"a variant missing", `missing variant "C"`, `match k { K.A | K.B => {} }`},
		{"_ twice", "duplicate pattern _", `match n { _ => {}
  _ => {} }`},
		{"_ among others", "_ matches everything", `match k { K.A | _ => {} }`},
		{"a binding among several patterns", "an arm with several patterns cannot bind a payload: write Some(_)", `match p { P.None | P.Some(v) => {} }`},
		{"text for a number", "text pattern cannot match type i32", `match n { "a" => {}
  _ => {} }`},
		{"a number for text", "integer pattern cannot match type str", `match s { 1 => {}
  _ => {} }`},
		{"a constant of another type", "constant TEN is of type i32 and cannot match str", `match s { TEN => {}
  _ => {} }`},
		{"a variable", `"m" is not a constant`, `let m = 3
 match n { m => {}
  _ => {} }`},
		{"a variable that hides a constant", `"TEN" is not a constant`, `let TEN = 3
 match n { TEN => {}
  _ => {} }`},
		{"a character that does not fit", "200 does not fit in i8", `let c: i8 = 1
 match c { 'a' | 200 => {}
  _ => {} }`},
		{"a float", "match works on enums, structs with Eq, integers, bool, str and unit, not f64", `match x { _ => {} }`},
		{"a cast of an enum with a payload", "cannot cast from P to i32: only an enum without payloads is a number, and its variant Some has one", `let i = p as i32`},
		{"an enum of another name", `pattern enum "P" does not match scrutinee type K`, `match k { P.A => {}
  _ => {} }`},
		{"an enum of a package that is not there", `pattern enum "lib.K" does not match scrutinee type K`, `match k { lib.K.A => {}
  _ => {} }`},
		{"a constant that is a variant with a payload", "constant SOME is P.Some(3), and a pattern cannot compare a payload", "const SOME = P.Some(3)\nmatch p { SOME => {}\n _ => {} }"},
		{"a constant for a variant matched already", "duplicate pattern A", "const FIRST = K.A\nmatch k { FIRST => {}\n K.A => {}\n _ => {} }"},
		{"a cast of an enum to a float", "cannot cast from K to f64", `let i = k as f64`},
		{"a cast to an enum", "cannot cast from i32 to K", `let i = n as K`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, text, err := driver.CheckSource("neg.aster", []byte(decls+" "+tc.body+"\n}\nfn main() -> i32 { return 0 }\n"))
			if err == nil || !strings.Contains(text, tc.want) {
				t.Fatalf("want an error containing %q, got:\n%s", tc.want, text)
			}
		})
	}
}

// A match on a value that nothing can change meanwhile reads the payload where it is, whatever the arm does with it.
func TestMatchReadsInPlace(t *testing.T) {
	t.Parallel()
	runInEveryMode(t, map[string]string{"app/main.aster": `import "std/core"
import "std/io"
import "std/thread"
import "std/vec"

struct Part { name: str, tags: vec.Vec<str> }
enum Inner { One(Part), Zero }
enum Node { Leaf(Part), Pair(Pair), Deep(Inner), Num(i32), Text(str), List(vec.Vec<Node>) }
struct Pair { left: Inner, right: Inner }

fn part(name: str) -> Part {
    var tags = vec.Vec<str>.new()
    tags.push(core.to_str(name.len()))
    return Part { name: name, tags: tags }
}

fn call(f: fn(str) -> str) -> str { return f("-") }
fn call_mut(f: inout fn(i32)) { f(2)
    f(3) }
fn same<T: Eq>(a: T, b: T) -> bool { return a == b }
fn keep(p: Part) -> Part { return Part { name: p.name, tags: p.tags.clone() } }

fn show(n: Node, depth: i32) -> str {
    match n {
        Node.Leaf(p) => {
            if !same(p, p) || p != p.clone() { panic("not itself") }
            // A closure borrows the binding, and one inside it does too.
            return call([p] |s| call([p] |r| core.to_str(p.tags.len()) ) )
        }
        Node.Pair(p) => {
            match p.left {
                Inner.One(q) => match p.right {
                    Inner.One(p) => return p.name // another p
                    Inner.Zero => return q.name
                }
                Inner.Zero => return "none"
            }
        }
        Node.Deep(i) => match i {
            Inner.One(p) => {
                let q = keep(p)
                return thread.spawn([sink q] || q.name).join()
            }
            Inner.Zero => return "zero"
        }
        Node.Num(k) => {
            var sum = k
            call_mut([sum, k] |x| { sum += x * k })
            return core.to_str(sum)
        }
        Node.Text(s) => return s
        Node.List(xs) => {
            var b = core.Builder.new()
            for x in xs {
                b.push(show(x, depth + 1))
                b.push(" ")
            }
            return b.into_str()
        }
    }
}

fn main() -> i32 {
    var xs = vec.Vec<Node>.new()
    xs.push(Node.Leaf(part("a leaf that is longer than fifteen")))
    xs.push(Node.Pair(Pair { left: Inner.One(part("left, longer than fifteen bytes")), right: Inner.One(part("right, longer than fifteen bytes")) }))
    xs.push(Node.Pair(Pair { left: Inner.One(part("only left")), right: Inner.Zero }))
    xs.push(Node.Deep(Inner.One(part("deep, longer than fifteen bytes"))))
    xs.push(Node.Num(4))
    xs.push(Node.Text("text, longer than fifteen bytes"))
    let all = Node.List(xs)
    io.println(show(all, 0))
    io.println(show(all, 0) == show(all, 0))
    return 0
}
`}, "1 right, longer than fifteen bytes only left deep, longer than fifteen bytes 24 text, longer than fifteen bytes \ntrue\n")
}

// A pattern may name the package of a generic enum, as it may that of any other.
func TestMatchGenericEnumOfPackage(t *testing.T) {
	t.Parallel()
	const app = `import "std/core"
import "std/io"
import "a"
import "b"
fn show(o: Option<i32>, r: Result<i32, str>, t: a.Tree<i32>) {
    match o { core.Option.Some(x) => io.println(x)  core.Option.None => io.println("none") }
    match r { core.Result.Ok(x) => io.println(x)  core.Result.Err(e) => io.println(e) }
    match t { PKG.Tree.Of(x) => io.println(x)  PKG.Tree.Leaf => io.println("leaf") }
    let core.Option.Some(y) = o else { return }
    io.println(y)
}
fn main() -> i32 {
    show(Option.Some(1), Result.Err("bad"), a.Tree.Of(3))
    show(Option.None, Result.Ok(2), a.Tree.Leaf)
    return 0
}
`
	project := func(pkg string) string {
		const tree = "pub enum Tree<T> { Leaf, Of(T) }\n"
		return writeProject(t, map[string]string{"a/a.aster": tree, "b/b.aster": tree, "app/main.aster": strings.ReplaceAll(app, "PKG", pkg)})
	}
	if code, out := runSanitized(t, sanitizedPackage(t, project("a")+"/app", "")); code != 0 || out != "1\nbad\n3\n1\nnone\n2\nleaf\n" {
		t.Errorf("exit %d, output:\n%s", code, out)
	}
	const want = `pattern enum "b.Tree" does not match scrutinee type a.Tree<i32>`
	if err := driver.CheckProject(project("b"), "app", packageOptions(t)); err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("want an error containing %q, got: %v", want, err)
	}
}
