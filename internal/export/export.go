package export

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/dustin/go-humanize"
	"github.com/mattn/go-runewidth"
	openreportsversioned "github.com/openreports/reports-api/pkg/client/clientset/versioned"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/dynamic"

	"github.com/bakito/kubexporter/internal/client"
	"github.com/bakito/kubexporter/internal/export/metrics"
	"github.com/bakito/kubexporter/internal/export/progress"
	"github.com/bakito/kubexporter/internal/export/progress/bar"
	"github.com/bakito/kubexporter/internal/export/progress/nop"
	"github.com/bakito/kubexporter/internal/export/progress/simple"
	"github.com/bakito/kubexporter/internal/export/progress/tui"
	"github.com/bakito/kubexporter/internal/export/worker"
	"github.com/bakito/kubexporter/internal/log"
	"github.com/bakito/kubexporter/internal/render"
	"github.com/bakito/kubexporter/internal/types"
	"github.com/bakito/kubexporter/version"
)

// enabled is the value used for entries that only represent an enabled flag.
const enabled = "enabled"

// indent is the indentation of all content printed below a heading.
const indent = "  "

// minErrorWidth is the smallest width an error message is truncated to.
const minErrorWidth = 20

// NewExporter create a new exporter.
func NewExporter(config *types.Config) (Exporter, error) {
	ac, err := client.NewAPIClient(config)
	if err != nil {
		return nil, err
	}

	return &exporter{
		config: config,
		ac:     ac,
		l:      config.Logger(),
		stats:  &worker.Stats{},
	}, nil
}

// newProgress creates the progress for the configured mode; quiet mode never shows any progress.
func newProgress(
	ctx context.Context,
	config *types.Config,
	resources []*types.GroupResource,
	cancel progress.Canceler,
	info tui.Info,
) progress.Progress {
	if config.Quiet {
		return nop.NewProgress()
	}
	switch config.Progress {
	case types.ProgressBar:
		return bar.NewProgress(ctx, resources, cancel)
	case types.ProgressTUI:
		return tui.NewProgress(ctx, resources, info, cancel)
	case types.ProgressSimple:
		return simple.NewProgress(config.Logger(), resources)
	default:
		return nop.NewProgress()
	}
}

// Exporter interface.
type Exporter interface {
	Export(ctx context.Context) error
}

type exporter struct {
	start           time.Time
	l               log.YALI
	config          *types.Config
	stats           *worker.Stats
	archive         string
	deletedArchives []string
	canceled        bool
	// failed is the error the export failed with.
	failed error
	// duration is the duration of the export, if it differs from the time since its start:
	// an interactive progress view stays open after the work is done.
	duration time.Duration
	// discoveryErrors are the API groups that could not be discovered.
	discoveryErrors []resourceError
	ac              *client.APIClient
}

// resourceError is an error that occurred for a kind or an API group.
type resourceError struct {
	name string
	err  string
}

func (e *exporter) Export(ctx context.Context) (err error) {
	e.start = time.Now()

	// the export can also be canceled from within the progress view
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	var resources []*types.GroupResource
	defer func() {
		e.canceled = ctx.Err() != nil
		e.failed = err
		e.printErrors(resources)
		e.printStats()
	}()
	if e.config.ClearTarget {
		if err := e.purgeTarget(); err != nil {
			return err
		}
	}

	e.writeIntro()

	resources, err = e.listResources()
	if err != nil {
		return err
	}

	if len(resources) == 0 {
		e.l.Printf("No resources found")
		return nil
	}

	slices.SortStableFunc(resources, func(a, b *types.GroupResource) int {
		ret := strings.Compare(a.APIGroup, b.APIGroup)
		if ret != 0 {
			return ret
		}
		return strings.Compare(a.APIResource.Kind, b.APIResource.Kind)
	})

	prog := newProgress(ctx, e.config, resources, progress.Canceler(cancel), e.viewInfo())
	var workers []worker.Worker
	for i := range e.config.Worker {
		workers = append(workers, worker.New(ctx, i, e.config, e.ac, prog))
	}

	if view, ok := prog.(progress.Interactive); ok {
		return e.exportInteractive(ctx, cancel, view, workers, resources)
	}

	if err := e.runExport(ctx, cancel, prog, workers, resources); err != nil {
		return err
	}
	return e.finishExport(ctx, resources)
}

