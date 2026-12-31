// Package simple is a progress printing one line for every exported kind.
package simple

import (
	"github.com/bakito/kubexporter/internal/export/progress"
	"github.com/bakito/kubexporter/internal/log"
	"github.com/bakito/kubexporter/internal/types"
)

// NewProgress creates a progress printing one line for every exported kind.
func NewProgress(l log.YALI, resources []*types.GroupResource) progress.Progress {
	return &simpleProgress{l: l, labelWidth: progress.LabelWidth(resources)}
}

type simpleProgress struct {
	l log.YALI
	// labelWidth is the width of the kind column.
	labelWidth int
}

func (*simpleProgress) Async() bool {
	return false
}

func (*simpleProgress) Run() error {
	return nil
}

func (s *simpleProgress) NewWorker() progress.Progress {
	return s
}

func (*simpleProgress) Finish() {
}

func (*simpleProgress) StartKind(_ types.GroupResource) {
}

// FinishKind prints the line of the kind. Kinds skipped by a canceled export are not printed.
func (s *simpleProgress) FinishKind(res types.GroupResource) {
	kind := res.GroupKind()
	switch res.Error {
	case "":
		s.l.Checkf("%-*s  %6d resources  %s\n", s.labelWidth, kind, res.ExportedInstances,
			types.FormatDuration(res.QueryDuration+res.ExportDuration))
	case types.ErrorCanceled:
	default:
		s.l.Printf("  ! %-*s  %s\n", s.labelWidth, kind, res.Error)
	}
}

func (*simpleProgress) NewSearchBar(_ progress.Step) {
}

func (*simpleProgress) NewExportBar(_ progress.Step) {
}

func (*simpleProgress) IncrementResourceBarBy(_, _ int) {
}

func (*simpleProgress) AddError() {
}
