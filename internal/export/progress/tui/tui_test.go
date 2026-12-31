package tui

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/bakito/kubexporter/internal/export/progress"
	"github.com/bakito/kubexporter/internal/export/progress/progresstest"
	"github.com/bakito/kubexporter/internal/types"
)

func res(group, kind string) *types.GroupResource {
	return &types.GroupResource{APIGroup: group, APIVersion: "v1", APIResource: metav1.APIResource{Kind: kind}}
}

// newTestModel creates a model with 2 workers and a fixed time.
func newTestModel(resources ...*types.GroupResource) *model {
	p := newTUIProgress(resources, Info{Version: "v1", Fields: []Field{{Label: "target", Value: "exports"}}})
	now := time.Now()
	p.model.start = now
	p.model.now = func() time.Time { return now }
	p.NewWorker()
	p.NewWorker()
	return p.model
}

func defaultModel() *model {
	m := newTestModel(res("", "ConfigMap"), res("apps", "Deployment"), res("apps", "StatefulSet"), res("batch", "Job"))
	return m
}

func press(m *model, keys ...string) tea.Cmd {
	var cmd tea.Cmd
	for _, k := range keys {
		code, _ := utf8.DecodeRuneInString(k)
		msg := tea.KeyPressMsg{Code: code, Text: k}
		switch k {
		case "enter":
			msg = tea.KeyPressMsg{Code: tea.KeyEnter}
		case "esc":
			msg = tea.KeyPressMsg{Code: tea.KeyEscape}
		case "down":
			msg = tea.KeyPressMsg{Code: tea.KeyDown}
		case "backspace":
			msg = tea.KeyPressMsg{Code: tea.KeyBackspace}
		case "ctrl+c":
			msg = tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl}
		}
		_, cmd = m.Update(msg)
	}
	return cmd
}

func isQuit(cmd tea.Cmd) bool {
	if cmd == nil {
		return false
	}
	_, ok := cmd().(tea.QuitMsg)
	return ok
}

func finish(m *model, r *types.GroupResource, mutate func(r *types.GroupResource)) {
	c := *r
	if mutate != nil {
		mutate(&c)
	}
	m.Update(finishKindMsg{res: c})
}

func kinds(m *model) string {
	names := make([]string, 0, len(m.visible))
	for _, k := range m.visible {
		names = append(names, k.res.APIResource.Kind)
	}
	return strings.Join(names, ",")
}

func TestKindStatesAndTotals(t *testing.T) {
	m := defaultModel()
	m.Update(startKindMsg{worker: 1, key: m.kinds[0].res.GroupKind()})
	m.Update(startKindMsg{worker: 2, key: m.kinds[1].res.GroupKind()})
	if m.kinds[0].state != stateActive || m.kinds[2].state != stateQueued {
		t.Fatalf("unexpected states %v %v", m.kinds[0].state, m.kinds[2].state)
	}
	finish(m, &m.kinds[0].res, func(r *types.GroupResource) { r.ExportedInstances = 3; r.ExportedSize = 100 })
	finish(m, &m.kinds[1].res, func(r *types.GroupResource) { r.Error = "Forbidden" })
	finish(m, &m.kinds[2].res, func(r *types.GroupResource) { r.Error = types.ErrorCanceled })

	if m.kinds[0].state != stateDone || m.kinds[1].state != stateError || m.kinds[2].state != stateCanceled {
		t.Errorf("unexpected states %v %v %v", m.kinds[0].state, m.kinds[1].state, m.kinds[2].state)
	}
	if m.totals.done != 2 || m.totals.errors != 1 || m.totals.resources != 3 || m.totals.size != 100 {
		t.Errorf("unexpected totals %+v", m.totals)
	}
	view := ansi.Strip(m.render())
	for _, want := range []string{"Kinds 2/4", "✓ done", "✗ error", "- canceled", "· queued", "errors 1", "exporting"} {
		if !strings.Contains(view, want) {
			t.Errorf("view does not contain %q:\n%s", want, view)
		}
	}
}

