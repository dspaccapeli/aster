package driver_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"aster-lang/internal/driver"
)

const imageH = `#include <stdint.h>
typedef struct Image Image;
typedef struct { double x, y; } Point;
typedef struct { char *data; int64_t size; } Buffer;
void inspect(Buffer buf);
Image *image_open(const char *path);
int image_resize(Image *image, int width, int height);
long long image_bytes(Image *image);
void image_seek(Image *image, long long offset);
void image_size(Image *image, int *width, long long *bytes);
Point point_add(Point a, Point b);
Point get_point(void);
void set_callback(int (*cb)(int));
int (*get_callback(void))(int);
void variadic(int count, ...);
`

// An extern "C" declaration that does not fit the header is an error at its own line.
func TestExternIsCheckedAgainstHeader(t *testing.T) {
	cases := []struct{ name, decl, wantErr string }{
		{"correct", `extern "C" fn image_resize(image: Ptr<unit>, width: i32, height: i32) -> i32`, ""},
		{"result ignored", `extern "C" fn image_resize(image: Ptr<unit>, width: i32, height: i32)`, ""},
		{"wider argument is converted", `extern "C" fn image_seek(image: Ptr<unit>, offset: i32)`, ""},
		{"pointers to numbers", `extern "C" fn image_size(image: Ptr<unit>, width: Ptr<i32>, bytes: Ptr<i64>)`, ""},
		{"handle", "struct Image {}\n" + `extern "C" fn image_bytes(image: Ptr<Image>) -> i64`, ""},
		{"missing parameter", `extern "C" fn image_resize(image: Ptr<unit>, width: i32) -> i32`, "too few arguments"},
		{"extra parameter", `extern "C" fn image_resize(image: Ptr<unit>, a: i32, b: i32, c: i32) -> i32`, "too many arguments"},
		{"number for a pointer", `extern "C" fn image_bytes(image: i64) -> i64`, "pointer"},
		{"argument loses bits", `extern "C" fn image_resize(image: Ptr<unit>, width: i64, height: i32) -> i32`, "conversion"},
		{"argument loses a fraction", `extern "C" fn image_resize(image: Ptr<unit>, width: f64, height: i32) -> i32`, "conversion"},
		{"result loses bits", `extern "C" fn image_bytes(image: Ptr<unit>) -> i32`, "conversion"},
		{"no result", `extern "C" fn image_seek(image: Ptr<unit>, offset: i64) -> i32`, "void"},
		{"number result for a pointer", `extern "C" fn image_open(path: str) -> i64`, "pointer"},
		{"pointer to another type", `extern "C" fn image_size(image: Ptr<unit>, width: Ptr<f64>, bytes: Ptr<i64>)`, "pointer"},
		{"unknown function", `extern "C" fn image_resise(image: Ptr<unit>) -> i32`, "a C header must declare"},
		{"struct", "@copy struct Point { x: f64, y: f64 }\n" + `extern "C" fn point_add(a: Point, b: Point) -> Point`, ""},
		{"struct with fields swapped", "@copy struct Point { y: f64, x: f64 }\n" + `extern "C" fn point_add(a: Point, b: Point) -> Point`, ""},
		{"struct with narrowing field", "@copy struct Point { x: i64, y: f64 }\n" + `extern "C" fn point_add(a: Point, b: Point) -> Point`, "conversion"},
		{"struct with extra C field", "@copy struct Point { x: f64 }\n" + `extern "C" fn point_add(a: Point, b: Point) -> Point`, ""},
		{"struct with missing C field", "@copy struct Point { x: f64, z: f64 }\n" + `extern "C" fn point_add(a: Point, b: Point) -> Point`, "z"},
		{"returned struct with missing C field", "@copy struct Point { z: f64 }\n" + `extern "C" fn get_point() -> Point`, "z"},
		{"pointer field", "@copy struct Buffer { data: Ptr<unit>, size: i64 }\n" + `extern "C" fn inspect(buf: Buffer)`, ""},
		{"integer for pointer field", "@copy struct Buffer { data: usize, size: i64 }\n" + `extern "C" fn inspect(buf: Buffer)`, "pointer"},
		{"pointer for integer field", "@copy struct Buffer { data: Ptr<unit>, size: Ptr<unit> }\n" + `extern "C" fn inspect(buf: Buffer)`, "pointer"},
		{"pointer to nonempty struct", "@copy struct Point { x: f64, y: f64 }\n" + `extern "C" fn point_scale(p: Ptr<Point>)`, "C has no type like"},
		{"returned pointer to nonempty struct", "@copy struct Point { x: f64, y: f64 }\n" + `extern "C" fn point_ptr() -> Ptr<Point>`, "C has no type like"},
		{"pointer to pointer to nonempty struct", "@copy struct Point { x: f64, y: f64 }\n" + `extern "C" fn point_ptr(p: Ptr<Ptr<Point>>)`, "C has no type like"},
		{"nested struct", "@copy struct P { x: f64 }\n@copy struct Point { x: P, y: f64 }\n" + `extern "C" fn point_add(a: Point, b: Point) -> Point`, "C has no type like"},
		{"noncopy struct", "struct Point { x: f64, y: f64 }\n" + `extern "C" fn point_add(a: Point, b: Point) -> Point`, "C has no type like"},
		{"empty struct by value", "@copy struct Point {}\n" + `extern "C" fn get_point() -> Point`, "C has no type like"},
		{"callback", `extern "C" fn set_callback(cb: extern "C" fn(i32) -> i32)`, ""},
		{"callback parameter type", `extern "C" fn set_callback(cb: extern "C" fn(f64) -> i32)`, "incompatible"},
		{"callback parameter count", `extern "C" fn set_callback(cb: extern "C" fn() -> i32)`, "incompatible"},
		{"callback result type", `extern "C" fn set_callback(cb: extern "C" fn(i32) -> i64)`, "incompatible"},
		{"returned callback", `extern "C" fn get_callback() -> extern "C" fn(i32) -> i32`, ""},
		{"returned callback mismatch", `extern "C" fn get_callback() -> extern "C" fn(f64) -> i32`, "incompatible"},
		{"callback with const parameters", `extern "C" fn qsort(base: Ptr<unit>, n: usize, size: usize, cmp: extern "C" fn(Ptr<unit>, Ptr<unit>) -> i32)`, "incompatible"},
		{"variadic fixed argument missing", `extern "C" fn variadic()`, "too few arguments"},
		{"variadic fixed argument mismatch", `extern "C" fn variadic(count: Ptr<unit>, value: i32)`, "pointer"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			root := writeProject(t, map[string]string{
				"app/image.h":    imageH,
				"app/main.aster": "// first line\n" + tc.decl + "\nfn main() -> i32 { return 0 }\n",
			})
			opts := packageOptions(t)
			opts.Output = filepath.Join(t.TempDir(), "app")
			_, err := driver.BuildProject(root, "app", opts)
			if tc.wantErr == "" {
				// The functions themselves are not defined, but nothing calls them in a way that the check rejects.
				if err != nil && !strings.Contains(err.Error(), "linking failed") {
					t.Fatalf("want no header error, got %v", err)
				}
				return
			}
			line := 2 + strings.Count(tc.decl, "\n")
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) || !strings.Contains(err.Error(), "main.aster:"+string(rune('0'+line))+":") {
				t.Fatalf("want an error at line %d containing %q, got %v", line, tc.wantErr, err)
			}
		})
	}
}

