package tui

import (
	"fmt"
	"image/color"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/dustin/go-humanize"
	"github.com/mattn/go-runewidth"

	"github.com/bakito/kubexporter/internal/export/progress"
	"github.com/bakito/kubexporter/internal/types"
)

const (
	// defaultWidth and defaultHeight are used as long as the size of the terminal is not known.
	defaultWidth  = 100
	defaultHeight = 30

	// headLines are the lines above the panes: title, info, main progress and totals.
	headLines = 4
	// footLines is the line with the keys.
	footLines = 1
	// minTableLines is the smallest size of the table of kinds: title, header and some rows.
	minTableLines = 5
	// detailLines is the number of lines of the details pane, without its title.
	detailLines = 4
	// minFlexWidth is the smallest width of the group and the kind column.
	minFlexWidth = 14

	separator = " · "
	margin    = " "

	// the markers of a row of the table of kinds.
	markerNone     = "  "
	markerSelected = "> "
	markerExcluded = "⊘ "
)

// paneLayout is the vertical layout of the view.
type paneLayout struct {
	// workers is true if the rows of the workers are shown.
	workers bool
	// details is the number of lines of the details pane, 0 if it is hidden.
	details int
	// tableRows is the number of kinds shown at once.
	tableRows int
}

// panes calculates the vertical layout. On small terminals the workers and the details
// are hidden in favor of the table of kinds.
func (m *model) panes() paneLayout {
	available := m.height - headLines - footLines
	var l paneLayout

	// the workers are only of interest while the export is running
	workerLines := 1 + len(m.workers)
	if m.phase == phaseExporting && len(m.workers) > 0 && available-workerLines >= minTableLines {
		l.workers = true
		available -= workerLines
	}
	if available-(1+detailLines) >= minTableLines+3 {
		l.details = detailLines
		available -= 1 + detailLines
	}
	// the title and the header of the table
	l.tableRows = max(available-2, 1)
	return l
}

func (m *model) tableRows() int {
	return m.panes().tableRows
}

// layout adapts the view to the size of the terminal.
func (m *model) layout() {
	width := m.width - len(margin)
	m.wide = progress.IsWide(width)
	fixed := progress.FixedWidth(m.wide)
	m.labelWidth = progress.FitLabelWidth(m.maxLabelWidth, width, fixed)
	m.bar.SetWidth(max(width-fixed-m.labelWidth, progress.MinBarWidth))
	m.refresh()
}

func (m *model) View() tea.View {
	v := tea.NewView(m.render())
	v.AltScreen = true
	return v
}

// render renders the whole view: every line fits into the width of the terminal and the
// view never has more lines than the terminal.
func (m *model) render() string {
	l := m.panes()

	lines := []string{m.titleLine(), m.infoLine(), m.barRow(m.mainRow()), m.totalsLine()}
	if l.workers {
		lines = append(lines, m.section("Workers", ""))
		now := m.now()
		for _, w := range m.workers {
			lines = append(lines, m.barRow(w.Row(now)))
		}
	}
	if m.showHelp {
		lines = append(lines, m.section("Help", ""))
		lines = append(lines, fill(m.helpLines(), l.tableRows+1)...)
	} else {
		lines = append(lines, m.section(m.tableTitle()))
		lines = append(lines, m.table(l.tableRows)...)
	}
	if l.details > 0 {
		lines = append(lines, m.section("Details", ""))
		lines = append(lines, fill(m.details(l.details), l.details)...)
	}
	lines = append(lines, m.footer())

	for i, line := range lines {
		lines[i] = ansi.Truncate(line, m.width, "…")
	}
	if len(lines) > m.height && m.height > 0 {
		// very small terminal: keep the head and the footer
		lines = append(lines[:m.height-1], lines[len(lines)-1])
	}
	return strings.Join(lines, "\n")
}

// fill returns exactly n lines: the given ones, cut or filled up with empty lines.
func fill(lines []string, n int) []string {
	if len(lines) > n {
		return lines[:n]
	}
	for len(lines) < n {
		lines = append(lines, "")
	}
	return lines
}

