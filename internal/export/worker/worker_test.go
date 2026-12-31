package worker

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/ghodss/yaml"
	"github.com/google/uuid"
	gm "go.uber.org/mock/gomock"
	appsv1 "k8s.io/api/apps/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	amtypes "k8s.io/apimachinery/pkg/types"
	"k8s.io/cli-runtime/pkg/genericclioptions"

	"github.com/bakito/kubexporter/internal/client"
	"github.com/bakito/kubexporter/internal/export/progress/nop"
	mock "github.com/bakito/kubexporter/internal/mocks/client"
	"github.com/bakito/kubexporter/internal/types"
)

func setupWorker(t *testing.T) (*worker, string) {
	t.Helper()
	tmpDir := t.TempDir()
	mockCtrl := gm.NewController(t)
	mockClient := mock.NewMockInterface(mockCtrl)
	config := types.NewConfig(nil, &genericclioptions.PrintFlags{
		OutputFormat:       new(types.DefaultFormat),
		JSONYamlPrintFlags: genericclioptions.NewJSONYamlPrintFlags(),
	})
	config.Target = tmpDir

	err := config.Validate()
	if err != nil {
		t.Fatal(err)
	}

	w := &worker{
		config: config,
		ac:     &client.APIClient{Client: mockClient},
		prog:   nop.NewProgress(),
	}
	return w, tmpDir
}

func getTestData() (*types.GroupResource, *unstructured.UnstructuredList) {
	res := &types.GroupResource{
		APIGroup:        "",
		APIVersion:      "v1",
		APIGroupVersion: "v1",
		APIResource: metav1.APIResource{
			Kind:       "Deployment",
			Namespaced: true,
		},
	}

	dl := &appsv1.DeploymentList{
		Kind: "DeploymentList",
		Items: []appsv1.Deployment{
			deployment(1, 1),
			deployment(1, 2),
			deployment(2, 1),
		},
	}

	ulc, _ := runtime.DefaultUnstructuredConverter.ToUnstructured(dl)
	ul := &unstructured.UnstructuredList{}
	ul.SetUnstructuredContent(ulc)
	return res, ul
}

func TestWorker_exportLists(t *testing.T) {
	tests := []struct {
		name     string
		res      *types.GroupResource
		ul       *unstructured.UnstructuredList
		validate func(t *testing.T, tmpDir string)
	}{
		{
			name: "should do nothing with nil args",
			res:  nil,
			ul:   nil,
		},
		{
			name: "should create two dirs with one file each",
			res: func() *types.GroupResource {
				res, _ := getTestData()
				return res
			}(),
			ul: func() *unstructured.UnstructuredList {
				_, ul := getTestData()
				return ul
			}(),
			validate: func(t *testing.T, tmpDir string) {
				t.Helper()
				dirs := checkDir(t, 2, tmpDir)
				if dirs[0].Name() != "namespace-1" {
					t.Errorf("expected namespace-1, but got %s", dirs[0].Name())
				}
				if dirs[1].Name() != "namespace-2" {
					t.Errorf("expected namespace-2, but got %s", dirs[1].Name())
				}

				ns1 := checkDir(t, 1, tmpDir, dirs[0].Name())
				if ns1[0].Name() != "Deployment.yaml" {
					t.Errorf("expected Deployment.yaml, but got %s", ns1[0].Name())
				}
				l1 := unstructuredListFrom(t, tmpDir, dirs[0].Name(), ns1[0].Name())
				if len(l1.Items) != 2 {
					t.Errorf("expected 2 items, but got %d", len(l1.Items))
				}
				checkDeployment(t, 1, 1, &l1.Items[0])
				checkDeployment(t, 1, 2, &l1.Items[1])

				ns2 := checkDir(t, 1, tmpDir, dirs[1].Name())
				if ns2[0].Name() != "Deployment.yaml" {
					t.Errorf("expected Deployment.yaml, but got %s", ns2[0].Name())
				}
				l2 := unstructuredListFrom(t, tmpDir, dirs[1].Name(), ns2[0].Name())
				if len(l2.Items) != 1 {
					t.Errorf("expected 1 item, but got %d", len(l2.Items))
				}
				checkDeployment(t, 2, 1, &l2.Items[0])
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w, tmpDir := setupWorker(t)
			w.exportLists(t.Context(), tt.res, tt.ul)
			if tt.validate != nil {
				tt.validate(t, tmpDir)
			}
		})
	}
}

