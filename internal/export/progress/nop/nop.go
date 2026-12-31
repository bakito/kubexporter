package nop

import (
	"github.com/bakito/kubexporter/internal/export/progress"
	"github.com/bakito/kubexporter/internal/types"
)

func NewProgress() progress.Progress {
	return &nilProgress{}
}

type nilProgress struct{}

func (*nilProgress) Async() bool {
	return false
}

func (*nilProgress) Run() error {
	return nil
}

func (*nilProgress) NewSearchBar(_ progress.Step) {
}

func (*nilProgress) NewExportBar(_ progress.Step) {
}

func (*nilProgress) StartKind(_ types.GroupResource) {
}

func (*nilProgress) Finish() {
}

func (n *nilProgress) NewWorker() progress.Progress {
	return n
}

func (*nilProgress) FinishKind(_ types.GroupResource) {
}

func (*nilProgress) IncrementResourceBarBy(_, _ int) {
}

func (*nilProgress) AddError() {
}
