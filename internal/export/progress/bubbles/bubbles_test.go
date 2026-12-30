package bubbles

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/bakito/kubexporter/internal/export/progress"
	"github.com/bakito/kubexporter/internal/types"
)

func testResources(kinds ...string) []*types.GroupResource {
	var resources []*types.GroupResource
	for _, kind := range kinds {
		resources = append(resources, &types.GroupResource{
			APIGroup:    "",
			APIVersion:  "v1",
			APIResource: metav1.APIResource{Kind: kind},
		})
	}
	return resources
}

func newTestProgress(kinds ...string) (*bubblesProgress, *model) {
	p := newBubblesProgress(testResources(kinds...))
	return p, p.model
}

func TestMainBarStartsAtZero(t *testing.T) {
	_, m := newTestProgress("Pod", "Deployment", "Service")

	if m.mainPercent() != 0 {
		t.Errorf("expected main progress to start at 0, but was %v", m.mainPercent())
	}
}

func TestMainBarReaches100(t *testing.T) {
	p, m := newTestProgress("Pod", "Deployment", "Service")
	p.NewWorker()

	for range 3 {
		m.Update(updateMainMsg(1))
	}

	if m.mainPercent() != 1 {
		t.Errorf("expected main progress to be 1, but was %v", m.mainPercent())
	}
}

func TestMainBarDoesNotOverflow(t *testing.T) {
	_, m := newTestProgress("Pod", "Deployment")

	for range 5 {
		m.Update(updateMainMsg(1))
	}

	if m.mainPercent() != 1 {
		t.Errorf("expected main progress to be 1, but was %v", m.mainPercent())
	}
	if m.done != m.resources {
		t.Errorf("expected done to be %d, but was %d", m.resources, m.done)
	}
}

func TestSearchBar(t *testing.T) {
	p, m := newTestProgress("Pod")
	p.NewWorker()

	m.Update(searchMsg(progress.Step{WorkerID: 1, CurrentKind: "Pod"}))
	if m.workerStates[0].percent != 0 {
		t.Errorf("expected search progress to start at 0, but was %v", m.workerStates[0].percent)
	}

	m.Update(updateWorkerMsq{workerID: 1, incr: 1})
	if m.workerStates[0].percent != 1 {
		t.Errorf("expected search progress to be 1, but was %v", m.workerStates[0].percent)
	}
}

func TestExportBarReaches100(t *testing.T) {
	p, m := newTestProgress("Pod")
	p.NewWorker()

	m.Update(exportMsg(progress.Step{WorkerID: 1, CurrentKind: "Pod", Total: 4}))
	if m.workerStates[0].percent != 0 {
		t.Errorf("expected export progress to start at 0, but was %v", m.workerStates[0].percent)
	}

	for range 4 {
		m.Update(updateWorkerMsq{workerID: 1, incr: 1})
	}
	if m.workerStates[0].percent != 1 {
		t.Errorf("expected export progress to be 1, but was %v", m.workerStates[0].percent)
	}

	// must not overflow
	m.Update(updateWorkerMsq{workerID: 1, incr: 10})
	if m.workerStates[0].percent != 1 {
		t.Errorf("expected export progress to stay at 1, but was %v", m.workerStates[0].percent)
	}
}

func TestEmptyExportBarIsComplete(t *testing.T) {
	p, m := newTestProgress("Pod")
	p.NewWorker()

	m.Update(exportMsg(progress.Step{WorkerID: 1, CurrentKind: "Pod", Total: 0}))
	if m.workerStates[0].percent != 1 {
		t.Errorf("expected export progress to be 1, but was %v", m.workerStates[0].percent)
	}
}

func TestFinishCompletesEverything(t *testing.T) {
	p, m := newTestProgress("Pod", "Deployment")
	p.NewWorker()
	p.NewWorker()

	m.Update(exportMsg(progress.Step{WorkerID: 1, CurrentKind: "Pod", Total: 10}))
	m.Update(updateWorkerMsq{workerID: 1, incr: 3})
	m.Update(searchMsg(progress.Step{WorkerID: 2, CurrentKind: "Deployment"}))

	_, cmd := m.Update(finishMsg(true))
	if cmd == nil {
		t.Error("expected the program to be quit on finish")
	}

	if m.mainPercent() != 1 {
		t.Errorf("expected main progress to be 1, but was %v", m.mainPercent())
	}
	for i, state := range m.workerStates {
		if state.percent != 1 {
			t.Errorf("expected worker %d progress to be 1, but was %v", i+1, state.percent)
		}
		if state.icon != iconDone {
			t.Errorf("expected worker %d icon to be %q, but was %q", i+1, iconDone, state.icon)
		}
	}
}

func TestUnknownWorkerIsIgnored(_ *testing.T) {
	p, m := newTestProgress("Pod")
	p.NewWorker()

	// must not panic
	m.Update(searchMsg(progress.Step{WorkerID: 5, CurrentKind: "Pod"}))
	m.Update(updateWorkerMsq{workerID: 0, incr: 1})
}

