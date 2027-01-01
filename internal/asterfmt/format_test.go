package asterfmt

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"aster-lang/internal/diag"
	"aster-lang/internal/lexer"
	"aster-lang/internal/parser"
)

func TestFormatCanonical(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "struct literals in array lengths keep the parentheses that they need",
			in: `struct S {
    a: [i32;(Size {n:2}).n],
    b: [[i32; ((Size {}).n)];1+(Size {}).n],
    c: [bool; (Pair<i32,i32> { a:1,b:2 }==(PAIR)) as usize],
}
`,
			want: `struct S {
    a: [i32; (Size { n: 2 }).n],
    b: [[i32; (Size {}).n]; 1 + (Size {}).n],
    c: [bool; (Pair<i32, i32> { a: 1, b: 2 } == PAIR) as usize],
}
`,
		},
		{
			name: "linear types and values taken apart",
			in: `@linear struct Tx { id: i64 }
struct Box< @linear  T:Eq,U > { v: T }
fn f(sink g:@sendable   @linear sink fn(), h: fn(@linear sink fn())) {
  let Tx{id}=sink g
  let lib . Tx {id:_ , log :log}=f( )
  let Tx { } = f()
  let [ a,_ , ]=sink b
  let [] = c
  let Tx {
     id, // the number
     // unused
     log: _ }= sink t
}
`,
			want: `@linear
struct Tx { id: i64 }

struct Box<@linear T: Eq, U> { v: T }

fn f(sink g: @sendable @linear sink fn(), h: fn(@linear sink fn())) {
    let Tx { id } = sink g
    let lib.Tx { id: _, log } = f()
    let Tx {} = f()
    let [a, _] = sink b
    let [] = c
    let Tx {
        id, // the number
        // unused
        log: _,
    } = sink t
}
`,
		},
		{
			name: "ignored values",
			in: `fn f() {
  _=g( )
  match x { 1=>_=g(), _=>{ _ = h()? } }
}
`,
			want: `fn f() {
    _ = g()
    match x {
        1 => _ = g()
        _ => { _ = h()? }
    }
}
`,
		},
		{
			name: "compile-time assertions stay next to constants",
			in: `const N = 1
const assert(N==
  1) // after
const assert(
  N == 1, WHY) 
const WHY = "why"

const assert(N > 0)
fn f(a: i32) {
  const M = 2
  const assert(M==2)
  const assert(M == 2,
    "two")
  match a {
    1 => const assert(M == 2)
    _ => @copy struct S { x: i32 }
  }
}
fn g() { const assert(N == 1) }
`,
			want: `const N = 1
const assert(N == 1) // after
const assert(
    N == 1,
    WHY,
)
const WHY = "why"

const assert(N > 0)

fn f(a: i32) {
    const M = 2
    const assert(M == 2)
    const assert(
        M == 2,
        "two",
    )
    match a {
        1 => const assert(M == 2)
        _ => @copy struct S { x: i32 }
    }
}

fn g() { const assert(N == 1) }
`,
		},
		{
			name: "compile-time assertions",
			in: `const   assert(1+1==2,)

const assert(
// Keep this comment with the condition.
true,"",
)
`,
			want: `const assert(1 + 1 == 2)

const assert(
    // Keep this comment with the condition.
    true,
    "",
)
`,
		},
		{
			name: "spacing and indentation",
			in: `import   "std/io"
struct   Point{
x:i32,
  y:   i32
}
fn   add( a:i32,b:i32 )->i32{
return   a+b*2
}
`,
			want: `import "std/io"

struct Point {
    x: i32,
    y: i32,
}

fn add(a: i32, b: i32) -> i32 {
    return a + b * 2
}
`,
		},
		{
			name: "preserves single line struct and block",
			in: `struct Point { x: i32, y: i32 }

fn id(x: i32) -> i32 { return x }
`,
			want: `struct Point { x: i32, y: i32 }

fn id(x: i32) -> i32 { return x }
`,
		},
		{
			name: "preserves comments and trailing comments",
			in: `// File header comment.

import "std/io" // import comment

// A point in 2D space.
struct Point {
    // horizontal
    x: i32, // x coord
    y: i32,
}

fn main() {
    let p = Point { x: 1, y: 2 } // inline
    // end of block
}
// trailing EOF comment
`,
			want: `// File header comment.

import "std/io" // import comment

// A point in 2D space.
struct Point {
    // horizontal
    x: i32, // x coord
    y: i32,
}

fn main() {
    let p = Point { x: 1, y: 2 } // inline
    // end of block
}
// trailing EOF comment
`,
		},
		{
			name: "preserves literals and precedence",
			in: `fn lit() -> i32 {
    let hex = 0xFF
    let big = 1_000_000
    let ch = 'a'
    let x = (1 + 2) * (3 - 4)
    return hex + big + ch + x
}
`,
			want: `fn lit() -> i32 {
    let hex = 0xFF
    let big = 1_000_000
    let ch = 'a'
    let x = (1 + 2) * (3 - 4)
    return hex + big + ch + x
}
`,
		},
		{
			name: "struct literal in a statement header",
			in: `fn f() {
    if (Point { x: 1 }).x == 1 { return }
}
`,
			want: `fn f() {
    if (Point { x: 1 }).x == 1 { return }
}
`,
		},
		{
			name: "comments on call arguments",
			in: `fn f() {
    foo(
        1, // first
        2, // second
    )
    bar()
}
`,
			want: `fn f() {
    foo(
        1, // first
        2, // second
    )
    bar()
}
`,
		},
		{
			name: "comment after a call with a comment between its arguments",
			in: `fn main() {
    f(true /* why */, "m") // t2
    f(g(1 /* one */, 2), 3) /* a */ // b
}
`,
			want: `fn main() {
    f(
        true, /* why */
        "m",
    ) // t2
    f(
        g(
            1, /* one */
            2,
        ),
        3,
    ) /* a */ // b
}
`,
		},
		{
			name: "comment after a slice literal with a comment between its elements",
			in: `fn main() {
    let xs = [1 /* one */, 2] // t2
}
`,
			want: `fn main() {
    let xs = [
        1, /* one */
        2,
    ] // t2
}
`,
		},
		{
			name: "comment after a struct literal with a comment between its fields",
			in: `fn main() {
    let p = Point { x: 1 /* w */, y: 2 } // t
    f(Point { x: 1 /* w */, y: 2 }, 3) // t2
}
`,
			want: `fn main() {
    let p = Point {
        x: 1, /* w */
        y: 2,
    } // t
    f(
        Point {
            x: 1, /* w */
            y: 2,
        },
        3,
    ) // t2
}
`,
		},
		{
			name: "comment after a one-line declaration with a comment inside",
			in: `struct Point { x: i32 /* w */, y: i32 } // struct

enum E { A /* w */, B } // enum

trait T { fn a(self) -> i32 /* w */ } // trait

impl T for Point { fn a(self) -> i32 { return 1 } /* w */ } // impl

fn g() { h() /* w */ } // fn
`,
			want: `struct Point {
    x: i32, /* w */
    y: i32,
} // struct

enum E {
    A, /* w */
    B,
} // enum

trait T {
    fn a(self) -> i32 /* w */
} // trait

impl T for Point {
    fn a(self) -> i32 { return 1 } /* w */
} // impl

fn g() {
    h() /* w */
} // fn
`,
		},
		{
			name: "comment after a one-line block with a comment inside",
			in: `fn main() {
    if a { b() /* w */ } // if
    if a { b() /* w */ } else { c() } // else
    unsafe { b() /* w */ } // unsafe
    k(|| { b() /* w */ }) // lambda
    match x { 1 => { b() /* w */ } _ => c() } // match
}
`,
			want: `fn main() {
    if a {
        b() /* w */
    } // if
    if a {
        b() /* w */
    } else { c() } // else
    unsafe {
        b() /* w */
    } // unsafe
    k(
        || {
            b() /* w */
        },
    ) // lambda
    match x {
        1 => {
            b() /* w */
        }
        _ => c()
    } // match
}
`,
		},
		{
			name: "names of arguments",
			in: `fn main() {
    f(a:1,b :  inout x)
    f(
        // first
        a: 1, // one
        /* second */
        b: sink y /* two */, 3)
}
`,
			want: `fn main() {
    f(a: 1, b: inout x)
    f(
        // first
        a: 1, // one
        /* second */
        b: sink y, /* two */
        3,
    )
}
`,
		},
		{
			name: "each argument on one line keeps its own comment",
			in: `fn main() {
    f(1 /* one */, 2 /* two */) // t
    f(a /* a */, inout b /* b */)
    f(a, /* about b */ b)
    let xs = [1 /* one */, 2, 3 /* three */]
}
`,
			want: `fn main() {
    f(
        1, /* one */
        2, /* two */
    ) // t
    f(
        a, /* a */
        inout b, /* b */
    )
    f(
        a, /* about b */
        b,
    )
    let xs = [
        1, /* one */
        2,
        3, /* three */
    ]
}
`,
		},
		{
			name: "each field, variant and method on one line keeps its own comment",
			in: `struct P { x: i32 /* x */, pub y: i32 /* y */ }

enum E { A /* a */, B(i32) /* b */ }

trait T { fn a(self) -> i32 /* a */ fn b(self) -> i32 /* b */ }

fn main() {
    let p = P { x: 1 /* one */, y: 2 /* two */ }
}
`,
			want: `struct P {
    x: i32, /* x */
    pub y: i32, /* y */
}

enum E {
    A, /* a */
    B(i32), /* b */
}

trait T {
    fn a(self) -> i32 /* a */
    fn b(self) -> i32 /* b */
}

fn main() {
    let p = P {
        x: 1, /* one */
        y: 2, /* two */
    }
}
`,
		},
		{
			name: "each match arm and statement on one line keeps its own comment",
			in: `fn main() {
    match x { 1 => { b() /* w */ } /* u */ _ => c() /* v */ }
    a() /* a */; b() /* b */
    @copy struct S { x: i32 } /* s */ struct R { x: i32 } /* r */
}
`,
			want: `fn main() {
    match x {
        1 => {
            b() /* w */
        } /* u */
        _ => c() /* v */
    }
    a() /* a */
    b() /* b */
    @copy
    struct S { x: i32 } /* s */
    struct R { x: i32 } /* r */
}
`,
		},
		{
			name: "each import and declaration on one line keeps its own comment",
			in: `import "a" /* a */ import "b" /* b */ struct A { x: i32 } /* A */ struct B { x: i32 } /* B */
`,
			want: `import "a" /* a */
import "b" /* b */

struct A { x: i32 } /* A */

struct B { x: i32 } /* B */
`,
		},
		{
			name: "comment after a declaration on the line of its attributes",
			in: `@copy struct S { x: i32 } // t

@copy /* 1 */ @repr(C) /* 2 */ pub struct Q { x: i32 /* x */, y: i32 } // t2

@copy // own
struct V { x: i32 } // t3
`,
			want: `@copy
struct S { x: i32 } // t

@copy /* 1 */
@repr(C) /* 2 */
pub struct Q {
    x: i32, /* x */
    y: i32,
} // t2

@copy // own
struct V { x: i32 } // t3
`,
		},
		{
			name: "comments in and after a compile-time assertion",
			in: `const assert(true /* why */, "m" /* msg */) // t

fn main() {
    const assert(true /* why */, "m") // t2
    match a { 1 => const assert(true) /* one */ _ => @copy struct S { x: i32 } /* rest */ } // m
}
`,
			want: `const assert(
    true, /* why */
    "m", /* msg */
) // t

fn main() {
    const assert(
        true, /* why */
        "m",
    ) // t2
    match a {
        1 => const assert(true) /* one */
        _ => @copy struct S { x: i32 } /* rest */
    } // m
}
`,
		},
		{
			name: "callable types and modes",
			in: `fn run(f: fn((inout fn())), g: fn(sink (sink fn())), h: @sendable sink fn(inout i32) -> bool) {}
`,
			want: `fn run(f: fn((inout fn())), g: fn(sink (sink fn())), h: @sendable sink fn(inout i32) -> bool) {}
`,
		},
		{
			name: "match and borrow accessor",
			in: `impl Box {
    borrow [i: usize](inout self) -> i32 {
        return self.x
    }
}

fn pick(sink o: Option<i32>) -> i32 {
    match sink o {
        Option.Some(v) => { return v }
        Option.None => { return 0 }
    }
}
`,
			want: `impl Box {
    borrow [i: usize](inout self) -> i32 {
        return self.x
    }
}

fn pick(sink o: Option<i32>) -> i32 {
    match sink o {
        Option.Some(v) => { return v }
        Option.None => { return 0 }
    }
}
`,
		},
		{
			name: "let else",
			in: `fn f(sink o:Option<i32>)->i32{
// before
let Option.Some(a)=g(1)else{return 0} // after the first

// about the second
let  Option.Some(b) = sink o else {
// in the block
return a // why
}
let c=a+b


{ let lib.E.Red = c else { return 1 } }
{ let Some(d) = h(S{x:1}) else { return 1 }
}
match c { 1 => let Some(_) = o else { return 2 }, _ => {} }
let Some(e)=o else{
return 3
}
// at the end
}
`,
			want: `fn f(sink o: Option<i32>) -> i32 {
    // before
    let Option.Some(a) = g(1) else { return 0 } // after the first

    // about the second
    let Option.Some(b) = sink o else {
        // in the block
        return a // why
    }
    let c = a + b

    { let lib.E.Red = c else { return 1 } }
    {
        let Some(d) = h(S { x: 1 }) else { return 1 }
    }
    match c {
        1 => let Some(_) = o else { return 2 }
        _ => {}
    }
    let Some(e) = o else {
        return 3
    }
    // at the end
}
`,
		},
		{
			name: "local_decls",
			in: `fn main()->i32{
@copy
struct Pair{a:i32,b:i32}
enum Tag{A(i32),B}
fn add(p:Pair)->i32{return p.a+p.b}
unsafe fn raw(x:i32)->i32{return x}
let p=Pair{a:1,b:2}
return add(p)
}
`,
			want: `fn main() -> i32 {
    @copy
    struct Pair { a: i32, b: i32 }
    enum Tag { A(i32), B }
    fn add(p: Pair) -> i32 { return p.a + p.b }
    unsafe fn raw(x: i32) -> i32 { return x }
    let p = Pair { a: 1, b: 2 }
    return add(p)
}
`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Format([]byte(tc.in))
			if err != nil {
				t.Fatalf("Format error: %v", err)
			}
			if string(got) != tc.want {
				t.Fatalf("Format mismatch:\n--- got ---\n%s--- want ---\n%s", string(got), tc.want)
			}
			// Idempotence check.
			got2, err := Format(got)
			if err != nil {
				t.Fatalf("second Format error: %v", err)
			}
			if !bytes.Equal(got, got2) {
				t.Fatalf("Format not idempotent:\n--- first ---\n%s--- second ---\n%s", string(got), string(got2))
			}
		})
	}
}

