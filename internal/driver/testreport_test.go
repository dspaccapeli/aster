package driver

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestParsePanic(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, out string
		want      *Panic
	}{
		{"no panic", "hello\n", nil},
		{"at a line", "hello\npanic at app/a.aster:3: boom\n", &Panic{Message: "boom", At: Place{"app/a.aster", 3}}},
		{
			"in a function, with a trace",
			"panic at app/a.aster:3: boom: 1\n  in std/vec/vec.aster:9\ncalled from:\n  app/a.aster:3  f\n  app/b.aster:4  g\n",
			&Panic{Message: "boom: 1", At: Place{"app/a.aster", 3}, In: &Place{"std/vec/vec.aster", 9}},
		},
		{
			"a message of several lines",
			"panic at a.aster:3: one\n\n  two\ncalled from:\n  a.aster:3  f\n",
			&Panic{Message: "one\n\n  two", At: Place{"a.aster", 3}},
		},
		{"the last one", "panic at a.aster:1: printed\npanic at a.aster:2: real\n", &Panic{Message: "real", At: Place{"a.aster", 2}}},
	} {
		if got := parsePanic(tc.out); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: got %+v, want %+v", tc.name, got, tc.want)
		}
	}
}

func TestLocatePanic(t *testing.T) {
	t.Parallel()
	p := &Panic{At: Place{"app/a.aster", 3}, In: &Place{"runtime/runtime.h", 9}}
	p.locate(map[string]string{"app/a.aster": "/work/app/a.aster"})
	if p.At != (Place{"/work/app/a.aster", 3}) || *p.In != (Place{"runtime/runtime.h", 9}) {
		t.Errorf("got %+v in %+v", p.At, *p.In)
	}
	(*Panic)(nil).locate(nil) // of a test that passed
}

func TestReadReport(t *testing.T) {
	t.Parallel()
	whole := "value 4 3\ntext\"a\"eq 5 0\na\nb 1ne 1 1\n12"
	parts := []reportPart{{"value", "text", `"a"`}, {"eq", "a\nb 1", ""}, {"ne", "1", "2"}}
	for _, tc := range []struct {
		name, data string
		want       []reportPart
	}{
		{"whole", whole, parts},
		{"cut off in a text", whole[:len(whole)-1], parts[:2]},
		{"cut off in the lengths", whole[:len(whole)-5], parts[:2]},
		{"empty", "", nil},
		{"lengths that are wrong", "eq -1 2\nabc", nil},
		{"lengths that are too large", "eq 9223372036854775807 9223372036854775807\nabc", nil},
	} {
		path := filepath.Join(t.TempDir(), "report")
		if err := os.WriteFile(path, []byte(tc.data), 0600); err != nil {
			t.Fatal(err)
		}
		if got := readReport(path); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
	if got := readReport(filepath.Join(t.TempDir(), "gone")); got != nil {
		t.Errorf("no file: got %q", got)
	}
}
