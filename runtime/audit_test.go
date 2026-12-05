package runtime

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NanQiaoMi/auto-harness/audit"
	"github.com/NanQiaoMi/auto-harness/config"
	"github.com/NanQiaoMi/auto-harness/ext"
	"github.com/NanQiaoMi/auto-harness/llm"
	"github.com/NanQiaoMi/auto-harness/perm"
	"github.com/NanQiaoMi/auto-harness/tools"
)

// auditFor opens a log in a temp directory.
func auditFor(t *testing.T) (*auditSetup, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "audit.jsonl")
	enabled := true
	cfg := &config.Config{Audit: &config.AuditConfig{Enabled: &enabled, Path: path}}
	setup := loadAudit(cfg)
	if setup == nil || setup.logger == nil {
		t.Fatal("the audit log should be open")
	}
	t.Cleanup(func() { setup.close() })
	return setup, path
}

func TestLoadAuditHonoursTheSwitch(t *testing.T) {
	off := false
	if setup := loadAudit(&config.Config{Audit: &config.AuditConfig{Enabled: &off}}); setup != nil {
		t.Fatal("a disabled log must not be opened")
	}
	if setup := loadAudit(nil); setup != nil {
		t.Fatal("nil config must not open a log")
	}
	// A path that cannot be created disables the log with a warning instead
	// of failing the run.
	// A regular file as the parent directory fails on every platform; /proc
	// is only unwritable on Linux.
	blocker := filepath.Join(t.TempDir(), "not-a-directory")
	if err := os.WriteFile(blocker, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	bad := &config.Config{Audit: &config.AuditConfig{Path: filepath.Join(blocker, "audit.jsonl")}}
	if setup := loadAudit(bad); setup != nil {
		t.Fatal("an unwritable path must disable the log")
	}
}

func TestPermissionAuditRecordsTheDecision(t *testing.T) {
	setup, path := auditFor(t)
	guard := perm.NewGuard(perm.Builtin(), t.TempDir())
	wirePermissionAudit(setup, guard)

	approved := true
	guard.OnDecision(perm.DecisionEvent{Tool: "bash", Decision: perm.Decision(perm.ActionDeny), Rule: "destructive", Reason: "recursive removal"})
	guard.OnDecision(perm.DecisionEvent{Tool: "read", Decision: perm.Decision(perm.ActionAllow), Rule: "read-only tools"})
	guard.OnDecision(perm.DecisionEvent{Tool: "write", Decision: perm.Decision(perm.ActionAsk), Allowed: &approved})

	entries, err := audit.Tail(path, 0)
	if err != nil {
		t.Fatalf("tail: %v", err)
	}
	if len(entries) != 3 {
		t.Fatalf("entries = %d", len(entries))
	}
	if entries[0].Kind != audit.KindPermission || entries[0].Subject != "bash" || entries[0].Action != "deny" {
		t.Fatalf("first = %+v", entries[0])
	}
	if entries[0].Detail != "recursive removal" {
		t.Fatalf("detail = %q", entries[0].Detail)
	}
	if entries[1].Action != "allow" {
		t.Fatalf("second = %+v", entries[1])
	}
	if entries[2].Action != "approved" {
		t.Fatalf("third = %+v", entries[2])
	}
	report, err := audit.Verify(path)
	if err != nil || !report.Valid {
		t.Fatalf("report = %+v err = %v", report, err)
	}
}

func TestPermissionAuditRecordsADeclinedQuestion(t *testing.T) {
	setup, path := auditFor(t)
	guard := perm.NewGuard(perm.Builtin(), t.TempDir())
	wirePermissionAudit(setup, guard)
	declined := false
	guard.OnDecision(perm.DecisionEvent{Tool: "bash", Decision: perm.Decision(perm.ActionAsk), Allowed: &declined, Reason: "the user did not approve"})
	entries, _ := audit.Tail(path, 0)
	if len(entries) != 1 || entries[0].Action != "declined" {
		t.Fatalf("entries = %+v", entries)
	}
}

func TestToolAuditRecordsOutcomes(t *testing.T) {
	setup, path := auditFor(t)
	bus := ext.NewBus()
	wireToolAudit(setup, bus)

	_ = bus.Emit(&ext.Event{Type: ext.EventToolExecutionEnd,
		ToolCall:   &llm.ToolCall{Name: "read"},
		ToolResult: &tools.Result{Content: "ok"}})
	_ = bus.Emit(&ext.Event{Type: ext.EventToolExecutionEnd,
		ToolCall:   &llm.ToolCall{Name: "bash"},
		ToolResult: &tools.Result{IsError: true, ExitCode: 2}})
	_ = bus.Emit(&ext.Event{Type: ext.EventToolExecutionEnd,
		ToolCall:    &llm.ToolCall{Name: "write"},
		Block:       true,
		BlockReason: "outside the workspace"})

	entries, err := audit.Tail(path, 0)
	if err != nil {
		t.Fatalf("tail: %v", err)
	}
	if len(entries) != 3 {
		t.Fatalf("entries = %+v", entries)
	}
	if entries[0].Action != "ok" || entries[0].Subject != "read" {
		t.Fatalf("first = %+v", entries[0])
	}
	if entries[1].Action != "error" || !strings.Contains(entries[1].Detail, "exit 2") {
		t.Fatalf("second = %+v", entries[1])
	}
	if entries[2].Action != "blocked" || entries[2].Detail != "outside the workspace" {
		t.Fatalf("third = %+v", entries[2])
	}
}

func TestExtensionAuditRecordsLoads(t *testing.T) {
	setup, path := auditFor(t)
	wireExtensionAudit(setup, "user", []ext.Extension{namedExtension{name: "demo"}})
	entries, _ := audit.Tail(path, 0)
	if len(entries) != 1 || entries[0].Kind != audit.KindPlugin || entries[0].Detail != "user" {
		t.Fatalf("entries = %+v", entries)
	}
}

// TestAuditNeverPanicsWithoutALog keeps the wiring safe when the log is off.
func TestAuditNeverPanicsWithoutALog(t *testing.T) {
	var setup *auditSetup
	setup.log(audit.KindTool, "read", "ok", "")
	wirePermissionAudit(nil, nil)
	wireToolAudit(nil, nil)
	wireExtensionAudit(nil, "user", nil)
	if err := setup.close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	if setup.path() != "" {
		t.Fatalf("path = %q", setup.path())
	}
}

// TestAuditEntriesCarryNoContent is the privacy rule: names and verdicts, not
// prompts, arguments or file contents.
func TestAuditEntriesCarryNoContent(t *testing.T) {
	setup, path := auditFor(t)
	guard := perm.NewGuard(perm.Builtin(), t.TempDir())
	wirePermissionAudit(setup, guard)
	guard.OnDecision(perm.DecisionEvent{Tool: "bash", Decision: perm.Decision(perm.ActionAllow)})
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var entry audit.Entry
	if err := json.Unmarshal([]byte(strings.TrimSpace(string(data))), &entry); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if entry.Subject != "bash" || entry.Action != "allow" {
		t.Fatalf("entry = %+v", entry)
	}
}

// namedExtension is a loadable extension with just a name.
type namedExtension struct{ name string }

func (n namedExtension) Name() string         { return n.name }
func (n namedExtension) Setup(*ext.API) error { return nil }

var _ = context.Background
