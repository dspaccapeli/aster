package main

import (
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"aster-lang/internal/diag"
	"aster-lang/internal/driver"
	"aster-lang/internal/query"
)

// queryVersion is the `version` of what `aster query --json` prints. It goes up when a field changes its meaning or goes away.
const queryVersion = 1

type queryJSON struct {
	OK          bool           `json:"ok"`
	Version     int            `json:"version"`
	Query       string         `json:"query"`
	Name        string         `json:"name"`
	Diagnostics []diag.Message `json:"diagnostics"`
	NotChecked  []string       `json:"not_checked,omitempty"`
	Candidates  []symbolJSON   `json:"candidates,omitempty"`

	Symbols      *[]symbolJSON     `json:"symbols,omitempty"`      // of symbol and exports
	Package      string            `json:"package,omitempty"`      // of exports
	Symbol       *symbolJSON       `json:"symbol,omitempty"`       // of references and capabilities
	References   *[]diag.Range     `json:"references,omitempty"`   // of references
	Capabilities *[]capabilityJSON `json:"capabilities,omitempty"` // of capabilities, and so are the next two
	Complete     *bool             `json:"complete,omitempty"`
	Unresolved   *[]unresolvedJSON `json:"unresolved,omitempty"`
}

type symbolJSON struct {
	Name      string     `json:"name"`
	Kind      query.Kind `json:"kind"`
	Package   string     `json:"package"`
	Pub       bool       `json:"pub"`
	Trait     string     `json:"trait,omitempty"`
	Signature string     `json:"signature"`
	diag.Range
}

type capabilityJSON struct {
	Name string   `json:"name"`
	Path []string `json:"path"`
	diag.Range
}

type unresolvedJSON struct {
	Function string `json:"function"`
	Message  string `json:"message"`
	diag.Range
}

func symbolsJSON(symbols []*query.Symbol) []symbolJSON {
	out := make([]symbolJSON, len(symbols)) // not nil, which would be null
	for i, s := range symbols {
		out[i] = symbolJSON{Name: s.Name, Kind: s.Kind, Package: s.Package, Pub: s.Pub, Trait: s.Trait, Signature: s.Signature, Range: s.At}
	}
	return out
}

var queryKinds = []string{"symbol", "references", "exports", "capabilities"}

func parseQueryArgs(args []string) (kind, name, target string, asJSON bool, err error) {
	var words []string
	for _, arg := range args {
		switch {
		case arg == "-h" || arg == "--help":
			return "", "", "", false, errShowHelp
		case arg == "--json":
			asJSON = true
		case strings.HasPrefix(arg, "-"):
			return "", "", "", false, fmt.Errorf("unknown flag %q for \"query\"", arg)
		default:
			words = append(words, arg)
		}
	}
	switch {
	case len(words) == 0 || !slices.Contains(queryKinds, words[0]):
		return "", "", "", false, fmt.Errorf("query needs one of %s", strings.Join(queryKinds, ", "))
	case len(words) == 1 || words[1] == "":
		return "", "", "", false, fmt.Errorf("query %s needs a name", words[0])
	case len(words) > 3:
		return "", "", "", false, fmt.Errorf("unexpected extra argument %q", words[3])
	}
	target = "./..."
	if len(words) == 3 {
		target = words[2]
	}
	return words[0], words[1], target, asJSON, nil
}

// runQueryCmd answers a question about the declarations in the packages of a directory.
func runQueryCmd(args []string, stdout, stderr io.Writer) int {
	kind, name, target, asJSON, err := parseQueryArgs(args)
	if err == errShowHelp {
		usage(stdout)
		return 0
	}
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 2
	}
	res := queryJSON{Version: queryVersion, Query: kind, Name: name}
	text, unchecked, err := answer(&res, target)

	msgs := unchecked.Errors
	var failure *query.Failure
	if errors.As(err, &failure) {
		msgs = append(msgs, diag.ErrorMessages(diag.WithCode(failure.Code, err))...)
		res.Candidates = symbolsJSON(failure.Candidates)
	} else {
		msgs = append(msgs, diag.ErrorMessages(err)...)
	}
	res.OK = len(msgs) == 0 && len(unchecked.Packages) == 0
	res.Diagnostics, res.NotChecked = diagnosticsJSON(msgs), unchecked.Packages
	if res.Complete != nil {
		*res.Complete = *res.Complete && res.OK
	}
	if asJSON {
		writeJSON(stdout, res)
	} else {
		fmt.Fprint(stdout, text)
		for _, m := range unchecked.Errors {
			fmt.Fprint(stderr, m.Rendered)
		}
		for _, p := range unchecked.Packages {
			fmt.Fprintf(stderr, "note: %s was not checked, since a package that it imports has errors\n", p)
		}
		if err != nil {
			fmt.Fprintf(stderr, "error: %v\n", err)
			if failure != nil {
				fmt.Fprint(stderr, symbolsText(failure.Candidates))
			}
		} else if !res.OK {
			fmt.Fprintln(stderr, "note: because of these errors, the answer may lack something")
		}
	}
	if !res.OK {
		return 1
	}
	return 0
}

