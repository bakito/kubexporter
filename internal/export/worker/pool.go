package worker

import (
	"context"

	wp "github.com/vardius/worker-pool/v3"

	"github.com/bakito/kubexporter/internal/types"
)

// RunExport run the export with the given workers.
func RunExport(ctx context.Context, workers []Worker, resources []*types.GroupResource) (*Stats, error) {
	poolSize := len(resources)

	// create new pool
	pool := wp.New[*types.GroupResource](poolSize)

	for _, w := range workers {
		pool.AddWorker(w.GenerateWork())
	}

	var delegateErr error
	for i, res := range resources {
		if err := pool.Delegate(ctx, res); err != nil {
			// the remaining resources are not exported anymore
			for _, skipped := range resources[i:] {
				skipped.Error = canceled
			}
			if ctx.Err() == nil {
				delegateErr = err
			}
			break
		}
	}

	// stop all workers after jobs are done
	pool.Stop()
	st := &Stats{}
	for _, w := range workers {
		st.Add(new(w.Stop()))
	}
	// the stats are also returned if the export was canceled; the cancellation itself
	// is reported by the context
	return st, delegateErr
}
