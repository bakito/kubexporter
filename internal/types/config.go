package types

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"text/template"
	"time"

	"github.com/Masterminds/sprig"
	"github.com/ghodss/yaml"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/cli-runtime/pkg/genericclioptions"
	"k8s.io/client-go/rest"
	cmdutil "k8s.io/kubectl/pkg/cmd/util"

	"github.com/bakito/kubexporter/internal/log"
)

const (
	// EnvConfig is the environment variable for the path of the config file.
	EnvConfig = "KUBEXPORTER_CONFIG"
	// EnvProgress is the environment variable for the progress mode.
	EnvProgress = "KUBEXPORTER_PROGRESS"

	// DefaultFileNameTemplate default file name template.
	DefaultFileNameTemplate = `{{default "_cluster_" .Namespace}}/{{if .Group}}{{printf "%s." .Group }}{{end}}{{.Kind}}.{{.Name}}.{{.Extension}}`
	// DefaultListFileNameTemplate default list file name template.
	DefaultListFileNameTemplate = `{{default "_cluster_" .Namespace}}/{{if .Group}}{{printf "%s." .Group }}{{end}}{{.Kind}}.{{.Extension}}`
	// DefaultFormat default output format.
	DefaultFormat = "yaml"
	// DefaultTarget default export target dir.
	DefaultTarget = "exports"

	// ProgressBar progress bar mode.
	ProgressBar = Progress("bar")
	// ProgressBarBubbles bubbles progress bar mode.
	//
	// It is still accepted and handled as ProgressBar.
	ProgressBarBubbles = Progress("bubbles")
	// ProgressTUI full screen terminal ui mode.
	ProgressTUI = Progress("tui")
	// ProgressSimple simple progress mode.
	ProgressSimple = Progress("simple")
	// ProgressNone no progress.
	ProgressNone = Progress("none")

	// ErrorCanceled is the error of a resource that was not exported because the export was canceled.
	ErrorCanceled = "Canceled"

	// DefaultMaskReplacement Default Mask Replacement.
	DefaultMaskReplacement = "*****"
)

var (
	invalidFileChars = regexp.MustCompile(`[^a-zA-Z0-9.\-]`)

	// DefaultExcludedFields the default field to be excluded.
	DefaultExcludedFields = [][]string{
		{"status"},
		{"metadata", "uid"},
		{"metadata", "selfLink"},
		{"metadata", "resourceVersion"},
		{"metadata", "creationTimestamp"},
		{"metadata", "deletionTimestamp"},
		{"metadata", "deletionGracePeriodSeconds"},
		{"metadata", "generation"},
		{"metadata", "annotations", "kubectl.kubernetes.io/last-applied-configuration"},
	}

	// DefaultExcludedKinds the kind to be excluded if default excludes are enabled.
	DefaultExcludedKinds = []string{
		// Runtime workload instances / controller-generated resources
		"apps.ControllerRevision",
		"apps.ReplicaSet",
		"batch.Job",
		"Pod",
		"ReplicationController",

		// Endpoint/discovery objects, usually generated from Services/Pods
		"discovery.k8s.io.EndpointSlice",
		"Endpoints",

		// Events and transient cluster observations
		"Event",
		"events.k8s.io.Event",

		// Coordination / leader election / runtime locks
		"coordination.k8s.io.Lease",

		// Metrics API resources, transient and not restorable config
		"metrics.k8s.io.NodeMetrics",
		"metrics.k8s.io.PodMetrics",

		// Deprecated / legacy / rarely useful for restore
		"ComponentStatus",

		// Sensitive; excluded by default unless explicitly encrypted/masked
		"Secret",

		// Admission/auth review objects; generally request/response APIs, not backup state
		"LocalSubjectAccessReview",
		"SelfSubjectAccessReview",
		"SelfSubjectRulesReview",
		"SubjectAccessReview",
		"TokenReview",

		// Binding is generally not useful as durable desired state
		"Binding",
	}
)

// UpdateFrom the config from the file with given path.
func UpdateFrom(config *Config, path string) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if err := yaml.Unmarshal(b, config); err != nil {
		return err
	}
	config.configFile = path
	return nil
}

