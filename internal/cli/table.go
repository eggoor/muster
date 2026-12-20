package cli

import (
	"io"
	"text/tabwriter"
)

// newTable returns a writer that aligns tab-separated human output into
// columns two spaces apart. Call Flush after the last row.
func newTable(w io.Writer) *tabwriter.Writer {
	return tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
}
