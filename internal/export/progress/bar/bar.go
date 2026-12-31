package bar

import (
	"context"
	"errors"
	"strings"
	"time"

	bp "charm.land/bubbles/v2/progress"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"

	"github.com/bakito/kubexporter/internal/export/progress"
	"github.com/bakito/kubexporter/internal/types"
)

// defaultBarWidth is the width of a progress bar as long as the terminal width is not known.
const defaultBarWidth = 20

// NewProgress creates the progress showing a bar for the export and for every worker. The cancel function is called when the
// user cancels the export from within the progress view.
func NewProgress(ctx context.Context, resources []*types.GroupResource, cancel progress.Canceler) progress.Progress {
	p := newBarProgress(resources)
	p.ctx = ctx
	p.model.cancel = cancel
	return p
}

func newBarProgress(resources []*types.GroupResource) *barProgress {
	// bubbletea adapts the colors to the capabilities of the terminal itself
	styles := progress.NewStyles(colorprofile.TrueColor)
	labelWidth := progress.LabelWidth(resources)
	m := &model{
		resources:     len(resources),
		styles:        styles,
		bar:           newProgressModel(styles),
		maxLabelWidth: labelWidth,
		labelWidth:    labelWidth,
		wide:          true,
		start:         time.Now(),
		now:           time.Now,
	}
	return &barProgress{
		model: m,
		// The program is created up front, so messages can be sent before Run() is called.
		// Signals are handled by the export itself: it cancels its context, which finishes
		// the progress, so the final state of the canceled export is still rendered.
		program: tea.NewProgram(m, tea.WithoutSignalHandler()),
	}
}

func newProgressModel(styles progress.Styles) bp.Model {
	m := bp.New(
		bp.WithColors(styles.Primary),
		bp.WithFillCharacters('━', '─'),
		bp.WithWidth(defaultBarWidth),
		// the percentage is rendered as an own cell, the same way in all progress modes
		bp.WithoutPercentage(),
	)
	m.EmptyColor = styles.Empty
	return m
}

type barProgress struct {
	//nolint:containedctx // only used to find out if the export was canceled when it finishes
	ctx     context.Context
	model   *model
	program *tea.Program
}

// workerProgress is the progress handle of a single worker.
type workerProgress struct {
	*barProgress

	id int
}

func (*barProgress) Async() bool {
	return true
}

func (b *barProgress) Run() error {
	_, err := b.program.Run()
	if errors.Is(err, tea.ErrInterrupted) {
		// interrupted by a signal, this cancels the export and is no error of the progress
		b.model.cancelExport()
		return nil
	}
	return err
}

func (b *barProgress) NewSearchBar(step progress.Step) {
	b.program.Send(searchMsg(step))
}

func (b *barProgress) NewExportBar(step progress.Step) {
	b.program.Send(exportMsg(step))
}

func (*barProgress) StartKind(_ types.GroupResource) {
	// only applicable for a worker
}

// StartKind is called when the worker starts with a new kind.
func (w *workerProgress) StartKind(_ types.GroupResource) {
	w.program.Send(startKindMsg(w.id))
}

// Finish ends the progress. If the export was not canceled, all bars are completed.
func (b *barProgress) Finish() {
	b.program.Send(finishMsg(b.ctx == nil || b.ctx.Err() == nil))
}

func (b *barProgress) NewWorker() progress.Progress {
	b.model.workers = append(b.model.workers, &progress.WorkerState{})
	return &workerProgress{barProgress: b, id: len(b.model.workers)}
}

func (b *barProgress) FinishKind(_ types.GroupResource) {
	b.program.Send(updateMainMsg(1))
}

func (b *barProgress) IncrementResourceBarBy(id, inc int) {
	b.program.Send(updateWorkerMsq{workerID: id, incr: inc})
}

func (b *barProgress) AddError() {
	b.program.Send(errorMsg(1))
}

