package format

import (
	"bufio"
	"fmt"
	"io"
	"strings"

	"github.com/chimanjain/gomajor/internal/modpath"
	"github.com/chimanjain/gomajor/internal/sanitize"
	"github.com/chimanjain/gomajor/pkg/model"
	"github.com/fatih/color"
)

// SanitizeTerminalString strips ANSI escape sequences, ASCII control characters,
// and Unicode bidirectional / invisible formatting characters to prevent terminal injection.
func SanitizeTerminalString(s string) string {
	return sanitize.TerminalString(s)
}

func padWithLen(s string, vlen, w int) string {
	diff := w - vlen
	if diff <= 0 {
		return s
	}
	return s + strings.Repeat(" ", diff)
}

type formattedRow struct {
	cells [5]string
	vLens [4]int
}

var (
	tableHeader     = [5]string{"MODULE", "CURRENT", "MINOR", "MAJOR", "NEW PATH"}
	tableHeaderLens = [4]int{6, 7, 5, 5} // static display widths of MODULE, CURRENT, MINOR, MAJOR
)

// TextOptions configures terminal text output formatting.
type TextOptions struct {
	SingleMode   bool
	DisableMinor bool
	NoColor      bool
}

type palette struct {
	cyan       func(...any) string
	hiCyan     func(...any) string
	green      func(...any) string
	yellow     func(...any) string
	hiBlack    func(...any) string
	headerFunc func(...any) string
}

func newPalette(noColor bool) palette {
	mk := func(attrs ...color.Attribute) func(...any) string {
		c := color.New(attrs...)
		if noColor {
			c.DisableColor()
		}
		return c.SprintFunc()
	}
	return palette{
		cyan:       mk(color.FgCyan),
		hiCyan:     mk(color.FgHiCyan),
		green:      mk(color.FgGreen),
		yellow:     mk(color.FgYellow),
		hiBlack:    mk(color.FgHiBlack),
		headerFunc: mk(color.Bold, color.Underline),
	}
}

func buildFormattedRow(mod, current, minorVer string, hasMinor bool, majorVer, majorPath string, hasMajor bool) formattedRow {
	return buildFormattedRowWithPalette(newPalette(false), mod, current, minorVer, hasMinor, majorVer, majorPath, hasMajor)
}

func buildFormattedRowWithPalette(p palette, mod, current, minorVer string, hasMinor bool, majorVer, majorPath string, hasMajor bool) formattedRow {
	mod, modVLen := sanitize.AndVisualLen(mod)
	current, curVLen := sanitize.AndVisualLen(current)

	minor := "-"
	minorVLen := 1
	if hasMinor {
		sanitized, vLen := sanitize.AndVisualLen(minorVer)
		minor = p.green(sanitized)
		minorVLen = vLen
	}

	major, newPath := "-", "-"
	majorVLen := 1
	if hasMajor {
		sanitizedMaj, vLen := sanitize.AndVisualLen(majorVer)
		major = p.yellow(sanitizedMaj)
		majorVLen = vLen
		sanitizedPath, _ := sanitize.AndVisualLen(majorPath)
		newPath = p.hiBlack(sanitizedPath)
	}

	return formattedRow{
		cells: [5]string{p.cyan(mod), current, minor, major, newPath},
		vLens: [4]int{modVLen, curVLen, minorVLen, majorVLen},
	}
}

func renderTable(w io.Writer, indent string, rows []formattedRow) {
	renderTableWithPalette(w, newPalette(false), indent, rows)
}

func renderTableWithPalette(w io.Writer, p palette, indent string, rows []formattedRow) {
	if len(rows) == 0 {
		return
	}

	widths := tableHeaderLens
	for _, row := range rows {
		for col := range 4 {
			widths[col] = max(widths[col], row.vLens[col])
		}
	}
	for col := range 4 {
		widths[col] += 3
	}

	_, _ = fmt.Fprintf(
		w, "%s%s%s%s%s%s\n",
		indent,
		p.headerFunc(padWithLen(tableHeader[0], tableHeaderLens[0], widths[0])),
		p.headerFunc(padWithLen(tableHeader[1], tableHeaderLens[1], widths[1])),
		p.headerFunc(padWithLen(tableHeader[2], tableHeaderLens[2], widths[2])),
		p.headerFunc(padWithLen(tableHeader[3], tableHeaderLens[3], widths[3])),
		p.headerFunc(tableHeader[4]),
	)

	for _, row := range rows {
		_, _ = fmt.Fprintf(
			w, "%s%s%s%s%s%s\n",
			indent,
			padWithLen(row.cells[0], row.vLens[0], widths[0]),
			padWithLen(row.cells[1], row.vLens[1], widths[1]),
			padWithLen(row.cells[2], row.vLens[2], widths[2]),
			padWithLen(row.cells[3], row.vLens[3], widths[3]),
			row.cells[4],
		)
	}
}

