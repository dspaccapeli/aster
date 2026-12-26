package trace

import (
	"bytes"
	"os"
	"testing"
)

func TestPrintEdgeCases(t *testing.T) {
	var buf bytes.Buffer
	if err := Print(&buf, []string{"prog", "main.aster:1", "."}); err == nil {
		t.Fatal("expected error for too few args")
	}
	if err := Print(&buf, []string{"prog", "main.aster:1", ".", "..."}); err != nil {
		t.Fatalf("ellipsis without addresses: unexpected error: %v", err)
	}
	if buf.Len() != 0 {
		t.Fatalf("expected no output, got %q", buf.String())
	}

	// Running Print against a binary without aster_trace_with (this test binary) must not panic or emit output.
	// On Linux the Go test binary may have no ELF symbol section, in which case Print returns an error instead of nil.
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	_ = Print(&buf, []string{self, "main.aster:1", ".", "1000", "2000"})
	if buf.Len() != 0 {
		t.Fatalf("expected no output for missing anchor, got %q", buf.String())
	}
}
