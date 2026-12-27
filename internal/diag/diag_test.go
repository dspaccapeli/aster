package diag

import (
	"strings"
	"testing"
)

func TestMultiSpanAndNotes(t *testing.T) {
	fs := NewFileSet()
	src := "fn main() {\n    let x = Box { v: 1 }\n    drop_it(sink x)\n    use_it(x)\n}\n"
	f := fs.AddFile("main.aster", []byte(src))

	moveStart := strings.Index(src, "sink x")
	useStart := strings.Index(src, "use_it(x)") + len("use_it(")

	var bag Bag
	bag.Add(Span{File: f.ID, Start: useStart, End: useStart + 1}, "use of moved value %q", "x").
		Label(Span{File: f.ID, Start: moveStart, End: moveStart + len("sink x")}, "value moved here").
		Label(Span{}, "ignored zero span").
		Note("consider cloning before moving")

	if !bag.HasErrors() {
		t.Fatal("expected HasErrors() == true")
	}
	if bag.HasWarnings() {
		t.Fatal("expected HasWarnings() == false")
	}
	if got := bag.ErrorCount(); got != 1 {
		t.Fatalf("ErrorCount() = %d, want 1", got)
	}
	if len(bag.Diags[0].Labels) != 1 {
		t.Fatalf("expected 1 label (zero span ignored), got %d", len(bag.Diags[0].Labels))
	}

	out := bag.Format(fs)
	for _, want := range []string{
		`main.aster:4:12: error: use of moved value "x"`,
		`main.aster:3:13: note: value moved here`,
		`------`,
		`note: consider cloning before moving`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("Format output missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "ignored zero span") {
		t.Errorf("zero span label should not appear:\n%s", out)
	}
}

func TestWarningsVsErrors(t *testing.T) {
	fs := NewFileSet()
	src := "import \"std/fmt\"\nfn main() {\n    let unused = 1\n}\n"
	f := fs.AddFile("main.aster", []byte(src))

	var bag Bag
	bag.Warn(Span{File: f.ID, Start: 0, End: len(`import "std/fmt"`)}, "unused import %q", "std/fmt")
	bag.Warn(Span{File: f.ID, Start: strings.Index(src, "let unused"), End: strings.Index(src, "let unused") + len("let unused = 1")}, "unused variable %q", "unused")

	if bag.HasErrors() {
		t.Fatal("warnings should not make HasErrors() true")
	}
	if !bag.HasWarnings() {
		t.Fatal("expected HasWarnings() == true")
	}
	if got := bag.ErrorCount(); got != 0 {
		t.Fatalf("ErrorCount() = %d, want 0", got)
	}

	warns := bag.FormatWarnings(fs)
	if !strings.Contains(warns, `main.aster:1:1: warning: unused import "std/fmt"`) {
		t.Errorf("missing import warning:\n%s", warns)
	}
	if !strings.Contains(warns, `main.aster:3:5: warning: unused variable "unused"`) {
		t.Errorf("missing variable warning:\n%s", warns)
	}

	bag.Add(Span{File: f.ID, Start: 0, End: 6}, "some error")
	if !bag.HasErrors() || bag.ErrorCount() != 1 {
		t.Fatalf("expected 1 error, got %d", bag.ErrorCount())
	}
	if strings.Contains(bag.FormatWarnings(fs), "some error") {
		t.Errorf("FormatWarnings should exclude errors:\n%s", bag.FormatWarnings(fs))
	}
}
