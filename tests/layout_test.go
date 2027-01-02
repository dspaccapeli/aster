package tests

import (
	"fmt"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The runtime computes the layout of a generic struct or enum instance from its type arguments' descriptors, and
// generic code relies on it matching the C struct that concrete code declares for the same instance. This checks
// the two agree, field by field, for many mixes of field types.
func TestComputedLayoutsMatchC(t *testing.T) {
	t.Parallel()
	ctypes := []string{"uint8_t", "bool", "uint16_t", "uint32_t", "float", "uint64_t", "double", "AsterStr", "N1", "N2", "E1"}
	rng := rand.New(rand.NewSource(15))
	var b strings.Builder
	b.WriteString(`#include "runtime.h"
#include <stddef.h>
#include <stdio.h>
typedef struct { uint8_t a; uint64_t b; } N1;
typedef struct { uint16_t a; uint8_t b; } N2;
typedef struct { uint32_t tag; union { uint8_t x; uint16_t y; }; } E1;
#define TI(T) static const AsterTypeInfo ti_##T = { sizeof(T), _Alignof(T), NULL, NULL };
`)
	for _, c := range ctypes {
		fmt.Fprintf(&b, "TI(%s)\n", c)
	}
	b.WriteString("static int bad = 0;\n#define CHECK(c, what) if (!(c)) { printf(\"%s\\n\", what); bad = 1; }\n")
	var body strings.Builder
	for i := 0; i < 300; i++ {
		n := rng.Intn(6)
		enum := i%3 == 2
		var names []string
		for j := 0; j < n; j++ {
			names = append(names, ctypes[rng.Intn(len(ctypes))])
		}
		if enum {
			fmt.Fprintf(&b, "typedef struct { uint32_t tag;")
			if n > 0 {
				b.WriteString(" union {")
				for j, c := range names {
					fmt.Fprintf(&b, " %s f%d;", c, j)
				}
				b.WriteString(" };")
			}
			fmt.Fprintf(&b, " } T%d;\n", i)
		} else {
			fmt.Fprintf(&b, "typedef struct {")
			if n == 0 {
				b.WriteString(" uint8_t _empty;")
			}
			for j, c := range names {
				fmt.Fprintf(&b, " %s f%d;", c, j)
			}
			fmt.Fprintf(&b, " } T%d;\n", i)
		}
		fmt.Fprintf(&body, "    {\n        const AsterTypeInfo* f[] = { NULL")
		for _, c := range names {
			fmt.Fprintf(&body, ", &ti_%s", c)
		}
		fmt.Fprintf(&body, " };\n        size_t off[8], al, po;\n")
		if enum {
			fmt.Fprintf(&body, "        size_t sz = aster_layout_enum(f + 1, %d, &po, &al);\n", n)
			if n > 0 {
				fmt.Fprintf(&body, "        CHECK(po == offsetof(T%d, f0), \"T%d payload\");\n", i, i)
			}
		} else {
			fmt.Fprintf(&body, "        size_t sz = aster_layout_struct(f + 1, %d, off, &al);\n", n)
			for j := range names {
				fmt.Fprintf(&body, "        CHECK(off[%d] == offsetof(T%d, f%d), \"T%d field %d\");\n", j, i, j, i, j)
			}
		}
		fmt.Fprintf(&body, "        CHECK(sz == sizeof(T%d) && al == _Alignof(T%d), \"T%d size or alignment\");\n    }\n", i, i, i)
	}
	b.WriteString("int main(void) {\n" + body.String() + "    return bad;\n}\n")

	dir := t.TempDir()
	src := filepath.Join(dir, "layout.c")
	if err := os.WriteFile(src, []byte(b.String()), 0644); err != nil {
		t.Fatal(err)
	}
	rt, _ := filepath.Abs("../runtime")
	bin := filepath.Join(dir, "layout")
	cc, flags := cCompiler(t)
	flags = append(flags, "-std=c11", "-I", rt, src, "-lpthread", "-o", bin)
	if out, err := exec.Command(cc, flags...).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if out, err := exec.Command(bin).CombinedOutput(); err != nil {
		t.Fatalf("computed layouts differ from C's:\n%s", out)
	}
}