// status describes the state of the export and the color of its badge.
func (m *model) status() (string, color.Color) {
	switch {
	case m.phase == phaseDone && m.canceled:
		return "canceled", m.styles.Warning
	case m.phase == phaseDone && m.err != nil:
		return "failed", m.styles.Red
	case m.phase == phaseDone && m.totals.errors > 0:
		return "done with errors", m.styles.Red
	case m.phase == phaseDone:
		return "done", m.styles.Green
	case m.cancelRequested || m.canceled:
		return "canceling", m.styles.Warning
	case m.phase == phasePostProcessing:
		return "post-processing", m.styles.Secondary
	default:
		return "exporting", m.styles.Primary
	}
}

// badge renders a text on a colored background.
func (m *model) badge(text string, background color.Color) string {
	return lipgloss.NewStyle().Bold(true).Foreground(m.styles.OnPrimary).Background(background).Render(" " + text + " ")
}

// fg is a style with the given text color.
func fg(c color.Color) lipgloss.Style {
	return lipgloss.NewStyle().Foreground(c)
}

// elapsedTime is the duration of the export.
func (m *model) elapsedTime() string {
	elapsed := m.elapsed
	if m.running() {
		elapsed = m.now().Sub(m.start)
	}
	return elapsed.Truncate(time.Second).String()
}

func (m *model) titleLine() string {
	left := margin + m.badge("kubexporter", m.styles.Primary)
	if m.info.Version != "" {
		left += " " + fg(m.styles.Secondary).Render(m.info.Version)
	}
	status, background := m.status()
	right := fg(m.styles.Accent).Bold(true).Render(m.elapsedTime()) + "  " + m.badge(status, background) + margin
	return spread(left, right, m.width)
}

// spread puts the left and the right part on both ends of a line of the given width.
func spread(left, right string, width int) string {
	gap := max(width-ansi.StringWidth(left)-ansi.StringWidth(right), 2)
	return left + strings.Repeat(" ", gap) + right
}

func (m *model) infoLine() string {
	parts := make([]string, 0, len(m.info.Fields))
	for _, f := range m.info.Fields {
		parts = append(parts, m.styles.Details.Render(f.Label)+" "+fg(m.styles.Accent).Render(f.Value))
	}
	return margin + strings.Join(parts, m.styles.Details.Render(separator))
}

// mainRow is the row of the main progress.
func (m *model) mainRow() progress.Row {
	elapsed := m.elapsed
	if m.running() {
		elapsed = m.now().Sub(m.start)
	}
	return progress.MainRow(elapsed, m.totals.done, len(m.kinds))
}

// barRow renders a progress row from the cells shared by all progress modes.
func (m *model) barRow(r progress.Row) string {
	return m.styles.Details.Render(r.ElapsedCell()) +
		r.LabelStyle(m.styles).Render(r.LabelCell(m.labelWidth)) +
		m.bar.ViewAs(r.Percent) +
		m.styles.Details.Render(r.DetailsCell(m.wide))
}

func (m *model) totalsLine() string {
	label := m.styles.Details.Render
	value := func(name, v string, c color.Color) string {
		return label(name) + " " + fg(c).Bold(true).Render(v)
	}
	parts := []string{
		value("resources", strconv.Itoa(m.totals.resources), m.styles.Green),
		value("size", humanize.Bytes(uint64(max(m.totals.size, 0))), m.styles.Secondary),
	}
	if m.info.PageSize > 0 {
		parts = append(parts, value("pages", strconv.Itoa(m.totals.pages), m.styles.Accent))
	}
	errColor := m.styles.Green
	if m.totals.errors > 0 {
		errColor = m.styles.Red
	}
	parts = append(parts, value("errors", strconv.Itoa(m.totals.errors), errColor))
	return margin + strings.Join(parts, label(separator))
}

// section renders the title line of a pane.
func (m *model) section(title, right string) string {
	rule := m.styles.Details.Render
	line := rule("─ ") + m.styles.Title.Render(title) + " "
	tail := ""
	if right != "" {
		tail = " " + fg(m.styles.Secondary).Render(right) + rule(" ──")
	}
	fillWidth := max(m.width-ansi.StringWidth(line)-ansi.StringWidth(tail), 0)
	return line + rule(strings.Repeat("─", fillWidth)) + tail
}

