package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"aster-lang/internal/diag"
	"aster-lang/internal/driver"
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
	path, symbol := splitDocName(name)
	iface, pkgName, err := driver.LoadInterface(path, driver.Options{})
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

// splitDocName splits std/vec.Vec.push into the package and the name in it, which starts after the first dot of the path's
// last part. A directory that starts with a dot or slash can have dots.
func splitDocName(name string) (path, symbol string) {
	if strings.HasPrefix(name, ".") || filepath.IsAbs(name) {
		if info, err := os.Stat(name); err == nil && info.IsDir() {
			return name, ""
		}
	}
	slash := strings.LastIndex(name, "/") + 1
	last, symbol, _ := strings.Cut(name[slash:], ".")
	return name[:slash] + last, symbol
}
