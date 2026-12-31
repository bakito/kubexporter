// Package progresstest holds a scenario all progress modes showing bars have to render the same way.
package progresstest

import (
	"regexp"
	"strings"

	"github.com/charmbracelet/x/ansi"

	"github.com/bakito/kubexporter/internal/export/progress"
)

const (
	// Width is the terminal width the scenario is rendered with.
	Width = 100
	// Resources is the number of kinds of the scenario.
	Resources = 8
	// LabelWidth is the width of the longest label of the scenario.
	LabelWidth = len("apps.Deployment")
	// Workers is the number of workers of the scenario.
	Workers = 4
)

// Driver applies the steps of the scenario to a progress mode.
type Driver interface {
	StartKind(worker int)
	Search(step progress.Step)
	Export(step progress.Step)
	Add(worker, inc int)
	Main()
	Error()
}

// Run runs the scenario with several workers, each one in a different state:
//   - worker 1 exports the second page of a kind
//   - worker 2 is still searching
//   - worker 3 found a kind without instances
//   - worker 4 did not start yet
func Run(d Driver) {
	d.StartKind(1)
	d.Search(progress.Step{WorkerID: 1, CurrentKind: "apps.Deployment", PageSize: 10, CurrentPage: 2})
	d.Add(1, 1)
	d.Export(progress.Step{WorkerID: 1, CurrentKind: "apps.Deployment", PageSize: 10, CurrentPage: 2, Total: 12})
	d.Add(1, 3)

	d.StartKind(2)
	d.Search(progress.Step{WorkerID: 2, CurrentKind: "batch.CronJob"})

	d.StartKind(3)
	d.Search(progress.Step{WorkerID: 3, CurrentKind: "Secret"})
	d.Add(3, 1)
	d.Export(progress.Step{WorkerID: 3, CurrentKind: "Secret", Total: 0})

	d.Main()
	d.Main()
	d.Error()
}

// Running is the expected view while the scenario is running.
var Running = []string{
	"  kubexporter  ❗ 1 error  ctrl+c to cancel",
	"     0s 📦 Resources        ━━━━━━━━━━━───────────────────────────────   25%          2/8",
	"     0s 👷 apps.Deployment  ━━━━━━━━━━━───────────────────────────────   25%         3/12  page 2",
	"     0s 🔍 batch.CronJob    ──────────────────────────────────────────    0%",
	"     0s 🔍 Secret           ━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━  100%",
	"           idle             ──────────────────────────────────────────    0%",
}

// Finished is the expected view after the scenario finished.
var Finished = []string{
	"  kubexporter  ❗ 1 error",
	"     0s 📦 Resources        ━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━  100%          8/8",
	"  ❗ 8 kinds exported, 1 with errors",
}

// Canceled is the expected view after the scenario was canceled.
var Canceled = []string{
	"  kubexporter  ❗ 1 error",
	"     0s 📦 Resources        ━━━━━━━━━━━───────────────────────────────   25%          2/8",
	"  🛑 canceled after 2 of 8 kinds",
}

var elapsed = regexp.MustCompile(`^ +\d+s `)

// Lines returns the plain lines of a rendered view: without styling, trailing spaces
// and empty lines. The elapsed times are normalized to 0s.
func Lines(view string) []string {
	var lines []string
	for line := range strings.SplitSeq(ansi.Strip(view), "\n") {
		line = strings.TrimRight(line, " \r")
		if line == "" {
			continue
		}
		lines = append(lines, elapsed.ReplaceAllString(line, "     0s "))
	}
	return lines
}
