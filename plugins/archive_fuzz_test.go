package plugins

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type archiveEntry struct {
	name     string
	body     string
	typeflag byte
	linkname string
}

// tarGz builds a plugin archive from entries.
func tarGz(t testing.TB, entries []archiveEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	gzipWriter := gzip.NewWriter(&buf)
	tarWriter := tar.NewWriter(gzipWriter)
	for _, entry := range entries {
		typeflag := entry.typeflag
		if typeflag == 0 {
			typeflag = tar.TypeReg
		}
		header := &tar.Header{
			Name:     entry.name,
			Mode:     0o644,
			Size:     int64(len(entry.body)),
			Typeflag: typeflag,
			Linkname: entry.linkname,
		}
		if typeflag == tar.TypeSymlink || typeflag == tar.TypeLink {
			header.Size = 0
		}
		if err := tarWriter.WriteHeader(header); err != nil {
			t.Fatal(err)
		}
		if header.Size > 0 {
			if _, err := tarWriter.Write([]byte(entry.body)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tarWriter.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gzipWriter.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// FuzzExtractArchive feeds arbitrary bytes through the plugin archive
// extractor.
//
// An archive is untrusted input: whatever it contains, extraction must
// either fail or stay inside the destination. A file outside the
// temporary parent is a security bug, so it fails the fuzz target.
func FuzzExtractArchive(f *testing.F) {
	f.Add(tarGz(f, []archiveEntry{
		{name: "plugin.json", body: `{"name":"demo"}`},
		{name: "bin/demo", body: "#!/bin/sh\n"},
	}))
	f.Add(tarGz(f, []archiveEntry{{name: "../escape.txt", body: "x"}}))
	f.Add(tarGz(f, []archiveEntry{{name: "/tmp/escape.txt", body: "x"}}))
	f.Add(tarGz(f, []archiveEntry{{name: "link", typeflag: tar.TypeSymlink, linkname: "/etc/passwd"}}))
	f.Add(tarGz(f, []archiveEntry{
		{name: "same.txt", body: "one"},
		{name: "same.txt", body: "two"},
	}))
	f.Add(tarGz(f, []archiveEntry{{name: "fifo", typeflag: tar.TypeFifo}}))
	f.Add([]byte("not gzip"))
	f.Add([]byte{})

	f.Fuzz(func(t *testing.T, data []byte) {
		parent, err := os.MkdirTemp("", "plugin-archive-fuzz-")
		if err != nil {
			t.Fatal(err)
		}
		defer os.RemoveAll(parent)
		dest := filepath.Join(parent, "extract")
		if err := extractArchive(data, dest); err != nil {
			return
		}
		// Extraction reported success: everything it created must be
		// under the destination, and no link may have been planted.
		err = filepath.WalkDir(parent, func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if path == parent {
				return nil
			}
			if path != dest && !strings.HasPrefix(path, dest+string(os.PathSeparator)) {
				t.Fatalf("extraction wrote outside its destination: %s", path)
			}
			if entry.Type()&fs.ModeSymlink != 0 {
				t.Fatalf("extraction created a symlink: %s", path)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	})
}
