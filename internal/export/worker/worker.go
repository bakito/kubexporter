package worker

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"

	"github.com/bakito/kubexporter/internal/client"
	"github.com/bakito/kubexporter/internal/export/progress"
	"github.com/bakito/kubexporter/internal/types"
	"github.com/bakito/kubexporter/internal/utils"
)

// canceled is the error reported for a resource that was not exported because the export was canceled.
const canceled = Canceled

// Canceled is the error reported for a resource that was not exported because the export was canceled.
const Canceled = "Canceled"

// Worker interface.
type Worker interface {
	GenerateWork() func(resource *types.GroupResource)
	Stop() Stats
}

type worker struct {
	id            int
	ctx           context.Context //nolint:containedctx // v3 worker-pool does not pass context to worker funcs, so it must be stored
	config        *types.Config
	prog          progress.Progress
	currentKind   string
	currentPage   int
	ac            *client.APIClient
	queryFinished bool
	stats         Stats
	// names counts the exported names of the current kind, to detect names only differing in case.
	names map[string]int
	// labelWidth is the width of the kind column of the simple progress.
	labelWidth int
}

// Option configures a worker.
type Option func(*worker)

// WithLabelWidth sets the width of the kind column printed by the simple progress.
func WithLabelWidth(width int) Option {
	return func(w *worker) {
		w.labelWidth = width
	}
}

// Stats worker stats.
type Stats struct {
	Errors       int
	namespaces   map[string]bool
	Kinds        int
	Pages        int
	Resources    int
	ExportedSize int64
}

// Add stats.
func (s *Stats) Add(o *Stats) {
	if o != nil {
		s.Kinds += o.Kinds
		s.Pages += o.Pages
		s.Resources += o.Resources
		s.ExportedSize += o.ExportedSize
		s.Errors += o.Errors
		for ns := range o.namespaces {
			s.addNamespace(ns)
		}
	}
}

func (s *Stats) addNamespace(ns string) {
	if ns == "" {
		return
	}
	if s.namespaces == nil {
		s.namespaces = make(map[string]bool)
	}
	s.namespaces[ns] = true
}

// Namespaces get the number of namespaces.
func (s *Stats) Namespaces() int {
	return len(s.namespaces)
}

// HasErrors true if errors >0.
func (s *Stats) HasErrors() bool {
	return s.Errors > 0
}

// New create a new worker.
func New(
	ctx context.Context,
	id int,
	config *types.Config,
	ac *client.APIClient,
	prog progress.Progress,
	opts ...Option,
) Worker {
	w := &worker{
		id:     id + 1,
		ctx:    ctx,
		config: config,
		ac:     ac,
		prog:   prog.NewWorker(),
	}
	for _, opt := range opts {
		opt(w)
	}

	return w
}

// fail reports an error of the given resource. The errors are counted per kind, so
// only the first error of a kind is counted; the last error is the one reported.
func (w *worker) fail(res *types.GroupResource, msg string) {
	if res.Error == "" || res.Error == canceled {
		w.stats.Errors++
		w.prog.AddError()
	}
	res.Error = msg
}

// cancel marks the resource as canceled, unless an error was already reported for it.
func cancel(res *types.GroupResource) {
	if res.Error == "" {
		res.Error = canceled
	}
}

// printSimpleProgress prints the line of a finished kind in simple progress mode.
func (w *worker) printSimpleProgress(res *types.GroupResource) {
	if w.config.Progress != types.ProgressSimple {
		return
	}
	l := w.config.Logger()
	kind := res.GroupKind()
	if res.Error != "" && res.Error != canceled {
		l.Printf("  ! %-*s  %s\n", w.labelWidth, kind, res.Error)
		return
	}
	l.Checkf("%-*s  %6d resources  %s\n", w.labelWidth, kind, res.ExportedInstances,
		types.FormatDuration(res.QueryDuration+res.ExportDuration))
}

// Stop end worker.
func (w *worker) Stop() Stats {
	return w.stats
}