// NewConfig create a new config.
func NewConfig(configFlags *genericclioptions.ConfigFlags, printFlags *genericclioptions.PrintFlags) *Config {
	return &Config{
		FileNameTemplate:     DefaultFileNameTemplate,
		ListFileNameTemplate: DefaultListFileNameTemplate,
		QueryPageSize:        0,
		Target:               DefaultTarget,
		Summary:              false,
		Progress:             ProgressBar,
		Worker:               1,
		Masked: &Masked{
			KindFields: KindFields{},
		},
		Encrypted: &Encrypted{
			KindFields: KindFields{},
		},
		Excluded: Excluded{
			Fields:          DefaultExcludedFields,
			KindFields:      KindFields{},
			KindsByField:    make(map[string][]FieldValue),
			PreservedFields: PreservedFields{},
		},
		SortSlices:  KindFields{},
		configFlags: configFlags,
		PrintFlags:  printFlags,
	}
}

// Config export config.
type Config struct {
	Excluded                Excluded           `docs:"Excluded resources"                                                     json:"excluded"                      yaml:"excluded"`
	Included                Included           `docs:"Included resources"                                                     json:"included"                      yaml:"included"`
	CreatedWithin           time.Duration      `docs:"The max allowed age duration for the resources"                         docs-cli:"created-within"            json:"createdWithin"           yaml:"createdWithin"`
	ConsiderOwnerReferences bool               `docs:"Consider owner references for not excluded resources"                   json:"considerOwnerReferences"       yaml:"considerOwnerReferences"`
	Masked                  *Masked            `docs:"Field masking config"                                                   json:"masked"                        yaml:"masked"`
	Encrypted               *Encrypted         `docs:"Field encryption config"                                                json:"encrypted"                     yaml:"encrypted"`
	SortSlices              KindFields         `docs:"sort the slice field value before exporting"                            json:"sortSlices"                    yaml:"sortSlices"`
	FileNameTemplate        string             `docs:"Custom resource file name template"                                     json:"fileNameTemplate"              yaml:"fileNameTemplate"`
	ListFileNameTemplate    string             `docs:"Custom resource list file name template"                                json:"listFileNameTemplate"          yaml:"listFileNameTemplate"`
	AsLists                 bool               `docs:"Export as lists instead of individual files"                            docs-cli:"lists"                     json:"asLists"                 yaml:"asLists"`
	QueryPageSize           int                `docs:"Kubernetes query page size (0 use default)"                             json:"queryPageSize"                 yaml:"queryPageSize"`
	Target                  string             `docs:"The target directory"                                                   docs-cli:"target"                    json:"target"                  yaml:"target"`
	ClearTarget             bool               `docs:"Clear the target directory before exporting"                            docs-cli:"clear-target"              json:"clearTarget"             yaml:"clearTarget"`
	Summary                 bool               `docs:"If enabled, a summary is printed"                                       docs-cli:"summary"                   json:"summary"                 yaml:"summary"`
	Progress                Progress           `docs:"Progress mode bar|tui|simple|none (env KUBEXPORTER_PROGRESS)"           docs-cli:"progress"                  json:"progress"                yaml:"progress"`
	Namespace               *string            `docs:"A single namespace (default all)"                                       docs-cli:"namespace"                 json:"namespace,omitempty"     yaml:"namespace,omitempty"`
	Namespaces              []string           `docs:"Multiple namespaces (joined with namespace, if both are set)"           json:"namespaces,omitempty"          yaml:"namespaces,omitempty"`
	IncludeClusterResources bool               `docs:"Export cluster-scoped resources too, when a namespace filter is active" docs-cli:"include-cluster-resources" json:"includeClusterResources" yaml:"includeClusterResources"`
	Worker                  int                `docs:"The number of parallel worker"                                          docs-cli:"worker"                    json:"worker"                  yaml:"worker"`
	Archive                 bool               `docs:"Create a tar.gz archive"                                                docs-cli:"archive"                   json:"archive"                 yaml:"archive"`
	ArchiveRetentionDays    int                `docs:"Number of days to keep old archives"                                    json:"archiveRetentionDays"          yaml:"archiveRetentionDays"`
	ArchiveTarget           string             `docs:"The target directory for the archive(default \"exports\")"              json:"archiveTarget"                 yaml:"archiveTarget"`
	S3Config                *S3Config          `docs:"S3 Configuration to upload the archive to an S3 compatible storage"     json:"s3"                            yaml:"s3"`
	GCSConfig               *GCSConfig         `docs:"Google storage bucket configuration"                                    json:"gcs"                           yaml:"gcs"`
	Metrics                 *Metrics           `docs:"Metrics configuration"                                                  json:"metrics"                       yaml:"metrics"`
	OpenReports             *OpenReportsConfig `docs:"OpenReports configuration"                                              json:"openReports"                   yaml:"openReports"`
	Quiet                   bool               `docs:"Output is prevented"                                                    docs-cli:"quiet"                     json:"quiet"                   yaml:"quiet"`
	Verbose                 bool               `docs:"Errors during export are listed in summary"                             docs-cli:"verbose"                   json:"verbose"                 yaml:"verbose"`
	PrintSize               bool               `docs:"Print the size of the exported files"                                   docs-cli:"size"                      json:"printSize"               yaml:"printSize"`

	excludedSet set
	includedSet set
	// configFile is the path of the file the config was read from.
	configFile string
	// templates caches the parsed file name templates
	templates   sync.Map
	log         log.YALI
	configFlags *genericclioptions.ConfigFlags
	PrintFlags  *genericclioptions.PrintFlags `json:"-" yaml:"-"`
}