func TestExternRequiresPrototype(t *testing.T) {
	root := writeProject(t, map[string]string{
		"app/api.h":      "int two();\n",
		"app/api.c":      "int two(int a, int b) { return a + b; }\n",
		"app/main.aster": "extern \"C\" fn two(x: i32) -> i32\nfn main() -> i32 { unsafe { return two(1) } }\n",
	})
	opts := packageOptions(t)
	opts.Output = filepath.Join(t.TempDir(), "app")
	if _, err := driver.BuildProject(root, "app", opts); err == nil || !strings.Contains(err.Error(), "prototype") {
		t.Fatalf("want a missing prototype error, got %v", err)
	}
}

func TestCompanionTracksPrivateIncludesWithoutLink(t *testing.T) {
	root := writeProject(t, map[string]string{
		"app/private/value.h": "#ifndef API_IMPL\n#error private header\n#endif\n#define VALUE 11\n",
		"app/private/value.c": "int number(void) { return VALUE; }\n",
		"app/api.h":           "int number(void);\n",
		"app/api.c":           "#define API_IMPL\n#include \"private/value.h\"\n#include \"private/value.c\"\n",
		"app/main.aster":      "extern \"C\" fn number() -> i32\nfn main() -> i32 { unsafe { return number() } }\n",
	})
	opts := packageOptions(t)
	opts.Output = filepath.Join(t.TempDir(), "app")
	if _, err := driver.BuildProject(root, "app", opts); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{"value.h", "value.c"} {
		path := filepath.Join(root, "app/private", file)
		original, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("#error changed private include\n"), 0644); err != nil {
			t.Fatal(err)
		}
		if _, err := driver.BuildProject(root, "app", opts); err == nil || !strings.Contains(err.Error(), "changed private include") {
			t.Fatalf("want the changed private %s to be read, got %v", file, err)
		}
		if err := os.WriteFile(path, original, 0644); err != nil {
			t.Fatal(err)
		}
		if _, err := driver.BuildProject(root, "app", opts); err != nil {
			t.Fatal(err)
		}
	}
}