func TestStatus(t *testing.T) {
	m := defaultModel()
	status := func() string { s, _ := m.status(); return s }
	if status() != "exporting" {
		t.Errorf("got %q", status())
	}
	m.Update(finishMsg{})
	if status() != "post-processing" {
		t.Errorf("got %q", status())
	}
	m.Update(logMsg("✓ archive created"))
	m.Update(doneMsg{})
	if status() != "done" || m.running() {
		t.Errorf("got %q", status())
	}
	if !strings.Contains(ansi.Strip(m.render()), "✓ archive created") {
		t.Error("the output of the post processing is not shown")
	}

	m = defaultModel()
	finish(m, &m.kinds[0].res, func(r *types.GroupResource) { r.Error = "boom" })
	m.Update(finishMsg{})
	m.Update(doneMsg{})
	if status() != "done with errors" {
		t.Errorf("got %q", status())
	}

	m = defaultModel()
	m.Update(finishMsg{canceled: true})
	if status() != "canceling" {
		t.Errorf("got %q", status())
	}
	m.Update(doneMsg{err: errors.New("export canceled")})
	if status() != "canceled" {
		t.Errorf("got %q", status())
	}

	m = defaultModel()
	m.Update(doneMsg{err: errors.New("upload failed")})
	if status() != "failed" {
		t.Errorf("got %q", status())
	}
	if !strings.Contains(ansi.Strip(m.render()), "failed: upload failed") {
		t.Error("the error is not shown")
	}
}

func TestSortFilterAndErrorsOnly(t *testing.T) {
	m := defaultModel()
	finish(m, &m.kinds[0].res, func(r *types.GroupResource) { r.Instances = 1; r.ExportedSize = 10 })
	finish(m, &m.kinds[1].res, func(r *types.GroupResource) { r.Instances = 5; r.ExportedSize = 50 })
	finish(m, &m.kinds[3].res, func(r *types.GroupResource) { r.Instances = 9; r.Error = "boom" })

	if got := kinds(m); got != "ConfigMap,Deployment,StatefulSet,Job" {
		t.Errorf("order of the export expected, got %s", got)
	}
	press(m, "s") // state: errors first, queued last
	if got := kinds(m); got != "Job,ConfigMap,Deployment,StatefulSet" {
		t.Errorf("sort by state: %s", got)
	}
	press(m, "s") // instances
	if got := kinds(m); got != "Job,Deployment,ConfigMap,StatefulSet" {
		t.Errorf("sort by instances: %s", got)
	}
	press(m, "s") // size
	if got := kinds(m); got != "Deployment,ConfigMap,StatefulSet,Job" {
		t.Errorf("sort by size: %s", got)
	}
	press(m, "s", "s") // duration, kind again
	if m.sort != sortKind {
		t.Errorf("expected to be back at the first sort mode, got %v", m.sort)
	}

	press(m, "/", "A", "p", "p", "x", "backspace", "enter")
	if got := kinds(m); got != "Deployment,StatefulSet" || m.filtering {
		t.Errorf("filter: %s", got)
	}
	// keys are part of the filter while it is edited
	press(m, "/", "q")
	if m.filter != "Appq" || m.confirmCancel {
		t.Errorf("unexpected filter %q", m.filter)
	}
	press(m, "esc")
	if m.filter != "" || len(m.visible) != 4 {
		t.Errorf("esc should clear the filter, got %q", m.filter)
	}

	press(m, "e")
	if got := kinds(m); got != "Job" {
		t.Errorf("errors only: %s", got)
	}
	if sel := m.selected(); sel == nil || !strings.Contains(ansi.Strip(m.render()), "boom") {
		t.Error("the error of the selected kind is not shown")
	}
	press(m, "/", "z", "enter")
	if !strings.Contains(ansi.Strip(m.render()), "no kinds match") || m.selected() != nil {
		t.Error("expected an empty table")
	}
}