func TestWorker_exportSingleResources(t *testing.T) {
	tests := []struct {
		name     string
		res      *types.GroupResource
		ul       *unstructured.UnstructuredList
		validate func(t *testing.T, tmpDir string)
	}{
		{
			name: "should do nothing with nil args",
			res:  nil,
			ul:   nil,
		},
		{
			name: "should create two dirs, one with one file, one with two files each",
			res: func() *types.GroupResource {
				res, _ := getTestData()
				return res
			}(),
			ul: func() *unstructured.UnstructuredList {
				_, ul := getTestData()
				return ul
			}(),
			validate: func(t *testing.T, tmpDir string) {
				t.Helper()
				dirs := checkDir(t, 2, tmpDir)

				if dirs[0].Name() != "namespace-1" {
					t.Errorf("expected namespace-1, but got %s", dirs[0].Name())
				}
				if dirs[1].Name() != "namespace-2" {
					t.Errorf("expected namespace-2, but got %s", dirs[1].Name())
				}

				ns1 := checkDir(t, 2, tmpDir, dirs[0].Name())
				if ns1[0].Name() != "Deployment.deployment-1.yaml" {
					t.Errorf("expected Deployment.deployment-1.yaml, but got %s", ns1[0].Name())
				}
				if ns1[1].Name() != "Deployment.deployment-2.yaml" {
					t.Errorf("expected Deployment.deployment-2.yaml, but got %s", ns1[1].Name())
				}
				d11 := unstructuredFrom(t, tmpDir, dirs[0].Name(), ns1[0].Name())
				checkDeployment(t, 1, 1, d11)
				d12 := unstructuredFrom(t, tmpDir, dirs[0].Name(), ns1[1].Name())
				checkDeployment(t, 1, 2, d12)

				ns2 := checkDir(t, 1, tmpDir, dirs[1].Name())
				if ns2[0].Name() != "Deployment.deployment-1.yaml" {
					t.Errorf("expected Deployment.deployment-1.yaml, but got %s", ns2[0].Name())
				}
				d21 := unstructuredFrom(t, tmpDir, dirs[1].Name(), ns2[0].Name())
				checkDeployment(t, 2, 1, d21)
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w, tmpDir := setupWorker(t)
			w.exportSingleResources(t.Context(), tt.res, tt.ul)
			if tt.validate != nil {
				tt.validate(t, tmpDir)
			}
		})
	}
}

func TestWorker_GenerateWorkCanceled(t *testing.T) {
	w, tmpDir := setupWorker(t)
	res, _ := getTestData()

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	w.ctx = ctx
	w.GenerateWork()(res)

	if res.Error != canceled {
		t.Errorf("expected the resource to be %q, but got %q", canceled, res.Error)
	}
	if w.stats.Kinds != 0 {
		t.Errorf("expected no exported kinds, but got %d", w.stats.Kinds)
	}
	if w.stats.HasErrors() {
		t.Errorf("expected no errors, but got %d", w.stats.Errors)
	}
	checkDir(t, 0, tmpDir)
}

func TestWorker_exportSingleResourcesCanceled(t *testing.T) {
	w, tmpDir := setupWorker(t)
	res, ul := getTestData()

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	cnt, size := w.exportSingleResources(ctx, res, ul)
	if cnt != 0 || size != 0 {
		t.Errorf("expected nothing to be exported, but got %d resources with size %d", cnt, size)
	}
	if res.Error != canceled {
		t.Errorf("expected the resource to be %q, but got %q", canceled, res.Error)
	}
	checkDir(t, 0, tmpDir)
}

func TestWorker_namespacesForResource(t *testing.T) {
	w, _ := setupWorker(t)
	namespaced, _ := getTestData()
	clusterScoped := *namespaced
	clusterScoped.APIResource.Namespaced = false

	t.Run("should query all namespaces without filter", func(t *testing.T) {
		got := w.namespacesForResource(namespaced)
		if !reflect.DeepEqual(got, types.EmptyNamespaces()) {
			t.Errorf("expected all namespace query, but got %v", got)
		}
	})
	t.Run("should query all namespaces with nil filter", func(t *testing.T) {
		w.config.Namespaces = nil
		got := w.namespacesForResource(namespaced)
		if !reflect.DeepEqual(got, types.EmptyNamespaces()) {
			t.Errorf("expected all namespace query, but got %v", got)
		}
	})

	t.Run("should query every namespace filter for namespaced resources", func(t *testing.T) {
		w.config.Namespaces = []string{"namespace-1", "namespace-2"}
		got := w.namespacesForResource(namespaced)
		if !reflect.DeepEqual(got, []string{"namespace-1", "namespace-2"}) {
			t.Errorf("expected namespace filter queries, but got %v", got)
		}
	})

	t.Run("should query cluster scope for cluster resources", func(t *testing.T) {
		w.config.Namespaces = []string{"namespace-1", "namespace-2"}
		got := w.namespacesForResource(&clusterScoped)
		if !reflect.DeepEqual(got, types.EmptyNamespaces()) {
			t.Errorf("expected cluster query, but got %v", got)
		}
	})
}

