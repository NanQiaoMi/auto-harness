package prompb

import "testing"

// FuzzDecode feeds arbitrary bytes through the protobuf decoder.
//
// A remote-write body is untrusted: malformed input must return an
// error, never panic, whatever field number or wire type it claims.
func FuzzDecode(f *testing.F) {
	f.Add(benchmarkRequest().Marshal())
	f.Add([]byte{})
	f.Add([]byte{0x0a, 0x00})
	f.Add([]byte{0x0a, 0x05, 0x0a, 0x03, 'a', 'b', 'c'})
	f.Add([]byte{0x1a, 0x00})
	f.Add([]byte{0xff, 0xff, 0xff, 0xff, 0x0f})
	f.Add([]byte{0x08, 0x96, 0x01})

	f.Fuzz(func(t *testing.T, data []byte) {
		_, _ = Decode(data)
	})
}