func TestFollowAndSelection(t *testing.T) {
	m := defaultModel()
	now := m.start
	m.now = func() time.Time { now = now.Add(time.Second); return now }

	m.Update(startKindMsg{worker: 1, key: m.kinds[1].res.GroupKind()})
	if m.selected() != m.kinds[1] {
		t.Error("the started kind should be selected")
	}
	m.Update(startKindMsg{worker: 2, key: m.kinds[2].res.GroupKind()})
	if m.selected() != m.kinds[2] {
		t.Error("the most recently started kind should be selected")
	}

	// moving manually stops following
	press(m, "g")
	if m.follow || m.selected() != m.kinds[0] {
		t.Error("expected the first kind to be selected and follow to be off")
	}
	m.Update(startKindMsg{worker: 1, key: m.kinds[3].res.GroupKind()})
	if m.selected() != m.kinds[0] {
		t.Error("the selection must not change without follow")
	}
	// the selected kind stays selected if the order changes
	press(m, "down", "s")
	if m.selected() != m.kinds[1] {
		t.Error("the selection should be kept when sorting")
	}
	press(m, "G")
	if m.cursor != len(m.visible)-1 {
		t.Errorf("cursor %d", m.cursor)
	}
	press(m, "down", "j")
	if m.cursor != len(m.visible)-1 {
		t.Error("the cursor must stay within the table")
	}
	press(m, "f")
	if !m.follow || m.selected() != m.kinds[3] {
		t.Error("follow should select the active kind again")
	}
}

func TestCancelAndClose(t *testing.T) {
	canceled := 0
	m := defaultModel()
	m.cancel = func() { canceled++ }

	// while exporting the view is not closed
	if isQuit(press(m, "enter")) || isQuit(press(m, "esc")) || isQuit(press(m, "q")) {
		t.Fatal("the view must not be closed while exporting")
	}
	if !m.confirmCancel || !strings.Contains(ansi.Strip(m.render()), "cancel the export?") {
		t.Fatal("expected a confirmation")
	}
	press(m, "n")
	if m.confirmCancel || canceled != 0 {
		t.Fatal("the export must not be canceled")
	}
	press(m, "q", "y")
	if canceled != 1 || !m.cancelRequested {
		t.Fatalf("expected the export to be canceled once, got %d", canceled)
	}
	// the view stays open until the export is stopped
	if isQuit(press(m, "q")) || m.confirmCancel {
		t.Error("no further confirmation expected")
	}
	m.Update(finishMsg{canceled: true})
	m.Update(doneMsg{err: errors.New("canceled")})
	if !isQuit(press(m, "q")) || !isQuit(press(m, "enter")) || !isQuit(press(m, "esc")) {
		t.Error("the view should be closed when nothing is running")
	}

	// ctrl+c cancels without confirmation, a second one closes the view
	m = defaultModel()
	m.cancel = func() { canceled++ }
	if isQuit(press(m, "ctrl+c")) || canceled != 2 {
		t.Errorf("expected ctrl+c to cancel the export, got %d", canceled)
	}
	if !isQuit(press(m, "ctrl+c")) || canceled != 2 {
		t.Error("expected the second ctrl+c to close the view")
	}
}

func TestHelp(t *testing.T) {
	m := defaultModel()
	press(m, "?")
	if !strings.Contains(ansi.Strip(m.render()), "close this help") {
		t.Error("help expected")
	}
	press(m, "q")
	if m.showHelp || m.confirmCancel {
		t.Error("any key should only close the help")
	}
}

