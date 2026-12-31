package types

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func writeConfig(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(content), 0o640); err != nil {
		t.Fatal(err)
	}
	return path
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func excludedKinds(t *testing.T, path string) []string {
	t.Helper()
	c := &Config{}
	if err := UpdateFrom(c, path); err != nil {
		t.Fatalf("config can not be read: %v\n%s", err, readFile(t, path))
	}
	return c.Excluded.Kinds
}

func TestUpdateFromSetsConfigFile(t *testing.T) {
	c := &Config{}
	if c.ConfigFile() != "" {
		t.Errorf("no config file expected, got %q", c.ConfigFile())
	}
	path := writeConfig(t, "worker: 2\n")
	if err := UpdateFrom(c, path); err != nil {
		t.Fatal(err)
	}
	if c.ConfigFile() != path {
		t.Errorf("config file %q expected, got %q", path, c.ConfigFile())
	}
}

func TestExcludeAndIncludeKind(t *testing.T) {
	tests := []struct {
		name    string
		content string
		// excluded is the expected file after the kind apps.ReplicaSet was excluded.
		excluded string
		// included is the expected file after the kind was included again, the initial content by default.
		included string
	}{
		{
			name: "list with comments",
			content: `# the config
worker: 5 # parallel
excluded:
  # the kinds
  kinds:
    - Pod # no pods
    - Event

  fields:
    - [status]
    - [metadata, uid]
`,
			excluded: `# the config
worker: 5 # parallel
excluded:
  # the kinds
  kinds:
    - Pod # no pods
    - Event
    - apps.ReplicaSet

  fields:
    - [status]
    - [metadata, uid]
`,
		},
		{
			name:     "list not indented, at the end without a line break",
			content:  "excluded:\n  kinds:\n  - Pod",
			excluded: "excluded:\n  kinds:\n  - Pod\n  - apps.ReplicaSet\n",
			included: "excluded:\n  kinds:\n  - Pod\n",
		},
		{
			name:     "windows line breaks",
			content:  "excluded:\r\n  kinds:\r\n    - Pod\r\nworker: 1\r\n",
			excluded: "excluded:\r\n  kinds:\r\n    - Pod\r\n    - apps.ReplicaSet\r\nworker: 1\r\n",
		},
		{
			name:     "no excluded",
			content:  "worker: 5\n# end",
			excluded: "worker: 5\n# end\nexcluded:\n  kinds:\n    - apps.ReplicaSet\n",
			included: "worker: 5\n# end\nexcluded:\n  kinds:\n",
		},
		{
			name:     "empty file",
			content:  "",
			excluded: "excluded:\n  kinds:\n    - apps.ReplicaSet\n",
			included: "excluded:\n  kinds:\n",
		},
		{
			name:     "empty excluded",
			content:  "excluded: # nothing yet\nworker: 5\n",
			excluded: "excluded: # nothing yet\n  kinds:\n    - apps.ReplicaSet\nworker: 5\n",
			included: "excluded: # nothing yet\n  kinds:\nworker: 5\n",
		},
		{
			name:     "excluded without kinds",
			content:  "excluded:\n    # fields\n    fields:\n      - [status]\n",
			excluded: "excluded:\n    kinds:\n      - apps.ReplicaSet\n    # fields\n    fields:\n      - [status]\n",
			included: "excluded:\n    kinds:\n    # fields\n    fields:\n      - [status]\n",
		},
		{
			name:     "empty kinds",
			content:  "excluded:\n  kinds:\n  fields:\n    - [status]\n",
			excluded: "excluded:\n  kinds:\n    - apps.ReplicaSet\n  fields:\n    - [status]\n",
		},
		{
			name:     "flow list is written as a whole",
			content:  "# the config\nexcluded:\n  kinds: [Pod, Event] # flow\nworker: 5\n",
			excluded: "# the config\nexcluded:\n  kinds: [Pod, Event, apps.ReplicaSet] # flow\nworker: 5\n",
		},
		{
			name:     "empty flow list",
			content:  "excluded:\n  kinds: []\n",
			excluded: "excluded:\n  kinds: [apps.ReplicaSet]\n",
		},
	}
	const kind = "apps.ReplicaSet"
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := writeConfig(t, tt.content)
			before := excludedKinds(t, path)

			if err := ExcludeKind(path, kind); err != nil {
				t.Fatal(err)
			}
			if got := readFile(t, path); got != tt.excluded {
				t.Errorf("unexpected file after exclude:\n%s\nwant:\n%s", got, tt.excluded)
			}
			if got := excludedKinds(t, path); !slices.Equal(got, append(slices.Clone(before), kind)) {
				t.Errorf("unexpected excluded kinds: %v", got)
			}

			// excluding an excluded kind changes nothing
			if err := ExcludeKind(path, kind); err != nil {
				t.Fatal(err)
			}
			if got := readFile(t, path); got != tt.excluded {
				t.Errorf("file changed by the second exclude:\n%s", got)
			}

			if err := IncludeKind(path, kind); err != nil {
				t.Fatal(err)
			}
			want := tt.included
			if want == "" {
				want = tt.content
			}
			if got := readFile(t, path); got != want {
				t.Errorf("unexpected file after include:\n%s\nwant:\n%s", got, want)
			}
			if got := excludedKinds(t, path); !slices.Equal(got, before) {
				t.Errorf("unexpected excluded kinds after include: %v, want %v", got, before)
			}

			// including a kind not excluded changes nothing
			if err := IncludeKind(path, kind); err != nil {
				t.Fatal(err)
			}
			if got := readFile(t, path); got != want {
				t.Errorf("file changed by the second include:\n%s", got)
			}
		})
	}
}

