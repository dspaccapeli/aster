package main

import (
	"fmt"
	"html"
	"io/fs"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

var include = regexp.MustCompile(`^\{\{#include ([^}:]+)\}\}\s*$`)

// findIncludes returns the pages of the book that are a file from elsewhere in the repository: from the path of the file
// to that of the page, relative to the book's src/. Such a page holds one line, {{#include ../path/to/file.md}}, which
// mdBook itself understands too.
func findIncludes(root string) (map[string]string, error) {
	src := filepath.Join(root, "site", "book", "src")
	included := map[string]string{}
	err := filepath.WalkDir(src, func(file string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || filepath.Ext(file) != ".md" {
			return err
		}
		text, err := os.ReadFile(file)
		if err != nil {
			return err
		}
		m := include.FindSubmatch(text)
		if m == nil {
			return nil
		}
		source, err := filepath.Rel(root, filepath.Join(filepath.Dir(file), string(m[1])))
		if err != nil {
			return err
		}
		page, err := filepath.Rel(src, file)
		if err != nil {
			return err
		}
		included[filepath.ToSlash(source)] = filepath.ToSlash(page)
		return nil
	})
	return included, err
}

// codeOrLink matches inline code, so that what looks like a link in it is left alone, or the target of a link.
var codeOrLink = regexp.MustCompile("`[^`]*`|\\]\\([^)\\s]+\\)")

// rewriteLinks makes the text of the file source work as the given page of the book. A link to a file that is a page of
// the book leads there, and one to any other file leads to GitHub.
func rewriteLinks(text, source, page string, included map[string]string, root string) (string, error) {
	var bad error
	link := func(target string) string {
		if strings.HasPrefix(target, "#") || strings.Contains(target, "://") {
			return target
		}
		file, anchor, _ := strings.Cut(target, "#")
		if anchor != "" {
			anchor = "#" + anchor
		}
		file = path.Join(path.Dir(source), file)
		if to, ok := included[file]; ok {
			rel, err := filepath.Rel(filepath.FromSlash(path.Dir(page)), filepath.FromSlash(to))
			if err != nil {
				bad = err
			}
			return filepath.ToSlash(rel) + anchor
		}
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(file))); err != nil {
			bad = fmt.Errorf("%s links to %s, which does not exist", source, target)
		}
		return repoURL + "blob/master/" + file + anchor // GitHub sends a folder on to tree/
	}

	lines := strings.Split(text, "\n")
	fenced := false
	for i, line := range lines {
		if info, ok := strings.CutPrefix(strings.TrimSpace(line), "```"); ok {
			// The files say sway for GitHub, which has it. The web page only has rust.
			if !fenced && info == "sway" {
				lines[i] = strings.Replace(line, "sway", "rust", 1)
			}
			fenced = !fenced
			continue
		}
		if fenced {
			continue
		}
		lines[i] = codeOrLink.ReplaceAllStringFunc(line, func(m string) string {
			if m[0] == '`' {
				return m
			}
			return "](" + link(m[2:len(m)-1]) + ")"
		})
	}
	return strings.Join(lines, "\n"), bad
}

var (
	notMarkup = regexp.MustCompile(`(?s)<!--.*?-->|<wbr>|(<script\b[^>]*>).*?</script>`)
	linkAttr  = regexp.MustCompile(`\s(?:href|src)="([^"]*)"`)
	idAttr    = regexp.MustCompile(`\sid="([^"]*)"`)
	ownURL    = regexp.MustCompile(regexp.QuoteMeta(siteURL) + `[^\s"'<>|]*`)
)

// checkSite returns the links in the site's pages that lead nowhere: to a file, or a place in a page, that the site does
// not have, or to a file on GitHub that is not in the repository at root. It does not use the network, so it leaves out
// links to other sites. A link that starts with / is an error too, since the site is not at the root of its domain.
func checkSite(site, root string) ([]string, error) {
	pages := map[string]string{} // by path, relative to the site
	ids := map[string]map[string]bool{}
	err := filepath.WalkDir(site, func(file string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || filepath.Ext(file) != ".html" {
			return err
		}
		data, err := os.ReadFile(file)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(site, file)
		if err != nil {
			return err
		}
		page := filepath.ToSlash(rel)
		pages[page] = notMarkup.ReplaceAllString(string(data), "$1")
		ids[page] = map[string]bool{}
		for _, m := range idAttr.FindAllStringSubmatch(pages[page], -1) {
			ids[page][html.UnescapeString(m[1])] = true
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	exists := func(file string) bool {
		_, err := os.Stat(file)
		return err == nil
	}
	check := func(page, link string) string {
		if own, ok := strings.CutPrefix(link, siteURL); ok {
			page, link = "index.html", own // the homepage's install command, for one
			if link == "" {
				return ""
			}
		}
		if inRepo, ok := strings.CutPrefix(link, repoURL); ok {
			for _, view := range []string{"blob/master/", "tree/master/"} {
				if file, ok := strings.CutPrefix(inRepo, view); ok {
					file, _, _ = strings.Cut(file, "#")
					if !exists(filepath.Join(root, filepath.FromSlash(file))) {
						return "is not in the repository"
					}
				}
			}
			return ""
		}
		u, err := url.Parse(link)
		if err != nil {
			return err.Error()
		}
		if u.Scheme != "" || u.Host != "" {
			return ""
		}
		if strings.HasPrefix(u.Path, "/") {
			return "starts at the root of the domain, and the site is below /aster/"
		}
		target := page
		if u.Path != "" {
			target = path.Join(path.Dir(page), u.Path)
			if target == ".." || strings.HasPrefix(target, "../") {
				return "leads out of the site"
			}
			if strings.HasSuffix(u.Path, "/") {
				target = path.Join(target, "index.html")
			}
			if !exists(filepath.Join(site, filepath.FromSlash(target))) {
				return "does not exist"
			}
		}
		if u.Fragment != "" && ids[target] != nil && !ids[target][u.Fragment] {
			return "leads to a place that the page does not have"
		}
		return ""
	}

	var problems []string
	for page, text := range pages {
		seen := map[string]bool{}
		links := ownURL.FindAllString(text, -1)
		for _, m := range linkAttr.FindAllStringSubmatch(text, -1) {
			links = append(links, m[1])
		}
		for _, link := range links {
			link = html.UnescapeString(link)
			if seen[link] {
				continue
			}
			seen[link] = true
			if problem := check(page, link); problem != "" {
				problems = append(problems, fmt.Sprintf("%s: %s %s", page, link, problem))
			}
		}
	}
	sort.Strings(problems)
	return problems, nil
}
