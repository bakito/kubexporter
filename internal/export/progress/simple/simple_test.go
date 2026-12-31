package simple

import (
	"io"
	"os"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/bakito/kubexporter/internal/log"
	"github.com/bakito/kubexporter/internal/types"
)

func capture(t *testing.T, f func()) string {
	t.Helper()
	old := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	defer func() { os.Stdout = old }()
	f()
	_ = w.Close()
	out, _ := io.ReadAll(r)
	return string(out)
}

func TestFinishKindPrintsALinePerKind(t *testing.T) {
	ok := types.GroupResource{APIGroup: "apps", APIResource: metav1.APIResource{Kind: "Deployment"}, ExportedInstances: 3}
	failed := types.GroupResource{APIResource: metav1.APIResource{Kind: "Secret"}, Error: "Forbidden"}
	canceled := types.GroupResource{APIResource: metav1.APIResource{Kind: "Pod"}, Error: types.ErrorCanceled}

	out := capture(t, func() {
		p := NewProgress(log.New(false, true), []*types.GroupResource{&ok, &failed, &canceled})
		w := p.NewWorker()
		for _, r := range []types.GroupResource{ok, failed, canceled} {
			w.StartKind(r)
			w.FinishKind(r)
		}
		p.Finish()
	})

	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected a line for each kind not canceled, got:\n%s", out)
	}
	if !strings.Contains(lines[0], "apps.Deployment") || !strings.Contains(lines[0], "3 resources") {
		t.Errorf("unexpected line %q", lines[0])
	}
	if !strings.Contains(lines[1], "! Secret") || !strings.Contains(lines[1], "Forbidden") {
		t.Errorf("unexpected line for a failed kind %q", lines[1])
	}
}
