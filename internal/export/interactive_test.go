package export

import (
	"bytes"
	"strings"
	"testing"

	"github.com/bakito/kubexporter/internal/export/progress"
	"github.com/bakito/kubexporter/internal/export/progress/nop"
	"github.com/bakito/kubexporter/internal/log"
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
