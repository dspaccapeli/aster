package tests

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"aster-lang/internal/driver"
)

const jsonCaseEnd = "\n=====\n"

// randomJSON writes a value in the many ways that JSON allows.
func randomJSON(r *rand.Rand, depth int) string {
	pick := func(xs ...string) string { return xs[r.Intn(len(xs))] }
	space := func() string { return pick("", "", "", " ", "\n", "\t ", "\r\n") }
	text := func() string {
		var b strings.Builder
		for range r.Intn(6) {
			b.WriteString(pick("a", "Z", " ", "é", "😀", "\u2028", "\x7f", `\n`, `\"`, `\\`, `\/`, `\b\f\r\t`, `\u0000`, `\u00e9`, `\uD83D\uDE00`, `\uffFF`, "some longer text"))
		}
		return `"` + b.String() + `"`
	}
	kind := r.Intn(9)
	if depth == 0 {
		kind = r.Intn(7)
	}
	switch kind {
	case 0:
		return pick("null", "true", "false")
	case 1:
		return fmt.Sprint(r.Int63n(1000) - 500)
	case 2:
		return pick("0", "-0", "9223372036854775807", "-9223372036854775808", "9223372036854775808", "123456789012345678901234567890")
	case 3:
		return pick("0.5", "-1.25e10", "1E-7", "1e+3", "0e0", "1.0", "3.141592653589793", "5e-324", "1.7976931348623157e308")
	case 4, 5, 6:
		return text()
	}
	var items []string
	for range r.Intn(5) {
		item := space() + randomJSON(r, depth-1) + space()
		if kind == 8 {
			item = space() + text() + space() + ":" + item
		}
		items = append(items, item)
	}
	if kind == 8 {
		return "{" + strings.Join(items, ",") + space() + "}"
	}
	return "[" + strings.Join(items, ",") + space() + "]"
}

// std/json takes and refuses the same texts as Go's encoding/json and reads the same values, also from what it wrote itself.
func TestJSONAgreesWithGo(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	cases := []string{"", " ", "nul", "nulll", "truefalse", "01", "-", "-01", "1.", ".5", "+1", "1e", "1e+", "0x10", "NaN", "Infinity", "[", "]", "[1", "[1,",
		"[1,]", "[,1]", "[1 2]", "{", "{}", "{,}", `{"a"}`, `{"a":}`, `{"a":1,}`, `{"a":1 "b":2}`, `{a:1}`, `{'a':1}`, `{"a":1,"a":2}`, `"`, `"\`, `"\x41"`,
		`"\u12"`, `"\u12G4"`, "\"a\nb\"", "\"\t\"", "\"a\x00b\"", "[]]", "1 1", "1,", "// 1\n1", "1e400", "-1e400", "\ufeff1", " [ ] ", "[[[[]]]]"}
	for range 1500 {
		s := randomJSON(r, 4)
		cases = append(cases, s)
		// The same with one change, which is mostly wrong.
		if ascii := strings.IndexFunc(s, func(c rune) bool { return c > 126 }) < 0; ascii && !strings.Contains(s, `\uD`) {
			at := r.Intn(len(s) + 1)
			broken := s[:at] + string(`",:[]{}\01e-. n`[r.Intn(15)]) + s[min(at+r.Intn(2), len(s)):]
			cases = append(cases, broken)
		}
	}
	root := writeProject(t, map[string]string{"cases.txt": strings.Join(cases, jsonCaseEnd), "app/main.aster": `import "std/core"
import "std/fs"
import "std/io"
import "std/json"
import "std/os"
import "std/text"

fn check(s: str) {
    match json.parse(s) {
        Result.Ok(v) => {
            io.println(v)
            // What it writes is read as the same value.
            match json.parse(core.to_str(v)) {
                Result.Ok(again) => {
                    if again != v { panic("compact text differs") }
                }
                Result.Err(e) => panic(core.to_str(e))
            }
            match json.parse(json.pretty(v)) {
                Result.Ok(again) => {
                    if again != v || again.clone() != v { panic("pretty text differs") }
                }
                Result.Err(e) => panic(core.to_str(e))
            }
        }
        Result.Err(e) => io.println("error")
    }
}

fn main() -> i32 {
    match fs.read_file(os.env("CASES").unwrap_or("")) {
        Result.Ok(s) => {
            for c in text.split(s, "\n=====\n") { check(c) }
        }
        Result.Err(e) => {
            io.println(e)
            return 1
        }
    }
    return 0
}
`})
	t.Setenv("CASES", filepath.Join(root, "cases.txt"))
	for _, san := range append([]string{""}, sanitizerModes()...) {
		t.Run("mode "+san, func(t *testing.T) {
			opts := packageOptions(t)
			opts.Output, opts.Sanitizer = filepath.Join(t.TempDir(), "app"), san
			if _, err := driver.BuildProject(root, "app", opts); err != nil {
				t.Fatal(err)
			}
			code, out := runSanitized(t, opts.Output)
			lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
			if code != 0 || len(lines) != len(cases) {
				t.Fatalf("exit %d with %d lines for %d cases:\n%s", code, len(lines), len(cases), out[max(0, len(out)-2000):])
			}
			valid := 0
			for i, src := range cases {
				var want, got any
				if err := json.Unmarshal([]byte(src), &want); err != nil {
					if lines[i] != "error" {
						t.Errorf("%q: took it as %s, but Go says: %v", src, lines[i], err)
					}
					continue
				}
				valid++
				if err := json.Unmarshal([]byte(lines[i]), &got); err != nil || !reflect.DeepEqual(got, want) {
					t.Errorf("%q: got %s, want %v", src, lines[i], want)
				}
			}
			if valid < 1000 || len(cases)-valid < 500 {
				t.Errorf("the cases do not test much: %d valid of %d", valid, len(cases))
			}
		})
	}
}

