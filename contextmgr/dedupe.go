package contextmgr

import (
	"crypto/sha256"
	"fmt"

	"github.com/NanQiaoMi/auto-harness/llm"
)

// dedupMinContentBytes is the smallest tool result worth replacing with
// a reference. Short results ("ok", an exit code) cost less than the
// reference text and are easier to read in full.
const dedupMinContentBytes = 256

// dedupeToolResults replaces a tool result whose content is byte-for-byte
// identical to an earlier tool result with a short reference to that
// earlier call.
//
// It operates on the outgoing request, never on the transcript: every
// reference this function writes points at a message in the same slice,
// so the result cannot dangle after a later compaction. The first
// occurrence of a result is kept in full; error results and short
// results are left alone. The returned slice is a copy only when at
// least one replacement was made.
func dedupeToolResults(messages []llm.Message) ([]llm.Message, int) {
	if len(messages) < 2 {
		return messages, 0
	}

	names := make(map[string]string)
	for _, m := range messages {
		for _, call := range m.ToolCalls {
			if call.ID != "" {
				names[call.ID] = call.Name
			}
		}
	}

	var out []llm.Message
	seen := make(map[string]string, len(messages))
	replaced := 0
	for i, m := range messages {
		if m.Role != llm.RoleTool || m.IsError || m.ToolCallID == "" ||
			len(m.Content) < dedupMinContentBytes {
			continue
		}
		name := names[m.ToolCallID]
		sum := sha256.Sum256([]byte(m.Content))
		key := name + "\x00" + string(sum[:])
		first, ok := seen[key]
		if !ok {
			seen[key] = m.ToolCallID
			continue
		}
		if first == m.ToolCallID {
			continue
		}
		if out == nil {
			out = append([]llm.Message(nil), messages...)
		}
		if name != "" {
			out[i].Content = fmt.Sprintf(
				"[duplicate of tool result id=%s (%s): %d bytes, identical content]",
				first, name, len(m.Content))
		} else {
			out[i].Content = fmt.Sprintf(
				"[duplicate of tool result id=%s: %d bytes, identical content]",
				first, len(m.Content))
		}
		replaced++
	}
	if out == nil {
		return messages, 0
	}
	return out, replaced
}
