package tui

import (
	"cmp"
	"slices"
	"strings"
	"time"

	bp "charm.land/bubbles/v2/progress"
	tea "charm.land/bubbletea/v2"

	"github.com/bakito/kubexporter/internal/export/progress"
	"github.com/bakito/kubexporter/internal/types"
)

// kindState is the state of the export of a kind.
type kindState int

const (
	stateQueued kindState = iota
	stateActive
	stateDone
	stateError
	stateCanceled
)

// kind is a row of the table of all kinds.
type kind struct {
	res   types.GroupResource
	state kindState
	// order is the position of the kind in the export.
	order int
	// started is used to follow the most recently started kind.
	started time.Time
	// excluded is true if the kind was excluded from future exports within this view.
	excluded bool
}

// phase is the phase of the whole export.
type phase int

const (
	phaseExporting phase = iota
	// phasePostProcessing the export is done, e.g. the archive is created.
	phasePostProcessing
	// phaseDone all work is done, the view can be closed.
	phaseDone
)

// sortMode is the order of the kinds.
type sortMode int

const (
	sortKind sortMode = iota
	sortState
	sortInstances
	sortSize
	sortDuration
	sortModes
)

func (s sortMode) String() string {
	switch s {
	case sortState:
		return "state"
	case sortInstances:
		return "instances"
	case sortSize:
		return "size"
	case sortDuration:
		return "duration"
	default:
		return "kind"
	}
}

// totals are the values summed up over all finished kinds.
type totals struct {
	done      int
	errors    int
	resources int
	size      int64
	pages     int
}

type model struct {
	info   Info
	styles progress.Styles
	// bar renders all progress bars, they only differ in their percentage.
	bar bp.Model

	kinds   []*kind
	byKey   map[string]*kind
	workers []*progress.WorkerState
	totals  totals
	// logs are the lines printed after the export.
	logs []string

	phase    phase
	canceled bool
	// err is the error the export failed with.
	err     error
	start   time.Time
	elapsed time.Duration
	now     func() time.Time
	// cancel cancels the export.
	cancel progress.Canceler
	// cancelRequested is true as soon as the user canceled the export.
	cancelRequested bool

	// view state
	width, height int
	// maxLabelWidth is the width needed to show the labels of all worker rows.
	maxLabelWidth int
	labelWidth    int
	wide          bool
	// visible are the kinds matching the filter, in the current order.
	visible []*kind
	// cursor is the index of the selected kind within visible.
	cursor int
	// offset is the index of the first shown kind within visible.
	offset     int
	filter     string
	filtering  bool
	sort       sortMode
	errorsOnly bool
	// follow keeps the most recently started kind selected.
	follow        bool
	showHelp      bool
	confirmCancel bool
	// notice is the result of the last exclude action.
	notice    string
	noticeErr bool
}

func (*model) Init() tea.Cmd {
	return tick()
}

// running reports whether there is still work going on.
func (m *model) running() bool {
	return m.phase != phaseDone
}

// worker returns the state of the given worker id or nil if the id is unknown.
func (m *model) worker(id int) *progress.WorkerState {
	if id < 1 || id > len(m.workers) {
		return nil
	}
	return m.workers[id-1]
}

// cancelExport cancels the export.
func (m *model) cancelExport() {
	m.cancelRequested = true
	m.confirmCancel = false
	if m.cancel != nil {
		m.cancel()
	}
}

