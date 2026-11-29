package ext

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/NanQiaoMi/auto-harness/tools"
)

// pythonContractExtensionScript declares the execution contract fields
// and returns a structured result.
const pythonContractExtensionScript = `
import json, sys

def read():
    line = sys.stdin.readline()
    if not line:
        return None
    return json.loads(line)

def send(msg):
    sys.stdout.write(json.dumps(msg) + "\n")
    sys.stdout.flush()

MANIFEST = {
    "name": "contract",
    "tools": [{
        "name": "structured",
        "description": "returns a structured result",
        "timeout_ms": 1500,
        "max_result_bytes": 128,
    }],
}

while True:
    try:
        msg = read()
    except Exception:
        break
    if msg is None:
        break
    method = msg.get("method", "")
    mid = msg.get("id")
    if method == "manifest":
        send({"id": mid, "result": MANIFEST})
    elif method == "tool.execute":
        send({"id": mid, "result": {
            "content": "the answer is 42",
            "structured": {"answer": 42},
        }})
    elif method == "shutdown":
        send({"id": mid, "result": {}})
        break
`

// TestManifestContractReachesTheTool checks that timeout, result cap and
// structured results survive the process bridge.
func TestManifestContractReachesTheTool(t *testing.T) {
	script := filepath.Join(t.TempDir(), "contract.py")
	writeFile(t, script, pythonContractExtensionScript)

	reg := tools.NewRegistry()
	api := NewAPI(NewBus(), reg, NewCommandRegistry())
	pe := NewProcessExtension("python3", script)
	if err := pe.Setup(api); err != nil {
		t.Fatalf("setup: %v", err)
	}
	defer pe.Stop()

	tool, ok := reg.Get("structured")
	if !ok {
		t.Fatal("structured not registered")
	}
	if tool.Timeout != 1500*time.Millisecond {
		t.Errorf("timeout = %s, want 1.5s", tool.Timeout)
	}
	if tool.MaxResultBytes != 128 {
		t.Errorf("max result bytes = %d, want 128", tool.MaxResultBytes)
	}

	result, err := tool.Execute(context.Background(), "call-1", json.RawMessage(`{}`), nil)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if result.Content != "the answer is 42" {
		t.Errorf("content = %q", result.Content)
	}
	var structured map[string]any
	if err := json.Unmarshal(result.Structured, &structured); err != nil {
		t.Fatalf("structured result: %v", err)
	}
	if structured["answer"] != float64(42) {
		t.Errorf("structured = %s", result.Structured)
	}
}
