package pkg

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestParseManifest(t *testing.T) {
	src := `
# Example manifest
name = "myapp"
allow_unsafe = [
    "@aster/task",
    "@aster/net",
]
allow_fs = ["@acme/cfg"]
allow_os = [
    "@acme/runner",
]
link = [
    "sqlite3 >= 3.40",
    "gtk+-3.0",
    { name = "openssl >= 3.0, < 4", headers = [
        "openssl/crypto.h", "openssl/ssl.h", # both are required
    ]
    },
    { name = "rx", path = "native/libs" },
]

[deps]
"@aster/task" = { git = "https://example.com/task.git", tag = "v0.1.0" }
"@aster/net"  = { git = "https://example.com/net.git", rev = "abc1234" }
"@alice/json" = { url = "https://example.com/json-1.0.tar.gz" }
"@local/util" = { path = "../util" }
`
	m, err := ParseManifest([]byte(src), "/proj")
	if err != nil {
		t.Fatalf("ParseManifest: %v", err)
	}
	if m.Name != "myapp" {
		t.Fatalf("Name = %q, want myapp", m.Name)
	}
	if len(m.AllowUnsafe) != 2 || m.AllowUnsafe[0] != "@aster/task" || m.AllowUnsafe[1] != "@aster/net" {
		t.Fatalf("AllowUnsafe = %v", m.AllowUnsafe)
	}
	if !reflect.DeepEqual(m.AllowFS, []string{"@acme/cfg"}) {
		t.Fatalf("AllowFS = %v", m.AllowFS)
	}
	if !reflect.DeepEqual(m.AllowOS, []string{"@acme/runner"}) {
		t.Fatalf("AllowOS = %v", m.AllowOS)
	}
	want := []CLibrary{
		{Name: "sqlite3", MinVersion: "3.40"},
		{Name: "gtk+-3.0"},
		{Name: "openssl", MinVersion: "3.0", BelowVersion: "4", Headers: []string{"openssl/crypto.h", "openssl/ssl.h"}},
		{Name: "rx", Path: "native/libs"},
	}
	if !reflect.DeepEqual(m.Link, want) {
		t.Fatalf("Link = %#v", m.Link)
	}
	if got := m.Deps["@aster/task"]; got.Git != "https://example.com/task.git" || got.Tag != "v0.1.0" {
		t.Fatalf("@aster/task = %+v", got)
	}
	if got := m.Deps["@aster/net"]; got.Rev != "abc1234" {
		t.Fatalf("@aster/net = %+v", got)
	}
	if got := m.Deps["@alice/json"]; got.URL != "https://example.com/json-1.0.tar.gz" {
		t.Fatalf("@alice/json = %+v", got)
	}
	if got := m.Deps["@local/util"]; got.Path != "../util" {
		t.Fatalf("@local/util = %+v", got)
	}
}

func TestParseManifestErrors(t *testing.T) {
	cases := []struct {
		name string
		src  string
		want string
	}{
		{"unscoped dep", "[deps]\n\"foo\" = { path = \"../foo\" }\n", "must start with '@'"},
		{"bad dep segment", "[deps]\n\"@org/..\" = { path = \"../foo\" }\n", "invalid scoped dependency"},
		{"git without ref", "[deps]\n\"@a/b\" = { git = \"https://x\" }\n", "must specify tag or rev"},
		{"git tag and rev", "[deps]\n\"@a/b\" = { git = \"https://x\", tag = \"v1\", rev = \"abc\" }\n", "cannot specify both"},
		{"multiple sources", "[deps]\n\"@a/b\" = { path = \"x\", url = \"https://x\" }\n", "exactly one"},
		{"unknown section", "[other]\nname = \"x\"\n", "unknown section"},
		{"link with -l", "link = [\"-lz\"]\n", "invalid C library"},
		{"link with a path", "link = [\"lib/z\"]\n", "invalid C library"},
		{"link with a linker option", "link = [\"z,-e,main\"]\n", "invalid C library"},
		{"link without the version", "link = [\"z >=\"]\n", "invalid C library"},
		{"link with another operator", "link = [\"z = 2\"]\n", "invalid C library"},
		{"link with two minimums", "link = [\"z >= 1, >= 2\"]\n", "invalid C library"},
		{"link with a trailing comma", "link = [\"z >= 1,\"]\n", "invalid C library"},
		{"top-level headers", `headers = ["x.h"]`, "unknown key"},
		{"absolute header", `link = [{ name = "x", headers = ["/etc/x.h"] }]`, "invalid C header"},
		{"header with more C", `link = [{ name = "x", headers = ["x.h>"] }]`, "invalid C header"},
		{"empty link name", "link = [\"\"]\n", "invalid C library"},
		{"missing library name", `link = [{ headers = ["x.h"] }]`, "name"},
		{"missing headers", `link = [{ name = "x" }]`, "headers"},
		{"unterminated link array", `link = [{ name = "x", headers = ["x.h"] }`, "unterminated array"},
		{"unsafe library name", `link = [{ name = "-lx", headers = ["x.h"] }]`, "invalid C library"},
		{"unsafe library header", `link = [{ name = "x", headers = ["../x.h"] }]`, "invalid C header"},
		{"empty override", `link = [{ name = "x", headers = [] }]`, "headers"},
		{"invalid header list", `link = [{ name = "x", headers = "x.h" }]`, "array"},
		{"library path out of the package", `link = [{ name = "x", path = "../x" }]`, "invalid directory"},
		{"absolute library path", `link = [{ name = "x", path = "/x" }]`, "invalid directory"},
		{"library path without quotes", `link = [{ name = "x", path = native }]`, "path"},
		{"headers of a library in the package", `link = [{ name = "x", path = "native", headers = ["x.h"] }]`, "beside its .aster files"},
		{"version of a library in the package", `link = [{ name = "x >= 1", path = "native" }]`, "cannot have version limits"},
		{"unknown link field", `link = [{ name = "x", header = ["x.h"] }]`, "unknown"},
		{"duplicate link field", `link = [{ name = "x", name = "y", headers = ["x.h"] }]`, "duplicate"},
		{"bad allow_unsafe", "allow_unsafe = [\"std/io\"]\n", "must start with '@'"},
		{"bad allow_fs", "allow_fs = [\"std/fs\"]\n", "must start with '@'"},
		{"bad allow_os", "allow_os = [\"@org/..\"]\n", "invalid scoped dependency"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseManifest([]byte(tc.src), "/proj")
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("want error containing %q, got %v", tc.want, err)
			}
		})
	}
}