// Calls convert as C does, whatever the function: standard ones, variadic ones, macros, callbacks and structs by value.
func TestCallsThroughHeader(t *testing.T) {
	root := writeProject(t, map[string]string{
		"geo/geo.h": `typedef struct __attribute__((packed)) { double y; int flags; double x; } Point;
Point point_add(Point a, Point b);
Point point_scale(Point p, double k);
long long wide(long long n);
#define TWICE(n) ((n) * 2)
#define main not_main
#define v_a broken(
`,
		"geo/geo.c": `#include "geo.h"
Point point_add(Point a, Point b) {
    return (Point){ .x = a.x + b.x + a.flags, .y = a.y + b.y + b.flags, .flags = 123 };
}
Point point_scale(Point p, double k) {
    return (Point){ .x = p.x * k + p.flags, .y = p.y * k, .flags = 456 };
}
long long wide(long long n) { return n; }
`,
		"geo/geo.aster": `@copy pub struct Point { pub x: f64, pub y: f64 }
extern "C" fn point_add(a: Point, b: Point) -> Point
extern "C" fn point_scale(p: Point, k: f64) -> Point
extern "C" fn TWICE(n: i32) -> i32
pub extern "C" fn wide(n: i32) -> i64
pub fn add(a: Point, b: Point) -> Point { unsafe { return point_add(a, b) } }
pub fn scaled(a: Point, k: f64) -> Point { unsafe { return point_scale(a, k) } }
pub fn twice(n: i32) -> i32 { unsafe { return TWICE(n) } }
`,
		"app/callback.h": `static inline int twice(int n) { return n * 2; }
static inline int apply(int (*callback)(int), int n) { return callback(n); }
static inline int (*get_callback(void))(int) { return twice; }
`,
		"app/main.aster": `import "geo"
import "std/io"
extern "C" fn getenv(name: str) -> Ptr<u8>
extern "C" fn snprintf(buf: Ptr<u8>, size: usize, format: str, a: i32, b: f64) -> i32
extern "C" fn apply(callback: extern "C" fn(i32) -> i32, n: i32) -> i32
extern "C" fn get_callback() -> extern "C" fn(i32) -> i32
fn add_one(n: i32) -> i32 { return n + 1 }
fn main() -> i32 {
    let p = geo.scaled(geo.add(geo.Point { x: 1.0, y: 2.0 }, geo.Point { x: 3.0, y: 4.0 }), 10.0)
    io.println(p.x)
    io.println(p.y)
    io.println(geo.twice(21))
    unsafe {
        io.println(geo.wide(-5))
        io.println(getenv("ASTER_SURELY_NOT_SET").is_null())
        let buf = Ptr<u8>.alloc(16)
        let n = snprintf(buf, 16, "%d %.1f", 42, 1.5)
        io.println(buf.as_str(n as usize))
        io.println(apply(add_one, 6))
        let callback = get_callback()
        io.println(callback(21))
        buf.free()
    }
    return 0
}
`,
	})
	if out, want := buildAndRunLinked(t, root), "40\n60\n42\n-5\ntrue\n42 1.5\n7\n42\n"; out != want {
		t.Fatalf("got %q, want %q", out, want)
	}
}

