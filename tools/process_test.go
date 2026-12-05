package tools

import (
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/NanQiaoMi/auto-harness/executor"
)

func newTestProcessManager(t *testing.T) (*ProcessManager, executor.Executor, string) {
	t.Helper()
	root := t.TempDir()
	ex := executor.NewLocal(root)
	t.Cleanup(func() { _ = ex.Close() })
	mgr := NewProcessManager(ex, filepath.Join(t.TempDir(), "processes"))
	t.Cleanup(func() { _ = mgr.Close() })
	return mgr, ex, root
}

func TestProcessManagerStartShowsImmediateExit(t *testing.T) {
	requirePOSIXSyntax(t, "echo hello; exit 3")
	mgr, _, _ := newTestProcessManager(t)

	info, err := mgr.Start(context.Background(), "echo hello; exit 3", "")
	if err != nil {
		t.Fatal(err)
	}
	if info.State != "exited" || info.ExitCode != 3 {
		t.Fatalf("info = %+v, want an exited process with code 3", info)
	}
	_, text, _, err := mgr.Logs(info.ID, 10)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(text, "hello") {
		t.Fatalf("logs = %q", text)
	}
	data, err := os.ReadFile(info.LogPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "hello") {
		t.Fatalf("log file = %q", data)
	}
	stat, err := os.Stat(info.LogPath)
	if err != nil {
		t.Fatal(err)
	}
	if stat.Mode().Perm() != fs.FileMode(0o600) {
		t.Fatalf("log mode = %v, want 0600", stat.Mode().Perm())
	}
}

