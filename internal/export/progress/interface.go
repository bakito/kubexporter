package progress

import "github.com/bakito/kubexporter/internal/types"

// Progress visualizes the progress of the export.
type Progress interface {
	// Async reports whether Run blocks until the progress is finished, so the export
	// has to run in its own goroutine.
	Async() bool
	// Run runs the progress view until it is finished.
	Run() error
	// NewWorker returns the progress of a single worker.
	NewWorker() Progress
	// Finish is called when the export is done or was canceled.
	Finish()

	// StartKind is called when a worker starts with the export of a kind.
	StartKind(res types.GroupResource)
	// FinishKind is called when a worker is done with a kind, also if the kind was skipped
	// because the export was canceled. The resource is a copy holding the final values.
	FinishKind(res types.GroupResource)
	// NewSearchBar is called when a worker queries the instances of a kind.
	NewSearchBar(step Step)
	// NewExportBar is called when a worker exports the queried instances.
	NewExportBar(step Step)
	// IncrementResourceBarBy reports the progress of the current step of a worker.
	IncrementResourceBarBy(id, inc int)
	// AddError is called for every kind an error occurred for.
	AddError()
}

// Interactive is a progress view that stays open after the export is done.
// The output of everything following the export is shown within the view.
type Interactive interface {
	Progress
	// Log shows a line printed after the export, e.g. by the post processing.
	Log(line string)
	// Done is called when all work is done. The view waits to be closed by the user.
	Done(err error)
}

type Step struct {
	WorkerID    int
	CurrentKind string
	PageSize    int
	CurrentPage int
	Total       int
}

// Canceler cancels the running export.
type Canceler func()