type model struct {
	resources int
	done      int
	errors    int
	styles    progress.Styles
	// bar renders all progress bars, they only differ in their percentage.
	bar     bp.Model
	workers []*progress.WorkerState
	// maxLabelWidth is the width needed to show all labels.
	maxLabelWidth int
	// labelWidth is the current width of the label column, it is reduced on narrow terminals.
	labelWidth int
	// wide is true if the terminal is wide enough to show the page column.
	wide  bool
	start time.Time
	now   func() time.Time
	// cancel cancels the export.
	cancel progress.Canceler
	// canceled is true as soon as the export was canceled.
	canceled bool
	// finished is true as soon as the export is done.
	finished bool
	elapsed  time.Duration
}

func (*model) Init() tea.Cmd {
	return tick()
}

// tickMsg triggers a redraw, so the elapsed times keep running.
type tickMsg time.Time

func tick() tea.Cmd {
	return tea.Tick(time.Second, func(t time.Time) tea.Msg {
		return tickMsg(t)
	})
}

// mainRow is the row of the main progress.
func (m *model) mainRow() progress.Row {
	elapsed := m.elapsed
	if !m.finished {
		elapsed = m.now().Sub(m.start)
	}
	return progress.MainRow(elapsed, m.done, m.resources)
}

// worker returns the state of the given worker id or nil if the id is unknown.
func (m *model) worker(id int) *progress.WorkerState {
	if id < 1 || id > len(m.workers) {
		return nil
	}
	return m.workers[id-1]
}

// setWidth adapts the layout to the available terminal width. On narrow terminals the
// page column is hidden and the labels are truncated, so a row never wraps.
func (m *model) setWidth(width int) {
	m.wide = progress.IsWide(width)
	fixed := progress.FixedWidth(m.wide)
	m.labelWidth = progress.FitLabelWidth(m.maxLabelWidth, width, fixed)
	m.bar.SetWidth(max(width-fixed-m.labelWidth, progress.MinBarWidth))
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

	case updateMainMsg:
		m.done = min(m.done+int(msg), m.resources)

	case errorMsg:
		m.errors += int(msg)

	case startKindMsg:
		if state := m.worker(int(msg)); state != nil {
			state.StartKind(m.now())
		}

	case searchMsg:
		if state := m.worker(msg.WorkerID); state != nil {
			state.Search(progress.Step(msg))
		}

	case exportMsg:
		if state := m.worker(msg.WorkerID); state != nil {
			state.Export(progress.Step(msg))
		}

	case updateWorkerMsq:
		if state := m.worker(msg.workerID); state != nil {
			state.Add(msg.incr)
		}

	case finishMsg:
		if !bool(msg) {
			m.canceled = true
		}
		if !m.canceled {
			// make sure the main progress ends up at 100%
			m.done = m.resources
		}
		m.finish()
		return m, tea.Quit
	}
	return m, nil
}

// finish freezes the view, the worker rows are replaced by a summary line.
func (m *model) finish() {
	if !m.finished {
		m.finished = true
		m.elapsed = m.now().Sub(m.start)
	}
}

func (m *model) View() tea.View {
	return tea.NewView(m.render())
}

// render renders the whole progress view.
func (m *model) render() string {
	var sb strings.Builder
	sb.WriteString(progress.Header(m.styles, m.errors, !m.finished) + "\n")
	sb.WriteString(m.row(m.mainRow()))

	if m.finished {
		sb.WriteString(progress.Summary(m.styles, m.done, m.resources, m.errors, m.canceled) + "\n")
		return sb.String()
	}

	now := m.now()
	for _, state := range m.workers {
		sb.WriteString(m.row(state.Row(now)))
	}
	return sb.String()
}

// row renders a single progress line from the cells shared by all progress modes.
func (m *model) row(r progress.Row) string {
	return m.styles.Details.Render(r.ElapsedCell()) +
		r.LabelStyle(m.styles).Render(r.LabelCell(m.labelWidth)) +
		m.bar.ViewAs(r.Percent) +
		m.styles.Details.Render(r.DetailsCell(m.wide)) + "\n"
}

type (
	updateMainMsg   int
	errorMsg        int
	startKindMsg    int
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
