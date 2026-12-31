package export

import (
	"archive/tar"
	"compress/gzip"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const archiveTimestampPattern = "2006-01-02-150405"

func (e *exporter) pruneArchives() error {
	dir, err := e.archiveDir()
	if err != nil {
		return err
	}

	pattern := regexp.MustCompile(
		fmt.Sprintf(`^%s-?.*-\d{4}-\d{2}-\d{2}-\d{6}\.tar\.gz$`, regexp.QuoteMeta(filepath.Base(e.config.Target))),
	)

	deleteOlderThan := e.config.MaxArchiveAge()
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	var matches []string
	for _, e := range entries {
		if !e.IsDir() && pattern.MatchString(e.Name()) {
			f, err := e.Info()
			if err != nil {
				return err
			}
			if f.ModTime().Before(deleteOlderThan) {
				name := filepath.Join(dir, f.Name())
				if err := os.Remove(name); err != nil {
					return err
				}
				matches = append(matches, name)
			}
		}
	}
	e.deletedArchives = matches
	return nil
}

func (e *exporter) tarGz() error {
	dir, err := e.archiveDir()
	if err != nil {
		return err
	}

	name := filepath.Join(dir, e.archiveName(time.Now()))
	if err := e.writeArchive(name); err != nil {
		// do not keep an incomplete archive
		_ = os.Remove(name)
		return err
	}
	e.archive = name
	return nil
}

// writeArchive writes all exported files into the archive with the given name.
func (e *exporter) writeArchive(name string) (err error) {
	file, err := os.Create(name)
	if err != nil {
		return err
	}
	gw := gzip.NewWriter(file)
	tw := tar.NewWriter(gw)
	defer func() {
		// the archive is only complete if all writers could be closed, as closing flushes them
		err = errors.Join(err, tw.Close(), gw.Close(), file.Close())
	}()

	// the names within the archive are relative to the parent of the target directory
	baseDir := filepath.Dir(e.config.Target)
	ext := "." + e.config.OutputFormat()
	return filepath.Walk(e.config.Target, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() || filepath.Ext(info.Name()) != ext {
			return nil
		}
		return addFile(tw, baseDir, path)
	})
}

func (e *exporter) archiveName(ts time.Time) (name string) {
	if e.config.HasNamespaces() {
		var namespaces string
		if len(e.config.Namespaces) > 1 {
			namespaces = fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join(e.config.Namespaces, ","))))[:8]
		} else {
			namespaces = strings.Join(e.config.Namespaces, "-")
		}
		name = fmt.Sprintf(
			"%s-%s-%s.tar.gz",
			filepath.Base(e.config.Target),
			namespaces,
			ts.Format(archiveTimestampPattern),
		)
	} else {
		name = fmt.Sprintf("%s-%s.tar.gz", filepath.Base(e.config.Target), ts.Format(archiveTimestampPattern))
	}
	return name
}

// archiveDir returns the directory the archives are created in.
func (e *exporter) archiveDir() (dir string, err error) {
	dir = e.config.Target
	if e.config.ArchiveTarget != "" {
		dir = e.config.ArchiveTarget
	}

	if _, err := os.Stat(dir); errors.Is(err, os.ErrNotExist) {
		if err := os.MkdirAll(dir, os.ModePerm); err != nil {
			return "", err
		}
	}

	return dir, nil
}

// addFile adds the file to the archive, named relative to the given base directory.
func addFile(tw *tar.Writer, baseDir, path string) error {
	name, err := filepath.Rel(baseDir, path)
	if err != nil {
		return err
	}

	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer closeIgnoreError(file)

	stat, err := file.Stat()
	if err != nil {
		return err
	}
	header := &tar.Header{
		Name:    filepath.ToSlash(name),
		Size:    stat.Size(),
		Mode:    int64(stat.Mode().Perm()),
		ModTime: stat.ModTime(),
	}
	if err := tw.WriteHeader(header); err != nil {
		return err
	}
	_, err = io.Copy(tw, file)
	return err
}

func closeIgnoreError(f io.Closer) {
	_ = f.Close()
}
