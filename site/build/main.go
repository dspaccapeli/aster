// Command build makes the website, https://dspaccapeli.github.io/aster/, in one folder and checks its links.
//
// Usage (from the repository root):
//
//	go run ./site/build                      # into _site/
//	go run ./site/build -o /tmp/site
//	go run ./site/build -serve :8000         # then serve it at http://localhost:8000/aster/, as GitHub Pages does
//
// It needs mdbook on PATH, the version that .github/workflows/pages.yml names.
//
//	_site/index.html, style.css    from site/
//	_site/aster-mascot.png         from docs/
//	_site/install.sh               the root install.sh
//	_site/book/                    site/book/, built by mdBook
//
// The book's reference pages include SPEC.md, std/README.md and docs/PRINCIPLES.md from where they are. Their links are
// relative to the repository, so the build points them at the page of the book or else at the file on GitHub.
package main

import (
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
)

const (
	siteURL = "https://dspaccapeli.github.io/aster/"
	repoURL = "https://github.com/dspaccapeli/aster/"
)

func main() {
	out := flag.String("o", "_site", "folder to write the site to; it is replaced")
	mdbook := flag.String("mdbook", "mdbook", "the mdBook program")
	serve := flag.String("serve", "", "address to serve the site on once it is built, such as :8000")
	flag.Parse()

	if err := build(".", *out, *mdbook); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	problems, err := checkSite(*out, ".")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	for _, p := range problems {
		fmt.Fprintln(os.Stderr, p)
	}
	if len(problems) > 0 {
		fmt.Fprintf(os.Stderr, "%d broken links\n", len(problems))
		os.Exit(1)
	}
	fmt.Printf("built %s, and its links work\n", *out)

	if *serve != "" {
		fmt.Printf("serving http://localhost%s/aster/\n", *serve)
		http.Handle("/aster/", http.StripPrefix("/aster/", http.FileServer(http.Dir(*out))))
		fmt.Fprintln(os.Stderr, http.ListenAndServe("localhost"+*serve, nil))
		os.Exit(1)
	}
}

// build makes the site of the repository at root in the folder out.
func build(root, out, mdbook string) error {
	if _, err := exec.LookPath(mdbook); err != nil {
		return fmt.Errorf("%w\nInstall mdBook: https://rust-lang.github.io/mdBook/guide/installation.html", err)
	}
	if err := clearSite(out); err != nil {
		return err
	}
	for from, to := range map[string]string{
		"site/index.html":       "index.html",
		"site/style.css":        "style.css",
		"docs/aster-mascot.png": "aster-mascot.png",
		"install.sh":            "install.sh",
	} {
		if err := copyFile(filepath.Join(root, from), filepath.Join(out, to)); err != nil {
			return err
		}
	}

	staged, err := os.MkdirTemp("", "aster-book-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(staged)
	if err := stageBook(root, staged); err != nil {
		return err
	}
	dest, err := filepath.Abs(filepath.Join(out, "book"))
	if err != nil {
		return err
	}
	cmd := exec.Command(mdbook, "build", "--dest-dir", dest, staged)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("mdbook build: %w", err)
	}
	return nil
}

// clearSite empties the folder out. It refuses one that holds something other than a site, such as a mistyped -o. The files
// it looks for are ones that only a build makes: site/ itself has a book folder too.
func clearSite(out string) error {
	entries, err := os.ReadDir(out)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if len(entries) > 0 {
		for _, built := range []string{"install.sh", "book/index.html"} {
			if _, err := os.Stat(filepath.Join(out, filepath.FromSlash(built))); err != nil {
				return fmt.Errorf("%s is not empty and holds no earlier build of the site", out)
			}
		}
	}
	for _, e := range entries {
		if err := os.RemoveAll(filepath.Join(out, e.Name())); err != nil {
			return err
		}
	}
	return os.MkdirAll(out, 0755)
}

// stageBook copies site/book to the folder staged, with the files that its pages include in place of those pages.
func stageBook(root, staged string) error {
	if err := os.CopyFS(staged, os.DirFS(filepath.Join(root, "site", "book"))); err != nil {
		return err
	}
	included, err := findIncludes(root)
	if err != nil {
		return err
	}
	for source, page := range included {
		text, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(source)))
		if err != nil {
			return err
		}
		expanded, err := rewriteLinks(string(text), source, page, included, root)
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(staged, "src", filepath.FromSlash(page)), []byte(expanded), 0644); err != nil {
			return err
		}
	}
	return copyFile(filepath.Join(root, "docs", "aster-mascot.png"), filepath.Join(staged, "theme", "favicon.png"))
}

func copyFile(from, to string) error {
	data, err := os.ReadFile(from)
	if err != nil {
		return err
	}
	return os.WriteFile(to, data, 0644)
}
