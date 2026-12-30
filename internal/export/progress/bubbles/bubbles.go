package bubbles

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	bp "charm.land/bubbles/v2/progress"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"

	"github.com/bakito/kubexporter/internal/export/progress"
	"github.com/bakito/kubexporter/internal/types"
)

const (
	padding  = 2
	maxWidth = 150
	// minWidth is the width of a progress bar as long as the terminal width is not known.
	minWidth = 20
	// iconWidth is the display width of the emoji icons.
	iconWidth = 2
	// countersWidth is the width of the current / total column.
	countersWidth = 11
	// pageWidth is the width of the page column, which is only shown on wide terminals.
	pageWidth = 9
	// wideTerminal is the terminal width the page column is shown from.
	wideTerminal = 100

	labelIdle = "idle"

	iconMain     = "📦"
	iconSearch   = "🔍"
	iconExport   = "👷"
	iconDone     = "✅"
	iconError    = "❗"
	iconCanceled = "🛑"
	// iconNone is the placeholder of a row without an icon.
	iconNone = "  "
)

// NewProgress creates a new bubbles based progress. The cancel function is called when the
// user cancels the export from within the progress view.
func NewProgress(ctx context.Context, resources []*types.GroupResource, cancel progress.Canceler) progress.Progress {
	p := newBubblesProgress(resources)
	p.ctx = ctx
	p.model.cancel = cancel
	return p
}

func newBubblesProgress(resources []*types.GroupResource) *bubblesProgress {
	// bubbletea adapts the colors to the capabilities of the terminal itself
	styles := progress.NewStyles(colorprofile.TrueColor)
	labelWidth := progress.LabelWidth(resources)
	m := &model{
		resources:     len(resources),
		styles:        styles,
		mainProgress:  newProgressModel(styles),
		maxLabelWidth: labelWidth,
		labelWidth:    labelWidth,
		wide:          true,
		start:         time.Now(),
	}
	return &bubblesProgress{
		model: m,
		// the program is created up front, so messages can be sent before Run() is called
		// Signals are handled by the export itself: it cancels its context, which finishes
		// the progress, so the final state of the canceled export is still rendered.
		program: tea.NewProgram(m, tea.WithoutSignalHandler()),
	}
}

func newProgressModel(styles progress.Styles) bp.Model {
	return bp.New(
		bp.WithColors(styles.PrimaryLight, styles.Primary),
		bp.WithScaled(true),
		bp.WithFillCharacters('━', '─'),
		bp.WithWidth(minWidth),
	)
}

type bubblesProgress struct {
	//nolint:containedctx // only used to find out if the export was canceled when it finishes
	ctx     context.Context
	model   *model
	program *tea.Program
}

func (*bubblesProgress) Async() bool {
	return true
}

func (b *bubblesProgress) Run() error {
	_, err := b.program.Run()
	if errors.Is(err, tea.ErrInterrupted) {
		// interrupted by a signal, this cancels the export and is no error of the progress
		b.model.cancelExport()
		return nil
	}
	return err
}

func (b *bubblesProgress) NewSearchBar(step progress.Step) {
	b.program.Send(searchMsg(step))
}

func (b *bubblesProgress) NewExportBar(step progress.Step) {
	b.program.Send(exportMsg(step))
}

func (*bubblesProgress) Reset() {
	// not applicable
}

// Finish ends the progress. If the export was not canceled, all bars are completed.
func (b *bubblesProgress) Finish() {
	b.program.Send(finishMsg(b.ctx == nil || b.ctx.Err() == nil))
}

func (b *bubblesProgress) NewWorker() progress.Progress {
	b.model.workerProgress = append(b.model.workerProgress, new(newProgressModel(b.model.styles)))
	b.model.workerStates = append(b.model.workerStates, &workerState{})
	return b
}

func (b *bubblesProgress) IncrementMainBar() {
	b.program.Send(updateMainMsg(1))
}

func (b *bubblesProgress) IncrementResourceBarBy(id, inc int) {
	b.program.Send(updateWorkerMsq{workerID: id, incr: inc})
}

func (b *bubblesProgress) AddError() {
	b.program.Send(errorMsg(1))
}

