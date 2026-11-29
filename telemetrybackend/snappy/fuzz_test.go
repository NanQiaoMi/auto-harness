package snappy

import (
	"bytes"
	"testing"
)

// FuzzDecode feeds arbitrary bytes through the block decoder.
//
// The decoder reads a remote-write body, so a malformed block must be
// rejected with an error, never panic or allocate what it declares.
func FuzzDecode(f *testing.F) {
	f.Add([]byte{0x00})
	f.Add([]byte{0x05, 0x10, 'h', 'e', 'l', 'l', 'o'})
	f.Add([]byte{0xff, 0xff, 0xff, 0xff, 0x0f}) // declares 4 GiB in five bytes
	f.Add([]byte{0x02, 0x01, 0x00})
	f.Add([]byte{0x01, 0x00})
	f.Add([]byte{0xff})
	f.Add([]byte{})

	f.Fuzz(func(t *testing.T, data []byte) {
		decoded, err := Decode(data)
		if err != nil {
			return
		}
		declared, err := DecodedLen(data)
		if err != nil {
			t.Fatalf("Decode accepted a block whose length is unreadable: %v", err)
		}
		if len(decoded) != declared {
			t.Fatalf("Decode returned %d bytes, block declares %d", len(decoded), declared)
		}
	})
}

// FuzzRoundTrip checks that whatever the encoder accepts, the decoder
// returns unchanged. Both sides read the same untrusted shape of data,
// so neither may panic.
func FuzzRoundTrip(f *testing.F) {
	f.Add([]byte("hello"))
	f.Add(bytes.Repeat([]byte("a"), 1000))
	f.Add([]byte{})
	f.Add([]byte{0x00, 0xff, 0x80})

	f.Fuzz(func(t *testing.T, data []byte) {
		encoded, err := Encode(data)
		if err != nil {
			return
		}
		decoded, err := Decode(encoded)
		if err != nil {
			t.Fatalf("Encode produced a block Decode rejects: %v", err)
		}
		if !bytes.Equal(decoded, data) {
			t.Fatalf("round trip changed %d bytes", len(data))
		}
	})
}