// list resources.
func (w *worker) list(
	ctx context.Context,
	group, version, kind string,
	namespace string,
	continueValue string,
) (*unstructured.UnstructuredList, error) {
	mapping, err := w.ac.Mapper.RESTMapping(schema.GroupKind{Group: group, Kind: kind}, version)
	if err != nil {
		return nil, err
	}

	var dr dynamic.ResourceInterface
	if mapping.Scope.Name() == meta.RESTScopeNameNamespace {
		// namespaced resources should specify the namespace
		dr = w.ac.Client.Resource(mapping.Resource).Namespace(namespace)
	} else {
		// for cluster-wide resources
		dr = w.ac.Client.Resource(mapping.Resource)
	}
	opts := metav1.ListOptions{Continue: continueValue}
	if !w.config.AsLists {
		// for lists, we do no pagination
		opts.Limit = int64(w.config.QueryPageSize)
	}
	return dr.List(ctx, opts)
}

// GenerateWork generate the work function.
func (w *worker) GenerateWork() func(resource *types.GroupResource) {
	return func(res *types.GroupResource) {
		if w.ctx.Err() != nil {
			// the export was canceled, skip the remaining resources
			res.Error = canceled
			w.prog.IncrementMainBar()
			return
		}
		w.stats.Kinds++
		w.queryFinished = false
		w.currentKind = res.GroupKind()
		w.names = make(map[string]int)
		w.prog.Reset()

		for _, namespace := range w.namespacesForResource(res) {
			if w.ctx.Err() != nil {
				break
			}
			hasMorePages := ""
			for {
				hasMorePages = w.listResources(w.ctx, res, namespace, hasMorePages)
				if hasMorePages == "" || w.ctx.Err() != nil {
					break
				}
			}
		}
		w.stats.Resources += res.ExportedInstances
		w.stats.ExportedSize += res.ExportedSize
		w.stats.Pages += res.Pages

		w.printSimpleProgress(res)

		w.prog.IncrementMainBar()
	}
}

func (w *worker) namespacesForResource(res *types.GroupResource) []string {
	if res.APIResource.Namespaced && len(w.config.Namespaces) != 0 {
		return w.config.Namespaces
	}
	return types.EmptyNamespaces()
}

func (w *worker) listResources(
	ctx context.Context,
	res *types.GroupResource,
	namespace string,
	hasMorePages string,
) string {
	w.currentPage = res.Pages + 1
	w.prog.NewSearchBar(
		progress.Step{
			WorkerID:    w.id,
			CurrentKind: w.currentKind,
			PageSize:    w.config.QueryPageSize,
			CurrentPage: w.currentPage,
		},
	)
	start := time.Now()
	ul, err := w.list(ctx, res.APIGroup, res.APIVersion, res.APIResource.Kind, namespace, hasMorePages)

	w.prog.IncrementResourceBarBy(w.id, 1)

	res.QueryDuration += time.Since(start)
	w.queryFinished = true
	start = time.Now()

	if err != nil {
		switch {
		case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
			// a canceled export is no export error
			cancel(res)
		case apierrors.IsNotFound(err):
			w.fail(res, "Not Found")
		case apierrors.IsMethodNotSupported(err):
			w.fail(res, "Not Allowed")
		case apierrors.IsForbidden(err):
			w.fail(res, "Forbidden")
		default:
			w.fail(res, "Error: "+err.Error())
		}
		return ""
	}
	w.prog.NewExportBar(
		progress.Step{
			WorkerID:    w.id,
			CurrentKind: w.currentKind,
			PageSize:    w.config.QueryPageSize,
			CurrentPage: w.currentPage,
			Total:       len(ul.Items),
		},
	)
	var instances int
	var exportedSize int64
	if w.config.AsLists {
		instances, exportedSize = w.exportLists(ctx, res, ul)
	} else {
		instances, exportedSize = w.exportSingleResources(ctx, res, ul)
	}
	res.ExportedInstances += instances
	res.ExportedSize += exportedSize

	res.ExportDuration += time.Since(start)

	res.Instances += len(ul.Items)
	res.Pages++

	return ul.GetContinue()
}

