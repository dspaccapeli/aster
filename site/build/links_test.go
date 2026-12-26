package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const repoRoot = "../.."

func TestRewriteLinks(t *testing.T) {
	included := map[string]string{"SPEC.md": "reference/spec.md", "std/README.md": "reference/std.md"}
	for _, c := range []struct{ name, source, text, want string }{
		{"a page of the book", "SPEC.md", "[std](std/README.md)", "[std](std.md)"},
		{"a place in one", "std/README.md", "[C](../SPEC.md#72-calling-c)", "[C](spec.md#72-calling-c)"},
		{"another file", "std/README.md", "[ci](../install.sh)", "[ci](" + repoURL + "blob/master/install.sh)"},
		{"the same page", "SPEC.md", "[x](#decisions)", "[x](#decisions)"},
		{"another site", "SPEC.md", "[x](https://example.com/a.md)", "[x](https://example.com/a.md)"},
		{"two on a line", "SPEC.md", "[a](SPEC.md) [b](std/README.md)", "[a](spec.md) [b](std.md)"},
		{"inline code", "SPEC.md", "`borrow [i: usize](self)`", "`borrow [i: usize](self)`"},
		{"a code block", "SPEC.md", "```sway\nf[i](x)\n```\n[a](SPEC.md)", "```rust\nf[i](x)\n```\n[a](spec.md)"},
	} {
		got, err := rewriteLinks(c.text, c.source, "reference/page.md", included, repoRoot)
		if err != nil || got != c.want {
			t.Errorf("%s: got %q, %v; want %q", c.name, got, err, c.want)
		}
	}
	if _, err := rewriteLinks("[x](no/such.md)", "SPEC.md", "reference/spec.md", included, repoRoot); err == nil {
		t.Error("a link to a file that does not exist is accepted")
	}
}

// The files that the book includes are found, and their links lead somewhere.
func TestStageBook(t *testing.T) {
	staged := t.TempDir()
	if err := stageBook(repoRoot, staged); err != nil {
		t.Fatal(err)
	}
	for page, heading := range map[string]string{
		"std.md": "# Standard library", "spec.md": "# Aster", "principles.md": "# Aster: Principles",
	} {
		text, err := os.ReadFile(filepath.Join(staged, "src", "reference", page))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(string(text), heading) {
			t.Errorf("reference/%s does not have the file that it includes", page)
		}
	}
}

// Only an earlier build is deleted, and not the source of the site, which has a book folder as well.
func TestClearSite(t *testing.T) {
	source := t.TempDir()
	if err := os.CopyFS(source, os.DirFS(filepath.Join(repoRoot, "site"))); err != nil {
		t.Fatal(err)
	}
	if err := clearSite(source); err == nil {
		t.Error("the source of the site is accepted as an earlier build")
	}
	for _, file := range []string{"index.html", "book/book.toml", "build/main.go"} {
		if _, err := os.Stat(filepath.Join(source, filepath.FromSlash(file))); err != nil {
			t.Errorf("the source of the site lost a file: %v", err)
		}
	}

	built := filepath.Join(t.TempDir(), "_site")
	if err := clearSite(built); err != nil {
		t.Fatalf("a folder that does not exist yet: %v", err)
	}
	if err := os.Mkdir(filepath.Join(built, "book"), 0755); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{"install.sh", "book/index.html"} {
		if err := os.WriteFile(filepath.Join(built, filepath.FromSlash(file)), nil, 0644); err != nil {
			t.Fatal(err)
		}
	}
	if err := clearSite(built); err != nil {
		t.Fatalf("an earlier build: %v", err)
	}
	if left, err := os.ReadDir(built); err != nil || len(left) > 0 {
		t.Errorf("an earlier build is not emptied: %v, %v", left, err)
	}
}

func TestCheckSite(t *testing.T) {
	site := t.TempDir()
	for name, text := range map[string]string{
		"install.sh": "",
		"index.html": `<h1 id="top">Aster</h1> <img src="gone.png"> <a href="book/page.html#here">ok</a> <a href="book/">ok</a>
			<a href="book/page.html#gone">x</a> <a href="/book/page.html">x</a> <a href="../up.html">x</a> <a href="#top">ok</a>
			<a href="https://example.com/">not checked</a> <code>curl ` + siteURL + `install.sh | sh</code> ` + siteURL + `gone.sh
			<a href="` + repoURL + `blob/master/SPEC.md#x">ok</a> <a href="` + repoURL + `tree/master/gone">x</a>`,
		"book/index.html": `<script>const s = '<a href="gone-in-script.html">'</script><!-- <a href="gone-in-comment.html"> -->`,
		"book/page.html":  `<h2 id="here">Here</h2> <a href="../index.html">ok</a>`,
	} {
		path := filepath.Join(site, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0644); err != nil {
			t.Fatal(err)
		}
	}
	got, err := checkSite(site, repoRoot)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"index.html: ../up.html leads out of the site",
		"index.html: /book/page.html starts at the root of the domain, and the site is below /aster/",
		"index.html: book/page.html#gone leads to a place that the page does not have",
		"index.html: gone.png does not exist",
		"index.html: " + siteURL + "gone.sh does not exist",
		"index.html: " + repoURL + "tree/master/gone is not in the repository",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("got:\n%s\n\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}