func TestFormatSyntaxErrorReturnsError(t *testing.T) {
	_, err := Format([]byte("fn main( {\n"))
	if err == nil {
		t.Fatal("expected error on invalid syntax, got nil")
	}
}

func TestFormatRepoCorpusIdempotentAndLossless(t *testing.T) {
	root := filepath.Join("..", "..")
	dirs := []string{"std", "examples", "internal/parser/testdata", "tests", "bench"}
	var count int
	for _, d := range dirs {
		base := filepath.Join(root, d)
		if _, err := os.Stat(base); err != nil {
			continue
		}
		err := filepath.WalkDir(base, func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if entry.IsDir() || !strings.HasSuffix(path, ".aster") {
				return nil
			}
			src, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			// Only test files that parse cleanly to begin with.
			fs0 := diag.NewFileSet()
			d0 := &diag.Bag{}
			f0 := fs0.AddFile(path, src)
			parser.Parse(f0.ID, lexer.Scan(f0, d0), d0)
			if d0.HasErrors() {
				return nil
			}

			count++
			formatted, err := FormatFile(path, src)
			if err != nil {
				t.Errorf("%s: FormatFile failed: %v", path, err)
				return nil
			}

			// Verify formatted output parses cleanly.
			fs1 := diag.NewFileSet()
			d1 := &diag.Bag{}
			f1 := fs1.AddFile(path, formatted)
			parser.Parse(f1.ID, lexer.Scan(f1, d1), d1)
			if d1.HasErrors() {
				t.Errorf("%s: formatted output failed to parse:\n%s\n--- formatted ---\n%s", path, d1.Format(fs1), string(formatted))
				return nil
			}

			// Verify idempotence.
			formatted2, err := FormatFile(path, formatted)
			if err != nil {
				t.Errorf("%s: second FormatFile failed: %v", path, err)
				return nil
			}
			if !bytes.Equal(formatted, formatted2) {
				t.Errorf("%s: FormatFile is not idempotent", path)
			}

			// Verify comment count is preserved.
			origComments := scanComments(src)
			newComments := scanComments(formatted)
			if len(origComments) != len(newComments) {
				t.Errorf("%s: comment count changed: orig=%d formatted=%d", path, len(origComments), len(newComments))
			}
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", base, err)
		}
	}
	if count == 0 {
		t.Fatal("expected to format at least one .aster file in repo corpus")
	}
	t.Logf("formatted and verified %d .aster corpus files", count)
}
