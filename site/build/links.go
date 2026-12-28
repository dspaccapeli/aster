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

// included has the files from elsewhere in the repository that are pages of the book. SUMMARY.md lists them under
// reference/, where stageBook writes them.
var included = map[string]string{
	"SPEC.md":            "spec.md",
	"docs/JSON.md":       "json.md",
	"std/README.md":      "std.md",
	"docs/PRINCIPLES.md": "principles.md",
}

// codeOrLink matches inline code, so that what looks like a link in it is left alone, or the target of a link.
var codeOrLink = regexp.MustCompile("`[^`]*`|\\]\\([^)\\s]+\\)")

// rewriteLinks makes the text of an included file work as a page of the book. A link to a file that is a page of the book
// leads there, and one to any other file leads to GitHub, where checkSite checks that it exists.
func rewriteLinks(text, source string) string {
	link := func(target string) string {
		if strings.HasPrefix(target, "#") || strings.Contains(target, "://") {
			return target
		}
		file, anchor, _ := strings.Cut(target, "#")
		if anchor != "" {
			anchor = "#" + anchor
		}
		file = path.Join(path.Dir(source), file)
		if page, ok := included[file]; ok {
			return page + anchor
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
	return strings.Join(lines, "\n")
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