func checkDir(t *testing.T, expectedFiles int, dir ...string) []os.DirEntry {
	t.Helper()
	files, err := os.ReadDir(filepath.Join(dir...))
	if err != nil {
		t.Fatalf("failed to read dir: %v", err)
	}
	if len(files) != expectedFiles {
		t.Fatalf("expected %d files, but got %d", expectedFiles, len(files))
	}
	return files
}

func checkDeployment(t *testing.T, n, d int, u *unstructured.Unstructured) {
	t.Helper()
	if u.GetNamespace() != fmt.Sprintf("namespace-%d", n) {
		t.Errorf("expected namespace-%d, but got %s", n, u.GetNamespace())
	}
	if u.GetName() != fmt.Sprintf("deployment-%d", d) {
		t.Errorf("expected deployment-%d, but got %s", d, u.GetName())
	}
	if _, ok := u.Object["status"]; ok {
		t.Error("expected status to be removed")
	}
	metadata, ok := u.Object["metadata"].(map[string]any)
	if !ok {
		t.Fatal("expected metadata to be a map")
	}
	if _, ok := metadata["uid"]; ok {
		t.Error("expected uid to be removed")
	}
}

func deployment(n, d int) appsv1.Deployment {
	return appsv1.Deployment{
		Kind:      "Deployment",
		Namespace: fmt.Sprintf("namespace-%d", n),
		Name:      fmt.Sprintf("deployment-%d", d),
		UID:       amtypes.UID(uuid.New().String()),
		Status: appsv1.DeploymentStatus{
			Replicas: 1,
		},
	}
}

func unstructuredListFrom(t *testing.T, path ...string) *unstructured.UnstructuredList {
	t.Helper()
	ul := &unstructured.UnstructuredList{}
	b, err := os.ReadFile(filepath.Join(path...))
	if err != nil {
		t.Fatalf("failed to read file: %v", err)
	}
	err = yaml.Unmarshal(b, ul)
	if err != nil {
		t.Fatalf("failed to unmarshal yaml: %v", err)
	}
	return ul
}

func unstructuredFrom(t *testing.T, path ...string) *unstructured.Unstructured {
	t.Helper()
	u := &unstructured.Unstructured{}
	b, err := os.ReadFile(filepath.Join(path...))
	if err != nil {
		t.Fatalf("failed to read file: %v", err)
	}
	err = yaml.Unmarshal(b, u)
	if err != nil {
		t.Fatalf("failed to unmarshal yaml: %v", err)
	}
	return u
}

func TestStats_Add(t *testing.T) {
	t.Run("should do nothing with nil", func(t *testing.T) {
		s := &Stats{Kinds: 1, Pages: 2, Resources: 3, ExportedSize: 100, Errors: 0}
		s.Add(nil)
		if s.Kinds != 1 || s.Pages != 2 || s.Resources != 3 || s.ExportedSize != 100 || s.Errors != 0 {
			t.Error("expected stats to be unchanged after adding nil")
		}
	})

	t.Run("should accumulate values", func(t *testing.T) {
		s := &Stats{Kinds: 1, Pages: 2, Resources: 3, ExportedSize: 100, Errors: 0}
		o := &Stats{Kinds: 5, Pages: 10, Resources: 20, ExportedSize: 500, Errors: 2}
		s.Add(o)
		if s.Kinds != 6 {
			t.Errorf("expected Kinds 6, but got %d", s.Kinds)
		}
		if s.Pages != 12 {
			t.Errorf("expected Pages 12, but got %d", s.Pages)
		}
		if s.Resources != 23 {
			t.Errorf("expected Resources 23, but got %d", s.Resources)
		}
		if s.ExportedSize != 600 {
			t.Errorf("expected ExportedSize 600, but got %d", s.ExportedSize)
		}
		if s.Errors != 2 {
			t.Errorf("expected Errors 2, but got %d", s.Errors)
		}
	})

	t.Run("should accumulate namespaces", func(t *testing.T) {
		s := &Stats{namespaces: map[string]bool{"ns1": true}}
		o := &Stats{namespaces: map[string]bool{"ns2": true, "ns3": true}}
		s.Add(o)
		if got := s.Namespaces(); got != 3 {
			t.Errorf("expected 3 namespaces, but got %d", got)
		}
		if !s.namespaces["ns1"] || !s.namespaces["ns2"] || !s.namespaces["ns3"] {
			t.Error("expected all namespaces to be present")
		}
	})
}

