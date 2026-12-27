package tests

import (
	"path/filepath"
	"strings"
	"testing"

	"aster-lang/internal/driver"
)

// An interface lists the packages that it mentions, and a release build's mentions more of them than a dev build's. Which
// ones they are decides what is loaded and rebuilt, but never what a name means or whether a program compiles.
func TestMentionsDoNotChangeWhatNamesMean(t *testing.T) {
	t.Parallel()
	const (
		point = "pub struct Pt { pub x: i32 }\n"
		show  = "import \"a\"\npub trait Show { fn show(self) -> i32 }\nimpl Show for a.Pt { fn show(self) -> i32 { return self.x } }\n" +
			"impl Show for i32 { fn show(self) -> i32 { return self } }\npub fn id<T>(sink x: T) -> T { return x }\n"
	)
	cases := []struct {
		name  string
		files map[string]string
		code  int    // what the program returns
		err   string // or the error
	}{
		{
			// In a release build, the interface of b mentions y/util too, since pick calls second with a type of it.
			name: "two packages with the same last name",
			files: map[string]string{
				"x/util/util.aster": "pub struct A { pub n: i32 }\n",
				"y/util/util.aster": "pub struct B { pub n: i32 }\n",
				"c/c.aster": "import \"y/util\"\npub fn get() -> util.B { return util.B { n: 1 } }\n" +
					"pub fn second<T, U>(sink x: T, sink y: U) -> T { return x }\n",
				"b/b.aster": "import \"x/util\"\nimport \"c\"\npub struct Box<T> { pub v: T, pub u: util.A }\n" +
					"pub fn pick<T>(sink x: T) -> T { return c.second(sink x, c.get()) }\n",
				"app/app.aster": "import \"x/util\"\nimport \"b\"\nfn main() -> i32 {\n" +
					"    let q = b.Box<i32> { v: 4, u: util.A { n: 5 } }\n    return q.u.n + b.pick(q.v)\n}\n",
			},
			code: 9,
		},
		{
			name: "a method from a package that an import uses in a body",
			files: map[string]string{
				"a/a.aster": point, "c/c.aster": show,
				"b/b.aster":     "import \"a\"\nimport \"c\"\npub fn use() -> i32 { return a.Pt { x: 3 }.show() }\n",
				"app/app.aster": "import \"a\"\nimport \"b\"\nfn main() -> i32 { return a.Pt { x: 4 }.show() + b.use() }\n",
			},
			err: `type a.Pt has no method "show"`,
		},
		{
			// In a release build, the interface of b mentions c.
			name: "a method from a package that an import uses in a generic body",
			files: map[string]string{
				"a/a.aster": point, "c/c.aster": show,
				"b/b.aster":     "import \"c\"\npub fn keep<T>(sink x: T) -> T { return c.id(sink x) }\n",
				"app/app.aster": "import \"a\"\nimport \"b\"\nfn main() -> i32 { return b.keep(a.Pt { x: 4 }).show() }\n",
			},
			err: `type a.Pt has no method "show"`,
		},
		{
			name: "a method from a package that an import mentions",
			files: map[string]string{
				"a/a.aster": point, "c/c.aster": show,
				"b/b.aster":     "import \"c\"\npub fn show<T: c.Show>(x: T) -> i32 { return x.show() }\n",
				"app/app.aster": "import \"a\"\nimport \"b\"\nfn main() -> i32 { return a.Pt { x: 4 }.show() + 1.show() }\n",
			},
			err: `type a.Pt has no method "show" here: its impl of c.Show is in a package that is not imported. Add: import "c"`,
		},
		{
			name: "a bound that needs no import",
			files: map[string]string{
				"a/a.aster": point, "c/c.aster": show,
				"b/b.aster":     "import \"c\"\npub fn show<T: c.Show>(x: T) -> i32 { return x.show() }\n",
				"app/app.aster": "import \"a\"\nimport \"b\"\nfn main() -> i32 { return b.show(a.Pt { x: 4 }) + b.show(3) }\n",
			},
			code: 7,
		},
		{
			name: "a method from an imported package",
			files: map[string]string{
				"a/a.aster": point, "c/c.aster": show,
				"app/app.aster": "import \"a\"\nimport \"c\"\nfn main() -> i32 {\n    let n: i32 = 3\n    return a.Pt { x: 4 }.show() + n.show()\n}\n",
			},
			code: 7,
		},
		{
			// The impl is in the package of the type, which gives its values their methods wherever they go.
			name: "a method from the type's own package",
			files: map[string]string{
				"c/c.aster":     "pub trait Show { fn show(self) -> i32 }\n",
				"a/a.aster":     "import \"c\"\npub struct Pt { pub x: i32 }\nimpl c.Show for Pt { fn show(self) -> i32 { return self.x } }\n",
				"b/b.aster":     "import \"a\"\npub fn pt() -> a.Pt { return a.Pt { x: 7 } }\n",
				"app/app.aster": "import \"b\"\nfn main() -> i32 { return b.pt().show() }\n",
			},
			code: 7,
		},
		{
			name: "a trait of the prelude",
			files: map[string]string{
				"app/app.aster": "fn main() -> i32 {\n    let n: i32 = 7\n    return n.cmp(3) + 6\n}\n",
			},
			code: 7,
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
				root := writeProject(t, tc.files)
				opts := packageOptions(t)
				opts.Release = release
				opts.CacheDir, opts.Output = filepath.Join(root, "cache"), filepath.Join(root, "bin")
				_, err := driver.BuildProject(root, "app", opts)
				if tc.err != "" {
					if err == nil || !strings.Contains(err.Error(), tc.err) {
						t.Fatalf("error %v, want %s", err, tc.err)
					}
					return
				}
				if err != nil {
					t.Fatal(err)
				}
				if code := runBin(t, opts.Output); code != tc.code {
					t.Errorf("exit code %d, want %d", code, tc.code)
				}
			})
		}
	}
}
