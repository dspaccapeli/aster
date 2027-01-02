package tests

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// TestStdReadmeCoversAllPackages verifies that every std/* package directory is documented in std/README.md
// and that std/README.md does not document removed std/* packages.
func TestStdReadmeCoversAllPackages(t *testing.T) {
	entries, err := os.ReadDir("../std")
	if err != nil {
		t.Fatalf("read std/: %v", err)
	}
	readmeBytes, err := os.ReadFile("../std/README.md")
	if err != nil {
		t.Fatalf("read std/README.md: %v", err)
	}
	readme := string(readmeBytes)

	headingRe := regexp.MustCompile("(?m)^## `std/([a-z0-9_]+)`\\s*$")
	documented := make(map[string]bool)
	for _, m := range headingRe.FindAllStringSubmatch(readme, -1) {
		documented[m[1]] = true
	}

	dirs := make(map[string]bool)
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		name := e.Name()
		dirs[name] = true
		if !documented[name] {
			t.Errorf("std/%s is missing a '## `std/%s`' section in std/README.md", name, name)
		}
	}

	for name := range documented {
		if !dirs[name] {
			t.Errorf("std/README.md documents std/%s, but directory std/%s does not exist", name, name)
		}
	}
}
