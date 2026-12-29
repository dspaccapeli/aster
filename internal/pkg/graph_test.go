package pkg

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestSourceName(t *testing.T) {
	dir := t.TempDir()
	file := func(name, text string) {
		t.Helper()
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0644); err != nil {
			t.Fatal(err)
		}
	}
	const empty = "fn f() {}\n"
	file("aster/std/aster.pkg", "")
	file("aster/std/core/core.aster", empty)
	file("aster/std/vec/vec.aster", empty)
	file("project/aster.pkg", "[deps]\n\"@acme/near\" = { path = \"../near\" }\n")
	file("project/main.aster", empty)
	file("project/tools/gen/main.aster", "import \"tools/util\"\nimport \"@acme/near/sub\"\nimport \"@acme/copied\"\nimport \"std/vec\"\n"+empty)
	file("project/tools/util/util.aster", empty)
	file("project/vendor/@acme/copied/copied.aster", empty)
	file("near/sub/sub.aster", empty)
	file("loose/app/main.aster", "import \"util\"\n"+empty)
	file("loose/util/util.aster", empty)
	manifest, err := LoadManifest(filepath.Join(dir, "project"))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		what, root, entry, file string
		manifest                *Manifest
		want                    []string // of the project and its dependencies, without what they import from std
	}{
		{"a package in a project", "project/tools", "gen", "", manifest,
			[]string{"@acme/copied/copied.aster", "@acme/near/sub/sub.aster", "tools/gen/main.aster", "tools/util/util.aster"}},
		{"a project that is one package", "", "project", "", manifest, []string{"main.aster"}},
		{"packages without a project", "loose", "app", "", nil, []string{"app/main.aster", "util/util.aster"}},
		{"a file without a project", "loose", "app", "loose/app/main.aster", nil, []string{"main.aster", "util/util.aster"}},
		{"a file in a project", "project/tools", "gen", "project/tools/gen/main.aster", manifest,
			[]string{"@acme/copied/copied.aster", "@acme/near/sub/sub.aster", "tools/gen/main.aster", "tools/util/util.aster"}},
		{"a package of std", "aster/std", "vec", "", nil, nil},
	} {
		opts := DiscoverOptions{RootDir: filepath.Join(dir, tc.root), StdDir: filepath.Join(dir, "aster", "std"), EntryPkg: tc.entry, Manifest: tc.manifest}
		if tc.file != "" {
			opts.EntryFile = filepath.Join(dir, tc.file)
		}
		pkgs, err := DiscoverWithOptions(opts)
		if err != nil {
			t.Errorf("%s: %v", tc.what, err)
			continue
		}
		var got, std []string
		for _, p := range pkgs {
			for _, f := range p.Files {
				if name := p.SourceName(f); strings.HasPrefix(name, "std/") {
					std = append(std, name)
				} else {
					got = append(got, name)
				}
			}
		}
		slices.Sort(got)
		if !slices.Equal(got, tc.want) {
			t.Errorf("%s: got %q, want %q", tc.what, got, tc.want)
		}
		if !slices.Contains(std, "std/core/core.aster") || tc.entry == "vec" && !slices.Contains(std, "std/vec/vec.aster") {
			t.Errorf("%s: std has %q", tc.what, std)
		}
	}
}