func TestJSONValues(t *testing.T) {
	t.Parallel()
	src := `import "std/core"
import "std/io"
import "std/json"
import "std/map"
import "std/text"
import "std/thread"
import "std/vec"

fn wrong(s: str) {
    match json.parse(s) {
        Result.Ok(v) => io.println(v)
        Result.Err(e) => io.println(e)
    }
}

fn nested(n: i32) -> str {
    var b = core.Builder.new()
    for i in 0..n { b.push("{\"a\":[") }
    for i in 0..n { b.push("]}") }
    return b.into_str()
}

fn deep(n: i32) -> str {
    match json.parse(nested(n)) {
        Result.Ok(v) => return core.to_str(v.clone() == v)
        Result.Err(e) => return e.message
    }
}

fn run() -> Result<bool, json.Error> {
    var doc = json.parse("{\"user\": {\"name\": \"Ada, with a name of more than fifteen bytes\", \"age\": 36}, \"on\": true, \"none\": null, \"list\": [1, 2.5]}")?
    // Members are read where they are.
    let name = doc["user"]["name"].as_str().unwrap_or("?")
    io.println(name)
    io.println(doc["user"]["age"].as_i64().unwrap_or(0) + 1)
    io.println(doc["user"]["age"].as_f64().unwrap_or(0.0) / 8.0)
    io.println(doc["user"]["age"].as_str().is_none())
    io.println(doc["on"].as_bool().unwrap_or(false) && doc["none"].is_null())
    io.println(doc.get("missing").is_none() && doc["on"].get("x").is_none())
    match doc["list"] {
        json.Value.Array(items) => {
            for x in items { io.println(x.as_f64().unwrap_or(0.0) * 2.0) }
        }
        _ => {}
    }
    // And changed there, in a variable.
    doc["user"]["age"] = json.Value.Int(37)
    doc["none"] = json.Value.Str("a \"quoted\"\ttext\\")
    match doc.get("user") {
        Option.Some(user) => io.println(user)
        Option.None => {}
    }
    io.println(doc)

    var items = vec.Vec<json.Value>.new()
    items.push(json.Value.Float(1.0 / 0.0))
    items.push(json.Value.Float(3.0))
    items.push(json.Value.Object(map.Map<str, json.Value>.new()))
    var m = map.Map<str, json.Value>.new()
    m.insert("b", json.Value.Array(items))
    m.insert("a", json.Value.Array(vec.Vec<json.Value>.new()))
    let made = json.Value.Object(m)
    io.println(json.pretty(made))
    return Result.Ok(true)
}

fn main() -> i32 {
    match run() {
        Result.Ok(_) => {}
        Result.Err(e) => io.println(e)
    }
    io.println(json.parse("{\"a\":1,\"b\":[2]}").unwrap_or(json.Value.Null) == json.parse("{\"b\":[2],\"a\":1}").unwrap_or(json.Value.Null))
    io.println(json.parse("1").unwrap_or(json.Value.Null) == json.parse("1.0").unwrap_or(json.Value.Null))

    wrong("[1,\n  2 3]")
    wrong("{\"a\" 1}")
    wrong("\"\\ud800\"")
    wrong("\"\\ud800\\u0041\"")
    wrong("\"\\udc00\"")
    wrong("\"open")
    wrong("\"a\nb\"")
    wrong("")
    wrong("1e999")

    // As deep as it goes, in a thread, whose stack can be small.
    io.println(thread.spawn(|| deep(64)).join())
    io.println(deep(65))
    return 0
}
`
	runInEveryMode(t, map[string]string{"app/main.aster": src}, `Ada, with a name of more than fifteen bytes
37
4.5
true
true
true
2
5
{"name":"Ada, with a name of more than fifteen bytes","age":37}
{"user":{"name":"Ada, with a name of more than fifteen bytes","age":37},"on":true,"none":"a \"quoted\"\ttext\\","list":[1,2.5]}
{
  "b": [
    null,
    3.0,
    {}
  ],
  "a": []
}
true
false
line 2, column 5: expected , or ]
line 1, column 6: expected :
line 1, column 8: half of a surrogate pair
line 1, column 14: half of a surrogate pair
line 1, column 8: half of a surrogate pair
line 1, column 6: this text has no closing quote
line 1, column 3: a control character has to be written as an escape, such as \n
line 1, column 1: expected a value
line 1, column 6: this number is too large
true
arrays and objects are nested too deep
`)
}