// ConfigFile is the path of the file the config was read from, empty if no config file is used.
func (c *Config) ConfigFile() string {
	return c.configFile
}

func (c *Config) MaxArchiveAge() time.Time {
	return time.Now().AddDate(0, 0, -c.ArchiveRetentionDays)
}

// HasNamespaces returns true if export is limited to one or more namespaces.
func (c *Config) HasNamespaces() bool {
	return len(c.Namespaces) > 0
}

func (c *Config) normalizeNamespaces() {
	ns := append([]string(nil), c.Namespaces...)
	if c.Namespace != nil {
		ns = append(ns, strings.TrimSpace(*c.Namespace))
		c.Namespace = nil
	}
	for i := range ns {
		ns[i] = strings.TrimSpace(ns[i])
	}
	// an empty namespace means all namespaces and is no namespace filter
	ns = slices.DeleteFunc(ns, func(n string) bool { return n == "" })
	slices.Sort(ns)
	c.Namespaces = slices.Compact(ns)
}

func EmptyNamespaces() []string {
	return []string{``}
}

type S3Config struct {
	Endpoint        string `docs:"S3 Endpoint"              json:"endpoint"        yaml:"endpoint"`
	AccessKeyID     string `docs:"Access key ID"            json:"accessKeyID"     yaml:"accessKeyID"`
	SecretAccessKey string `docs:"Secret access key"        json:"secretAccessKey" yaml:"secretAccessKey"`
	Token           string `docs:"Session token (optional)" json:"token"           yaml:"token"`
	Secure          bool   `docs:"Use HTTPS (default true)" json:"secure"          yaml:"secure"`
	Bucket          string `docs:"Bucket name"              json:"bucket"          yaml:"bucket"`
}

type GCSConfig struct {
	Bucket string `docs:"Bucket name" json:"bucket" yaml:"bucket"`
}

type OpenReportsConfig struct {
	Enabled     bool              `docs:"OpenReports is enabled"            docs-cli:"openreports"           json:"enabled"     yaml:"enabled"`
	Namespace   string            `docs:"Target namespace for Report"       docs-cli:"openreports-namespace" json:"namespace"   yaml:"namespace"`
	Annotations map[string]string `docs:"Custom annotations for the Report" json:"annotations"               yaml:"annotations"`
}

type Metrics struct {
	OTLP OTLP `docs:"OTel Metrics configuration" json:"otlp" yaml:"otlp"`
}

type OTLP struct {
	Enabled  bool   `docs:"OTLP Metrics are enabled" docs-cli:"otlp-metrics" json:"enabled"  yaml:"enabled"`
	Endpoint string `docs:"OTLP Metrics endpoint"    json:"endpoint"         yaml:"endpoint"`
	Insecure bool   `docs:"OTLP Metrics insecure"    json:"insecure"         yaml:"insecure"`
}

