package bar

import (
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/bakito/kubexporter/internal/export/progress"
	"github.com/bakito/kubexporter/internal/export/progress/progresstest"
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

func newTestProgress(kinds ...string) (*barProgress, *model) {
	p := newBarProgress(testResources(kinds...))
	return p, p.model
}

// driver applies the shared scenario to the model.
type driver struct {
	m *model
}

func (d driver) StartKind(worker int)      { d.m.Update(startKindMsg(worker)) }
func (d driver) Search(step progress.Step) { d.m.Update(searchMsg(step)) }
func (d driver) Export(step progress.Step) { d.m.Update(exportMsg(step)) }
func (d driver) Add(worker, inc int)       { d.m.Update(updateWorkerMsq{workerID: worker, incr: inc}) }
func (d driver) Main()                     { d.m.Update(updateMainMsg(1)) }
func (d driver) Error()                    { d.m.Update(errorMsg(1)) }

func scenario(t *testing.T) *model {
	t.Helper()
	kinds := make([]string, progresstest.Resources)
	for i := range kinds {
		kinds[i] = "Kind"
	}
	kinds[0] = "apps.Deployment"
	p, m := newTestProgress(kinds...)
	for range progresstest.Workers {
		p.NewWorker()
	}
	m.Update(tea.WindowSizeMsg{Width: progresstest.Width})
	progresstest.Run(driver{m})
	return m
}

func assertView(t *testing.T, m *model, want []string) {
	t.Helper()
	got := progresstest.Lines(m.render())
	if !slices.Equal(got, want) {
		t.Errorf("unexpected view:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// TestSharedScenario makes sure the view is the same as in all other progress modes showing bars.
func TestSharedScenario(t *testing.T) {
	t.Run("running", func(t *testing.T) {
		assertView(t, scenario(t), progresstest.Running)
	})
	t.Run("finished", func(t *testing.T) {
		m := scenario(t)
		if _, cmd := m.Update(finishMsg(true)); cmd == nil {
			t.Error("expected the program to be quit on finish")
		}
		assertView(t, m, progresstest.Finished)
	})
	t.Run("canceled", func(t *testing.T) {
		m := scenario(t)
		m.Update(finishMsg(false))
		assertView(t, m, progresstest.Canceled)
	})
}

func TestMainBarDoesNotOverflow(t *testing.T) {
	_, m := newTestProgress("Pod", "Deployment")

	for range 5 {
		m.Update(updateMainMsg(1))
	}
	if m.done != m.resources {
		t.Errorf("expected done to be %d, but was %d", m.resources, m.done)
	}
}

func TestUnknownWorkerIsIgnored(_ *testing.T) {
	p, m := newTestProgress("Pod")
	p.NewWorker()

	// must not panic
	m.Update(searchMsg(progress.Step{WorkerID: 5, CurrentKind: "Pod"}))
	m.Update(updateWorkerMsq{workerID: 0, incr: 1})
	m.Update(startKindMsg(7))
}

func TestWorkersHaveOwnIDs(t *testing.T) {
	p, _ := newTestProgress("Pod")
	for want := 1; want <= 3; want++ {
		w, ok := p.NewWorker().(*workerProgress)
		if !ok || w.id != want {
			t.Errorf("expected worker %d, but got %+v", want, w)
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

func TestRowsNeverWrapOnNarrowTerminals(t *testing.T) {
	long := "verylonggroup.subdomain.example.com.SomeVeryLongCustomResourceKindName"
	for _, width := range []int{54, 60, 80, 100, 200} {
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
		if !strings.Contains(out, progress.LabelIdle) {
			t.Errorf("width %d: expected the second worker to be idle:\n%s", width, out)
		}
	}
}
