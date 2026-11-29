package agent

import (
	"context"
	"fmt"

	"github.com/NanQiaoMi/auto-harness/llm"
	"github.com/NanQiaoMi/auto-harness/tools"
)

// finalizeToolResult records result metrics and applies the tool's
// textual output cap. The full content is saved to the session artifact
// store before it is cut, so the model can read it back.
func (a *Agent) finalizeToolResult(ctx context.Context, t *tools.Tool, call *llm.ToolCall, result tools.Result) tools.Result {
	result.OriginalBytes = len(result.Content)
	limit := t.ResultLimit()
	if limit < 0 || len(result.Content) <= limit {
		return result
	}

	full := result.Content
	if store := a.Config().Artifacts; store != nil {
		name := "tool-" + call.ID + "-" + t.Name
		if path, err := store.Put(ctx, name, full); err == nil {
			result.ArtifactPath = path
		}
	}

	kept := tools.TruncateUTF8(full, limit)
	marker := fmt.Sprintf("\n\n[tool output truncated: %d of %d bytes shown", len(kept), len(full))
	if result.ArtifactPath != "" {
		marker += "; full output: " + result.ArtifactPath
	}
	marker += "]"
	result.Content = kept + marker
	result.Truncated = true
	return result
}
