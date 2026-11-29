package plugins

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func BenchmarkExtractArchive(b *testing.B) {
	entries := make([]archiveEntry, 0, 12)
	for i := 0; i < 12; i++ {
		entries = append(entries, archiveEntry{
			name: fmt.Sprintf("bin/tool-%02d", i),
			body: "#!/bin/sh\n" + string(make([]byte, 1024)),
		})
	}
	entries = append(entries, archiveEntry{name: "plugin.json", body: `{"name":"demo"}`})
	data := tarGz(b, entries)

	parent := b.TempDir()
	b.SetBytes(int64(len(data)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		dest := filepath.Join(parent, fmt.Sprintf("extract-%d", i))
		if err := extractArchive(data, dest); err != nil {
			b.Fatal(err)
		}
	}
	b.StopTimer()
	if err := os.RemoveAll(parent); err != nil {
		b.Fatal(err)
	}
}