func TestProcessManagerRunningLogsStopAndList(t *testing.T) {
	requirePOSIXSyntax(t, "echo ready; sleep 30")
	mgr, _, _ := newTestProcessManager(t)

	info, err := mgr.Start(context.Background(), "echo ready; sleep 30", "")
	if err != nil {
		t.Fatal(err)
	}
	if info.State != "running" {
		t.Fatalf("state = %s, want running", info.State)
	}
	if info.PID <= 0 {
		t.Fatalf("pid = %d", info.PID)
	}
	_, text, dropped, err := mgr.Logs(info.ID, 5)
	if err != nil {
		t.Fatal(err)
	}
	if dropped {
		t.Fatal("small output reported as dropped")
	}
	if !strings.Contains(text, "ready") {
		t.Fatalf("logs = %q", text)
	}
	list := mgr.List()
	if len(list) != 1 || list[0].ID != info.ID {
		t.Fatalf("list = %+v", list)
	}

	stopped, err := mgr.Stop(context.Background(), info.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stopped.State != "stopped" {
		t.Fatalf("state = %s, want stopped", stopped.State)
	}
	if _, err := mgr.Info("p999"); err == nil || !strings.Contains(err.Error(), "unknown process") {
		t.Fatalf("unknown id error = %v", err)
	}
}

func TestProcessManagerResetClearsTable(t *testing.T) {
	mgr, _, _ := newTestProcessManager(t)

	info, err := mgr.Start(context.Background(), "sleep 30", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := mgr.Reset(); err != nil {
		t.Fatalf("reset: %v", err)
	}
	if list := mgr.List(); len(list) != 0 {
		t.Fatalf("list after reset = %+v", list)
	}
	if _, err := mgr.Info(info.ID); err == nil {
		t.Fatal("the process survived a reset")
	}
	// The table stays usable after a reset.
	if _, err := mgr.Start(context.Background(), "exit 0", ""); err != nil {
		t.Fatalf("start after reset: %v", err)
	}
}

func TestProcessManagerMaxRunning(t *testing.T) {
	mgr, _, _ := newTestProcessManager(t)
	mgr.maxRunning = 1

	if _, err := mgr.Start(context.Background(), "sleep 30", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.Start(context.Background(), "sleep 30", ""); err == nil ||
		!strings.Contains(err.Error(), "already running") {
		t.Fatalf("second start error = %v", err)
	}
}

func TestProcessManagerDisabledRefusesStart(t *testing.T) {
	mgr, _, _ := newTestProcessManager(t)
	mgr.DisabledReason = "sandboxed"

	if _, err := mgr.Start(context.Background(), "sleep 30", ""); err == nil ||
		!strings.Contains(err.Error(), "sandboxed") {
		t.Fatalf("start error = %v", err)
	}
	if done := mgr.List(); len(done) != 0 {
		t.Fatalf("list = %+v", done)
	}
}

// plainExecutor has no ProcessStarter capability.
type plainExecutor struct{}

func (plainExecutor) Name() string      { return "plain" }
func (plainExecutor) Workspace() string { return "" }
func (plainExecutor) Close() error      { return nil }
func (plainExecutor) Run(context.Context, executor.Command) (executor.Result, error) {
	return executor.Result{}, nil
}
func (plainExecutor) ReadFile(context.Context, string) ([]byte, error) { return nil, nil }
func (plainExecutor) WriteFile(context.Context, string, []byte, fs.FileMode) error {
	return nil
}
func (plainExecutor) Stat(context.Context, string) (executor.FileInfo, error) {
	return executor.FileInfo{}, nil
}

func TestProcessManagerNeedsAPluggableExecutor(t *testing.T) {
	mgr := NewProcessManager(plainExecutor{}, "")
	if _, err := mgr.Start(context.Background(), "true", ""); err == nil ||
		!strings.Contains(err.Error(), "does not support") {
		t.Fatalf("error = %v", err)
	}
}

func TestRingBufferKeepsRecentBytes(t *testing.T) {
	r := newRingBuffer(8)
	r.Write([]byte("abcdef"))
	r.Write([]byte("ghij"))
	if got := r.String(); got != "cdefghij" {
		t.Fatalf("ring = %q, want cdefghij", got)
	}
	if !r.dropped {
		t.Fatal("dropped = false, want true")
	}

	r.Write([]byte("0123456789"))
	if got := r.String(); got != "23456789" {
		t.Fatalf("ring = %q, want 23456789", got)
	}
}

func TestProcessToolActions(t *testing.T) {
	requirePOSIXSyntax(t, "echo up; sleep 30")
	mgr, ex, root := newTestProcessManager(t)
	tool := NewProcessTool(ex, root, mgr)
	call := func(args string) Result {
		t.Helper()
		res, err := tool.Execute(context.Background(), "call", json.RawMessage(args), nil)
		if err != nil {
			t.Fatalf("execute: %v", err)
		}
		return res
	}

	res := call(`{"action":"start","command":"echo up; sleep 30"}`)
	if res.IsError || !strings.Contains(res.Content, "started p1") {
		t.Fatalf("start = %q (error %v)", res.Content, res.IsError)
	}
	res = call(`{"action":"list"}`)
	if res.IsError || !strings.Contains(res.Content, "p1") {
		t.Fatalf("list = %q", res.Content)
	}
	res = call(`{"action":"status","id":"p1"}`)
	if res.IsError || !strings.Contains(res.Content, "running") {
		t.Fatalf("status = %q", res.Content)
	}
	res = call(`{"action":"logs","id":"p1"}`)
	if res.IsError || !strings.Contains(res.Content, "up") {
		t.Fatalf("logs = %q", res.Content)
	}
	res = call(`{"action":"stop","id":"p1"}`)
	if res.IsError || !strings.Contains(res.Content, "stopped p1") {
		t.Fatalf("stop = %q", res.Content)
	}

	if res := call(`{"action":"bogus"}`); !res.IsError || !strings.Contains(res.Content, "unknown action") {
		t.Fatalf("bogus action = %q", res.Content)
	}
	if res := call(`{"action":"start"}`); !res.IsError || !strings.Contains(res.Content, "command is required") {
		t.Fatalf("missing command = %q", res.Content)
	}
	if res := call(`{"action":"logs","id":"p404"}`); !res.IsError || !strings.Contains(res.Content, "unknown process") {
		t.Fatalf("unknown process = %q", res.Content)
	}
}

func TestProcessManagerLogsTail(t *testing.T) {
	requirePOSIXSyntax(t, "for i in 1 2 3 4 5; do echo line-$i; done; sleep 30")
	mgr, _, _ := newTestProcessManager(t)

	info, err := mgr.Start(context.Background(),
		"for i in 1 2 3 4 5; do echo line-$i; done; sleep 30", "")
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		_, text, _, err := mgr.Logs(info.ID, 2)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(text, "line-5") {
			if strings.Contains(text, "line-3") {
				t.Fatalf("tail kept too much: %q", text)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("output did not arrive: %q", text)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// TestProcessRunsBetweenToolCalls is the acceptance shape without a
// network: a background command does work after start returns, bash
// observes the result, and logs shows what the process said.
func TestProcessRunsBetweenToolCalls(t *testing.T) {
	requirePOSIXSyntax(t, "sleep 1; echo served > ready.txt; …")
	mgr, ex, root := newTestProcessManager(t)
	procTool := NewProcessTool(ex, root, mgr)
	bashTool := NewBashToolWithExecutor(ex, root)
	call := func(tool *Tool, args string) Result {
		t.Helper()
		res, err := tool.Execute(context.Background(), "call", json.RawMessage(args), nil)
		if err != nil {
			t.Fatalf("execute: %v", err)
		}
		return res
	}

	res := call(procTool, `{"action":"start","command":"sleep 1; echo served > ready.txt; echo listening; sleep 30"}`)
	if res.IsError {
		t.Fatalf("start = %q", res.Content)
	}
	request := call(bashTool, `{"command":"for i in $(seq 1 100); do [ -f ready.txt ] && { cat ready.txt; exit 0; }; sleep 0.1; done; exit 1"}`)
	if request.IsError || strings.TrimSpace(request.Content) != "served" {
		t.Fatalf("request = %q (error %v)", request.Content, request.IsError)
	}
	logs := call(procTool, `{"action":"logs","id":"p1"}`)
	if logs.IsError || !strings.Contains(logs.Content, "listening") {
		t.Fatalf("logs = %q", logs.Content)
	}
	stop := call(procTool, `{"action":"stop","id":"p1"}`)
	if stop.IsError || !strings.Contains(stop.Content, "stopped p1") {
		t.Fatalf("stop = %q", stop.Content)
	}
}