// Progress type.
type Progress string

// Excluded exclusion params.
type Excluded struct {
	Kinds           []string                `docs:"List all kinds to be excluded"                                                                   docs-cli:"exclude-kinds" json:"kinds"           yaml:"kinds"`
	Fields          [][]string              `docs:"List fields that should be removed for all resources before exported; slices are also traversed" json:"fields"            yaml:"fields"`
	KindFields      KindFields              `docs:"Kind specific excluded fields"                                                                   json:"kindFields"        yaml:"kindFields"`
	KindsByField    map[string][]FieldValue `docs:"Allows to exclude single instances with certain field values"                                    json:"kindByField"       yaml:"kindByField"`
	PreservedFields PreservedFields         `docs:"List of fields to be preserved"                                                                  json:"preservedFields"   yaml:"preservedFields"`
}

// PreservedFields defines fields that should be preserved when their parent field is excluded.
type PreservedFields struct {
	Fields [][]string `docs:"Fields to be preserved" json:"fields" yaml:"fields"` // Global preserved fields
}

// KindFields map kinds to fields.
type KindFields map[string][][]string

// Diff returns new KindFields with values that are only in the provided argument and not in this.
func (f KindFields) Diff(other KindFields) KindFields {
	diff := KindFields{}
	for thisKind, thisFields := range f {
		if otherFields, ok := other[thisKind]; ok {
			df := diffFields(thisFields, otherFields)
			if len(df) > 0 {
				diff[thisKind] = df
			}
			delete(other, thisKind)
		}
	}

	for kind, fields := range other {
		if len(fields) > 0 {
			diff[kind] = fields
		}
	}

	return diff
}

func (f KindFields) String() string {
	var kinds []string
	for k, v := range f {
		kinds = append(kinds, fmt.Sprintf("%s: [%s]", k, strings.Join(joinAll(v), ", ")))
	}
	slices.Sort(kinds)
	return strings.Join(kinds, ", ")
}

func joinAll(in [][]string) []string {
	var s []string
	for _, val := range in {
		s = append(s, fmt.Sprintf("[%s]", strings.Join(val, ",")))
	}
	return s
}

func diffFields(this, other [][]string) [][]string {
	removes := make(map[string]bool)

	for _, f := range this {
		fs := strings.Join(f, ";")
		for _, o := range other {
			myOS := strings.Join(o, ";")
			if strings.HasPrefix(myOS, fs) {
				removes[myOS] = true
			}
		}
	}

	var diff [][]string
	for _, o := range other {
		parts := strings.Join(o, ";")
		if _, ok := removes[parts]; !ok {
			diff = append(diff, o)
		}
	}

	return diff
}

// Included inclusion params.
type Included struct {
	Kinds []string `docs:"List all kinds to be included" docs-cli:"include-kinds" json:"kinds" yaml:"kinds"`
}

// FieldValue field with value.
type FieldValue struct {
	Field  []string `json:"field"  yaml:"field"`
	Values []string `json:"values" yaml:"values"`
}