type model struct {
	resources      int
	done           int
	errors         int
	styles         progress.Styles
	mainProgress   bp.Model
	workerProgress []*bp.Model
	workerStates   []*workerState
	// maxLabelWidth is the width needed to show all labels.
	maxLabelWidth int
	// labelWidth is the current width of the label column, it is reduced on narrow terminals.
	labelWidth int
	// wide is true if the terminal is wide enough to show the page column.
	wide  bool
	start time.Time
	// cancel cancels the export.
	cancel progress.Canceler
	// canceled is true as soon as the export was canceled.
	canceled bool
	// finished is true as soon as the export is done.
	finished bool
	elapsed  time.Duration
}

type workerState struct {
	progress.Step

	current int
	percent float64
	icon    string
}

// counters describes the processed and the total number of resources of the current step.
func (w *workerState) counters() string {
	if w.Total <= 0 {
		return ""
	}
	return fmt.Sprintf("%d/%d", w.current, w.Total)
}

// page describes the current page of a worker.
func (w *workerState) page() string {
	if w.PageSize > 0 && w.CurrentPage > 0 {
		return fmt.Sprintf("page %d", w.CurrentPage)
	}
	return ""
}

func (*model) Init() tea.Cmd {
	return tick()
}

// tickMsg triggers a redraw, so the elapsed time keeps running.
type tickMsg time.Time

func tick() tea.Cmd {
	return tea.Tick(time.Second, func(t time.Time) tea.Msg {
		return tickMsg(t)
	})
}

func (m *model) mainPercent() float64 {
	if m.resources <= 0 {
		return 1
	}
	return math.Min(float64(m.done)/float64(m.resources), 1)
}

// worker returns the state of the given worker id or nil if the id is unknown.
func (m *model) worker(id int) *workerState {
	if id < 1 || id > len(m.workerStates) {
		return nil
	}
	return m.workerStates[id-1]
}

func (m *model) startBar(step progress.Step, icon string) {
	state := m.worker(step.WorkerID)
	if state == nil {
		return
	}
	state.Step = step
	state.icon = icon
	// as long as nothing was processed, the bar is empty
	state.percent = 0
	state.current = 0
	if step.Total == 0 && icon == iconExport {
		// nothing to export for this step
		state.percent = 1
	}
}

// detailsWidth is the width of the trailing details column.
func (m *model) detailsWidth() int {
	if m.wide {
		return countersWidth + 2 + pageWidth
	}
	return countersWidth
}

// setWidth adapts the layout to the available terminal width. On narrow terminals the
// page column is hidden and the labels are truncated, so a row never wraps.
func (m *model) setWidth(width int) {
	m.wide = width >= wideTerminal
	// everything except the label and the bar: padding, icon, separators and the details column
	fixed := 2*padding + iconWidth + 1 + 2 + 2 + m.detailsWidth()
	m.labelWidth = progress.FitLabelWidth(m.maxLabelWidth, width, fixed)
	barWidth := min(max(width-fixed-m.labelWidth, progress.MinBarWidth), maxWidth)
	m.mainProgress.SetWidth(barWidth)
	for _, bar := range m.workerProgress {
		bar.SetWidth(barWidth)
	}
}

// cancelExport cancels the export.
func (m *model) cancelExport() {
	m.canceled = true
	if m.cancel != nil {
		m.cancel()
	}
}

// isCancelKey reports whether the key cancels the export. All other keys are ignored, so
// the progress is not lost by accidentally pressing a key.
func isCancelKey(msg tea.KeyPressMsg) bool {
	switch msg.String() {
	case "ctrl+c", "q", "esc":
		return true
	default:
		return false
	}
}

func (m *model) Update(msgIn tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msgIn.(type) {
	case tea.KeyPressMsg:
		if !isCancelKey(msg) {
			return m, nil
		}
		// in raw mode ctrl+c is a key and no signal, so the export has to be canceled here
		m.cancelExport()
		m.finish()
		return m, tea.Quit

	case tickMsg:
		return m, tick()

	case tea.WindowSizeMsg:
		m.setWidth(msg.Width)
		return m, nil

	case updateMainMsg:
		if m.done < m.resources {
			m.done += int(msg)
		}
		if m.done > m.resources {
			m.done = m.resources
		}
		return m, nil

	case errorMsg:
		m.errors += int(msg)
		return m, nil

	case searchMsg:
		m.startBar(progress.Step(msg), iconSearch)
		return m, nil

	case exportMsg:
		m.startBar(progress.Step(msg), iconExport)
		return m, nil

	case updateWorkerMsq:
		state := m.worker(msg.workerID)
		if state == nil {
			return m, nil
		}
		if state.Total <= 0 {
			// unknown total (search), the step is done as soon as it reports progress
			state.percent = 1
		} else {
			state.current = min(state.current+msg.incr, state.Total)
			state.percent = float64(state.current) / float64(state.Total)
		}
		return m, nil

	case finishMsg:
		if !bool(msg) {
			m.canceled = true
		}
		if !m.canceled {
			// make sure everything ends up at 100%
			m.done = m.resources
			for _, state := range m.workerStates {
				state.percent = 1
				state.current = max(state.Total, 0)
				state.icon = iconDone
			}
		}
		m.finish()
		return m, tea.Quit

	default:
		return m, nil
	}
}