func printDependencies(w io.Writer, p palette, indent string, deps []model.DependencyInfo, disableMinor bool) bool {
	var rows []formattedRow
	for _, dep := range deps {
		if dep.HasUpdate || dep.HasMinorUpdate {
			basePath := dep.BasePath
			if basePath == "" {
				basePath, _, _ = modpath.ParseModulePath(dep.Module)
			}
			rows = append(rows, buildFormattedRowWithPalette(p, basePath, dep.CurrentVersion, dep.LatestMinorVersion, dep.HasMinorUpdate, dep.LatestMajorVersion, dep.LatestMajorPath, dep.HasUpdate))
		}
	}

	if len(rows) == 0 {
		msg := "✔ All checked dependencies are up to date."
		if disableMinor {
			msg = "✔ All checked dependencies are on their latest major versions."
		}
		_, _ = fmt.Fprintln(w, p.green(indent+msg))
		return false
	}
	renderTableWithPalette(w, p, indent, rows)
	return true
}

// PrintTextResults renders formatted dependency results to w using global color settings.
func PrintTextResults(w io.Writer, results []model.SourceResult, singleMode bool, disableMinor bool) {
	PrintTextResultsWithOptions(w, results, TextOptions{
		SingleMode:   singleMode,
		DisableMinor: disableMinor,
	})
}

// PrintTextResultsWithOptions renders formatted dependency results to w with explicit options
// (avoiding mutation of the global color.NoColor setting).
func PrintTextResultsWithOptions(w io.Writer, results []model.SourceResult, opts TextOptions) {
	if w == nil {
		return
	}
	p := newPalette(opts.NoColor)
	bw := bufio.NewWriter(w)
	defer func() { _ = bw.Flush() }()

	for i, res := range results {
		if i > 0 {
			_, _ = fmt.Fprintln(bw)
		}

		indent := "  "
		if opts.SingleMode {
			indent = ""
		} else {
			source := SanitizeTerminalString(res.Source)
			sourceType := SanitizeTerminalString(string(res.SourceType))
			_, _ = fmt.Fprintf(bw, "%s (%s)\n", p.hiCyan(source), p.hiBlack(sourceType))
		}

		if len(res.Dependencies) == 0 {
			if opts.SingleMode {
				_, _ = fmt.Fprintln(bw, "No matching dependencies found in", SanitizeTerminalString(res.Source))
			} else {
				_, _ = fmt.Fprintln(bw, "  No matching dependencies found.")
			}
			continue
		}

		if printDependencies(bw, p, indent, res.Dependencies, opts.DisableMinor) && opts.SingleMode {
			_, _ = fmt.Fprintln(bw)
		}
	}
}

// PrintAnalysisHeader displays the analyzing dependencies banner using global color settings.
func PrintAnalysisHeader(w io.Writer, count int, checkAll bool, path string) {
	PrintAnalysisHeaderWithOptions(w, count, checkAll, path, false)
}

// PrintAnalysisHeaderWithOptions displays the analyzing dependencies banner with explicit color control.
func PrintAnalysisHeaderWithOptions(w io.Writer, count int, checkAll bool, path string, noColor bool) {
	if w == nil {
		return
	}
	p := newPalette(noColor)
	path = SanitizeTerminalString(path)
	scope := "direct dependencies"
	if checkAll {
		scope = "dependencies (direct and indirect)"
	}
	_, _ = fmt.Fprintf(w, "%s from %s...\n\n", p.hiCyan(fmt.Sprintf("Analyzing %d %s", count, scope)), p.hiBlack(path))
}
