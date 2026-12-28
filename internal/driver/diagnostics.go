package driver

import (
	"fmt"
	"io"
	"slices"
	"strings"

	"aster-lang/internal/diag"
)

// Diagnostics collects warnings from all packages in one command.
type Diagnostics struct {
	warnings []diag.Report
}

func (opts Options) reportWarnings(warnings []diag.Report) {
	if opts.Diagnostics != nil {
		opts.Diagnostics.warnings = append(opts.Diagnostics.warnings, warnings...)
	}
	if opts.WarnWriter != nil && len(warnings) > 0 {
		_, _ = io.WriteString(opts.WarnWriter, diag.FormatReports(warnings))
	}
}

// Print emits compiler warnings and errors in one source-ordered stream,
// followed by any command error or hint that has no source location.
func (d *Diagnostics) Print(w io.Writer, err error) {
	if failure, ok := err.(*checkError); ok {
		_, _ = io.WriteString(w, diag.FormatReports(slices.Concat(d.warnings, failure.reports)))
		if failure.hint != "" {
			fmt.Fprintln(w, failure.hint)
		}
		return
	}
	_, _ = io.WriteString(w, diag.FormatReports(d.warnings))
	if err != nil {
		fmt.Fprintln(w, strings.TrimRight(err.Error(), "\n"))
	}
}
