package tests

import (
	"path/filepath"
	"strings"
	"testing"

	"aster-lang/internal/driver"
)

// Regression tests for Hardening Slice B: borrow, type, and codegen soundness fixes.

const hardeningBDropsAndClosuresProgram = `
import "std/sync"
import "std/vec"

struct Tracked {
    drops: sync.Atomic,
}

impl Drop for Tracked {
    fn drop(inout self) {
        self.drops.add(1)
    }
}

enum DropUnit {
    Empty,
    Full(Tracked),
}

impl Drop for DropUnit {
    fn drop(inout self) {
        // Count via a global-free path: Full drops Tracked automatically; for Empty test we hold Atomic in struct below.
    }
}

enum DropTag {
    Tag(sync.Atomic),
}

impl Drop for DropTag {
    fn drop(inout self) {
        match self {
            DropTag.Tag(a) => { a.add(1) }
        }
    }
}

// 1. let _ = <opaque> must drop generic T values.
fn discard<T>(sink x: T) {
    let _ = x
}

// 2. Owned closure temporary passed to let param must be dropped.
fn call_owned(f: fn() -> i32) -> i32 {
    return f()
}

// 3. An owned closure lent without a name must be evaluated once and dropped.
fn call_lent(f: fn() -> i32) -> i32 {
    return f()
}

fn make_owned(sink t: Tracked, calls: sync.Atomic) -> fn() -> i32 {
    calls.add(1)
    return [sink t] || { return t.drops.load() as i32 }
}

// 4. sink fn callee must be dropped if a later argument returns early via ?.
fn fail_arg() -> Result<i32, i32> {
    return Result.Err(99)
}

fn try_once(sink t: Tracked) -> Result<i32, i32> {
    let f: sink fn(i32) -> i32 = [sink t] |n| { return n }
    return Result.Ok(f(fail_arg()?))
}

// 5. renderClosureCall non-ident callee evaluated once.
fn make_adder(calls: sync.Atomic) -> sink fn(i32) -> i32 {
    calls.add(1)
    return |x| x + 5
}

// 6. ExprTry (?) inside a closure returning generic R (lamRetOut).
fn with_fallback<R>(sink fallback: R, f: fn() -> R) -> R {
    return f()
}

fn lock_try(ok_flag: bool) -> Result<i32, i32> {
    return with_fallback(Result<i32, i32>.Ok(0), [ok_flag] || {
        if !ok_flag {
            let v = fail_arg()?
            return Result.Ok(v)
        }
        return Result.Ok(11)
    })
}

// 7. Generic lent closure capturing and receiving opaque Option<T>.
fn map_opt<T>(sink o: Option<T>, f: fn(Option<T>) -> i32) -> i32 {
    let held = o
    return call_lent([f, held] || f(held))
}

// 8. Empty marker trait (both concrete and generic impl).
trait Marker {}
struct Plain { x: i32 }
impl Marker for Plain {}
struct Boxed<T> { x: T }
impl<T> Marker for Boxed<T> {}
fn accept_marker<T: Marker>(x: T) -> i32 { return 1 }

// 9. Local variable named like an imported package alias (vec).
fn local_shadows_pkg() -> usize {
    var vec = vec.Vec<i32>.new()
    vec.push(1)
    vec.push(2)
    return vec.len()
}

// 10. Private structs with inferred impls and private generic drops declared before their field types.
struct OuterPriv { inner: InnerPriv }
struct InnerPriv { v: i32 }

struct GenOuter<T> { inner: GenInner<T> }
struct GenInner<T> { v: T }

fn main() -> i32 {
    let drops = sync.Atomic.new(0)

    // Test 1: let _ = <opaque>
    discard(Tracked { drops: drops.clone() })
    if drops.load() != 1 { return 10 }

    // Test 2: owned closure temp passed to let param
    let t2 = Tracked { drops: drops.clone() }
    let _ = call_owned([sink t2] || 1)
    if drops.load() != 2 { return 11 }

    // Test 3: an owned closure lent without a name is evaluated once and dropped
    let made = sync.Atomic.new(0)
    let _ = call_lent(make_owned(Tracked { drops: drops.clone() }, made.clone()))
    if made.load() != 1 || drops.load() != 3 { return 12 }

    // Test 4: sink fn dropped when later arg triggers ?
    match try_once(Tracked { drops: drops.clone() }) {
        Result.Ok(v) => { return 13 }
        Result.Err(e) => {
            if e != 99 || drops.load() != 4 { return 14 }
        }
    }

    // Test 5: non-ident closure callee evaluated once
    let adder_calls = sync.Atomic.new(0)
    let sum = make_adder(adder_calls.clone())(37)
    if sum != 42 || adder_calls.load() != 1 { return 15 }

    // Test 6: ? inside closure returning generic R
    match lock_try(false) {
        Result.Ok(v) => { return 16 }
        Result.Err(e) => { if e != 99 { return 17 } }
    }
    match lock_try(true) {
        Result.Ok(v) => { if v != 11 { return 18 } }
        Result.Err(e) => { return 19 }
    }

    // Test 7: opaque Option<T> in generic lent closure
    let got = map_opt(Option.Some(42), |o| {
        match o {
            Option.Some(v) => { return v }
            Option.None => { return 0 }
        }
    })
    if got != 42 { return 20 }

    // Test 8: empty marker trait
    let mk = accept_marker(Plain { x: 1 }) + accept_marker(Boxed<i32> { x: 2 })
    if mk != 2 { return 21 }

    // Test 9: local shadows pkg alias
    if local_shadows_pkg() != 2 { return 22 }

    // Test 10: private inferred impls and private generic drop forward prototypes
    let a = OuterPriv { inner: InnerPriv { v: 7 } }
    let b = OuterPriv { inner: InnerPriv { v: 7 } }
    if !a.eq(b) { return 23 }
    let go = GenOuter<Tracked> { inner: GenInner<Tracked> { v: Tracked { drops: drops.clone() } } }
    discard(sink go)
    if drops.load() != 5 { return 24 }

    return 0
}
`

