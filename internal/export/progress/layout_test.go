package progress

import (
	"testing"
	"time"

	"github.com/charmbracelet/colorprofile"
	"github.com/mattn/go-runewidth"
)

func TestFit(t *testing.T) {
	tests := []struct {
		value string
		width int
		want  string
	}{
		{"Pod", 6, "Pod   "},
		{"Pod", 3, "Pod"},
		{"apps.Deployment", 8, "apps.De…"},
		{"Pod", 0, ""},
	}
	for _, tt := range tests {
		got := Fit(tt.value, tt.width)
		if got != tt.want {
			t.Errorf("Fit(%q, %d) = %q, want %q", tt.value, tt.width, got, tt.want)
		}
		if runewidth.StringWidth(got) != max(tt.width, 0) {
			t.Errorf("Fit(%q, %d) has width %d", tt.value, tt.width, runewidth.StringWidth(got))
		}
	}
}

func TestFitLabelWidth(t *testing.T) {
	tests := []struct {
		name                 string
		wanted, width, fixed int
		want                 int
	}{
		{"unknown terminal width", 60, 0, 40, 60},
		{"wide terminal", 30, 200, 40, 30},
		{"narrow terminal", 60, 80, 40, 30},
		{"very narrow terminal", 60, 40, 40, MinLabelWidth},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := FitLabelWidth(tt.wanted, tt.width, tt.fixed); got != tt.want {
				t.Errorf("FitLabelWidth() = %d, want %d", got, tt.want)
			}
		})
	}
}

func TestWorkerStateRows(t *testing.T) {
	now := time.Now()
	w := &WorkerState{}

	if r := w.Row(now); !r.Idle || r.Label != LabelIdle || r.Elapsed >= 0 || r.Percent != 0 {
		t.Errorf("unexpected idle row: %+v", r)
	}

	w.StartKind(now.Add(-3 * time.Second))
	w.Search(Step{CurrentKind: "Pod", PageSize: 10, CurrentPage: 1})
	if r := w.Row(now); r.Icon != IconSearch || r.Percent != 0 || r.Counters != "" || r.Elapsed != 3*time.Second {
		t.Errorf("unexpected search row: %+v", r)
	}
	w.Add(1)
	if r := w.Row(now); r.Percent != 1 || r.Counters != "" {
		t.Errorf("unexpected finished search row: %+v", r)
	}

	// nothing to export: the finished search step is kept
	w.Export(Step{CurrentKind: "Pod", Total: 0})
	if r := w.Row(now); r.Icon != IconSearch || r.Percent != 1 {
		t.Errorf("unexpected row of a kind without instances: %+v", r)
	}

	w.Export(Step{CurrentKind: "Pod", Total: 4, PageSize: 10, CurrentPage: 2})
	w.Add(1)
	if r := w.Row(now); r.Icon != IconExport || r.Percent != 0.25 || r.Counters != "1/4" || r.Page != "page 2" {
		t.Errorf("unexpected export row: %+v", r)
	}
	// must not overflow
	w.Add(10)
	if cur, total := w.Progress(); cur != 4 || total != 4 {
		t.Errorf("expected 4/4, but got %d/%d", cur, total)
	}
}

func TestRowCellsHaveAFixedWidth(t *testing.T) {
	rows := []Row{
		MainRow(75*time.Second, 3, 120),
		{Elapsed: -1, Label: LabelIdle, Idle: true},
		{
			Elapsed: time.Second, Icon: IconExport, Label: "a.very.long.group.Kind",
			Percent: 1, Counters: "12345/12345", Page: "page 12",
		},
	}
	for _, wide := range []bool{true, false} {
		for _, r := range rows {
			got := runewidth.StringWidth(r.ElapsedCell() + r.LabelCell(10) + r.DetailsCell(wide))
			if want := FixedWidth(wide) + 10; got != want {
				t.Errorf("wide %v: row %q is %d cells wide, want %d", wide, r.Label, got, want)
			}
		}
	}
}

func TestHeaderAndSummary(t *testing.T) {
	st := NewStyles(colorprofile.ASCII)
	tests := []struct{ got, want string }{
		{Header(st, 0, true), "  kubexporter  ctrl+c to cancel"},
		{Header(st, 2, false), "  kubexporter  ❗ 2 errors"},
		{Summary(st, 5, 5, 0, false), "  ✅ 5 kinds exported"},
		{Summary(st, 1, 1, 1, false), "  ❗ 1 kind exported, 1 with errors"},
		{Summary(st, 2, 5, 1, true), "  🛑 canceled after 2 of 5 kinds"},
	}
	for _, tt := range tests {
		if tt.got != tt.want {
			t.Errorf("got %q, want %q", tt.got, tt.want)
		}
	}
}
