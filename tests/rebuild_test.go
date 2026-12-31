package tests

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"aster-lang/internal/driver"
)

// A package is rebuilt when something changes that it can see through its imports, however it reaches it, and not when
// something changes that it cannot see.
func TestRebuildReachesWhatPackagesSee(t *testing.T) {
	t.Parallel()
	const point = "pub struct Pt { pub x: i32 }\npub fn pt(n: i32) -> Pt { return Pt { x: n } }\n"
	const wide = "pub struct Pt { pub pad: i64, pub x: i32 }\npub fn pt(n: i32) -> Pt { return Pt { pad: 9, x: n } }\n"
	cases := []struct {
		name      string
		a, edited string // package a before and after the edit
		b         string // imports a
		app       string // imports b
		want      []string
		release   []string // want in a release build, if it is not the same
		code      int      // what app returns after the edit, and before it unless was is set
		was       int
	}{
		{
			name: "a function nobody mentions", a: point, edited: point + "pub fn more() {}\n",
			b:    `pub fn get() -> i32 { return a.pt(5).x }`,
			app:  `fn main() -> i32 { return b.get() }`,
			want: []string{"a", "b"}, code: 5,
		},
		{
			name: "a type used only in a body", a: point, edited: wide,
			b: `import "std/vec"
pub fn get() -> i32 {
    var v = vec.Vec<a.Pt>.new()
    v.push(a.pt(5))
    return v[0].x
}`,
			app:  `fn main() -> i32 { return b.get() }`,
			want: []string{"a", "b"}, code: 5,
		},
		{
			name: "a private type used only in a body",
			a:    "struct P { x: i32 }\npub fn get() -> i32 { return P { x: 5 }.x }\n", edited: "struct P { pad: i64, x: i32 }\npub fn get() -> i32 { return P { pad: 1, x: 5 }.x }\n",
			b:    `pub fn get() -> i32 { return a.get() }`,
			app:  `fn main() -> i32 { return b.get() }`,
			want: []string{"a"}, code: 5,
		},
		{
			name: "returned by a function", a: point, edited: wide,
			b:    `pub fn get() -> a.Pt { return a.pt(5) }`,
			app:  `fn main() -> i32 { return b.get().x }`,
			want: []string{"a", "b", "app"}, code: 5,
		},
		{
			name: "an argument of a generic type", a: point, edited: wide,
			b:    `pub fn get() -> Option<a.Pt> { return Option.Some(a.pt(5)) }`,
			app:  "fn main() -> i32 {\n    match b.get() {\n        Option.Some(p) => return p.x\n        Option.None => return 0\n    }\n}",
			want: []string{"a", "b", "app"}, code: 5,
		},
		{
			name: "a parameter of a callable", a: point, edited: wide,
			b:    `pub fn with(f: fn(a.Pt) -> i32) -> i32 { return f(a.pt(5)) }`,
			app:  `fn main() -> i32 { return b.with(|p| p.x) }`,
			want: []string{"a", "b", "app"}, code: 5,
		},
		{
			name: "a field", a: point, edited: wide,
			b:    "pub struct H { pub p: a.Pt, pub n: i32 }\npub fn get() -> H { return H { p: a.pt(5), n: 2 } }",
			app:  `fn main() -> i32 { return b.get().n + b.get().p.x }`,
			want: []string{"a", "b", "app"}, code: 7,
		},
		{
			name: "a private type in a private field", a: point, edited: wide,
			b:    "struct In { p: a.Pt }\npub struct H { i: In, pub n: i32 }\npub fn get() -> H { return H { i: In { p: a.pt(5) }, n: 7 } }",
			app:  `fn main() -> i32 { return b.get().n }`,
			want: []string{"a", "b", "app"}, code: 7,
		},
		{
			name: "a payload", a: point, edited: wide,
			b:    "pub enum E { One(a.Pt), Two }\npub fn get() -> E { return E.One(a.pt(5)) }",
			app:  "fn main() -> i32 {\n    match b.get() {\n        E.One(p) => return p.x\n        E.Two => return 0\n    }\n}",
			want: []string{"a", "b", "app"}, code: 5,
		},
		{
			name: "a field of a generic type", a: point, edited: wide,
			b:    "pub struct Box<T> { pub v: T, pub p: a.Pt, pub n: i32 }\npub fn get() -> Box<i32> { return Box<i32> { v: 1, p: a.pt(5), n: 2 } }",
			app:  `fn main() -> i32 { return b.get().n + b.get().p.x }`,
			want: []string{"a", "b", "app"}, code: 7,
		},
		{
			name: "a trait bound",
			a:    "pub trait Sized2 { fn size(self) -> i32 }\nimpl Sized2 for i32 { fn size(self) -> i32 { return self } }\n",
			edited: "pub trait Sized2 {\n    fn extra(self) -> i32\n    fn size(self) -> i32\n}\n" +
				"impl Sized2 for i32 {\n    fn extra(self) -> i32 { return 100 }\n    fn size(self) -> i32 { return self }\n}\n",
			b:    `pub fn size<T: a.Sized2>(v: T) -> i32 { return v.size() }`,
			app:  `fn main() -> i32 { let n: i32 = 5` + "\n" + ` return b.size(n) }`,
			want: []string{"a", "b", "app"}, code: 5,
		},
		{
			name: "a trait written without its package in a generic type",
			a:    "pub trait Sized2 { fn size(self) -> i32 }\nimpl Sized2 for i32 { fn size(self) -> i32 { return self } }\n",
			edited: "pub trait Sized2 {\n    fn extra(self) -> i32\n    fn size(self) -> i32\n}\n" +
				"impl Sized2 for i32 {\n    fn extra(self) -> i32 { return 100 }\n    fn size(self) -> i32 { return self }\n}\n",
			b:    "pub struct Box<T> { pub v: T }\nimpl<T: Sized2> Box<T> {\n    pub fn size(self) -> i32 { return self.v.size() }\n}",
			app:  `fn main() -> i32 { return b.Box<i32> { v: 5 }.size() }`,
			want: []string{"a", "b", "app"}, code: 5,
		},
		{
			name: "a generic function that a generic function calls",
			a:    "pub fn first<T>(sink x: T, sink y: T) -> T { return x }\n", edited: "pub fn first<T>(sink x: T, sink y: T) -> T {\n    let z = y\n    return z\n}\n",
			b:    `pub fn pick<T>(sink x: T, sink y: T) -> T { return a.first(sink x, sink y) }`,
			app:  `fn main() -> i32 { return b.pick(3, 4) }`,
			want: []string{"a"}, code: 4, was: 3,
		},
		{
			// A release build makes a version for i32 of all three in app, so it has to know what each of them calls.
			name: "a generic function that starts to call another",
			a:    "fn second<T>(sink x: T, sink y: T) -> T { return y }\npub fn first<T>(sink x: T, sink y: T) -> T { return x }\n",
			edited: "fn second<T>(sink x: T, sink y: T) -> T { return y }\n" +
				"pub fn first<T>(sink x: T, sink y: T) -> T { return second(sink x, sink y) }\n",
			b:    `pub fn pick<T>(sink x: T, sink y: T) -> T { return a.first(sink x, sink y) }`,
			app:  `fn main() -> i32 { return b.pick(3, 4) }`,
			want: []string{"a"}, release: []string{"a", "b", "app"}, code: 4, was: 3,
		},
		{
			// Its calls pass the line that they are at from now on (SPEC §5.3).
			name: "a function that starts to panic",
			a:    "pub fn get() -> i32 { return 5 }\n", edited: "pub fn get() -> i32 {\n    if 1 + 1 == 3 { panic(\"no\") }\n    return 6\n}\n",
			b:    `pub fn twice() -> i32 { return a.get() + a.get() }`,
			app:  `fn main() -> i32 { return b.twice() }`,
			want: []string{"a", "b"}, code: 12, was: 10,
		},
		{
			name:   "a method of a generic type that starts to panic",
			a:      "pub struct C<T> { pub x: T }\nimpl<T> C<T> { pub fn n(self) -> i32 { return 5 } }\n",
			edited: "pub struct C<T> { pub x: T }\nimpl<T> C<T> { pub fn n(self) -> i32 {\n    if 1 + 1 == 3 { panic(\"no\") }\n    return 6\n} }\n",
			b:      `pub fn get() -> i32 { return a.C<bool> { x: true }.n() }`,
			app:    `fn main() -> i32 { return b.get() }`,
			want:   []string{"a", "b"}, code: 6, was: 5,
		},
		{
			name:   "a function that panics for another reason",
			a:      "pub fn get(n: i32) -> i32 {\n    if n == 9 { panic(\"no\") }\n    return 5\n}\n",
			edited: "pub fn get(n: i32) -> i32 {\n    if n == 8 { panic(\"not that\") }\n    if n == 9 { panic(\"no\") }\n    return 6\n}\n",
			b:      `pub fn twice() -> i32 { return a.get(1) + a.get(2) }`,
			app:    `fn main() -> i32 { return b.twice() }`,
			want:   []string{"a"}, code: 12, was: 10,
		},
		{
			name: "a default that a literal uses",
			a:    "pub struct C { pub x: i32 = 5, pub y: i32 = 1 }\n", edited: "pub struct C { pub x: i32 = 6, pub y: i32 = 1 }\n",
			b:    `pub fn get() -> i32 { return a.C { y: 0 }.x }`,
			app:  `fn main() -> i32 { return b.get() }`,
			want: []string{"a", "b"}, code: 6, was: 5,
		},
		{
			name: "a private constant that a generic type's default uses",
			a:    "const N = 5\npub struct C<T> { pub x: T, pub y: i32 = N }\n", edited: "const N = 6\npub struct C<T> { pub x: T, pub y: i32 = N }\n",
			b:    `pub fn get() -> i32 { return a.C<bool> { x: true }.y }`,
			app:  `fn main() -> i32 { return b.get() }`,
			want: []string{"a", "b"}, code: 6, was: 5,
		},
		{
			name: "an impl that the compiler writes",
			a:    "import \"std/core\"\npub struct C { pub x: i32 }\nimpl core.Encode for C {}\n", edited: "import \"std/core\"\npub struct C { pub x: i32 }\nimpl core.Encode for C { fn encode(self, out: inout fn(sink core.Event)) { out(core.Event.End)\n out(core.Event.End) } }\n",
			b:    "import \"std/core\"\nfn n<T: core.Encode>(v: T) -> i32 {\n    var n = 0\n    v.encode([n] |e| { n += 1 })\n    return n\n}\npub fn get() -> i32 { return n(a.C { x: 0 }) }",
			app:  `fn main() -> i32 { return b.get() }`,
			want: []string{"a", "b"}, code: 2, was: 4,
		},
		{
			name: "a field of a type whose Decode the compiler writes",
			a:    "import \"std/core\"\npub struct C { pub x: i32 = 4 }\nimpl core.Decode for C {}\n", edited: "import \"std/core\"\npub struct C { pub y: bool = true, pub x: i32 = 5 }\nimpl core.Decode for C {}\n",
			b:    "import \"std/json\"\npub fn get() -> i32 { return json.Decoder<a.C>.decode(\"{}\").unwrap().x }",
			app:  `fn main() -> i32 { return b.get() }`,
			want: []string{"a", "b"}, code: 5, was: 4,
		},
		{
			name: "the default of a private field",
			a:    "pub struct C { x: i32 = 5 }\npub fn make() -> C { return C {} }\nimpl C { pub fn get(self) -> i32 { return self.x } }\n",
			edited: "pub struct C { x: i32 = 6 }\npub fn make() -> C { return C {} }\n" +
				"impl C { pub fn get(self) -> i32 { return self.x } }\n",
			b:    `pub fn get() -> i32 { return a.make().get() }`,
			app:  `fn main() -> i32 { return b.get() }`,
			want: []string{"a"}, code: 6, was: 5,
		},
		{
			name: "a private field that an array length of a generic type goes through",
			a: "struct I { n: usize }\npub struct S { i: I }\npub const N = S { i: I { n: 5 } }\n" +
				"pub struct C<T> { pub xs: [T; N.i.n] }\npub fn make() -> C<i32> { return C<i32> { xs: [0; N.i.n] } }\n",
			edited: "struct I { n: usize }\npub struct S { i: I }\npub const N = S { i: I { n: 6 } }\n" +
				"pub struct C<T> { pub xs: [T; N.i.n] }\npub fn make() -> C<i32> { return C<i32> { xs: [0; N.i.n] } }\n",
			b:    `pub fn get() -> i32 { return a.make().xs.len() as i32 }`,
			app:  `fn main() -> i32 { return b.get() }`,
			want: []string{"a", "b"}, code: 6, was: 5,
		},
		{
			name:   "how an array length of the same value is written",
			a:      "pub struct C<T> { pub xs: [T; 5] }\npub fn make() -> C<i32> { return C<i32> { xs: [0; 5] } }\n",
			edited: "pub struct C<T> { pub xs: [T; 2 + 3] }\npub fn make() -> C<i32> { return C<i32> { xs: [0; 5] } }\n",
			b:      `pub fn get() -> i32 { return a.make().xs.len() as i32 }`,
			app:    `fn main() -> i32 { return b.get() }`,
			want:   []string{"a"}, code: 5,
		},
		{
			name: "how a default of the same value is written",
			a:    "pub struct C<T> { pub x: T, pub y: i32 = 5 }\n", edited: "pub struct C<T> { pub x: T, pub y: i32 = 2 + 3 }\n",
			b:    `pub fn get() -> i32 { return a.C<bool> { x: true }.y }`,
			app:  `fn main() -> i32 { return b.get() }`,
			want: []string{"a"}, code: 5,
		},
	}
	for _, release := range []bool{false, true} {
		mode := "dev"
		if release {
			mode = "release"
		}
		for _, tc := range cases {
			t.Run(mode+"/"+tc.name, func(t *testing.T) {
				t.Parallel()
				root := writeProject(t, map[string]string{
					"a/a.aster":     tc.a,
					"b/b.aster":     "import \"a\"\n" + tc.b + "\n",
					"app/app.aster": "import \"b\"\n" + tc.app + "\n",
				})
				opts := packageOptions(t)
				opts.Release = release
				opts.CacheDir = filepath.Join(root, "cache")
				opts.Output = filepath.Join(root, "bin")
				build := func(want int) *driver.BuildReport {
					rep, err := driver.BuildProject(root, "app", opts)
					if err != nil {
						t.Fatal(err)
					}
					if code := runBin(t, opts.Output); code != want {
						t.Fatalf("exit code %d, want %d", code, want)
					}
					return rep
				}
				before := tc.code
				if tc.was != 0 {
					before = tc.was
				}
				build(before)
				if err := os.WriteFile(filepath.Join(root, "a", "a.aster"), []byte(tc.edited), 0644); err != nil {
					t.Fatal(err)
				}
				want := tc.want
				if release && tc.release != nil {
					want = tc.release
				}
				if rep := build(tc.code); !slices.Equal(rep.Recompiled, want) {
					t.Errorf("recompiled %v, want %v", rep.Recompiled, want)
				}
			})
		}
	}
}
