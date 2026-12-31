package query

import (
	"slices"
	"strings"
	"testing"

	"aster-lang/internal/diag"
)

// capabilities returns each capability with the way to it, and the unresolved calls with a ? before them.
func capabilities(t *testing.T, ix *Index, name string) []string {
	t.Helper()
	caps, unchecked, err := ix.Capabilities(name)
	if err != nil {
		t.Fatalf("capabilities %s: %v", name, err)
	}
	if unchecked.Errors != nil || unchecked.Packages != nil {
		t.Errorf("capabilities %s: %+v", name, unchecked)
	}
	var out []string
	for _, c := range caps.Found {
		out = append(out, c.Name+": "+strings.Join(c.Path, " > "))
	}
	for _, u := range caps.Unresolved {
		out = append(out, "?"+u.In+" "+u.Text)
	}
	return out
}

func TestCapabilities(t *testing.T) {
	ix, _ := checked(t, map[string]string{
		"disk/disk.aster": `import "std/fs"
pub trait Run { fn run(self) }
pub struct Wipe { n: i32 }
impl Wipe { pub fn new() -> Wipe { return Wipe { n: 1 } } }
impl Run for Wipe { fn run(self) { wipe("x") } }
pub fn wipe(p: str) { _ = fs.remove(p) }
pub fn each(f: fn(str)) { f("x") }
pub fn start<T: Run>(t: T) { t.run() }
`,
		"app/main.aster": `import "disk"
import "std/vec"
import "std/os"
struct Calm { n: i32 }
impl disk.Run for Calm { fn run(self) { _ = self.n } }
struct Noisy { n: i32 }
impl Drop for Noisy { fn drop(inout self) { disk.wipe("n") } }
struct Holder { noisy: Noisy }

fn direct() { unsafe { } }
unsafe fn marked() {}
fn through() { direct(); disk.wipe("a") }
fn both() { through(); disk.wipe("b"); _ = os.env("HOME") }
fn calm() { disk.start(Calm { n: 1 }) }
fn wild() { disk.start(disk.Wipe.new()) }
fn closure() { disk.each(|p| disk.wipe(p)) }
fn quiet() { disk.each(|p| { _ = p }) }
fn named() { disk.each(disk.wipe) }
fn kept() { let f: fn(str) = |p| { _ = p }; f("x") }
fn given(f: fn(str)) { disk.each(f) }
fn wrapped(f: fn(str)) { disk.each([f] |p| f(p)) }
fn generic<T: disk.Run>(t: T) { disk.start(t) }
fn drops() { _ = Holder { noisy: Noisy { n: 1 } } }
fn list() { var v = vec.Vec<Noisy>.new(); v.push(Noisy { n: 1 }) }
fn std_only() { var v = vec.Vec<i32>.new(); v.push(1) }
fn loops(n: i32) { if n > 0 { back(n - 1) } }
fn back(n: i32) { loops(n); disk.wipe("l") }
fn nested() {
    fn inner() { disk.wipe("i") }
    inner()
}
fn unused() {
    fn inner() { disk.wipe("i") }
}
fn main() {}
`,
	})
	fs := func(way string) string { return "std/fs: " + way + " > disk.wipe > std/fs.remove" }
	for name, want := range map[string][]string{
		"direct":     {"unsafe: app.direct"},
		"marked":     {"unsafe: app.marked"},
		"through":    {"unsafe: app.through > app.direct", fs("app.through")},
		"both":       {"unsafe: app.both > app.through > app.direct", fs("app.both"), "std/os: app.both > std/os.env"},
		"calm":       nil,
		"wild":       {fs("app.wild > disk.Wipe.run")},
		"closure":    {fs("app.closure")},
		"quiet":      nil,
		"named":      {fs("app.named")},
		"kept":       nil,
		"given":      {"?disk.each calls the function value `f`, which may come from the caller"},
		"drops":      {fs("app.drops > app.Noisy.drop")},
		"list":       {fs("app.list > app.Noisy.drop")},
		"std_only":   nil,
		"loops":      {fs("app.loops > app.back")},
		"nested":     {fs("app.nested > app.inner")},
		"unused":     nil,
		"disk.start": {"?disk.start calls Run.run of the type parameter T"},
		"Run.run":    {"?disk.Run.run a trait's method has no body: which one runs depends on the type"},
		"std/fs.remove": {
			"std/fs: std/fs.remove",
		},
	} {
		equal(t, name, capabilities(t, ix, name), want)
	}
	if got := capabilities(t, ix, "wrapped"); len(got) == 0 || slices.ContainsFunc(got, func(s string) bool { return s[0] != '?' }) {
		t.Errorf("wrapped: %q", got)
	}
	if got := capabilities(t, ix, "generic"); !slices.Contains(got, "?app.generic may call the Run methods of the type parameter T") {
		t.Errorf("generic: %q", got)
	}
	if _, _, err := ix.Capabilities("disk.Wipe"); err == nil || !strings.Contains(err.Error(), "not a function") {
		t.Errorf("disk.Wipe: %v", err)
	}
}

// Errors in a package only matter for the functions that get there.
func TestCapabilitiesWithErrors(t *testing.T) {
	ix, _ := index(t, map[string]string{
		"bad/bad.aster": "pub fn wrong() -> i32 { return \"\" }\nfn near() {}\n",
		"far/far.aster": "pub fn away() {}\n",
	})
	if _, unchecked, err := ix.Capabilities("near"); err != nil || len(unchecked.Errors) != 1 || unchecked.Errors[0].Code != diag.TypeMismatch {
		t.Errorf("near: %+v, %v", unchecked, err)
	}
	if _, unchecked, err := ix.Capabilities("away"); err != nil || unchecked.Errors != nil {
		t.Errorf("away: %+v, %v", unchecked, err)
	}
}