// answer runs the query in res, and puts the answer there and in text.
func answer(res *queryJSON, target string) (text string, unchecked query.Unchecked, err error) {
	ws, err := driver.LoadWorkspace(target, driver.Options{})
	if err != nil {
		return "", unchecked, err
	}
	ix := query.New(ws)
	switch res.Query {
	case "symbol":
		var found []*query.Symbol
		if found, unchecked = ix.Symbols(res.Name); len(found) == 0 {
			err = query.NotFound(res.Name)
		}
		symbols := symbolsJSON(found)
		res.Symbols = &symbols
		return symbolsText(found), unchecked, err

	case "exports":
		var exported []*query.Symbol
		if res.Package, exported, unchecked, err = ix.Exports(res.Name); err != nil {
			return "", unchecked, err
		}
		symbols := symbolsJSON(exported)
		res.Symbols = &symbols
		if len(exported) == 0 && len(unchecked.Packages) == 0 {
			return res.Package + " exports nothing\n", unchecked, nil
		}
		return symbolsText(exported), unchecked, nil

	case "references":
		var sym *query.Symbol
		var uses []query.Use
		if sym, uses, unchecked, err = ix.References(res.Name); err != nil {
			return "", unchecked, err
		}
		places := make([]diag.Range, len(uses))
		var sb strings.Builder
		for i, u := range uses {
			places[i] = u.At
			fmt.Fprintf(&sb, "%s: %s\n", place(u.At), u.Line)
		}
		if len(uses) == 0 {
			fmt.Fprintf(&sb, "%s is not used\n", sym.Name)
		}
		res.Symbol, res.References = &symbolsJSON([]*query.Symbol{sym})[0], &places
		return sb.String(), unchecked, nil
	}

	caps, unchecked, err := ix.Capabilities(res.Name)
	if err != nil {
		return "", unchecked, err
	}
	found, unresolved := []capabilityJSON{}, []unresolvedJSON{}
	var sb strings.Builder
	if len(caps.Found) == 0 {
		fmt.Fprintf(&sb, "%s: no restricted capabilities found\n", caps.Of.Name)
	} else {
		fmt.Fprintf(&sb, "%s may use:\n", caps.Of.Name)
	}
	for _, c := range caps.Found {
		found = append(found, capabilityJSON{Name: c.Name, Path: c.Path, Range: c.At})
		fmt.Fprintf(&sb, "  %s: %s\n    %s\n", c.Name, strings.Join(c.Path, " -> "), place(c.At))
	}
	if len(caps.Unresolved) > 0 {
		fmt.Fprintf(&sb, "incomplete: it may use more, since these calls are not resolved:\n")
	}
	for _, u := range caps.Unresolved {
		unresolved = append(unresolved, unresolvedJSON{Function: u.In, Message: u.Text, Range: u.At})
		fmt.Fprintf(&sb, "  %s %s\n    %s\n", u.In, u.Text, place(u.At))
	}
	complete := len(unresolved) == 0
	res.Symbol = &symbolsJSON([]*query.Symbol{caps.Of})[0]
	res.Capabilities, res.Unresolved, res.Complete = &found, &unresolved, &complete
	return sb.String(), unchecked, nil
}

func place(r diag.Range) string {
	return fmt.Sprintf("%s:%d:%d", r.File, r.Start.Line, r.Start.Column)
}

// symbolsText shows each symbol on two lines: what it is and where.
func symbolsText(symbols []*query.Symbol) string {
	var sb strings.Builder
	for _, s := range symbols {
		fmt.Fprintf(&sb, "%s: %s %s\n    %s\n", place(s.At), s.Kind, s.Name, s.Signature)
	}
	return sb.String()
}
