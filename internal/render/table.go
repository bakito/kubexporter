package render

import (
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/mattn/go-runewidth"
)

// columnGap is the number of spaces separating two columns.
const columnGap = 2

// Style renders a line of the table, e.g. to colorize it.
type Style func(string) string

type row struct {
	cols  []string
	style Style
}

// Tbl represents a kubectl-style table builder.
type Tbl struct {
	w      io.Writer
	header []string
	rows   []row
	footer []string

	rightAligned []int
	headerStyle  Style
	footerStyle  Style
	footerRule   string
}

// Table creates a new kubectl-style table writing to stdout.
// Use Header(), Append(), Footer(), and Render() to build and output the table.
func Table() *Tbl {
	return TableTo(os.Stdout)
}

// TableTo creates a new kubectl-style table writing to the given writer.
func TableTo(w io.Writer) *Tbl {
	return &Tbl{w: w}
}

// Header sets the table header columns. All strings are converted to uppercase.
func (t *Tbl) Header(cols ...string) {
	upper := make([]string, len(cols))
	for i, c := range cols {
		upper[i] = strings.ToUpper(c)
	}
	t.header = upper
}

// Append adds a row to the table.
func (t *Tbl) Append(cols ...string) {
	t.rows = append(t.rows, row{cols: cols})
}

// AppendStyled adds a row to the table, which is rendered with the given style.
func (t *Tbl) AppendStyled(style Style, cols ...string) {
	t.rows = append(t.rows, row{cols: cols, style: style})
}

// Footer sets the table footer row.
func (t *Tbl) Footer(cols ...string) {
	t.footer = cols
}

// AlignRight right aligns the columns with the given indexes, e.g. for numeric values.
func (t *Tbl) AlignRight(cols ...int) {
	t.rightAligned = append(t.rightAligned, cols...)
}

// HeaderStyle sets the style of the header line.
func (t *Tbl) HeaderStyle(style Style) {
	t.headerStyle = style
}

// FooterStyle sets the style of the footer line.
func (t *Tbl) FooterStyle(style Style) {
	t.footerStyle = style
}

// FooterRule separates the footer from the rows with a line of the given character.
func (t *Tbl) FooterRule(rule string) {
	t.footerRule = rule
}

// Render writes the table to the configured writer in kubectl style.
func (t *Tbl) Render() error {
	widths := t.columnWidths()

	var sb strings.Builder
	if t.header != nil {
		sb.WriteString(t.line(t.header, widths, t.headerStyle))
	}
	for _, r := range t.rows {
		sb.WriteString(t.line(r.cols, widths, r.style))
	}
	if t.footer != nil {
		if t.footerRule != "" {
			total := columnGap * max(len(widths)-1, 0)
			for _, w := range widths {
				total += w
			}
			sb.WriteString(strings.Repeat(t.footerRule, total) + "\n")
		}
		sb.WriteString(t.line(t.footer, widths, t.footerStyle))
	}

	_, err := fmt.Fprint(t.w, sb.String())
	return err
}

// columnWidths calculates the display width of every column.
func (t *Tbl) columnWidths() []int {
	var widths []int
	measure := func(cols []string) {
		for i, c := range cols {
			if i >= len(widths) {
				widths = append(widths, 0)
			}
			widths[i] = max(widths[i], runewidth.StringWidth(c))
		}
	}
	measure(t.header)
	for _, r := range t.rows {
		measure(r.cols)
	}
	measure(t.footer)
	return widths
}

// line renders a single line with aligned columns. Trailing spaces are omitted.
func (t *Tbl) line(cols []string, widths []int, style Style) string {
	var sb strings.Builder
	for i, c := range cols {
		pad := strings.Repeat(" ", max(widths[i]-runewidth.StringWidth(c), 0))
		if slices.Contains(t.rightAligned, i) {
			sb.WriteString(pad + c)
		} else {
			sb.WriteString(c + pad)
		}
		if i < len(cols)-1 {
			sb.WriteString(strings.Repeat(" ", columnGap))
		}
	}
	line := strings.TrimRight(sb.String(), " ")
	if style != nil && line != "" {
		line = style(line)
	}
	return line + "\n"
}