func (w *worker) exportLists(
	ctx context.Context,
	res *types.GroupResource,
	ul *unstructured.UnstructuredList,
) (int, int64) {
	if res == nil || ul == nil {
		return 0, 0
	}
	clone := ul.DeepCopy()
	clone.Items = nil
	unstructured.RemoveNestedField(clone.Object, "metadata")

	perNs := make(map[string]*unstructured.UnstructuredList)
	for _, u := range ul.Items {
		if w.config.IsInstanceExcluded(res, u) {
			continue
		}
		w.config.FilterFields(res, u)
		w.config.MaskFields(res, u)
		w.config.EncryptFields(res, u)
		w.config.SortSliceFields(res, u)

		if _, ok := perNs[u.GetNamespace()]; !ok {
			ul := &unstructured.UnstructuredList{}
			clone.DeepCopyInto(ul)
			perNs[u.GetNamespace()] = ul
		}
		perNs[u.GetNamespace()].Items = append(perNs[u.GetNamespace()].Items, u)
	}

	cnt := 0
	processed := 0
	var exportedSize int64
	for ns, usl := range perNs {
		if ctx.Err() != nil {
			cancel(res)
			break
		}
		ok, s := w.exportOneSingleList(res, ns, usl)
		if ok {
			cnt += len(usl.Items)
			exportedSize += s
		}
		processed += len(usl.Items)
		w.prog.IncrementResourceBarBy(w.id, len(usl.Items))
	}
	// also account for the excluded instances, the progress bar total is based on all items
	if skipped := len(ul.Items) - processed; skipped > 0 {
		w.prog.IncrementResourceBarBy(w.id, skipped)
	}
	return cnt, exportedSize
}

func (w *worker) exportOneSingleList(res *types.GroupResource, ns string, usl *unstructured.UnstructuredList) (bool, int64) {
	w.stats.addNamespace(ns)
	filename, err := w.config.ListFileName(res, ns)
	if err != nil {
		w.fail(res, err.Error())
		return false, 0
	}

	size, err := w.writeFile(filename, usl)
	if err != nil {
		w.fail(res, err.Error())
		return false, 0
	}
	return true, size
}

// writeFile writes the object to the file with the given name within the target
// directory and returns the size of the written file.
func (w *worker) writeFile(filename string, obj runtime.Object) (size int64, err error) {
	filename = filepath.Join(w.config.Target, filename)
	if err := os.MkdirAll(filepath.Dir(filename), os.ModePerm); err != nil {
		return 0, err
	}
	f, err := os.Create(filename)
	if err != nil {
		return 0, err
	}
	defer func() {
		// a failing close means the content was not completely written
		if cErr := f.Close(); cErr != nil && err == nil {
			size, err = 0, cErr
		}
	}()

	if err := utils.PrintObj(w.config.PrintFlags, obj, f); err != nil {
		return 0, err
	}
	fi, err := f.Stat()
	if err != nil {
		return 0, err
	}
	return fi.Size(), nil
}

func (w *worker) exportSingleResources(
	ctx context.Context,
	res *types.GroupResource,
	ul *unstructured.UnstructuredList,
) (int, int64) {
	if res == nil || ul == nil {
		return 0, 0
	}
	if w.names == nil {
		w.names = make(map[string]int)
	}
	cnt := 0
	var exportedSize int64
	for _, u := range ul.Items {
		if ctx.Err() != nil {
			cancel(res)
			break
		}
		ok, s := w.exportOneSingleResource(res, u)
		if ok {
			cnt++
			exportedSize += s
		}
		w.prog.IncrementResourceBarBy(w.id, 1)
	}
	return cnt, exportedSize
}

func (w *worker) exportOneSingleResource(res *types.GroupResource, u unstructured.Unstructured) (bool, int64) {
	if w.config.IsInstanceExcluded(res, u) {
		return false, 0
	}
	w.stats.addNamespace(u.GetNamespace())
	w.config.FilterFields(res, u)
	w.config.MaskFields(res, u)
	w.config.EncryptFields(res, u)
	w.config.SortSliceFields(res, u)
	us := &u

	namespaceName := strings.ToLower(fmt.Sprintf("%s.%s", us.GetNamespace(), us.GetName()))
	nameCnt := w.names[namespaceName]

	filename, err := w.config.FileName(res, us, nameCnt)
	if err != nil {
		w.fail(res, err.Error())
		return false, 0
	}

	w.names[namespaceName] = nameCnt + 1

	size, err := w.writeFile(filename, us)
	if err != nil {
		w.fail(res, err.Error())
		return false, 0
	}
	return true, size
}