func (m *model) Update(msgIn tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msgIn.(type) {
	case tea.KeyPressMsg:
		cmd := m.key(msg)
		return m, cmd

	case tickMsg:
		return m, tick()

	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.layout()

	case startKindMsg:
		if state := m.worker(msg.worker); state != nil {
			state.StartKind(m.now())
		}
		if k := m.byKey[msg.key]; k != nil {
			k.state = stateActive
			k.started = m.now()
		}
		m.refresh()

	case finishKindMsg:
		m.finishKind(msg.res)
		m.refresh()

	case searchMsg:
		if state := m.worker(msg.WorkerID); state != nil {
			state.Search(progress.Step(msg))
		}

	case exportMsg:
		if state := m.worker(msg.WorkerID); state != nil {
			state.Export(progress.Step(msg))
		}

	case updateWorkerMsg:
		if state := m.worker(msg.worker); state != nil {
			state.Add(msg.incr)
		}

	case finishMsg:
		if msg.canceled {
			m.canceled = true
		}
		if m.phase == phaseExporting {
			m.phase = phasePostProcessing
			m.layout()
		}

	case excludeMsg:
		m.excludeResult(msg)

	case logMsg:
		m.logs = append(m.logs, string(msg))

	case doneMsg:
		m.err = msg.err
		if m.phase != phaseDone {
			m.phase = phaseDone
			m.elapsed = m.now().Sub(m.start)
			m.confirmCancel = false
			m.layout()
		}
	}
	return m, nil
}

// finishKind takes over the final values of a kind.
func (m *model) finishKind(res types.GroupResource) {
	k := m.byKey[res.GroupKind()]
	if k == nil {
		return
	}
	k.res = res
	switch res.Error {
	case "":
		k.state = stateDone
	case types.ErrorCanceled:
		// a canceled kind was not exported: it does not count as done
		k.state = stateCanceled
		return
	default:
		k.state = stateError
		m.totals.errors++
	}
	m.totals.done++
	m.totals.resources += res.ExportedInstances
	m.totals.size += res.ExportedSize
	m.totals.pages += res.Pages
}

// refresh updates the visible kinds: filter, order and selection.
func (m *model) refresh() {
	var selected *kind
	if m.cursor >= 0 && m.cursor < len(m.visible) {
		selected = m.visible[m.cursor]
	}

	filter := strings.ToLower(m.filter)
	m.visible = m.visible[:0]
	for _, k := range m.kinds {
		if m.errorsOnly && k.state != stateError {
			continue
		}
		if filter != "" && !strings.Contains(strings.ToLower(k.res.GroupKind()), filter) {
			continue
		}
		m.visible = append(m.visible, k)
	}
	slices.SortStableFunc(m.visible, m.compare)

	if m.follow && m.phase == phaseExporting {
		// select the most recently started kind
		var latest *kind
		for _, k := range m.visible {
			if k.state == stateActive && (latest == nil || k.started.After(latest.started)) {
				latest = k
			}
		}
		if latest != nil {
			selected = latest
		}
	}

	// keep the selected kind selected, also if its position changed
	m.cursor = max(slices.Index(m.visible, selected), 0)
	m.scroll()
}

// compare orders two kinds by the current sort mode; kinds being equal keep the order of the export.
func (m *model) compare(a, b *kind) int {
	var c int
	switch m.sort {
	case sortState:
		c = cmp.Compare(stateRank(a.state), stateRank(b.state))
	case sortInstances:
		c = cmp.Compare(b.res.Instances, a.res.Instances)
	case sortSize:
		c = cmp.Compare(b.res.ExportedSize, a.res.ExportedSize)
	case sortDuration:
		c = cmp.Compare(b.res.QueryDuration+b.res.ExportDuration, a.res.QueryDuration+a.res.ExportDuration)
	default:
	}
	if c != 0 {
		return c
	}
	return cmp.Compare(a.order, b.order)
}

// stateRank orders the states by relevance: what needs attention first.
func stateRank(s kindState) int {
	switch s {
	case stateError:
		return 0
	case stateActive:
		return 1
	case stateDone:
		return 2
	case stateQueued:
		return 3
	default:
		return 4
	}
}

// scroll makes sure the selected kind is shown.
func (m *model) scroll() {
	rows := m.tableRows()
	m.cursor = min(max(m.cursor, 0), max(len(m.visible)-1, 0))
	if m.cursor < m.offset {
		m.offset = m.cursor
	}
	if m.cursor >= m.offset+rows {
		m.offset = m.cursor - rows + 1
	}
	m.offset = min(max(m.offset, 0), max(len(m.visible)-rows, 0))
}

// move moves the selection; moving manually stops following the active kinds.
func (m *model) move(delta int) {
	m.follow = false
	m.cursor += delta
	m.scroll()
}