// finish freezes the view, the worker rows are replaced by a summary line.
func (m *model) finish() {
	if !m.finished {
		m.finished = true
		m.elapsed = time.Since(m.start)
	}
}

func (m *model) View() tea.View {
	return tea.NewView(m.render())
}

// render renders the whole progress view.
func (m *model) render() string {
	pad := strings.Repeat(" ", padding)

	var sb strings.Builder
	sb.WriteString("\n" + pad + m.header() + "\n\n")
	sb.WriteString(pad + m.row(
		iconMain,
		m.styles.Main.Render(progress.Fit(progress.MainTitle, m.labelWidth)),
		m.mainProgress.ViewAs(m.mainPercent()),
		fmt.Sprintf("%d/%d", m.done, m.resources),
		"",
	))

	if m.finished {
		sb.WriteString("\n" + pad + m.summary() + "\n")
		return sb.String()
	}

	sb.WriteString("\n")
	for i, bar := range m.workerProgress {
		state := m.workerStates[i]
		icon, label := state.icon, state.CurrentKind
		if icon == "" {
			// the worker did not start yet
			icon, label = iconNone, labelIdle
		}
		sb.WriteString(pad + m.row(
			icon,
			m.styles.Label.Render(progress.Fit(label, m.labelWidth)),
			bar.ViewAs(state.percent),
			state.counters(),
			state.page(),
		))
	}
	return sb.String()
}

// header renders the title line with the elapsed time, the errors and the key hint.
func (m *model) header() string {
	elapsed := m.elapsed
	if !m.finished {
		elapsed = time.Since(m.start)
	}
	header := m.styles.Title.Render("kubexporter") +
		"  " + m.styles.Details.Render("⏱ "+elapsed.Truncate(time.Second).String())
	if m.errors > 0 {
		header += "  " + m.styles.Error.Render(fmt.Sprintf("%s %s", iconError, plural(m.errors, "error")))
	}
	if !m.finished {
		header += "  " + m.styles.Details.Render("ctrl+c to cancel")
	}
	return header
}

// summary renders the line replacing the worker rows as soon as the export is done.
func (m *model) summary() string {
	switch {
	case m.canceled:
		return iconCanceled + " " + m.styles.Error.Render(
			fmt.Sprintf("canceled after %d of %s", m.done, plural(m.resources, "kind")))
	case m.errors > 0:
		return iconError + " " + m.styles.Error.Render(
			fmt.Sprintf("%s exported, %d with errors", plural(m.resources, "kind"), m.errors))
	default:
		return iconDone + " " + m.styles.Success.Render(plural(m.resources, "kind")+" exported")
	}
}

func plural(count int, noun string) string {
	if count == 1 {
		return fmt.Sprintf("%d %s", count, noun)
	}
	return fmt.Sprintf("%d %ss", count, noun)
}

// row renders a single aligned progress line.
// All icons are emoji occupying two cells.
func (m *model) row(icon, label, bar, counters, page string) string {
	details := fmt.Sprintf("%*s", countersWidth, counters)
	if m.wide {
		details += "  " + progress.Fit(page, pageWidth)
	}
	return icon + " " + label + "  " + bar + "  " + m.styles.Details.Render(details) + "\n"
}

type (
	updateMainMsg   int
	errorMsg        int
	updateWorkerMsq struct {
		workerID int
		incr     int
	}
)

type (
	// finishMsg ends the progress, the value is false if the export was canceled.
	finishMsg bool
	searchMsg progress.Step
	exportMsg progress.Step
)