// An entry with several mistakes gives the same error each time, whatever order Go's maps come in.
func TestParseManifestErrorIsStable(t *testing.T) {
	cases := []struct{ name, src, want string }{
		{"link", `link = [{ name = "z", foo = "a", bar = "b" }]`, `unknown link field "bar"`},
		{"dependency values", "[deps]\n\"@a/b\" = { path = 1, git = 2, tag = 3 }\n", "git: expected quoted string"},
		{"dependency fields", "[deps]\n\"@a/b\" = { foo = \"x\", bar = \"y\" }\n", `unknown dependency field "bar"`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for range 100 {
				_, err := ParseManifest([]byte(tc.src), "/proj")
				if err == nil || !strings.Contains(err.Error(), tc.want) {
					t.Fatalf("want error containing %q, got %v", tc.want, err)
				}
			}
		})
	}
}

func TestLockfileRoundTrip(t *testing.T) {
	lf := &Lockfile{
		Packages: map[string]LockedDep{
			"@z/pkg": {Source: "url+https://example.com/z.tar.gz", SHA256: "deadbeef"},
			"@a/pkg": {Source: "git+https://example.com/a.git#v1.0.0", Rev: "123456", SHA256: "cafebabe"},
		},
	}
	encoded := FormatLockfile(lf)
	got, err := ParseLockfile(encoded)
	if err != nil {
		t.Fatalf("ParseLockfile: %v", err)
	}
	if len(got.Packages) != 2 || got.Packages["@a/pkg"] != lf.Packages["@a/pkg"] || got.Packages["@z/pkg"] != lf.Packages["@z/pkg"] {
		t.Fatalf("round-trip mismatch:\ngot:  %+v\nwant: %+v", got.Packages, lf.Packages)
	}
}

func TestSplitScopedImport(t *testing.T) {
	dep, sub, ok := SplitScopedImport("@aster/task")
	if !ok || dep != "@aster/task" || sub != "" {
		t.Fatalf("got (%q, %q, %v)", dep, sub, ok)
	}
	dep, sub, ok = SplitScopedImport("@aster/task/sched/queue")
	if !ok || dep != "@aster/task" || sub != "sched/queue" {
		t.Fatalf("got (%q, %q, %v)", dep, sub, ok)
	}
	for _, bad := range []string{"std/io", "@onlyorg", "@org/pkg/../escape", "@org//pkg"} {
		if _, _, ok := SplitScopedImport(bad); ok {
			t.Fatalf("expected %q to be rejected", bad)
		}
	}
}

// Everything a dependency can use counts, wherever it is.
func TestHashDirCoversAllFiles(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "native", "vendor"), 0755); err != nil {
		t.Fatal(err)
	}
	seen := make(map[string]string)
	check := func(change string) {
		t.Helper()
		h, err := HashDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		if other, dup := seen[h]; dup {
			t.Fatalf("the hash is the same after %q and %q", other, change)
		}
		seen[h] = change
	}
	check("nothing")
	lib, link := filepath.Join(dir, "native", "vendor", "libx.a"), filepath.Join(dir, "liby.a")
	for _, text := range []string{"one", "two"} {
		if err := os.WriteFile(lib, []byte(text), 0644); err != nil {
			t.Fatal(err)
		}
		check("writing " + text)
	}
	for _, target := range []string{"native/vendor/libx.a", "elsewhere"} {
		_ = os.Remove(link)
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
		check("linking to " + target)
	}
}

func TestHashDirIgnoresVCSAndCache(t *testing.T) {
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "lib.aster"), []byte("pub fn f() -> i32 { return 1 }\n"), 0644)
	h1, err := HashDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	_ = os.MkdirAll(filepath.Join(dir, ".git"), 0755)
	_ = os.WriteFile(filepath.Join(dir, ".git", "HEAD"), []byte("ref: refs/heads/main\n"), 0644)
	_ = os.MkdirAll(filepath.Join(dir, ".aster-cache"), 0755)
	_ = os.WriteFile(filepath.Join(dir, ".aster-cache", "junk"), []byte("x"), 0644)
	h2, err := HashDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if h1 != h2 {
		t.Fatalf("HashDir changed after adding ignored dirs: %s != %s", h1, h2)
	}
}