// selected is the selected kind or nil if no kind is shown.
func (m *model) selected() *kind {
	if m.cursor < 0 || m.cursor >= len(m.visible) {
		return nil
	}
	return m.visible[m.cursor]
}

// key handles a pressed key.
func (m *model) key(msg tea.KeyPressMsg) tea.Cmd {
	key := msg.String()

	if key == "ctrl+c" {
		if !m.running() || m.cancelRequested {
			// nothing to cancel anymore, or canceling was already requested: close the view
			return tea.Quit
		}
		m.cancelExport()
		return nil
	}

	switch {
	case m.filtering:
		m.filterKey(msg)
		return nil
	case m.confirmCancel:
		if key == "y" {
			m.cancelExport()
		} else {
			m.confirmCancel = false
		}
		return nil
	case m.showHelp:
		// any key closes the help
		m.showHelp = false
		return nil
	}

	// the notice is shown until the next key is pressed
	m.notice, m.noticeErr = "", false

	switch key {
	case "x":
		return m.toggleExclude()
	case "q", "esc", "enter":
		if !m.running() {
			return tea.Quit
		}
		if key == "q" && !m.cancelRequested {
			m.confirmCancel = true
		}
	case "up", "k":
		m.move(-1)
	case "down", "j":
		m.move(1)
	case "pgup", "ctrl+b":
		m.move(-m.tableRows())
	case "pgdown", "ctrl+f", "space":
		m.move(m.tableRows())
	case "home", "g":
		m.move(-len(m.visible))
	case "end", "G", "shift+g":
		m.move(len(m.visible))
	case "/":
		m.filtering = true
	case "s":
		m.sort = (m.sort + 1) % sortModes
		m.refresh()
	case "e":
		m.errorsOnly = !m.errorsOnly
		m.refresh()
	case "f":
		m.follow = !m.follow
		m.refresh()
	case "?":
		m.showHelp = true
	}
	return nil
}

// toggleExclude excludes the selected kind from future exports or includes it again. The
// export being shown is not changed.
func (m *model) toggleExclude() tea.Cmd {
	if m.info.Excluder == nil {
		m.notice, m.noticeErr = "kinds can only be excluded if a config file is used (--config or "+types.EnvConfig+")", true
		return nil
	}
	k := m.selected()
	if k == nil {
		return nil
	}
	excluder, key, exclude := m.info.Excluder, k.res.GroupKind(), !k.excluded
	return func() tea.Msg {
		var err error
		if exclude {
			err = excluder.Exclude(key)
		} else {
			err = excluder.Include(key)
		}
		return excludeMsg{key: key, excluded: exclude, err: err}
	}
}

// excludeResult takes over the result of excluding a kind or including it again.
func (m *model) excludeResult(msg excludeMsg) {
	if msg.err != nil {
		action := "include"
		if msg.excluded {
			action = "exclude"
		}
		m.notice, m.noticeErr = action+" "+msg.key+" failed: "+msg.err.Error(), true
		return
	}
	if k := m.byKey[msg.key]; k != nil {
		k.excluded = msg.excluded
	}
	m.noticeErr = false
	if msg.excluded {
		m.notice = "excluded " + msg.key + " in the config file, applies from the next export"
	} else {
		m.notice = "included " + msg.key + " again in the config file"
	}
}

// excludedKinds is the number of kinds excluded within this view.
func (m *model) excludedKinds() int {
	n := 0
	for _, k := range m.kinds {
		if k.excluded {
			n++
		}
	}
	return n
}

// filterKey handles a key while the filter is edited.
func (m *model) filterKey(msg tea.KeyPressMsg) {
	switch msg.String() {
	case "enter":
		m.filtering = false
	case "esc":
		m.filtering = false
		m.filter = ""
	case "backspace":
		if r := []rune(m.filter); len(r) > 0 {
			m.filter = string(r[:len(r)-1])
		}
	default:
		if msg.Text == "" {
			return
		}
		m.filter += msg.Text
	}
	m.refresh()
}