// TestLayout makes sure the view fits into terminals of every size.
func TestLayout(t *testing.T) {
	var resources []*types.GroupResource
	for i := range 40 {
		resources = append(resources, res("a-quite-long-group.example.com", "KindWithALongName"+strings.Repeat("x", i%7)))
	}
	sizes := [][2]int{{160, 50}, {100, 30}, {80, 24}, {60, 20}, {54, 12}, {40, 8}, {20, 4}}
	for _, size := range sizes {
		m := newTestModel(resources...)
		m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		m.Update(startKindMsg{worker: 1, key: resources[30].GroupKind()})
		finish(m, resources[3], func(r *types.GroupResource) { r.Error = strings.Repeat("a long error ", 30) })
		press(m, "g", "down", "down", "down")
		for _, phase := range []string{"exporting", "help", "done"} {
			switch phase {
			case "help":
				press(m, "?")
			case "done":
				press(m, "x")
				m.Update(finishMsg{})
				m.Update(doneMsg{})
			}
			lines := strings.Split(m.render(), "\n")
			if len(lines) > size[1] {
				t.Errorf("%dx%d %s: %d lines", size[0], size[1], phase, len(lines))
			}
			for _, line := range lines {
				if w := ansi.StringWidth(line); w > size[0] {
					t.Errorf("%dx%d %s: line of width %d: %q", size[0], size[1], phase, w, ansi.Strip(line))
				}
			}
		}
	}

	// small terminals show the table only, wide ones all columns
	m := newTestModel(resources...)
	m.Update(tea.WindowSizeMsg{Width: 60, Height: 12})
	if l := m.panes(); l.workers || l.details != 0 {
		t.Errorf("expected the workers and the details to be hidden: %+v", l)
	}
	if n := len(m.columns()); n >= 9 {
		t.Errorf("expected columns to be dropped, got %d", n)
	}
	m.Update(tea.WindowSizeMsg{Width: 160, Height: 50})
	if l := m.panes(); !l.workers || l.details == 0 || len(m.columns()) != 9 {
		t.Errorf("expected everything to be shown: %+v, %d columns", l, len(m.columns()))
	}
	// the selected kind is always shown
	press(m, "G")
	if m.cursor < m.offset || m.cursor >= m.offset+m.tableRows() {
		t.Errorf("cursor %d not within %d+%d", m.cursor, m.offset, m.tableRows())
	}
}

// driver applies the shared scenario to the model.
type driver struct {
	m *model
}

func (d driver) StartKind(worker int)      { d.m.Update(startKindMsg{worker: worker}) }
func (d driver) Search(step progress.Step) { d.m.Update(searchMsg(step)) }
func (d driver) Export(step progress.Step) { d.m.Update(exportMsg(step)) }
func (d driver) Add(worker, inc int)       { d.m.Update(updateWorkerMsg{worker: worker, incr: inc}) }
func (d driver) Main()                     { d.m.totals.done++ }
func (driver) Error()                      {}

// TestWorkersAreShownAsInBarMode makes sure the rows of the workers are the same as in the bar mode.
func TestWorkersAreShownAsInBarMode(t *testing.T) {
	resources := make([]*types.GroupResource, progresstest.Resources)
	for i := range resources {
		resources[i] = res("", "Kind")
	}
	resources[0] = res("apps", "Deployment")
	p := newTUIProgress(resources, Info{})
	now := time.Now()
	p.model.start = now
	p.model.now = func() time.Time { return now }
	for range progresstest.Workers {
		p.NewWorker()
	}
	m := p.model
	// the view has a margin of one column
	m.Update(tea.WindowSizeMsg{Width: progresstest.Width + len(margin), Height: 40})
	progresstest.Run(driver{m})

	got := progresstest.Lines(m.render())
	// the rows of the scenario, without its header line
	for _, want := range progresstest.Running[1:] {
		found := false
		for _, line := range got {
			if strings.TrimRight(line, " ") == strings.TrimRight(want, " ") {
				found = true
			}
		}
		if !found {
			t.Errorf("row %q not found in:\n%s", want, strings.Join(got, "\n"))
		}
	}
}

// fakeExcluder collects the excluded kinds.
type fakeExcluder struct {
	kinds []string
	err   error
}

func (f *fakeExcluder) Exclude(groupKind string) error {
	if f.err != nil {
		return f.err
	}
	f.kinds = append(f.kinds, groupKind)
	return nil
}