func TestStats_HasErrors(t *testing.T) {
	t.Run("should return false with zero errors", func(t *testing.T) {
		s := &Stats{Errors: 0}
		if s.HasErrors() {
			t.Error("expected HasErrors to be false")
		}
	})

	t.Run("should return true with errors", func(t *testing.T) {
		s := &Stats{Errors: 5}
		if !s.HasErrors() {
			t.Error("expected HasErrors to be true")
		}
	})
}

func TestStats_Namespaces(t *testing.T) {
	t.Run("should return zero with no namespaces", func(t *testing.T) {
		s := &Stats{}
		if got := s.Namespaces(); got != 0 {
			t.Errorf("expected 0 namespaces, but got %d", got)
		}
	})

	t.Run("should return count of namespaces", func(t *testing.T) {
		s := &Stats{namespaces: map[string]bool{"ns1": true, "ns2": true, "ns3": true}}
		if got := s.Namespaces(); got != 3 {
			t.Errorf("expected 3 namespaces, but got %d", got)
		}
	})
}

func TestStats_addNamespace(t *testing.T) {
	t.Run("should skip empty namespace", func(t *testing.T) {
		s := &Stats{}
		s.addNamespace("")
		if s.namespaces != nil {
			t.Error("expected namespaces map to be nil after adding empty namespace")
		}
	})

	t.Run("should add namespace and initialize map", func(t *testing.T) {
		s := &Stats{}
		s.addNamespace("default")
		if s.namespaces == nil {
			t.Fatal("expected namespaces map to be initialized")
		}
		if !s.namespaces["default"] {
			t.Error("expected default namespace to be present")
		}
	})

	t.Run("should not duplicate existing namespace", func(t *testing.T) {
		s := &Stats{namespaces: map[string]bool{"default": true}}
		s.addNamespace("default")
		if got := s.Namespaces(); got != 1 {
			t.Errorf("expected 1 namespace, but got %d", got)
		}
	})
}

func TestWorker_writeErrorsAreCounted(t *testing.T) {
	w, tmpDir := setupWorker(t)
	res, ul := getTestData()
	// the target is a file, so nothing can be written into it
	w.config.Target = filepath.Join(tmpDir, "file")
	if err := os.WriteFile(w.config.Target, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	cnt, size := w.exportSingleResources(t.Context(), res, ul)
	if cnt != 0 || size != 0 {
		t.Errorf("expected nothing to be exported, but got %d resources with size %d", cnt, size)
	}
	if res.Error == "" {
		t.Error("expected the error to be reported for the resource")
	}
	// errors are counted per kind, not per instance
	if w.stats.Errors != 1 {
		t.Errorf("expected 1 error, but got %d", w.stats.Errors)
	}

	res2, ul2 := getTestData()
	w.exportLists(t.Context(), res2, ul2)
	if res2.Error == "" || w.stats.Errors != 2 {
		t.Errorf("expected the list error to be counted, got %q and %d errors", res2.Error, w.stats.Errors)
	}
}

func TestWorker_namesDifferingInCaseAreDetectedAcrossPages(t *testing.T) {
	w, tmpDir := setupWorker(t)
	res, _ := getTestData()

	page := func(name string) *unstructured.UnstructuredList {
		u := unstructured.Unstructured{}
		u.SetAPIVersion("v1")
		u.SetKind("Deployment")
		u.SetNamespace("ns")
		u.SetName(name)
		return &unstructured.UnstructuredList{Items: []unstructured.Unstructured{u}}
	}

	w.exportSingleResources(t.Context(), res, page("name"))
	w.exportSingleResources(t.Context(), res, page("NAME"))

	checkDir(t, 2, tmpDir, "ns")
}