func TestExcludeKindExampleConfig(t *testing.T) {
	example, err := os.ReadFile(filepath.Join("..", "..", "config.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	path := writeConfig(t, string(example))

	if err := ExcludeKind(path, "apps.Deployment"); err != nil {
		t.Fatal(err)
	}
	got := readFile(t, path)
	want := strings.Replace(string(example),
		"    - coordination.k8s.io.Lease\n", "    - coordination.k8s.io.Lease\n    - apps.Deployment\n", 1)
	if got != want || got == string(example) {
		t.Errorf("only one line expected to be added:\n%s", got)
	}

	if err := IncludeKind(path, "apps.Deployment"); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, path); got != string(example) {
		t.Errorf("the file is expected to be unchanged after include:\n%s", got)
	}

	// a kind listed more than once is removed completely
	if err := IncludeKind(path, "events.k8s.io.Event"); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, path); strings.Contains(got, "events.k8s.io.Event") {
		t.Errorf("the kind is still excluded:\n%s", got)
	}
}

func TestExcludeKindQuoted(t *testing.T) {
	path := writeConfig(t, "excluded:\n  kinds:\n    - Pod\n")
	// a kind read as a boolean without quotes
	if err := ExcludeKind(path, "true"); err != nil {
		t.Fatal(err)
	}
	if got := excludedKinds(t, path); !slices.Equal(got, []string{"Pod", "true"}) {
		t.Errorf("unexpected excluded kinds: %v\n%s", got, readFile(t, path))
	}
	if err := IncludeKind(path, "true"); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, path); got != "excluded:\n  kinds:\n    - Pod\n" {
		t.Errorf("unexpected file:\n%s", got)
	}
}

func TestExcludeKindKeepsFileMode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("file modes are not supported")
	}
	path := writeConfig(t, "worker: 1\n")
	if err := ExcludeKind(path, "Pod"); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o640 {
		t.Errorf("unexpected file mode %v", info.Mode().Perm())
	}
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Errorf("no temporary files expected: %v", entries)
	}
}

func TestExcludeKindLinkedFile(t *testing.T) {
	path := writeConfig(t, "worker: 1\n")
	link := filepath.Join(t.TempDir(), "link.yaml")
	if err := os.Symlink(path, link); err != nil {
		t.Skip("links are not supported")
	}
	if err := ExcludeKind(link, "Pod"); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Errorf("the link is expected to be kept: %v", err)
	}
	if got := excludedKinds(t, path); !slices.Equal(got, []string{"Pod"}) {
		t.Errorf("unexpected excluded kinds: %v", got)
	}
}

func TestExcludeKindErrors(t *testing.T) {
	tests := []struct {
		name    string
		content string
	}{
		{name: "invalid yaml", content: "excluded: [\n"},
		{name: "not a mapping", content: "- a\n- b\n"},
		{name: "kinds is not a list", content: "excluded:\n  kinds: Pod\n"},
		{name: "excluded is not a mapping", content: "excluded: all\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := writeConfig(t, tt.content)
			if err := ExcludeKind(path, "Pod"); err == nil {
				t.Error("error expected")
			}
			if got := readFile(t, path); got != tt.content {
				t.Errorf("the file must not be changed:\n%s", got)
			}
		})
	}

	if err := ExcludeKind("", "Pod"); err == nil {
		t.Error("error expected without a config file")
	}
	if err := ExcludeKind(filepath.Join(t.TempDir(), "missing.yaml"), "Pod"); err == nil {
		t.Error("error expected for a missing config file")
	}
	if err := ExcludeKind(writeConfig(t, ""), ""); err == nil {
		t.Error("error expected without a kind")
	}
}
