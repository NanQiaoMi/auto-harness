package rpc

import (
	"bytes"
	"testing"
)

func benchmarkRecords(n int) []byte {
	var buf bytes.Buffer
	for i := 0; i < n; i++ {
		record := Command{
			SchemaVersion: "1.0",
			ID:            "command-1",
			Type:          "prompt",
		}
		if err := WriteRecord(&buf, record); err != nil {
			panic(err)
		}
	}
	return buf.Bytes()
}

func BenchmarkReadRecords(b *testing.B) {
	data := benchmarkRecords(100)
	b.SetBytes(int64(len(data)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		reader := NewReader(bytes.NewReader(data))
		for {
			if _, err := reader.Read(); err != nil {
				break
			}
		}
	}
}

func BenchmarkWriteRecord(b *testing.B) {
	record := Response{
		SchemaVersion: "1.0",
		ID:            "command-1",
		Type:          "response",
		Command:       "prompt",
		Success:       true,
		Data:          map[string]any{"text": "a short answer"},
	}
	var buf bytes.Buffer
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		buf.Reset()
		if err := WriteRecord(&buf, record); err != nil {
			b.Fatal(err)
		}
	}
}
