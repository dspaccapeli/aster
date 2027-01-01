package main

import (
	"fmt"
	"io"
	"strings"

	"aster-lang/internal/diag"
	"aster-lang/internal/driver"
)

// listVersion is the `version` of what `aster list --json` prints. It goes up when a field changes its meaning or goes away.
const listVersion = 1

type listJSON struct {
	OK          bool           `json:"ok"`
	Version     int            `json:"version"`
	Diagnostics []diag.Message `json:"diagnostics"`
	Projects    []projectJSON  `json:"projects"`
}

type projectJSON struct {
	Name         string           `json:"name,omitempty"`
	Dir          string           `json:"dir"`
	Complete     bool             `json:"complete"`
	Packages     []packageJSON    `json:"packages"`
	Dependencies []dependencyJSON `json:"dependencies"`
}

type packageJSON struct {
	Name        string   `json:"name"`
	Dir         string   `json:"dir"`
	File        string   `json:"file,omitempty"`
	Program     bool     `json:"program"`
	Tests       bool     `json:"tests"`
	Imports     []string `json:"imports"`
	TestImports []string `json:"test_imports"`
}

type dependencyJSON struct {
	Name       string                  `json:"name"`
	Source     string                  `json:"source,omitempty"`
	Vendored   bool                    `json:"vendored"`
	Dir        string                  `json:"dir,omitempty"`
	Packages   []dependencyPackageJSON `json:"packages"`
	Uses       []useJSON               `json:"uses"`
	Allowed    []string                `json:"allowed"`
	NotAllowed []string                `json:"not_allowed"`
	Unused     *[]string               `json:"unused,omitempty"` // only if the project is complete
}

type dependencyPackageJSON struct {
	Name    string   `json:"name"`
	Dir     string   `json:"dir"`
	Imports []string `json:"imports"`
}

type useJSON struct {
	Name   string `json:"name"`
	Reason string `json:"reason,omitempty"`
	diag.Range
}

// runListCmd shows the packages of a project, what they import, and what its dependencies use and may use.
func runListCmd(args []string, stdout, stderr io.Writer) int {
	target, asJSON := "", false
	for _, arg := range args {
		switch {
		case arg == "-h" || arg == "--help":
			usage(stdout)
			return 0
		case arg == "--json":
			asJSON = true
		case strings.HasPrefix(arg, "-"):
			fmt.Fprintf(stderr, "error: unknown flag %q for \"list\"\n", arg)
			return 2
		case target != "":
			fmt.Fprintf(stderr, "error: unexpected extra argument %q\n", arg)
			return 2
		default:
			target = arg
		}
	}
	if target == "" {
		target = "./..."
	}
	list, err := driver.List(target, driver.Options{})
	if err != nil {
		list = &driver.Listing{Errors: diag.ErrorMessages(err)}
	}
	ok := len(list.Errors) == 0
	if asJSON {
		writeJSON(stdout, listJSON{OK: ok, Version: listVersion, Diagnostics: diagnosticsJSON(list.Errors), Projects: projectsJSON(list.Projects)})
	} else {
		fmt.Fprint(stdout, listText(list.Projects))
		for _, m := range list.Errors {
			if m.Range == nil {
				fmt.Fprint(stderr, "error: ")
			}
			fmt.Fprint(stderr, m.Rendered)
		}
		if !ok && err == nil {
			fmt.Fprintln(stderr, "note: because of these errors, the list may lack something")
		}
	}
	if !ok {
		return 1
	}
	return 0
}

func projectsJSON(projects []*driver.ListedProject) []projectJSON {
	out := make([]projectJSON, len(projects)) // no list is nil, which would be null
	for i, p := range projects {
		out[i] = projectJSON{Name: p.Name, Dir: p.Dir, Complete: p.Complete, Packages: []packageJSON{}, Dependencies: []dependencyJSON{}}
		for _, q := range p.Packages {
			out[i].Packages = append(out[i].Packages, packageJSON{
				Name: q.Name, Dir: q.Dir, File: q.File, Program: q.Program, Tests: q.Tests,
				Imports: append([]string{}, q.Imports...), TestImports: append([]string{}, q.TestImports...),
			})
		}
		for _, d := range p.Dependencies {
			dep := dependencyJSON{
				Name: d.Name, Source: d.Source, Vendored: d.Vendored, Dir: d.Dir, Packages: []dependencyPackageJSON{}, Uses: []useJSON{},
				Allowed: append([]string{}, d.Allowed...), NotAllowed: append([]string{}, d.NotAllowed...),
			}
			for _, q := range d.Packages {
				dep.Packages = append(dep.Packages, dependencyPackageJSON{Name: q.Name, Dir: q.Dir, Imports: append([]string{}, q.Imports...)})
			}
			for _, u := range d.Uses {
				dep.Uses = append(dep.Uses, useJSON{Name: u.Name, Reason: u.Reason, Range: u.At})
			}
			if d.Unused != nil {
				dep.Unused = &d.Unused
			}
			out[i].Dependencies = append(out[i].Dependencies, dep)
		}
	}
	return out
}

func listText(projects []*driver.ListedProject) string {
	var sb strings.Builder
	line := func(label string, items []string) {
		if len(items) > 0 {
			fmt.Fprintf(&sb, "    %s %s\n", label, strings.Join(items, ", "))
		}
	}
	for i, p := range projects {
		if i > 0 {
			sb.WriteString("\n")
		}
		if p.Name != "" {
			fmt.Fprintf(&sb, "%s in %s\n", p.Name, p.Dir)
		} else {
			fmt.Fprintf(&sb, "%s\n", p.Dir)
		}
		if len(p.Packages) == 0 {
			sb.WriteString("  no packages\n")
		}
		for _, q := range p.Packages {
			var is []string
			if q.Program {
				is = append(is, "program")
			}
			if q.Tests {
				is = append(is, "tests")
			}
			fmt.Fprintf(&sb, "  %s%s\n", q.Name, inParens(is))
			line("imports", q.Imports)
			line("tests import", q.TestImports)
		}
		if len(p.Dependencies) > 0 {
			sb.WriteString("dependencies:\n")
		}
		for _, d := range p.Dependencies {
			var is []string
			if d.Source != "" {
				is = append(is, d.Source)
			}
			if d.Vendored {
				is = append(is, "vendored")
			}
			fmt.Fprintf(&sb, "  %s%s\n", d.Name, inParens(is))
			if len(d.Packages) == 0 && p.Complete {
				sb.WriteString("    not imported\n")
			}
			for _, q := range d.Packages {
				label := "imports"
				if q.Name != d.Name {
					label = q.Name + " imports"
				}
				line(label, q.Imports)
			}
			for _, u := range d.Uses {
				fmt.Fprintf(&sb, "    uses %s%s\n      %s\n", u.Name, inParens(nonEmpty(u.Reason)), place(u.At))
			}
			line("[allow] lists", d.Allowed)
			line("[allow] lacks", d.NotAllowed)
			line("[allow] lists without need", d.Unused)
		}
	}
	return sb.String()
}

func nonEmpty(s string) []string {
	if s == "" {
		return nil
	}
	return []string{s}
}

func inParens(items []string) string {
	if len(items) == 0 {
		return ""
	}
	return " (" + strings.Join(items, ", ") + ")"
}