// A package's pub extern function needs unsafe in the packages that import it too.
func TestImportedExternIsUnsafe(t *testing.T) {
	root := writeProject(t, map[string]string{
		"low/low.aster":  "pub extern \"C\" fn abs(x: i32) -> i32\n",
		"app/main.aster": "import \"low\"\nfn main() -> i32 { return low.abs(0) }\n",
	})
	err := driver.CheckProject(root, "app", packageOptions(t))
	if err == nil || !strings.Contains(err.Error(), `call to extern function "abs" is unsafe`) {
		t.Fatalf("want an error about unsafe, got %v", err)
	}
}

func TestPublicNativeExtern(t *testing.T) {
	root := writeProject(t, map[string]string{
		"low/low.aster":  "pub extern \"C\" fn aster_native_probe(inout x: i32)\npub extern \"C\" fn aster_alloc(size: usize) -> Ptr<unit>\npub extern \"C\" fn aster_free(p: Ptr<unit>)\n",
		"low/probe.c":    "#include \"runtime.h\"\nvoid aster_native_probe(int32_t* x) { *x += 1; }\n",
		"app/main.aster": "import \"low\"\nfn main() -> i32 { var x = 41; unsafe { low.aster_native_probe(inout x); let p = low.aster_alloc(1); low.aster_free(p) }; return x - 42 }\n",
	})
	buildAndRunLinked(t, root)
	if err := os.WriteFile(filepath.Join(root, "app/main.aster"), []byte("import \"low\"\nfn main() -> i32 { var x = 41; low.aster_native_probe(inout x); return x - 42 }\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := driver.CheckProject(root, "app", packageOptions(t)); err == nil || !strings.Contains(err.Error(), "is unsafe") {
		t.Fatalf("want an unsafe error, got %v", err)
	}
}

// Upgrading an installed library changes nothing in the project, but its calls are checked again.
func TestChangedInstalledHeaderIsChecked(t *testing.T) {
	for _, tc := range []struct {
		name, flags string
		uncached    bool
	}{
		{"ordinary flags", "-MMD -MF ", false},
		{"forwarded flags", "-Wp,-MMD,", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			installCLib(t)
			// Library flags must not suppress tracking of the installed system header.
			t.Setenv("ASTER_TEST_INCLUDE_FLAG", "-isystem")
			t.Setenv("ASTER_TEST_CFLAGS", tc.flags+strings.ReplaceAll(filepath.Join(t.TempDir(), "other.d"), " ", `\ `))
			root := writeProject(t, map[string]string{
				"aster.pkg":      greetManifest,
				"app/main.aster": "extern \"C\" fn greet_add(a: i32, b: i32) -> i32\nfn main() -> i32 { unsafe { return greet_add(1, -1) } }\n",
			})
			opts := packageOptions(t)
			opts.GlobalCacheDir = t.TempDir()
			opts.Output = filepath.Join(t.TempDir(), "app")
			for _, wantRebuilt := range []bool{true, tc.uncached} {
				rep, err := driver.BuildProject(root, "app", opts)
				if err != nil {
					t.Fatal(err)
				}
				if (len(rep.Recompiled) > 0) != wantRebuilt {
					t.Fatalf("want rebuilt=%v, got %v", wantRebuilt, rep.Recompiled)
				}
			}
			header := filepath.Join(filepath.Dir(filepath.SplitList(os.Getenv("PATH"))[0]), "greet.h")
			if err := os.WriteFile(header, []byte("int greet_add(int a, int b, int c);\n"), 0644); err != nil {
				t.Fatal(err)
			}
			if _, err := driver.BuildProject(root, "app", opts); err == nil || !strings.Contains(err.Error(), "too few arguments") {
				t.Fatalf("want the changed header to be noticed, got %v", err)
			}
		})
	}
}