// FilterFields filter fields for a given resource.
func (c *Config) FilterFields(res *GroupResource, us unstructured.Unstructured) {
	// First, collect all preserved values before removing fields
	preservedValues := make(map[string]any)

	// Collect global preserved values
	for _, excludeField := range c.Excluded.Fields {
		for _, preservedField := range c.Excluded.PreservedFields.Fields {
			if len(preservedField) > len(excludeField) {
				// Check if this preserved field starts with our exclude path
				isSubField := true
				for i, excludeFieldPart := range excludeField {
					if i >= len(preservedField) || preservedField[i] != excludeFieldPart {
						isSubField = false
						break
					}
				}

				if isSubField {
					// This is a sub-field we want to preserve
					// Navigate to the parent field first
					m := us.Object
					for _, field := range excludeField {
						x, ok := m[field].(map[string]any)
						if !ok {
							break
						}
						m = x
					}

					// Now navigate to the sub-field
					subPath := preservedField[len(excludeField):]
					subM := m
					for _, pathPart := range subPath[:len(subPath)-1] {
						x, ok := subM[pathPart].(map[string]any)
						if !ok {
							break
						}
						subM = x
					}

					// Get the final value
					finalField := subPath[len(subPath)-1]
					if value, exists := subM[finalField]; exists {
						preservedKey := strings.Join(subPath, ".")
						preservedValues[preservedKey] = value
					}
				}
			}
		}
	}

	// Now remove the excluded fields
	for _, f := range c.Excluded.Fields {
		removeNestedField(us.Object, f...)
	}

	// Remove kind-specific excluded fields
	gk := res.GroupKind()
	if c.Excluded.KindFields != nil && c.Excluded.KindFields[gk] != nil {
		for _, f := range c.Excluded.KindFields[gk] {
			removeNestedField(us.Object, f...)
		}
	}

	// Finally, restore preserved values
	for key, value := range preservedValues {
		// Find the corresponding exclude field for this preserved value
		for _, excludeField := range c.Excluded.Fields {
			for _, preservedField := range c.Excluded.PreservedFields.Fields {
				if len(preservedField) > len(excludeField) {
					// Check if this preserved field starts with our exclude path
					isSubField := true
					for i, excludeFieldPart := range excludeField {
						if i >= len(preservedField) || preservedField[i] != excludeFieldPart {
							isSubField = false
							break
						}
					}

					if isSubField {
						subPathCheck := preservedField[len(excludeField):]
						subPathCheckStr := strings.Join(subPathCheck, ".")
						if subPathCheckStr == key {
							// This is the matching preserved field, restore it under the exclude field
							restorePath := make([]string, len(excludeField)+len(subPathCheck))
							copy(restorePath, excludeField)
							copy(restorePath[len(excludeField):], subPathCheck)
							_ = unstructured.SetNestedField(us.Object, value, restorePath...)
							break
						}
					}
				}
			}
		}
	}
}

// removeNestedField removes the nested field from the obj.
func removeNestedField(obj map[string]any, fields ...string) {
	m := obj
	for i, field := range fields[:len(fields)-1] {
		var x map[string]any
		var ok bool
		if x, ok = m[field].(map[string]any); !ok {
			if x, ok := m[field].([]any); ok {
				for _, y := range x {
					if yy, ok := y.(map[string]any); ok {
						removeNestedField(yy, fields[i+1:]...)
					}
				}
			}
			return
		}

		m = x
	}
	delete(m, fields[len(fields)-1])
}

// removeNestedFieldWithPreservation removes the nested field from the obj but preserves specified sub-fields.

func transformNestedFields(
	kf KindFields,
	transform func(val any) string,
	gk string,
	us unstructured.Unstructured,
) {
	if kf != nil && kf[gk] != nil {
		for _, f := range kf[gk] {
			transformNestedField(us.Object, transform, f...)
		}
	}
}

// transformNestedField transforms the nested field from the obj.
func transformNestedField(obj map[string]any, transform func(val any) string, fields ...string) {
	m := obj
	for i, field := range fields[:len(fields)-1] {
		var x map[string]any
		var ok bool
		if x, ok = m[field].(map[string]any); !ok {
			if x, ok := m[field].([]any); ok {
				for _, y := range x {
					if yy, ok := y.(map[string]any); ok {
						transformNestedField(yy, transform, fields[i+1:]...)
					}
				}
			}
			return
		}

		m = x
	}
	switch e := m[fields[len(fields)-1]].(type) {
	case map[string]any:
		for k := range e {
			e[k] = transform(e[k])
		}
	case string:
		m[fields[len(fields)-1]] = transform(m[fields[len(fields)-1]])
	}
}