// tableTitle is the title of the table and the description of what it shows.
func (m *model) tableTitle() (title, right string) {
	title = fmt.Sprintf("Kinds %d/%d", m.totals.done, len(m.kinds))
	var opts []string
	if m.filter != "" || m.filtering {
		opts = append(opts, "filter: "+m.filter)
	}
	if m.errorsOnly {
		opts = append(opts, "errors only")
	}
	opts = append(opts, "sort: "+m.sort.String())
	if m.follow && m.phase == phaseExporting {
		opts = append(opts, "follow")
	}
	if n := m.excludedKinds(); n > 0 {
		opts = append(opts, fmt.Sprintf("%d excluded", n))
	}
	if len(m.visible) != len(m.kinds) {
		opts = append(opts, fmt.Sprintf("%d shown", len(m.visible)))
	}
	return title, strings.Join(opts, separator)
}

// column is a column of the table of kinds.
type column struct {
	title string
	width int
	right bool
	value func(k *kind) string
	// color is the color of the values, nil for the default color of the row.
	color color.Color
}

func (c column) cell(value string) string {
	if c.right {
		if w := runewidth.StringWidth(value); w < c.width {
			return strings.Repeat(" ", c.width-w) + value
		}
	}
	return progress.Fit(value, c.width)
}

// finished returns the value of a kind that is only known when the kind is finished.
func finished(value func(res types.GroupResource) string) func(k *kind) string {
	return func(k *kind) string {
		if k.state == stateQueued || k.state == stateActive || k.state == stateCanceled {
			return ""
		}
		return value(k.res)
	}
}

func stateLabel(s kindState) string {
	switch s {
	case stateActive:
		return "● active"
	case stateDone:
		return "✓ done"
	case stateError:
		return "✗ error"
	case stateCanceled:
		return "- canceled"
	default:
		return "· queued"
	}
}

// columns are the columns fitting into the width of the terminal. On narrow terminals
// the least important columns are dropped and the group and the kind are truncated.
func (m *model) columns() []column {
	group := column{title: "GROUP", color: m.styles.Secondary, value: func(k *kind) string { return k.res.APIGroup }}
	name := column{title: "KIND", value: func(k *kind) string { return k.res.APIResource.Kind }}
	state := column{title: "STATE", width: 10, value: func(k *kind) string { return stateLabel(k.state) }}

	// optional columns, the first ones are dropped last
	optional := []column{
		{title: "INST", width: 6, right: true, value: finished(func(r types.GroupResource) string {
			return strconv.Itoa(r.Instances)
		})},
		{title: "NS", width: 3, color: m.styles.Accent, value: func(k *kind) string {
			if k.res.APIResource.Namespaced {
				return "yes"
			}
			return ""
		}},
		{title: "EXPORTED", width: 8, right: true, color: m.styles.Green, value: finished(func(r types.GroupResource) string {
			return strconv.Itoa(r.ExportedInstances)
		})},
		{title: "SIZE", width: 8, right: true, color: m.styles.Secondary, value: finished(func(r types.GroupResource) string {
			return humanize.Bytes(uint64(max(r.ExportedSize, 0)))
		})},
		{title: "QUERY", width: 7, right: true, value: finished(func(r types.GroupResource) string {
			return types.FormatDuration(r.QueryDuration)
		})},
		{title: "EXPORT", width: 7, right: true, value: finished(func(r types.GroupResource) string {
			return types.FormatDuration(r.ExportDuration)
		})},
	}

	// the marker of the selected row, the margin and the gaps between the columns
	const marker, gap = 2, 2
	used := func(cols []column) int {
		w := len(margin) + marker + state.width + 2*gap
		for _, c := range cols {
			w += c.width + gap
		}
		return w
	}
	for len(optional) > 0 && used(optional)+2*minFlexWidth > m.width {
		optional = optional[:len(optional)-1]
	}

	// the group and the kind share the remaining width
	flex := max(m.width-used(optional), 2*minFlexWidth)
	maxGroup, maxKind := len(group.title), len(name.title)
	for _, k := range m.kinds {
		maxGroup = max(maxGroup, runewidth.StringWidth(k.res.APIGroup))
		maxKind = max(maxKind, runewidth.StringWidth(k.res.APIResource.Kind))
	}
	name.width = min(maxKind, max(flex*3/5, flex-maxGroup))
	group.width = max(min(maxGroup, flex-name.width), minFlexWidth/2)

	// the order of the columns as shown
	cols := []column{state, group, name}
	order := []string{"NS", "INST", "EXPORTED", "SIZE", "QUERY", "EXPORT"}
	for _, title := range order {
		for _, c := range optional {
			if c.title == title {
				cols = append(cols, c)
			}
		}
	}
	return cols
}

