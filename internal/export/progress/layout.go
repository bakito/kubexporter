package progress

import (
	"os"
	"strings"

	"github.com/mattn/go-runewidth"
	"golang.org/x/term"

	"github.com/bakito/kubexporter/internal/types"
)

const (
	// MainTitle is the label of the main progress bar.
	MainTitle = "Resources"
	// MinLabelWidth is the smallest width the label column is reduced to on narrow terminals.
	MinLabelWidth = 12
	// MinBarWidth is the smallest width of a progress bar.
	MinBarWidth = 10

	ellipsis = "…"
)

// LabelWidth is the display width needed to show the labels of all resources.
func LabelWidth(resources []*types.GroupResource) int {
	width := runewidth.StringWidth(MainTitle)
	for _, res := range resources {
		width = max(width, runewidth.StringWidth(res.GroupKind()))
	}
	return width
}

// FitLabelWidth reduces the wanted label width, so a row with the given fixed width
// (everything except the label and the bar) and a minimal bar fits into the terminal.
// A terminal width <= 0 means the width is unknown, the wanted width is used then.
func FitLabelWidth(wanted, terminalWidth, fixedWidth int) int {
	if terminalWidth <= 0 {
		return wanted
	}
	available := terminalWidth - fixedWidth - MinBarWidth
	return min(wanted, max(available, MinLabelWidth))
}

// Fit pads or truncates the value to exactly the given display width.
func Fit(value string, width int) string {
	if width <= 0 {
		return ""
	}
	if runewidth.StringWidth(value) > width {
		value = runewidth.Truncate(value, width, ellipsis)
	}
	return value + strings.Repeat(" ", max(width-runewidth.StringWidth(value), 0))
}

// TerminalWidth returns the width of the terminal stdout is attached to, or 0 if it is unknown.
func TerminalWidth() int {
	width, _, err := term.GetSize(int(os.Stdout.Fd()))
	if err != nil {
		return 0
	}
	return width
}