// SortSliceFields sort fields for a given resource.
func (c *Config) SortSliceFields(res *GroupResource, us unstructured.Unstructured) {
	gk := res.GroupKind()
	if c.SortSlices != nil && c.SortSlices[gk] != nil {
		for _, f := range c.SortSlices[gk] {
			if sl, ok, err := unstructured.NestedSlice(us.Object, f...); ok && err == nil {
				if len(sl) > 0 {
					switch sl[0].(type) {
					case string:
						slices.SortFunc(sl, func(a, b any) int {
							//nolint:forcetypeassert // element type is checked by the enclosing type switch
							return strings.Compare(a.(string), b.(string))
						})
					case int64:
						slices.SortFunc(sl, func(a, b any) int {
							//nolint:forcetypeassert // element type is checked by the enclosing type switch
							return int(a.(int64)) - int(b.(int64))
						})
					case float64:
						slices.SortFunc(sl, func(a, b any) int {
							//nolint:forcetypeassert // element type is checked by the enclosing type switch
							fa, fb := a.(float64), b.(float64)
							if fa < fb {
								return -1
							}
							if fa > fb {
								return 1
							}
							return 0
						})
					default:
						slices.SortFunc(sl, func(a, b any) int {
							aa, _ := json.Marshal(a)
							bb, _ := json.Marshal(b)
							return bytes.Compare(aa, bb)
						})
					}
					_ = unstructured.SetNestedSlice(us.Object, sl, f...)
				}
			}
		}
	}
}

// IsExcluded check if the group resource is excluded.
func (c *Config) IsExcluded(gr *GroupResource) bool {
	if len(c.Included.Kinds) > 0 {
		if c.includedSet == nil {
			c.includedSet = newSet(c.Included.Kinds...)
		}

		return !c.includedSet.contains(gr.GroupKind())
	}

	if c.excludedSet == nil {
		c.excludedSet = newSet(c.Excluded.Kinds...)
	}
	return c.excludedSet.contains(gr.GroupKind())
}

// IsInstanceExcluded check if the kind instance is excluded.
func (c *Config) IsInstanceExcluded(res *GroupResource, us unstructured.Unstructured) bool {
	if c.isExcludedByOwnerReference(us) {
		return true
	}
	if c.CreatedWithin > 0 && us.GetCreationTimestamp().Time.Before(time.Now().Add(-c.CreatedWithin)) {
		return true
	}
	if fvs, ok := c.Excluded.KindsByField[res.GroupKind()]; ok {
		for _, fv := range fvs {
			for _, v := range fv.Values {
				if matches(us, fv.Field, v) {
					return true
				}
			}
		}
	}
	return false
}

func (c *Config) isExcludedByOwnerReference(us unstructured.Unstructured) bool {
	if c.ConsiderOwnerReferences && len(us.GetOwnerReferences()) > 0 {
		for _, or := range us.GetOwnerReferences() {
			gv, err := schema.ParseGroupVersion(or.APIVersion)
			r := &GroupResource{
				APIGroup:        gv.Group,
				APIVersion:      gv.Version,
				APIGroupVersion: gv.String(),
				APIResource:     metav1.APIResource{Kind: or.Kind},
			}

			if err == nil && c.IsExcluded(r) {
				return true
			}
		}
	}
	return false
}

func matches(us unstructured.Unstructured, field []string, filter string) bool {
	if v, ok, err := unstructured.NestedFieldCopy(us.Object, field...); ok && err == nil && v != nil {
		value := fmt.Sprintf("%v", v)
		if value == filter {
			return true
		}
	}
	return false
}

// FileName generate export file name.
func (c *Config) FileName(res *GroupResource, us *unstructured.Unstructured, index int) (string, error) {
	name := us.GetName()
	if index > 0 {
		// if index > 0 -> same name with different cases -> we add an index
		name = fmt.Sprintf("%s_%d", us.GetName(), index)
	}
	return c.fileNameInternal(res, us.GetNamespace(), name, c.FileNameTemplate)
}

// ListFileName generate export list file name.
func (c *Config) ListFileName(res *GroupResource, namespace string) (string, error) {
	return c.fileNameInternal(res, namespace, "", c.ListFileNameTemplate)
}

func (c *Config) fileNameInternal(res *GroupResource, namespace, name, templ string) (string, error) {
	t, err := c.fileNameTemplate(templ)
	if err != nil {
		return "", err
	}

	var tpl bytes.Buffer
	err = t.Execute(&tpl, map[string]string{
		"Namespace": namespace,
		"Name":      name,
		"Kind":      res.Kind(),
		"Group":     res.APIGroup,
		"Extension": *c.PrintFlags.OutputFormat,
	},
	)

	path := tpl.String()
	var pathElements []string
	for e := range strings.SplitSeq(filepath.Clean(path), string(os.PathSeparator)) {
		pathElements = append(pathElements, invalidFileChars.ReplaceAllString(e, "_"))
	}
	return filepath.Join(pathElements...), err
}

