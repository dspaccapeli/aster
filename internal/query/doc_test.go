package query

import (
	"os"
	"path/filepath"
	"testing"

	"aster-lang/internal/driver"
)

// `aster doc` reads interfaces and `aster query exports` the source. They have the same names for all of std.
func TestDocHasAllExports(t *testing.T) {
	opts := driver.Options{GlobalCacheDir: t.TempDir()}
	std, err := filepath.Abs("../../std")
	if err != nil {
		t.Fatal(err)
	}
	ws, err := driver.LoadWorkspace(std+"/...", opts)
	if err != nil {
		t.Fatal(err)
	}
	ix := New(ws)
	entries, err := os.ReadDir(std)
	if err != nil {
		t.Fatal(err)
	}
	checked := 0
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		name, exported, _, err := ix.Exports("std/" + e.Name())
		if err != nil {
			t.Fatal(err)
		}
		iface, _, err := driver.LoadInterface(name, opts)
		if err != nil {
			t.Fatal(err)
		}
		doc := NewDoc(name, iface)
		for _, s := range exported {
			if _, err := doc.Symbol(s.Name[len(name)+1:]); err != nil {
				t.Error(err)
			}
			checked++
		}
	}
	if checked < 200 {
		t.Errorf("only %d names in std", checked)
	}
}