func (f *fakeExcluder) Include(groupKind string) error {
	if f.err != nil {
		return f.err
	}
	f.kinds = slices.DeleteFunc(f.kinds, func(k string) bool { return k == groupKind })
	return nil
}

// pressExclude presses the exclude key and applies the result of the action.
func pressExclude(t *testing.T, m *model) {
	t.Helper()
	cmd := press(m, "x")
	if cmd == nil {
		t.Fatal("exclude action expected")
	}
	m.Update(cmd())
}

func TestExcludeAndInclude(t *testing.T) {
	m := defaultModel()
	excluder := &fakeExcluder{}
	m.info.Excluder = excluder
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	if view := ansi.Strip(m.render()); !strings.Contains(view, "x exclude") || strings.Contains(view, "⊘") {
		t.Errorf("exclude hint and no excluded kind expected:\n%s", view)
	}

	press(m, "down")
	pressExclude(t, m)
	if !slices.Equal(excluder.kinds, []string{"apps.Deployment"}) {
		t.Errorf("unexpected excluded kinds: %v", excluder.kinds)
	}
	view := ansi.Strip(m.render())
	for _, want := range []string{
		// the kind keeps its state
		"⊘ · queued", "1 excluded", "x include", "excluded in the config file",
		"excluded apps.Deployment in the config file, applies from the next export",
	} {
		if !strings.Contains(view, want) {
			t.Errorf("%q expected:\n%s", want, view)
		}
	}
	if m.totals.done != 0 || m.selected().state != stateQueued {
		t.Error("the export must not be changed by excluding a kind")
	}

	// the other kinds can still be excluded, the notice is removed by the next key
	press(m, "down")
	if view := ansi.Strip(m.render()); !strings.Contains(view, "x exclude") || strings.Contains(view, "applies from") {
		t.Errorf("exclude hint without notice expected:\n%s", view)
	}

	// an excluded kind is included again, also when the export is done
	m.Update(finishMsg{})
	m.Update(doneMsg{})
	press(m, "g", "down")
	pressExclude(t, m)
	if len(excluder.kinds) != 0 || m.selected().excluded {
		t.Errorf("kind expected to be included again: %v", excluder.kinds)
	}
	view = ansi.Strip(m.render())
	if strings.Contains(view, "⊘") || !strings.Contains(view, "included apps.Deployment again") {
		t.Errorf("no excluded kind expected:\n%s", view)
	}
}

func TestExcludeFails(t *testing.T) {
	m := defaultModel()
	m.info.Excluder = &fakeExcluder{err: errors.New("read-only\nfile")}
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	pressExclude(t, m)
	view := ansi.Strip(m.render())
	if m.selected().excluded || !strings.Contains(view, "exclude ConfigMap failed: read-only file") {
		t.Errorf("error expected:\n%s", view)
	}
}

func TestExcludeNeedsConfigFile(t *testing.T) {
	m := defaultModel()
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	if view := ansi.Strip(m.render()); strings.Contains(view, "x exclude") {
		t.Errorf("no exclude hint expected:\n%s", view)
	}
	if cmd := press(m, "x"); cmd != nil {
		t.Error("no action expected without a config file")
	}
	if view := ansi.Strip(m.render()); !strings.Contains(view, "config file is used (--config or "+types.EnvConfig+")") {
		t.Errorf("notice expected:\n%s", view)
	}
	press(m, "?")
	if view := ansi.Strip(m.render()); !strings.Contains(view, "needs a config file: --config or "+types.EnvConfig+")") {
		t.Errorf("help expected:\n%s", view)
	}

	// while the filter is edited, the key is part of the filter
	m.info.Excluder = &fakeExcluder{}
	press(m, "?", "/")
	if cmd := press(m, "x"); cmd != nil || m.filter != "x" {
		t.Errorf("filter expected, got %q", m.filter)
	}
}