// table renders the header and the given number of rows of the table of kinds.
func (m *model) table(rows int) []string {
	cols := m.columns()

	header := margin + "  "
	var headerSb387 strings.Builder
	for i, c := range cols {
		if i > 0 {
			headerSb387.WriteString("  ")
		}
		headerSb387.WriteString(c.cell(c.title))
	}
	header += headerSb387.String()
	lines := []string{fg(m.styles.Accent).Bold(true).Render(header)}

	if len(m.visible) == 0 {
		lines = append(lines, margin+"  "+m.styles.Details.Render("no kinds match"))
		return fill(lines, rows+1)
	}

	end := min(m.offset+rows, len(m.visible))
	for i := m.offset; i < end; i++ {
		lines = append(lines, m.tableRow(cols, m.visible[i], i == m.cursor))
	}
	return fill(lines, rows+1)
}

// tableRow renders the row of a kind. The selected row is highlighted as a whole; in
// all other rows the state and the values have their own colors.
func (m *model) tableRow(cols []column, k *kind, selected bool) string {
	marker := markerNone
	switch {
	case k.excluded:
		marker = markerExcluded
	case selected:
		marker = markerSelected
	}
	if selected {
		line := margin + marker
		var lineSb412 strings.Builder
		for j, c := range cols {
			if j > 0 {
				lineSb412.WriteString("  ")
			}
			lineSb412.WriteString(c.cell(c.value(k)))
		}
		line += lineSb412.String()
		return lipgloss.NewStyle().Bold(true).
			Foreground(m.styles.OnPrimary).Background(m.styles.Primary).
			Render(progress.Fit(line, m.width))
	}

	base := m.rowStyle(k.state)
	// only finished kinds have colored values, the others are shown in the color of their state
	colored := k.state == stateDone
	if k.excluded {
		// excluded kinds are dimmed, except for their state
		base, colored = m.styles.Details, false
	}
	var sb strings.Builder
	sb.WriteString(margin + fg(m.styles.Warning).Render(marker))
	for j, c := range cols {
		if j > 0 {
			sb.WriteString("  ")
		}
		value := c.value(k)
		style := base
		switch {
		case j == 0:
			style = m.stateStyle(k.state)
		case colored && isZero(value):
			style = m.styles.Details
		case colored && c.color != nil:
			style = fg(c.color)
		}
		sb.WriteString(style.Render(c.cell(value)))
	}
	return sb.String()
}

// isZero reports whether the value is a zero count or size, which is shown dimmed.
func isZero(value string) bool {
	return value == "0" || value == "0 B"
}

// stateStyle is the style of the state of a kind.
func (m *model) stateStyle(s kindState) lipgloss.Style {
	switch s {
	case stateDone:
		return fg(m.styles.Green)
	case stateActive:
		return fg(m.styles.Primary).Bold(true)
	case stateError:
		return fg(m.styles.Red).Bold(true)
	case stateCanceled:
		return fg(m.styles.Warning)
	default:
		return m.styles.Details
	}
}

// rowStyle is the style of the values of a kind without an own color.
func (m *model) rowStyle(s kindState) lipgloss.Style {
	switch s {
	case stateError:
		return fg(m.styles.Red)
	case stateActive:
		return fg(m.styles.Accent)
	case stateQueued, stateCanceled:
		return m.styles.Details
	default:
		return lipgloss.NewStyle()
	}
}

// details describes the selected kind and shows the lines printed after the export.
func (m *model) details(lines int) []string {
	var out []string
	if m.err != nil && !m.canceled {
		out = append(out, margin+m.styles.Error.Render("failed: "+oneLine(m.err.Error())))
	}
	if k := m.selected(); k != nil {
		head := m.styles.Main.Render(k.res.GroupKind()) + " " +
			fg(m.styles.Secondary).Render(k.res.APIGroupVersion) +
			m.styles.Details.Render(separator) + m.stateStyle(k.state).Render(stateLabel(k.state))
		if k.excluded {
			head += m.styles.Details.Render(
				separator,
			) + fg(
				m.styles.Warning,
			).Render(markerExcluded+"excluded in the config file")
		}
		out = append(out, margin+head)
		if k.state == stateError {
			// a long error is continued on the next line
			for _, part := range wrap(oneLine(k.res.Error), m.width-2*len(margin), 2) {
				out = append(out, margin+m.styles.Error.Render(part))
			}
		}
	}
	if m.notice != "" {
		style := fg(m.styles.Warning)
		if m.noticeErr {
			style = m.styles.Error
		}
		// the result of the last action is always shown
		out = append(out[:min(len(out), lines-1)], margin+style.Render(oneLine(m.notice)))
	}
	// the most recent lines printed after the export fill the remaining lines
	if free := lines - len(out); free > 0 && len(m.logs) > 0 {
		for _, l := range m.logs[max(len(m.logs)-free, 0):] {
			out = append(out, margin+m.logLine(l))
		}
	}
	return out
}