func TestViewRowsAreAligned(t *testing.T) {
	p, m := newTestProgress("ConfigMap", "apps/StatefulSet")
	p.NewWorker()
	p.NewWorker()

	m.Update(tea.WindowSizeMsg{Width: 120})
	m.Update(exportMsg(progress.Step{WorkerID: 1, CurrentKind: "ConfigMap", Total: 10}))
	m.Update(updateWorkerMsq{workerID: 1, incr: 4})
	m.Update(searchMsg(progress.Step{WorkerID: 2, CurrentKind: "apps/StatefulSet"}))

	var columns []int
	for line := range strings.SplitSeq(m.render(), "\n") {
		plain := ansi.Strip(line)
		if idx := strings.IndexAny(plain, "━─"); idx >= 0 {
			columns = append(columns, idx)
		}
	}
	if len(columns) != 3 {
		t.Fatalf("expected 3 progress bars, but got %d", len(columns))
	}
	for i, c := range columns {
		if c != columns[0] {
			t.Errorf("bar of line %d starts at %d, but expected %d:\n%s", i, c, columns[0], m.render())
		}
	}
}

func TestOnlyCancelKeysCancelTheExport(t *testing.T) {
	p, m := newTestProgress("Pod")
	p.NewWorker()
	canceled := 0
	m.cancel = func() { canceled++ }

	// any other key must be ignored, the progress must stay visible
	for _, key := range []tea.KeyPressMsg{{Code: 'a', Text: "a"}, {Code: tea.KeyEnter}, {Code: tea.KeySpace, Text: " "}} {
		if _, cmd := m.Update(key); cmd != nil {
			t.Errorf("expected key %q to be ignored", key.String())
		}
	}
	if canceled != 0 || m.canceled {
		t.Fatal("expected the export not to be canceled by other keys")
	}

	for _, key := range []tea.KeyPressMsg{{Code: 'c', Mod: tea.ModCtrl}, {Code: 'q', Text: "q"}, {Code: tea.KeyEscape}} {
		m.canceled = false
		before := canceled
		_, cmd := m.Update(key)
		if cmd == nil {
			t.Errorf("expected key %q to quit the progress", key.String())
		}
		if canceled != before+1 || !m.canceled {
			t.Errorf("expected key %q to cancel the export", key.String())
		}
	}
}

func TestFinishOfCanceledExportDoesNotCompleteTheBars(t *testing.T) {
	p, m := newTestProgress("Pod", "Deployment")
	p.NewWorker()
	m.Update(updateMainMsg(1))

	m.Update(finishMsg(false))

	if m.mainPercent() != 0.5 {
		t.Errorf("expected main progress to stay at 0.5, but was %v", m.mainPercent())
	}
	if out := ansi.Strip(m.render()); !strings.Contains(out, "canceled after 1 of 2 kinds") {
		t.Errorf("expected the view to show the cancellation, but got:\n%s", out)
	}
}

func TestErrorsAreShown(t *testing.T) {
	p, m := newTestProgress("Pod")
	p.NewWorker()

	m.Update(errorMsg(1))
	m.Update(errorMsg(1))
	if out := ansi.Strip(m.render()); !strings.Contains(out, "2 errors") {
		t.Errorf("expected the header to show the errors, but got:\n%s", out)
	}

	m.Update(finishMsg(true))
	if out := ansi.Strip(m.render()); !strings.Contains(out, "1 kind exported, 2 with errors") {
		t.Errorf("expected the summary to show the errors, but got:\n%s", out)
	}
}

func TestRowsNeverWrapOnNarrowTerminals(t *testing.T) {
	long := "verylonggroup.subdomain.example.com.SomeVeryLongCustomResourceKindName"
	for _, width := range []int{50, 60, 80, 100, 200} {
		p, m := newTestProgress("Pod", long)
		p.NewWorker()
		p.NewWorker()

		m.Update(tea.WindowSizeMsg{Width: width})
		m.Update(exportMsg(progress.Step{WorkerID: 1, CurrentKind: long, Total: 12345, PageSize: 500, CurrentPage: 12}))
		m.Update(updateWorkerMsq{workerID: 1, incr: 12345})

		for line := range strings.SplitSeq(m.render(), "\n") {
			if w := ansi.StringWidth(line); w > width {
				t.Errorf("width %d: line is %d cells wide:\n%s", width, w, ansi.Strip(line))
			}
		}
		out := ansi.Strip(m.render())
		if !strings.Contains(out, "12345/12345") {
			t.Errorf("width %d: expected the counters to be shown:\n%s", width, out)
		}
		if !strings.Contains(out, labelIdle) {
			t.Errorf("width %d: expected the second worker to be idle:\n%s", width, out)
		}
	}
}