// viewInfo describes the export for the header of the full screen progress view.
func (e *exporter) viewInfo() tui.Info {
	info := tui.Info{Version: version.Version, PageSize: e.config.QueryPageSize}
	// kinds can only be excluded if there is a config file to add them to
	if file := e.config.ConfigFile(); file != "" {
		info.Excluder = configExcluder(file)
	}
	// the entries identifying what is exported from where to where
	for _, en := range e.introEntries() {
		switch en.label {
		case "cluster", "context", "namespaces", "target":
			if en.value != "" {
				info.Fields = append(info.Fields, tui.Field{Label: en.label, Value: en.value})
			}
		}
	}
	return info
}

// configExcluder adds the kinds excluded within the progress view to the config file with
// this path. The running export is not changed, the kinds are excluded from the next export on.
type configExcluder string

func (c configExcluder) Exclude(groupKind string) error {
	return types.ExcludeKind(string(c), groupKind)
}

func (c configExcluder) Include(groupKind string) error {
	return types.IncludeKind(string(c), groupKind)
}

// finishExport does everything following the export itself: the summary and the post processing.
func (e *exporter) finishExport(ctx context.Context, resources []*types.GroupResource) error {
	if ctx.Err() != nil {
		// the export was canceled, skip all post processing
		// the same error for every way of canceling: a signal or a key in the progress view
		return fmt.Errorf("export canceled: %w", ctx.Err())
	}

	if e.config.Summary {
		if err := e.printSummary(resources); err != nil {
			return err
		}
	}

	return e.postProcess(ctx, resources)
}

// exportInteractive runs the export with a progress view that stays open until it is closed
// by the user. Everything printed after the export is shown within the view and is printed
// to the terminal as soon as the view is closed.
func (e *exporter) exportInteractive(
	ctx context.Context,
	cancel context.CancelFunc,
	view progress.Interactive,
	workers []worker.Worker,
	resources []*types.GroupResource,
) error {
	out := &viewOutput{view: view}
	restore := e.l.Redirect(out)
	defer restore()
	// print everything collected while the view was open, if not already done
	defer out.release()

	// the view also has to know when the export is canceled
	stopProgress := context.AfterFunc(ctx, view.Finish)
	defer stopProgress()

	var exportErr error
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer func() {
			// the time the view stays open is not part of the export
			e.duration = time.Since(e.start)
			view.Done(exportErr)
		}()
		s, err := worker.RunExport(ctx, workers, resources)
		e.stats.Add(s)
		view.Finish()
		if err != nil {
			exportErr = err
			return
		}
		// the summary is printed when the view is closed, the view itself shows all kinds
		out.forward(false)
		defer out.forward(true)
		exportErr = e.finishExportForwarding(ctx, resources, out)
	}()

	if err := view.Run(); err != nil {
		// without the progress view the export is not continued
		cancel()
		out.release()
		<-done
		return err
	}
	// the view is closed, all further output goes to the terminal
	out.release()
	<-done
	return exportErr
}

// finishExportForwarding is finishExport, showing the output of the post processing within the view.
func (e *exporter) finishExportForwarding(ctx context.Context, resources []*types.GroupResource, out *viewOutput) error {
	if ctx.Err() != nil {
		return fmt.Errorf("export canceled: %w", ctx.Err())
	}
	if e.config.Summary {
		if err := e.printSummary(resources); err != nil {
			return err
		}
	}
	out.forward(true)
	return e.postProcess(ctx, resources)
}

// viewOutput collects the output printed while an interactive progress view is open.
// The lines are shown within the view and are printed to the terminal when the view is closed.
type viewOutput struct {
	mx   sync.Mutex
	view progress.Interactive
	// buf holds everything printed while the view is open.
	buf bytes.Buffer
	// line is the not yet completed line to be shown in the view.
	line string
	// muted is true while the output is not shown within the view.
	muted bool
	// released is true as soon as the view is closed: the output is printed directly.
	released bool
}

func (o *viewOutput) Write(p []byte) (int, error) {
	o.mx.Lock()
	defer o.mx.Unlock()
	if o.released {
		return os.Stdout.Write(p)
	}
	o.buf.Write(p)
	if o.muted {
		return len(p), nil
	}
	o.line += string(p)
	for {
		line, rest, found := strings.Cut(o.line, "\n")
		if !found {
			break
		}
		o.line = rest
		if line = strings.TrimSpace(line); line != "" {
			o.view.Log(line)
		}
	}
	return len(p), nil
}

