package export

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bakito/kubexporter/internal/export/progress"
	"github.com/bakito/kubexporter/internal/export/progress/nop"
	"github.com/bakito/kubexporter/internal/log"
	"github.com/bakito/kubexporter/internal/types"
)

// fakeView collects the lines shown within an interactive progress view.
type fakeView struct {
	progress.Progress

	lines []string
}

func (f *fakeView) Log(line string) { f.lines = append(f.lines, line) }
func (*fakeView) Done(error)        {}

func TestViewOutput(t *testing.T) {
	view := &fakeView{Progress: nop.NewProgress()}
	out := &viewOutput{view: view}
	l := log.New(false, true)
	restore := l.Redirect(out)

	var printed string
	stdout := captureStdout(t, func() {
		l.Printf("  first line\npartial")
		l.Printf(" line\n\n")
		out.forward(false)
		l.Printf("summary table\n")
		out.forward(true)
		l.Printf("archive created\n")
		if got := strings.Join(view.lines, "|"); got != "first line|partial line|archive created" {
			t.Errorf("unexpected lines in the view: %q", got)
		}

		// closing the view prints everything collected, once
		out.release()
		out.release()
		// output of work still running is printed directly
		l.Printf("uploaded\n")
		restore()
		l.Printf("result\n")
	})
	printed = stdout

	want := "  first line\npartial line\n\nsummary table\narchive created\nuploaded\nresult\n"
	if printed != want {
		t.Errorf("unexpected output:\n%q\nwant:\n%q", printed, want)
	}
	if len(view.lines) != 3 {
		t.Errorf("no lines expected in the view after it was closed: %v", view.lines)
	}
}

func TestLoggerRedirect(t *testing.T) {
	l := log.New(false, true)
	var buf bytes.Buffer
	restore := l.Redirect(&buf)
	stdout := captureStdout(t, func() {
		l.Printf("redirected\n")
		restore()
		l.Printf("direct\n")
	})
	if buf.String() != "redirected\n" || stdout != "direct\n" {
		t.Errorf("buffer %q, stdout %q", buf.String(), stdout)
	}
}

func TestViewInfoExcluder(t *testing.T) {
	config := types.NewConfig(nil, nil)
	e := &exporter{config: config, l: log.New(true, false)}
	if e.viewInfo().Excluder != nil {
		t.Error("kinds can not be excluded without a config file")
	}

	file := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(file, []byte("worker: 2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := types.UpdateFrom(config, file); err != nil {
		t.Fatal(err)
	}
	excluder := e.viewInfo().Excluder
	if excluder == nil {
		t.Fatal("excluder expected with a config file")
	}
	if err := excluder.Exclude("apps.ReplicaSet"); err != nil {
		t.Fatal(err)
	}
	if err := excluder.Exclude("Pod"); err != nil {
		t.Fatal(err)
	}
	if err := excluder.Include("apps.ReplicaSet"); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if want := "worker: 2\nexcluded:\n  kinds:\n    - Pod\n"; string(b) != want {
		t.Errorf("unexpected config file:\n%s", b)
	}
	// the running export is not changed
	if len(config.Excluded.Kinds) != 0 {
		t.Errorf("unexpected excluded kinds: %v", config.Excluded.Kinds)
	}
}
