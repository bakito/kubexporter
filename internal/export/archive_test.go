package export

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/bakito/kubexporter/internal/types"
)

func TestArchiveName(t *testing.T) {
	tests := []struct {
		name     string
		config   *types.Config
		expected string
	}{
		{
			name: "all namespaces",
			config: &types.Config{
				Target: "/exports/cluster",
			},
			expected: "cluster-2026-06-26-080205.tar.gz",
		},
		{
			name: "single namespace",
			config: &types.Config{
				Namespaces: []string{"ns1"},
				Target:     "/exports/cluster",
			},
			expected: "cluster-ns1-2026-06-26-080205.tar.gz",
		},
		{
			name: "multiple namespaces",
			config: &types.Config{
				Namespaces: []string{"ns1", "ns2"},
				Target:     "/exports/cluster",
			},
			expected: "cluster-1b2e9198-2026-06-26-080205.tar.gz",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ex := &exporter{
				config: tt.config,
			}

			// Generate the archive name
			archiveName := ex.archiveName(time.Date(2026, 6, 26, 8, 2, 5, 0, time.UTC))

			// Assert it matches the expected name
			if tt.expected != archiveName {
				t.Errorf("archiveName() = %s, want %s", archiveName, tt.expected)
			}
		})
	}
}

func TestTarGzUsesNamesRelativeToTheTargetParent(t *testing.T) {
	// the target is not within the working directory
	target := filepath.Join(t.TempDir(), "exports")
	if err := os.MkdirAll(filepath.Join(target, "ns1"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(target, "ns1", "ConfigMap.cm.yaml"), []byte("kind: ConfigMap\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(target, "ns1", "ignored.txt"), []byte("ignored"), 0o600); err != nil {
		t.Fatal(err)
	}

	e := testExporter(t, types.ProgressNone)
	e.config.Target = target
	e.config.ArchiveTarget = t.TempDir()

	if err := e.tarGz(); err != nil {
		t.Fatal(err)
	}
	if e.archive == "" {
		t.Fatal("expected the archive name to be set")
	}

	f, err := os.Open(e.archive)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gr, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(gr)
	var names []string
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("the archive is not complete: %v", err)
		}
		names = append(names, h.Name)
	}
	if len(names) != 1 || names[0] != "exports/ns1/ConfigMap.cm.yaml" {
		t.Errorf("unexpected archive entries: %v", names)
	}
}

func TestTarGzRemovesIncompleteArchive(t *testing.T) {
	e := testExporter(t, types.ProgressNone)
	// the target does not exist, so the archive can not be created
	e.config.Target = filepath.Join(t.TempDir(), "missing")
	e.config.ArchiveTarget = t.TempDir()

	if err := e.tarGz(); err == nil {
		t.Fatal("expected an error")
	}
	if e.archive != "" {
		t.Errorf("expected no archive to be reported, but got %q", e.archive)
	}
	entries, err := os.ReadDir(e.config.ArchiveTarget)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Errorf("expected the incomplete archive to be removed, but found %d files", len(entries))
	}
}