// fileNameTemplate returns the parsed template. Templates are parsed only once, as
// the file name is generated for every single exported resource.
func (c *Config) fileNameTemplate(templ string) (*template.Template, error) {
	if cached, ok := c.templates.Load(templ); ok {
		if t, ok := cached.(*template.Template); ok {
			return t, nil
		}
	}
	t, err := template.New("base").Funcs(sprig.TxtFuncMap()).Parse(templ)
	if err != nil {
		return nil, err
	}
	c.templates.Store(templ, t)
	return t, nil
}

// ProgressModes are all supported progress modes.
var ProgressModes = []Progress{ProgressBar, ProgressTUI, ProgressSimple, ProgressNone}

// Validate the config.
func (c *Config) Validate() error {
	c.normalizeNamespaces()

	if c.FileNameTemplate == "" {
		return errors.New("file name template must not be empty")
	} else if _, err := c.FileName(&GroupResource{}, &unstructured.Unstructured{}, 0); err != nil {
		return fmt.Errorf("error parsing file name template [%s]", c.FileNameTemplate)
	}
	if c.ListFileNameTemplate == "" {
		return errors.New("list file name template must not be empty")
	} else if _, err := c.ListFileName(&GroupResource{}, ""); err != nil {
		return fmt.Errorf("error parsing list file name template [%s]", c.ListFileNameTemplate)
	}
	if c.Worker <= 0 {
		return errors.New("worker must be > 0")
	}

	abs, err := filepath.Abs(c.Target)
	if err != nil {
		return err
	}
	c.Target = abs

	if c.ArchiveTarget != "" {
		abs, err := filepath.Abs(c.ArchiveTarget)
		if err != nil {
			return err
		}
		c.ArchiveTarget = abs
	}

	if c.Quiet {
		c.Summary = false
		c.Progress = ProgressNone
	}

	if c.Progress == "" || c.Progress == ProgressBarBubbles {
		// bubbles is the deprecated name of the bar mode
		c.Progress = ProgressBar
	}
	if !slices.Contains(ProgressModes, c.Progress) {
		modes := make([]string, len(ProgressModes))
		for i, m := range ProgressModes {
			modes[i] = string(m)
		}
		return fmt.Errorf("unknown progress mode %q, must be one of: %s", c.Progress, strings.Join(modes, ", "))
	}
	return nil
}

// ValidateOpenReports checks that OpenReports configuration is valid.
//
// Deprecated: use export.ValidateOpenReportsConfig instead.
func (*Config) ValidateOpenReports() error {
	return nil
}

// Logger get the logger.
func (c *Config) Logger() log.YALI {
	if c.log == nil {
		c.log = log.New(c.Quiet, c.Progress == ProgressSimple || c.Progress == ProgressNone)
	}
	return c.log
}

// OutputFormat get the current output format.
func (c *Config) OutputFormat() string {
	if c.PrintFlags != nil && c.PrintFlags.OutputFormat != nil {
		return *c.PrintFlags.OutputFormat
	}
	return ""
}

// RestConfig get the current rest config.
func (c *Config) RestConfig() (*rest.Config, error) {
	// try to find a cube config
	cfg, err := cmdutil.NewFactory(c.configFlags).ToRESTConfig()
	if err == nil {
		return cfg, nil
	}

	// try in cluster config
	return rest.InClusterConfig()
}

type set map[string]bool

func (s set) contains(key string) bool {
	_, ok := s[key]
	return ok
}

func (s set) add(key string) {
	s[key] = true
}

func newSet(values ...string) set {
	s := make(set)
	for _, v := range values {
		s.add(v)
	}
	return s
}

// ContextName get the name of the current kubeconfig context.
func (c *Config) ContextName() *string {
	if c.configFlags == nil {
		return nil
	}
	return c.configFlags.Context
}
