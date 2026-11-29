package rpc

import (
	"bytes"
	"testing"
)

// FuzzReadCommand feeds arbitrary bytes through the wire framing and
// then through the command decoder, the same path the server takes.
//
// The property is safety, not acceptance: any input may be rejected,
// but none may panic or yield a command with no type.
func FuzzReadCommand(f *testing.F) {
	f.Add([]byte(`{"schema_version":"1.0","id":"1","type":"prompt","prompt":"hi"}` + "\n"))
	f.Add([]byte("{\"type\":\"get_state\"}\r\n\r\n"))
	f.Add([]byte("{\"type\":\"\"}\n"))
	f.Add([]byte("{\"schema_version\":\"9.9\",\"type\":\"prompt\"}\n"))
	f.Add([]byte("not json\n"))
	f.Add([]byte{0x00, 0xff, '\n'})

	f.Fuzz(func(t *testing.T, data []byte) {
		reader := NewReader(bytes.NewReader(data))
		for i := 0; i < 1000; i++ {
			raw, err := reader.Read()
			if err != nil {
				return
			}
			command, err := parseCommand(raw)
			if err != nil {
				continue
			}
			if command.Type == "" {
				t.Fatalf("parseCommand accepted a command with no type: %q", raw)
			}
		}
	})
}
