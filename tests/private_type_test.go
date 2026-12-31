package tests

import (
	"strings"
	"testing"

	"aster-lang/internal/driver"
)

// What a package exports can use only its pub types and traits. Inside, private ones can be used anywhere.
func TestPrivateTypesStayInside(t *testing.T) {
	t.Parallel()
	code, out := buildAndRun(t, `
struct Hidden { n: i32 }
struct Gen<T> { x: T }
trait Inner { fn go(self) -> Hidden }
@copy
pub struct Id { v: i32 }

pub struct Box {
    hidden: Hidden,
    gen: Gen<Hidden>,
    pub id: Option<Id>,
    pub f: fn(Id) -> Id,
}

impl Box {
    fn inner(self) -> Hidden { return Hidden { n: self.hidden.n } }
    pub fn get(self) -> i32 { return self.inner().n + self.gen.x.n }
}

impl Hidden { pub fn twice(self) -> Hidden { return Hidden { n: self.n * 2 } } }
impl Inner for Box { fn go(self) -> Hidden { return self.inner() } }
fn twice<T: Inner>(x: T) -> i32 { return x.go().twice().n }

fn main() -> i32 {
    let b = Box { hidden: Hidden { n: 3 }, gen: Gen<Hidden> { x: Hidden { n: 4 } }, id: Option.None, f: |i| i }
    return b.get() + twice(b)
}
`)
	if code != 13 {
		t.Fatalf("exit %d, want 13; output:\n%s", code, out)
	}
}

func TestPrivateTypeExposed(t *testing.T) {
	t.Parallel()
	cases := []struct{ name, src, want string }{
		{"field", `pub struct S { pub f: Hidden }`, `pub field "f" of struct S cannot use the private type "Hidden"`},
		{"field with a default", `pub struct S { pub f: Hidden = Hidden { n: 1 } }`, `pub field "f" of struct S cannot use the private type "Hidden"`},
		{"pointer in a field", `pub struct S { pub f: Ptr<Hidden> }`, `pub field "f" of struct S cannot use the private type "Hidden"`},
		{"array in a field", `pub struct S { pub f: [Hidden; 2] }`, `pub field "f" of struct S cannot use the private type "Hidden"`},
		{"callable in a field", `pub struct S { pub f: fn(Hidden) -> i32 }`, `pub field "f" of struct S cannot use the private type "Hidden"`},
		{"instance of a private generic type", `pub struct S { pub f: Gen<i32> }`, `pub field "f" of struct S cannot use the private type "Gen"`},
		{"payload", `pub enum E { A(Option<Hidden>), B }`, `variant "A" of pub enum E cannot use the private type "Hidden"`},
		{"parameter", `pub fn f(n: i32, h: Hidden) {}`, `pub function "f" cannot use the private type "Hidden"`},
		{"result", `pub fn f() -> Hidden { return Hidden { n: 1 } }`, `pub function "f" cannot use the private type "Hidden"`},
		{"generic function", `pub fn f<T>(g: Gen<T>) {}`, `pub function "f" cannot use the private type "Gen"`},
		{"method", "pub struct S { n: i32 }\nimpl S { pub fn m(self) -> Hidden { return Hidden { n: self.n } } }", `pub method "m" of S cannot use the private type "Hidden"`},
		{"bound of a function", `pub fn f<T: Eq + Inner>(x: T) {}`, `pub function "f" cannot use the private trait "Inner"`},
		{"bound of a method", "pub struct S { n: i32 }\nimpl S { pub fn m<T: Inner>(self, x: T) {} }", `pub method "m" of S cannot use the private trait "Inner"`},
		{"bound of a method of a generic type", "pub struct S<T> { x: T }\nimpl<T> S<T> { fn m<U: Inner>(self, x: U) {} }", `generic struct S is pub, so its fields, payloads and method signatures cannot use the private trait "Inner"`},
		{"trait", `pub trait Tr { fn m(self, h: Hidden) }`, `method "m" of pub trait Tr cannot use the private type "Hidden"`},
		{"constant", `pub const VALUE = Hidden { n: 1 }`, `pub constant "VALUE" cannot use the private type "Hidden"`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := writeProject(t, map[string]string{
				"app/main.aster": "struct Hidden { n: i32 }\nstruct Gen<T> { x: T }\ntrait Inner { fn go(self) -> i32 }\n" + tc.src + "\nfn main() {}\n",
			})
			err := driver.CheckProject(root, "app", packageOptions(t))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("want an error containing %q, got: %v", tc.want, err)
			}
			if n := strings.Count(err.Error(), "error:"); n != 1 {
				t.Errorf("want one error, got %d:\n%v", n, err)
			}
		})
	}
}
