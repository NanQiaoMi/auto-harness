package snappy

import (
	"bytes"
	"testing"
)

func benchmarkPayload() []byte {
	return bytes.Repeat([]byte("the quick brown fox jumps over the lazy dog. "), 1000)
}

func BenchmarkEncode(b *testing.B) {
	payload := benchmarkPayload()
	b.SetBytes(int64(len(payload)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := Encode(payload); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkDecode(b *testing.B) {
	payload := benchmarkPayload()
	encoded, err := Encode(payload)
	if err != nil {
		b.Fatal(err)
	}
	b.SetBytes(int64(len(payload)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		decoded, err := Decode(encoded)
		if err != nil {
			b.Fatal(err)
		}
		if len(decoded) != len(payload) {
			b.Fatalf("decoded %d bytes, want %d", len(decoded), len(payload))
		}
	}
}