// forward defines whether the output is shown within the view.
func (o *viewOutput) forward(enabled bool) {
	o.mx.Lock()
	defer o.mx.Unlock()
	o.muted = !enabled
}

// release prints everything collected so far to the terminal; all further output is printed directly.
func (o *viewOutput) release() {
	o.mx.Lock()
	defer o.mx.Unlock()
	if o.released {
		return
	}
	o.released = true
	_, _ = os.Stdout.Write(o.buf.Bytes())
	o.buf.Reset()
}

// runExport exports the resources with the given workers while showing the progress.
func (e *exporter) runExport(
	ctx context.Context,
	cancel context.CancelFunc,
	prog progress.Progress,
	workers []worker.Worker,
	resources []*types.GroupResource,
) error {
	var exportErr error
	var s *worker.Stats
	var done chan struct{}
	if prog.Async() {
		done = make(chan struct{})
		// make sure the progress ui also terminates when the export is canceled
		stopProgress := context.AfterFunc(ctx, prog.Finish)
		defer stopProgress()
		go func() {
			defer close(done)
			defer prog.Finish()
			s, exportErr = worker.RunExport(ctx, workers, resources)
			e.stats.Add(s)
		}()
		defer func() {
			<-done
		}()
	} else {
		s, exportErr = worker.RunExport(ctx, workers, resources)
		e.stats.Add(s)
		prog.Finish()
	}

	if err := prog.Run(); err != nil {
		// without the progress ui the export is not continued
		cancel()
		return err
	}
	if prog.Async() {
		<-done
	}
	return exportErr
}

