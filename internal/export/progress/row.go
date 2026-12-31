package progress

import (
	"fmt"
	"math"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
)

// The cells of a progress row. All progress modes showing bars render their rows from
// these cells, so they look and behave the same:
//
//	elapsed icon label  bar  percent  counters  page
const (
	IconMain     = "📦"
	IconSearch   = "🔍"
	IconExport   = "👷"
	IconDone     = "✅"
	IconError    = "❗"
	IconCanceled = "🛑"
	// iconNone is the placeholder of a row without an icon; all icons occupy two cells.
	iconNone = "  "

	// LabelIdle is the label of a worker that is not exporting a kind.
	LabelIdle = "idle"

	// WideTerminal is the terminal width the page column is shown from.
	WideTerminal = 100

	elapsedWidth  = 7
	percentWidth  = 4
	countersWidth = 11
	pageWidth     = 9

	// viewIndent is the indentation of the header and the summary line.
	viewIndent = "  "
)

// FixedWidth is the width of all cells of a row except the label and the bar.
func FixedWidth(wide bool) int {
	// elapsed, space, icon, space, <label>, 2 spaces, <bar>, 2 spaces, percent, 2 spaces, counters
	width := elapsedWidth + 1 + 2 + 1 + 2 + 2 + percentWidth + 2 + countersWidth
	if wide {
		width += 2 + pageWidth
	}
	return width
}

// IsWide reports whether the page column is shown for the given terminal width.
// An unknown width (<= 0) is considered wide.
func IsWide(terminalWidth int) bool {
	return terminalWidth <= 0 || terminalWidth >= WideTerminal
}

// Row is a single line of the progress view.
type Row struct {
	// Elapsed is only shown if it is >= 0.
	Elapsed time.Duration
	Icon    string
	Label   string
	// Main is true for the row of the main progress.
	Main bool
	// Idle is true for the row of a worker that is not exporting a kind.
	Idle     bool
	Percent  float64
	Counters string
	Page     string
}

// ElapsedCell is the leading elapsed time cell including its separator.
func (r Row) ElapsedCell() string {
	elapsed := ""
	if r.Elapsed >= 0 {
		elapsed = r.Elapsed.Truncate(time.Second).String()
	}
	return fmt.Sprintf("%*s ", elapsedWidth, elapsed)
}

// LabelCell is the icon and the label, fitted to the given label width, including its separator.
func (r Row) LabelCell(labelWidth int) string {
	icon := r.Icon
	if icon == "" {
		icon = iconNone
	}
	return icon + " " + Fit(r.Label, labelWidth) + "  "
}

// DetailsCell are the cells following the bar: percent, counters and, on wide terminals, the page.
func (r Row) DetailsCell(wide bool) string {
	percent := int(math.Floor(math.Max(math.Min(r.Percent, 1), 0) * 100))
	details := fmt.Sprintf("  %*d%%  %*s", percentWidth-1, percent, countersWidth, r.Counters)
	if wide {
		details += "  " + Fit(r.Page, pageWidth)
	}
	return details
}

// LabelStyle is the style of the label cell.
func (r Row) LabelStyle(st Styles) lipgloss.Style {
	switch {
	case r.Main:
		return st.Main
	case r.Idle:
		return st.Details
	default:
		return st.Label
	}
}

// MainRow is the row of the main progress.
func MainRow(elapsed time.Duration, done, total int) Row {
	percent := 1.0
	if total > 0 {
		percent = float64(min(done, total)) / float64(total)
	}
	return Row{
		Elapsed:  elapsed,
		Icon:     IconMain,
		Label:    MainTitle,
		Main:     true,
		Percent:  percent,
		Counters: fmt.Sprintf("%d/%d", done, total),
	}
}

// WorkerState is the state of the row of a worker. It is not safe for concurrent use.
type WorkerState struct {
	icon      string
	kind      string
	kindStart time.Time
	step      Step
	current   int
	// done is true if a step without a known total (search) is finished.
	done bool
}

// StartKind is called when the worker starts with a new kind.
func (w *WorkerState) StartKind(now time.Time) {
	w.kindStart = now
}

// Search starts the search step: its total is unknown, it is done as soon as the query returned.
func (w *WorkerState) Search(step Step) {
	w.icon = IconSearch
	w.kind = step.CurrentKind
	w.step = step
	w.step.Total = 0
	w.current = 0
	w.done = false
}

// Export starts the export step. If there is nothing to export, the finished search step is kept.
func (w *WorkerState) Export(step Step) {
	if step.Total <= 0 {
		w.done = true
		return
	}
	w.icon = IconExport
	w.kind = step.CurrentKind
	w.step = step
	w.current = 0
	w.done = false
}

// Add reports the progress of the current step.
func (w *WorkerState) Add(inc int) {
	if inc <= 0 {
		return
	}
	if w.step.Total <= 0 {
		w.done = true
		return
	}
	w.current = min(w.current+inc, w.step.Total)
}

// Idle reports whether the worker did not start with any kind yet.
func (w *WorkerState) Idle() bool {
	return w.icon == ""
}

// Percent is the progress of the current step (0 - 1).
func (w *WorkerState) Percent() float64 {
	switch {
	case w.done:
		return 1
	case w.step.Total <= 0:
		return 0
	default:
		return float64(w.current) / float64(w.step.Total)
	}
}

// Progress is the current and the total value of the step, as shown by a bar.
func (w *WorkerState) Progress() (current, total int) {
	switch {
	case w.Idle():
		return 0, 0
	case w.step.Total <= 0:
		if w.done {
			return 1, 1
		}
		return 0, 1
	default:
		return w.current, w.step.Total
	}
}

// Row is the row of the worker.
func (w *WorkerState) Row(now time.Time) Row {
	if w.Idle() {
		return Row{Elapsed: -1, Label: LabelIdle, Idle: true}
	}
	r := Row{
		Elapsed: now.Sub(w.kindStart),
		Icon:    w.icon,
		Label:   w.kind,
		Percent: w.Percent(),
	}
	if w.kindStart.IsZero() {
		r.Elapsed = -1
	}
	if w.step.Total > 0 {
		r.Counters = fmt.Sprintf("%d/%d", w.current, w.step.Total)
	}
	if w.step.PageSize > 0 && w.step.CurrentPage > 0 {
		r.Page = fmt.Sprintf("page %d", w.step.CurrentPage)
	}
	return r
}

// Header is the line above the bars: the title, the errors and, while the export is
// running, the hint how to cancel it.
func Header(st Styles, errors int, running bool) string {
	parts := []string{st.Title.Render("kubexporter")}
	if errors > 0 {
		parts = append(parts, st.Error.Render(IconError+" "+plural(errors, "error")))
	}
	if running {
		parts = append(parts, st.Details.Render("ctrl+c to cancel"))
	}
	return viewIndent + strings.Join(parts, "  ")
}

// Summary is the line replacing the rows of the workers as soon as the export is done.
func Summary(st Styles, done, total, errors int, canceled bool) string {
	switch {
	case canceled:
		return viewIndent + IconCanceled + " " + st.Error.Render(
			fmt.Sprintf("canceled after %d of %s", done, plural(total, "kind")))
	case errors > 0:
		return viewIndent + IconError + " " + st.Error.Render(
			fmt.Sprintf("%s exported, %d with errors", plural(total, "kind"), errors))
	default:
		return viewIndent + IconDone + " " + st.Success.Render(plural(total, "kind")+" exported")
	}
}

func plural(count int, noun string) string {
	if count == 1 {
		return fmt.Sprintf("%d %s", count, noun)
	}
	return fmt.Sprintf("%d %ss", count, noun)
}
