package tests

import (
	"os"
	"path/filepath"
	"regexp"
	"testing"

	"aster-lang/internal/driver"
)

// The C code of a package reads and makes text through runtime.h's functions.
func TestTextInCompanionC(t *testing.T) {
	t.Parallel()
	files := map[string]string{
		"words/words.c": `#include "runtime.h"
#include "words.h"

static AsterStr kept;

int64_t aster_words_count(AsterStr s, uint8_t byte) {
    const char* p = aster_str_ptr(&s);
    int64_t n = 0;
    for (size_t i = 0; i < aster_str_len(&s); i++) n += (uint8_t)p[i] == byte;
    return n;
}

AsterStr aster_words_twice(AsterStr s) {
    size_t n = aster_str_len(&s);
    uint8_t* p = aster_alloc(2 * n);
    memcpy(p, aster_str_ptr(&s), n);
    memcpy(p + n, aster_str_ptr(&s), n);
    AsterStr both = aster_str_from_bytes(p, 2 * n);
    aster_free(p);
    return both;
}

bool aster_words_is_c_string(AsterStr s) {
    const char* p = aster_cstr(s);
    return p && strlen(p) == aster_str_len(&s);
}

void aster_words_keep(AsterStr s) { kept = aster_str_retain(s); }

AsterStr aster_words_kept(void) {
    AsterStr s = kept;
    kept = aster_str_lit("nothing", 7);
    return s;
}

/* No text at all still has bytes to point at. */
bool aster_words_empty_ok(void) {
    AsterStr s = aster_str_lit(NULL, 0);
    return aster_str_ptr(&s) != NULL && aster_str_len(&s) == 0 && aster_words_is_c_string(s);
}
`,
		"words/words.h": `#include "runtime.h"
int64_t aster_words_count(AsterStr s, uint8_t byte);
AsterStr aster_words_twice(AsterStr s);
bool aster_words_is_c_string(AsterStr s);
void aster_words_keep(AsterStr s);
AsterStr aster_words_kept(void);
bool aster_words_empty_ok(void);
`,
		"words/words.aster": `extern "C" fn aster_words_count(s: str, byte: u8) -> i64
extern "C" fn aster_words_twice(s: str) -> str
extern "C" fn aster_words_is_c_string(s: str) -> bool
extern "C" fn aster_words_keep(s: str)
extern "C" fn aster_words_kept() -> str
extern "C" fn aster_words_empty_ok() -> bool

pub fn count(s: str, byte: u8) -> i64 { unsafe { return aster_words_count(s, byte) } }
pub fn twice(s: str) -> str { unsafe { return aster_words_twice(s) } }
pub fn is_c_string(s: str) -> bool { unsafe { return aster_words_is_c_string(s) } }
pub fn keep(s: str) { unsafe { aster_words_keep(s) } }
pub fn kept() -> str { unsafe { return aster_words_kept() } }
pub fn empty_ok() -> bool { unsafe { return aster_words_empty_ok() } }
`,
		"app/main.aster": `import "std/core"
import "std/io"
import "words"

fn made(n: i32) -> str {
    var b = core.Builder.new()
    b.push("a-b-")
    b.push(n)
    return b.into_str()
}

fn main() -> i32 {
    io.println(words.count("a-b-c", 45))
    io.println(words.count("", 45))
    io.println(words.twice(made(1)))
    io.println(words.twice("").len())
    io.println(words.is_c_string(made(2)))
    io.println(words.is_c_string("a\0b"))
    words.keep(made(3))
    io.println(words.kept())
    io.println(words.kept())
    io.println(words.empty_ok())
    return 0
}
`,
	}
	const want = "2\n0\na-b-1a-b-1\n0\ntrue\nfalse\na-b-3\nnothing\ntrue\n"
	for _, san := range append([]string{""}, sanitizerModes()...) {
		root := writeProject(t, files)
		opts := packageOptions(t)
		opts.Sanitizer, opts.CacheDir, opts.Output = san, filepath.Join(root, "cache"), filepath.Join(root, "bin")
		if _, err := driver.BuildProject(root, "app", opts); err != nil {
			t.Fatalf("sanitizer %q: %v", san, err)
		}
		if code, out := runSanitized(t, opts.Output); code != 0 || out != want {
			t.Fatalf("sanitizer %q: exit %d, output:\n%s", san, code, out)
		}
	}
}

// std does as it asks of other packages: what an AsterStr holds is known to runtime/ and the compiler only.
func TestStdDoesNotReadTextFields(t *testing.T) {
	t.Parallel()
	paths, err := filepath.Glob("../std/*/*.[ch]")
	if err != nil || len(paths) == 0 {
		t.Fatalf("no C files in std: %v", err)
	}
	field := regexp.MustCompile(`(\.|->)(ptr|len|block)\b`)
	for _, path := range paths {
		src, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if m := field.Find(src); m != nil {
			t.Errorf("%s uses the field %s: read text with aster_str_len and aster_str_ptr", path, m)
		}
	}
}