// postProcess creates and uploads the archive and publishes the metrics and reports.
// The single steps do not depend on each other: failing to publish the metrics must
// not prevent the archive from being created.
func (e *exporter) postProcess(ctx context.Context, resources []*types.GroupResource) error {
	var errs []error

	if e.config.Archive {
		e.l.Printf("\n")
		if err := e.archiveAndUpload(ctx); err != nil {
			errs = append(errs, err)
		}
	}

	if e.config.Metrics != nil && e.config.Metrics.OTLP.Enabled {
		if err := metrics.SendOTLP(ctx, e, e.config.Metrics.OTLP, resources); err != nil {
			errs = append(errs, err)
		}
	}

	if e.config.OpenReports != nil && e.config.OpenReports.Enabled {
		if err := SendOpenReports(ctx, e, e.config.OpenReports, resources); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (e *exporter) archiveAndUpload(ctx context.Context) error {
	if err := e.tarGz(); err != nil {
		return fmt.Errorf("error creating archive: %w", err)
	}
	e.l.Checkf("archive created\n")

	if e.config.ArchiveRetentionDays > 0 {
		if err := e.pruneArchives(); err != nil {
			return fmt.Errorf("error pruning archives: %w", err)
		}
	}

	var errs []error
	if e.config.S3Config != nil {
		if err := e.uploadS3(ctx); err != nil {
			errs = append(errs, fmt.Errorf("error uploading archive to S3: %w", err))
		} else {
			e.l.Checkf("archive uploaded to S3 bucket %s\n", e.config.S3Config.Bucket)
		}
	}
	if e.config.GCSConfig != nil {
		if err := e.uploadGCS(ctx); err != nil {
			errs = append(errs, fmt.Errorf("error uploading archive to GCS: %w", err))
		} else {
			e.l.Checkf("archive uploaded to GCS bucket %s\n", e.config.GCSConfig.Bucket)
		}
	}
	return errors.Join(errs...)
}

// entry is a single icon / label / value line of the intro or the final stats.
type entry struct {
	icon  string
	label string
	value string
}

// printEntries prints the entries as aligned label / value columns.
// Entries without a value are skipped. All icons are emoji with an own emoji
// presentation, occupying two cells; in simple mode they are omitted, so the
// columns stay aligned in both cases.
func printEntries(l log.YALI, entries []entry) {
	width := 0
	for _, en := range entries {
		if en.value == "" {
			continue
		}
		width = max(width, runewidth.StringWidth(en.label))
	}
	for _, en := range entries {
		if en.value == "" {
			continue
		}
		icon := ""
		if !l.Simple() {
			icon = en.icon + " "
		}
		pad := strings.Repeat(" ", max(width-runewidth.StringWidth(en.label), 0))
		l.Printf(indent+icon+en.label+pad+"  %s\n", en.value)
	}
}

func (e *exporter) writeIntro() {
	e.printHeading("🚀", "kubexporter "+version.Version)
	e.printHeading("🔧", "Configuration")
	printEntries(e.l, e.introEntries())
	e.l.Printf("\nExporting ...\n")
}

// printHeading prints a section heading underlined with a horizontal rule.
func (e *exporter) printHeading(icon, heading string) {
	rule := "─"
	width := runewidth.StringWidth(heading)
	if e.l.Simple() {
		rule = "-"
	} else if icon != "" {
		heading = icon + " " + heading
		// the icon is an emoji occupying two cells plus the separating space
		width += 3
	}
	e.l.Printf("\n%s\n%s\n", heading, strings.Repeat(rule, width))
}

func (e *exporter) introEntries() []entry {
	entries := []entry{
		{"🌐", "cluster", e.ClusterHost()},
	}
	if e.config.ContextName() != nil {
		entries = append(entries, entry{"🔖", "context", *e.config.ContextName()})
	}
	if !e.config.HasNamespaces() {
		entries = append(entries, entry{"🏠", "namespaces", "all"})
	} else {
		entries = append(entries, entry{"🏠", "namespaces", strings.Join(e.config.Namespaces, ", ")})
		if e.config.IncludeClusterResources {
			entries = append(entries, entry{"🌍", "cluster resources", "included"})
		}
	}
	entries = append(entries,
		entry{"📁", "target", e.config.Target},
		entry{"📜", "format", e.config.OutputFormat()},
	)
	if e.config.Worker > 1 {
		entries = append(entries, entry{"👷", "worker", strconv.Itoa(e.config.Worker)})
	}
	if e.config.Summary {
		entries = append(entries, entry{"📊", "summary", enabled})
	}
	if e.config.ConsiderOwnerReferences {
		entries = append(entries, entry{"👑", "owner references", "considered"})
	}
	if len(e.config.Masked.KindFields) > 0 {
		entries = append(entries, entry{"🤿", "masked fields", e.config.Masked.KindFields.String()})
	}
	if len(e.config.Encrypted.KindFields) > 0 {
		entries = append(entries, entry{"🔒", "encrypted fields", e.config.Encrypted.KindFields.String()})
		if algo := e.config.Encrypted.Algorithm(); algo != "" {
			entries = append(entries, entry{"🔐", "encryption algorithm", algo})
		}
	}
	if e.config.CreatedWithin > 0 {
		entries = append(entries, entry{"⏳", "created within", e.config.CreatedWithin.String()})
	}
	if e.config.AsLists {
		entries = append(entries, entry{"📦", "as lists", enabled})
	} else if e.config.QueryPageSize != 0 {
		entries = append(entries, entry{"📃", "query page size", strconv.Itoa(e.config.QueryPageSize)})
	}
	if e.config.PrintSize {
		entries = append(entries, entry{"📏", "print size", enabled})
	}
	entries = append(entries, e.introArchiveEntries()...)
	if e.config.Metrics != nil && e.config.Metrics.OTLP.Enabled {
		entries = append(entries, entry{"📈", "OTLP metrics", e.config.Metrics.OTLP.Endpoint})
	}
	if e.config.OpenReports != nil && e.config.OpenReports.Enabled {
		entries = append(entries, entry{"📋", "OpenReports", enabled})
	}
	return entries
}

func (e *exporter) introArchiveEntries() []entry {
	if !e.config.Archive {
		return nil
	}
	entries := []entry{{"💾", "archive", enabled}}
	if e.config.ArchiveRetentionDays > 0 {
		entries = append(entries, entry{
			"🚮", "archive retention",
			fmt.Sprintf("%d days", e.config.ArchiveRetentionDays),
		})
	}
	if e.config.S3Config != nil {
		entries = append(entries, entry{
			"🪣", "S3 upload",
			fmt.Sprintf("%s/%s", e.config.S3Config.Endpoint, e.config.S3Config.Bucket),
		})
	}
	if e.config.GCSConfig != nil {
		entries = append(entries, entry{"🪣", "GCS upload", e.config.GCSConfig.Bucket})
	}
	return entries
}

func (e *exporter) listResources() ([]*types.GroupResource, error) {
	lists, err := e.ac.DiscoveryClient.ServerPreferredResources()
	if err != nil {
		// if single API groups (e.g. an unavailable aggregated API) can not be discovered,
		// the resources of all other groups are returned and can still be exported
		if !discovery.IsGroupDiscoveryFailedError(err) {
			return nil, err
		}
		e.addDiscoveryErrors(err)
	}

	var resources []*types.GroupResource

	for _, list := range lists {
		if len(list.APIResources) == 0 {
			continue
		}
		gv, err := schema.ParseGroupVersion(list.GroupVersion)
		if err != nil {
			continue
		}
		for _, resource := range list.APIResources {
			r := &types.GroupResource{
				APIGroup:        gv.Group,
				APIVersion:      gv.Version,
				APIGroupVersion: gv.String(),
				APIResource:     resource,
			}
			if !allowsList(resource) ||
				e.config.IsExcluded(r) ||
				(!resource.Namespaced && e.config.HasNamespaces() && !e.config.IncludeClusterResources) {
				continue
			}

			resources = append(resources, r)
		}
	}
	return resources, nil
}

// addDiscoveryErrors reports the API groups that could not be discovered.
func (e *exporter) addDiscoveryErrors(err error) {
	var failed *discovery.ErrGroupDiscoveryFailed
	if !errors.As(err, &failed) {
		return
	}
	for gv, gErr := range failed.Groups {
		e.discoveryErrors = append(e.discoveryErrors, resourceError{name: gv.String(), err: gErr.Error()})
	}
	slices.SortFunc(e.discoveryErrors, func(a, b resourceError) int {
		return strings.Compare(a.name, b.name)
	})
	for _, de := range e.discoveryErrors {
		e.l.Printf("  ! API group %s could not be discovered and is skipped\n", de.name)
	}
	e.stats.Errors += len(e.discoveryErrors)
}

func allowsList(r metav1.APIResource) bool {
	return slices.Contains(r.Verbs, "list")
}

func (e *exporter) printSummary(resources []*types.GroupResource) error {
	withPages := e.config.QueryPageSize > 0
	withErrors := e.config.Verbose && e.stats.HasErrors()

	header := []string{"Group", "Version", "Kind", "Namespaced", "Instances", "Exported"}
	if e.config.PrintSize {
		header = append(header, "Size")
	}
	header = append(header, "Query Duration")
	if withPages {
		header = append(header, "Pages")
	}
	header = append(header, "Export Duration")
	if withErrors {
		header = append(header, "Error")
	}

	buf := &bytes.Buffer{}
	table := render.TableTo(buf)
	table.Header(header...)
	// all columns after the namespaced flag are numbers or durations, except the error
	numeric := len(header)
	if withErrors {
		numeric--
	}
	for col := 4; col < numeric; col++ {
		table.AlignRight(col)
	}
	var errorStyle render.Style
	if !e.l.Simple() {
		styles := progress.DefaultStyles()
		bold := func(line string) string { return styles.Main.Render(line) }
		table.HeaderStyle(bold)
		table.FooterStyle(bold)
		table.FooterRule("─")
		errorStyle = func(line string) string { return styles.Error.Render(line) }
	}

	var qd, ed time.Duration
	var inst, totalInst, pages int
	var size int64

	for _, r := range resources {
		if r.Error != "" && r.Error != worker.Canceled {
			table.AppendStyled(errorStyle, r.Report(e.config.PrintSize, withErrors, withPages)...)
		} else {
			table.Append(r.Report(e.config.PrintSize, withErrors, withPages)...)
		}
		qd += r.QueryDuration
		ed += r.ExportDuration
		totalInst += r.Instances
		inst += r.ExportedInstances
		size += r.ExportedSize
		pages += r.Pages
	}

	total := "TOTAL"
	if e.config.Worker > 1 {
		total = "CUMULATED " + total
	}
	footer := []string{
		total,
		"",
		"",
		"",
		strconv.Itoa(totalInst),
		strconv.Itoa(inst),
	}
	if e.config.PrintSize {
		footer = append(footer, humanize.Bytes(uint64(size)))
	}
	footer = append(footer, types.FormatDuration(qd))
	if withPages {
		footer = append(footer, strconv.Itoa(pages))
	}
	footer = append(footer, types.FormatDuration(ed))
	if withErrors {
		footer = append(footer, "")
	}
	table.Footer(footer...)

	e.printHeading("📊", "Summary")
	if err := table.Render(); err != nil {
		return err
	}
	e.printIndented(buf.String())
	return nil
}

// printIndented prints the given block indented like all other content below a heading.
func (e *exporter) printIndented(block string) {
	for line := range strings.SplitSeq(strings.TrimRight(block, "\n"), "\n") {
		e.l.Printf("%s%s\n", indent, strings.TrimRight(line, " "))
	}
}

// printErrors lists the errors of all kinds and API groups that could not be exported.
func (e *exporter) printErrors(resources []*types.GroupResource) {
	errs := slices.Clone(e.discoveryErrors)
	for _, r := range resources {
		if r.Error != "" && r.Error != worker.Canceled {
			errs = append(errs, resourceError{name: r.GroupKind(), err: r.Error})
		}
	}
	if len(errs) == 0 {
		return
	}

	width := 0
	for _, re := range errs {
		width = max(width, runewidth.StringWidth(re.name))
	}
	// long error messages are truncated, so every error stays on a single line
	maxErrWidth := progress.TerminalWidth() - len(indent) - width - 2
	e.printHeading("❗", "Errors")
	for _, re := range errs {
		msg := strings.Join(strings.Fields(re.err), " ")
		if maxErrWidth >= minErrorWidth && !e.config.Verbose {
			msg = runewidth.Truncate(msg, maxErrWidth, "...")
		}
		e.l.Printf("%s%s  %s\n", indent, progress.Fit(re.name, width), msg)
	}
}

func (e *exporter) printStats() {
	switch {
	case e.canceled:
		e.printHeading("🛑", "Canceled")
	case e.failed != nil:
		e.printHeading("❌", "Failed")
	case e.stats.HasErrors():
		e.printHeading("❗", "Completed with errors")
	default:
		e.printHeading("✅", "Result")
	}
	printEntries(e.l, e.statsEntries())
}

func (e *exporter) statsEntries() []entry {
	var entries []entry
	if e.archive != "" {
		entries = append(entries, entry{"💾", "archive", e.archive})
		if len(e.deletedArchives) > 0 {
			entries = append(entries, entry{"🚮", "deleted archives", strconv.Itoa(len(e.deletedArchives))})
		}
	}
	entries = append(entries, entry{"📜", "kinds", strconv.Itoa(e.stats.Kinds)})
	if e.config.QueryPageSize > 0 {
		entries = append(entries, entry{"📃", "query pages", strconv.Itoa(e.stats.Pages)})
	}
	entries = append(entries, entry{"📚", "exported resources", strconv.Itoa(e.stats.Resources)})
	if e.config.PrintSize {
		entries = append(entries, entry{"📏", "exported size", humanize.Bytes(uint64(e.stats.ExportedSize))})
	}
	entries = append(entries, entry{"🏠", "namespaces", strconv.Itoa(e.stats.Namespaces())})
	if e.stats.HasErrors() {
		entries = append(entries, entry{"❗", "errors", strconv.Itoa(e.stats.Errors)})
	}
	duration := e.duration
	if duration == 0 {
		duration = time.Since(e.start)
	}
	return append(entries, entry{"⏳", "duration", types.FormatDuration(duration)})
}

func (e *exporter) purgeTarget() error {
	if _, err := os.Stat(e.config.Target); os.IsNotExist(err) {
		return nil
	}

	if err := os.RemoveAll(e.config.Target); err != nil {
		return err
	}
	e.l.Checkf("target %q deleted\n", e.config.Target)
	return nil
}

func (e *exporter) Stats() *worker.Stats {
	return e.stats
}

func (e *exporter) Config() *types.Config {
	return e.config
}

func (e *exporter) Start() time.Time {
	return e.start
}

func (e *exporter) Logger() log.YALI {
	return e.l
}

func (e *exporter) ClusterHost() string {
	if e.ac != nil && e.ac.RestConfig != nil {
		return e.ac.RestConfig.Host
	}
	return ""
}

func (e *exporter) Client() dynamic.Interface {
	return e.ac.Client
}

func (e *exporter) OpenReportsClient() *openreportsversioned.Clientset {
	return e.ac.OpenReportsClient
}
