// Package tui is a full screen terminal ui visualizing the export.
package tui

import (
	"context"
	"errors"
	"time"

	bp "charm.land/bubbles/v2/progress"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"

	"github.com/bakito/kubexporter/internal/export/progress"
	"github.com/bakito/kubexporter/internal/types"
)

// Info describes the export shown in the header of the view.
type Info struct {
	// Version is the version of the application.
	Version string
	// Fields describe the export, e.g. the cluster and the target.
	Fields []Field
	// PageSize is the query page size, the number of pages is only shown if it is > 0.
	PageSize int
	// Excluder excludes kinds from future exports, nil if excluding is not supported:
	// kinds can only be excluded if a config file is used.
	Excluder Excluder
}

// Excluder persists the kinds excluded from within the view. The kinds are identified by
// their group and kind, see types.GroupResource.GroupKind.
type Excluder interface {
	// Exclude excludes the kind from future exports.
	Exclude(groupKind string) error
	// Include reverts the exclusion of a kind.
	Include(groupKind string) error
}

// Field is a label / value pair shown in the header of the view.
type Field struct {
	Label string
	Value string
}

// NewProgress creates the full screen progress view. It stays open after the export is
// done, until it is closed by the user. The cancel function is called when the user
// cancels the export from within the view.
func NewProgress(
	ctx context.Context,
	resources []*types.GroupResource,
	info Info,
	cancel progress.Canceler,
) progress.Interactive {
	p := newTUIProgress(resources, info)
	p.ctx = ctx
	p.model.cancel = cancel
	return p
}

func newTUIProgress(resources []*types.GroupResource, info Info) *tuiProgress {
	// bubbletea adapts the colors to the capabilities of the terminal itself
	styles := progress.NewStyles(colorprofile.TrueColor)
	bar := bp.New(
		// the bars are filled with a gradient
		bp.WithColors(styles.Accent, styles.Primary, styles.Secondary),
		bp.WithScaled(true),
		bp.WithFillCharacters('━', '─'),
		bp.WithoutPercentage(),
	)
	bar.EmptyColor = styles.Empty

	m := &model{
		info:          info,
		styles:        styles,
		bar:           bar,
		byKey:         make(map[string]*kind),
		maxLabelWidth: progress.LabelWidth(resources),
		follow:        true,
		start:         time.Now(),
		now:           time.Now,
		width:         defaultWidth,
		height:        defaultHeight,
	}
	for i, res := range resources {
		k := &kind{res: *res, order: i}
		m.kinds = append(m.kinds, k)
		m.byKey[res.GroupKind()] = k
	}
	m.layout()
	return &tuiProgress{
		model: m,
		// Signals are handled by the export itself: it cancels its context, which is
		// reported to the view, so it can show the canceled export.
		program: tea.NewProgram(m, tea.WithoutSignalHandler()),
	}
}

type tuiProgress struct {
	//nolint:containedctx // only used to find out if the export was canceled when it finishes
	ctx     context.Context
	model   *model
	program *tea.Program
}

// workerProgress is the progress handle of a single worker.
type workerProgress struct {
	*tuiProgress

	id int
}

func (*tuiProgress) Async() bool {
	return true
}

func (t *tuiProgress) Run() error {
	_, err := t.program.Run()
	if errors.Is(err, tea.ErrInterrupted) {
		// interrupted by a signal, this cancels the export and is no error of the view
		t.model.cancelExport()
		return nil
	}
	return err
}

func (t *tuiProgress) NewWorker() progress.Progress {
	t.model.workers = append(t.model.workers, &progress.WorkerState{})
	t.model.layout()
	return &workerProgress{tuiProgress: t, id: len(t.model.workers)}
}

// Finish is called when the export is done or was canceled. The view stays open.
func (t *tuiProgress) Finish() {
	t.program.Send(finishMsg{canceled: t.ctx != nil && t.ctx.Err() != nil})
}

// Log shows a line printed after the export.
func (t *tuiProgress) Log(line string) {
	t.program.Send(logMsg(line))
}

// Done is called when all work is done.
func (t *tuiProgress) Done(err error) {
	t.program.Send(doneMsg{err: err})
}

func (*tuiProgress) StartKind(_ types.GroupResource) {
	// only applicable for a worker
}

// StartKind is called when the worker starts with a new kind.
func (w *workerProgress) StartKind(res types.GroupResource) {
	w.program.Send(startKindMsg{worker: w.id, key: res.GroupKind()})
}

func (t *tuiProgress) FinishKind(res types.GroupResource) {
	t.program.Send(finishKindMsg{res: res})
}

func (t *tuiProgress) NewSearchBar(step progress.Step) {
	t.program.Send(searchMsg(step))
}

func (t *tuiProgress) NewExportBar(step progress.Step) {
	t.program.Send(exportMsg(step))
}

func (t *tuiProgress) IncrementResourceBarBy(id, inc int) {
	t.program.Send(updateWorkerMsg{worker: id, incr: inc})
}

func (*tuiProgress) AddError() {
	// the errors are counted when a kind is finished
}

type (
	startKindMsg struct {
		worker int
		key    string
	}
	finishKindMsg struct {
		res types.GroupResource
	}
	updateWorkerMsg struct {
		worker int
		incr   int
	}
	searchMsg progress.Step
	exportMsg progress.Step
	// finishMsg is sent when the export is done or was canceled.
	finishMsg struct {
		canceled bool
	}
	// logMsg is a line printed after the export.
	logMsg string
	// doneMsg is sent when all work is done.
	doneMsg struct {
		err error
	}
	// excludeMsg is the result of excluding a kind or including it again.
	excludeMsg struct {
		key      string
		excluded bool
		err      error
	}
	// tickMsg triggers a redraw, so the elapsed times keep running.
	tickMsg time.Time
)

func tick() tea.Cmd {
	return tea.Tick(time.Second, func(t time.Time) tea.Msg {
		return tickMsg(t)
	})
}
