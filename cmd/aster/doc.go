package main

import (
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"

	"aster-lang/internal/diag"
	"aster-lang/internal/driver"
	"aster-lang/internal/pkg"
	"aster-lang/internal/query"
)

// runDocCmd prints the public API of a package, or of one thing in it.
func runDocCmd(args []string, stdout, stderr io.Writer) int {
	var name string
	for _, arg := range args {
		switch {
		case arg == "-h" || arg == "--help":
			usage(stdout)
			return 0
		case strings.HasPrefix(arg, "-"):
			fmt.Fprintf(stderr, "error: unknown flag %q for \"doc\"\n", arg)
			return 2
		case name != "":
			fmt.Fprintf(stderr, "error: unexpected extra argument %q\n", arg)
			return 2
		}
		name = arg
	}
	if name == "" {
		fmt.Fprintln(stderr, "error: doc needs a package, such as std/vec, or a name in one, such as std/vec.Vec.push")
		return 2
	}
	iface, pkgName, symbol, err := loadDocName(name)
	if err != nil {
		for _, m := range diag.ErrorMessages(err) {
			if m.Range == nil {
				fmt.Fprint(stderr, "error: ")
			}
			fmt.Fprint(stderr, m.Rendered)
		}
		return 1
	}
	doc := query.NewDoc(pkgName, iface)
	text := ""
	if symbol == "" {
		text = doc.Text()
	} else if text, err = doc.Symbol(symbol); err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	fmt.Fprint(stdout, text)
	return 0
}

// loadDocName tries the longest package path first. A resolved package's errors are reported
// directly, so a broken dotted package cannot be mistaken for a symbol in a shorter package.
func loadDocName(name string) (*pkg.Interface, string, string, error) {
	name = filepath.ToSlash(name)
	symbol := ""
	path := name
	slash := strings.LastIndexByte(name, '/') + 1
	for {
		iface, pkgName, err := driver.LoadInterface(path, driver.Options{})
		var missing *pkg.EntryPackageError
		last := path[slash:]
		if !errors.As(err, &missing) || last == "." || last == ".." {
			return iface, pkgName, symbol, err
		}
		dot := strings.LastIndexByte(last, '.') + slash
		if dot < slash || dot == 0 {
			return nil, "", "", err
		}
		path, symbol = name[:dot], name[dot+1:]
	}
}