// oneLine replaces all whitespace, including line breaks, by single spaces.
func oneLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// wrap splits the text into at most maxLines lines of the given width; the rest is truncated.
func wrap(text string, width, maxLines int) []string {
	if width <= 0 {
		return nil
	}
	var lines []string
	for text != "" && len(lines) < maxLines {
		if len(lines) == maxLines-1 {
			lines = append(lines, runewidth.Truncate(text, width, "…"))
			break
		}
		part := runewidth.Truncate(text, width, "")
		lines = append(lines, part)
		text = strings.TrimPrefix(text, part)
	}
	return lines
}

// logLine colors a line printed after the export by its leading mark.
func (m *model) logLine(line string) string {
	switch {
	case strings.HasPrefix(line, "✓"):
		return fg(m.styles.Green).Render("✓") + strings.TrimPrefix(line, "✓")
	case strings.HasPrefix(line, "!"):
		return fg(m.styles.Red).Render(line)
	default:
		return m.styles.Details.Render(line)
	}
}

// keyHint renders a key and what it does.
func (m *model) keyHint(key, text string) string {
	return fg(m.styles.Accent).Bold(true).Render(key) + " " + m.styles.Details.Render(text)
}

func (m *model) footer() string {
	sep := m.styles.Details.Render(separator)
	switch {
	case m.filtering:
		return margin + fg(m.styles.Accent).Bold(true).Render("filter: ") + m.filter + fg(m.styles.Accent).Render("█") +
			"  " + m.keyHint("enter", "apply") + sep + m.keyHint("esc", "clear")
	case m.confirmCancel:
		return margin + m.badge("cancel the export?", m.styles.Warning) + " " +
			m.keyHint("y", "yes") + sep + m.keyHint("any other key", "no")
	}
	keys := []string{
		m.keyHint("↑/↓", "move"), m.keyHint("/", "filter"), m.keyHint("s", "sort"),
		m.keyHint("e", "errors only"), m.keyHint("f", "follow"), m.keyHint("?", "help"),
	}
	if m.info.Excluder != nil {
		if k := m.selected(); k != nil && k.excluded {
			keys = append(keys, m.keyHint("x", "include"))
		} else {
			keys = append(keys, m.keyHint("x", "exclude"))
		}
	}
	switch {
	case !m.running():
		keys = append(keys, m.keyHint("q", "close"))
	case m.cancelRequested:
		keys = append(keys, m.keyHint("ctrl+c", "close"))
	default:
		keys = append(keys, m.keyHint("q", "cancel"))
	}
	return margin + strings.Join(keys, sep)
}

// excludeHelp describes the key excluding a kind.
func (m *model) excludeHelp() string {
	if m.info.Excluder == nil {
		return "exclude the kind in the config file (needs a config file: --config or " + types.EnvConfig + ")"
	}
	return "exclude the kind in the config file from the next export on / include it again"
}

// helpLines describes all keys.
func (m *model) helpLines() []string {
	keys := [][2]string{
		{"↑/↓  j/k", "move the selection"},
		{"pgup/pgdn", "move a page"},
		{"g/G", "first / last kind"},
		{"/", "filter by group or kind (enter apply, esc clear)"},
		{"s", "change the order: kind, state, instances, size, duration"},
		{"e", "show only kinds with errors"},
		{"f", "follow the kinds being exported"},
		{"x", m.excludeHelp()},
		{"q", "cancel the export; close the view when it is done"},
		{"ctrl+c", "cancel the export immediately"},
		{"any key", "close this help"},
	}
	lines := make([]string, 0, len(keys))
	for _, k := range keys {
		lines = append(lines, margin+fg(m.styles.Accent).Bold(true).Render(progress.Fit(k[0], 14))+"  "+k[1])
	}
	return lines
}
