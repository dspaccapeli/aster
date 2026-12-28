package driver

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"aster-lang/internal/diag"
)

func TestFailureKind(t *testing.T) {
	t.Parallel()
	fallbackErr := errors.New("exit status 1")
	cases := []struct {
		name string
		out  string
		err  error
		want string
	}{
		{
			name: "simple panic",
			out:  "panic at app/main.aster:42: division by zero\n",
			err:  fallbackErr,
			want: "app/main.aster:42",
		},
		{
			name: "property is false",
			out:  "panic at std/test/property.aster:88: the property is false\n  in app/prop_test.aster:12\n",
			err:  fallbackErr,
			want: "false",
		},
		{
			name: "panic with user caller line",
			out:  "panic at app/helper.aster:10: index out of bounds\n  in app/main.aster:25\n",
			err:  fallbackErr,
			want: "app/main.aster:25",
		},
		{
			name: "panic with std caller line",
			out:  "panic at app/main.aster:14: unwrap on None\n  in std/core/option.aster:33\n",
			err:  fallbackErr,
			want: "app/main.aster:14 in std/core/option.aster:33",
		},
		{
			name: "panic with dependency caller line",
			out:  "panic at app/main.aster:14: bad input\n  in @dep/lib.aster:7\n",
			err:  fallbackErr,
			want: "app/main.aster:14 in @dep/lib.aster:7",
		},
		{
			name: "multiple panics uses last",
			out:  "panic at a.aster:1: first\nlog line\npanic at b.aster:99: second\n",
			err:  fallbackErr,
			want: "b.aster:99",
		},
		{
			name: "multiple in lines uses last",
			out:  "panic at a.aster:1: boom\n  in mid.aster:2\n  in leaf.aster:3\n",
			err:  fallbackErr,
			want: "leaf.aster:3",
		},
		{
			name: "panic path with colons",
			out:  `panic at C:\src\main.aster:12: key: 99: bad value` + "\n",
			err:  fallbackErr,
			want: `C:\src\main.aster:12`,
		},
		{
			name: "panic line with non-digit colon before real line",
			out:  "panic at a:bc: d:7: oops\n",
			err:  fallbackErr,
			want: "a:bc: d:7",
		},
		{
			name: "asan summary",
			out:  "==1234==ERROR: AddressSanitizer: heap-use-after-free\nSUMMARY: AddressSanitizer: heap-use-after-free /tmp/a.c:12 in f\n",
			err:  fallbackErr,
			want: "SUMMARY: AddressSanitizer: heap-use-after-free",
		},
		{
			name: "ubsan summary",
			out:  "SUMMARY: UndefinedBehaviorSanitizer: signed-integer-overflow main.c:5:10\n",
			err:  fallbackErr,
			want: "SUMMARY: UndefinedBehaviorSanitizer: signed-integer-overflow",
		},
		{
			name: "multiple summaries uses first",
			out:  "SUMMARY: ThreadSanitizer: data race a.c:1\nSUMMARY: ThreadSanitizer: lock-order-inversion b.c:2\n",
			err:  fallbackErr,
			want: "SUMMARY: ThreadSanitizer: data",
		},
		{
			name: "malformed summary falls back to err",
			out:  "SUMMARY: AddressSanitizer:  double-space\nSUMMARY: onlyone\n  SUMMARY: indented ok\n",
			err:  fallbackErr,
			want: "exit status 1",
		},
		{
			name: "no panic or summary falls back to err",
			out:  "segmentation fault\n",
			err:  errors.New("signal: segmentation fault"),
			want: "signal: segmentation fault",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := failureKind(tc.out, tc.err); got != tc.want {
				t.Errorf("failureKind() = %q, want %q", got, tc.want)
			}
		})
	}
}

// withSiblingHint relies on structured UndefinedNames rather than regex-parsing diagnostic text,
// so rewording a diagnostic message never breaks the sibling-file note.
func TestWithSiblingHintIgnoresDiagnosticWording(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	src := filepath.Join(dir, "main.aster")
	sib := filepath.Join(dir, "other.aster")
	if err := os.WriteFile(src, []byte("fn main() -> i32 { return helper() }\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sib, []byte("fn helper() -> i32 { return 0 }\n"), 0644); err != nil {
		t.Fatal(err)
	}

	err := withSiblingHint(src, &checkError{
		err:       &diag.Error{Messages: []diag.Message{{Text: "completely reworded", Rendered: "completely reworded diagnostic text\n"}}},
		undefined: []string{"helper"},
	})
	if err == nil || !strings.Contains(err.Error(), `note: "helper" is declared in`) || !strings.Contains(err.Error(), sib) {
		t.Fatalf("expected sibling hint note despite custom wording, got: %v", err)
	}

	plain := errors.New(`main.aster:1:1: error: undefined identifier "helper"`)
	if got := withSiblingHint(src, plain); got != plain {
		t.Fatalf("expected plain error without checkError metadata to pass through unchanged, got: %v", got)
	}
}