func TestHardeningBSoundnessAndCodegenUnderSanitizers(t *testing.T) {
	t.Parallel()
	for _, san := range append([]string{""}, sanitizerModes()...) {
		name := san
		if name == "" {
			name = "plain"
		}
		t.Run(name, func(t *testing.T) {
			code, out := runSanitized(t, sanitizedProgram(t, hardeningBDropsAndClosuresProgram, san))
			if code != 0 || (san != "" && hasSanitizerReport(out)) {
				t.Fatalf("exit %d, output:\n%s", code, out)
			}
		})
	}
}

func TestHardeningBCoherenceLocalTraitForForeignType(t *testing.T) {
	t.Parallel()
	root := writeProject(t, map[string]string{
		"geom/geom.aster": `
pub struct Point {
    pub x: i32,
    pub y: i32,
}
`,
		"app/main.aster": `
import "geom"

pub trait Label {
    fn tag(self) -> i32
}

// Local struct with the same name as geom.Point to ensure C mangling does not collide.
struct Point {
    v: i32,
}

impl Label for Point {
    fn tag(self) -> i32 { return self.v }
}

impl Label for geom.Point {
    fn tag(self) -> i32 { return self.x + self.y }
}

fn sum_tag<T: Label>(a: T) -> i32 {
    return a.tag()
}

fn main() -> i32 {
    let lp = Point { v: 10 }
    let fp = geom.Point { x: 12, y: 20 }
    if sum_tag(lp) + sum_tag(fp) == 42 {
        return 0
    }
    return 1
}
`,
	})
	for _, san := range append([]string{""}, sanitizerModes()...) {
		name := san
		if name == "" {
			name = "plain"
		}
		t.Run(name, func(t *testing.T) {
			bin := sanitizedPackage(t, filepath.Join(root, "app"), san)
			code, out := runSanitized(t, bin)
			if code != 0 || (san != "" && hasSanitizerReport(out)) {
				t.Fatalf("exit %d, output:\n%s", code, out)
			}
		})
	}
}

func TestHardeningBMapAsSliceIsReadOnly(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		src  string
	}{
		{
			"assigning entry key through map.as_slice",
			`import "std/map"
fn main() -> i32 {
    var m = map.Map<str, i32>.new()
    m.insert("a", 1)
    m.as_slice()[0].key = "b"
    return 0
}`,
		},
		{
			"passing inout map.as_slice",
			`import "std/map"
fn touch(inout s: Slice<map.Entry<str, i32>>) {}
fn main() -> i32 {
    var m = map.Map<str, i32>.new()
    m.insert("a", 1)
    touch(inout m.as_slice())
    return 0
}`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := writeProject(t, map[string]string{"app/main.aster": tc.src})
			err := driver.CheckProject(root, "app", packageOptions(t))
			if err == nil || !strings.Contains(err.Error(), "cannot mutate through read-only borrow accessor") {
				t.Fatalf("got %v, want read-only borrow accessor error", err)
			}
		})
	}
}
