package tools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/NanQiaoMi/auto-harness/memory"
)

func testMemoryManager(t *testing.T) *memory.Manager {
	t.Helper()
	now := time.Date(2026, 11, 2, 10, 0, 0, 0, time.UTC)
	mgr, err := memory.New(memory.Options{
		Dir:         t.TempDir(),
		ProjectRoot: "/projects/demo",
		SessionID:   "s1",
		Now:         func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = mgr.Close() })
	return mgr
}

func executeTool(t *testing.T, tool *Tool, args string) Result {
	t.Helper()
	res, err := tool.Execute(context.Background(), "call-1", json.RawMessage(args), nil)
	if err != nil {
		t.Fatalf("%s: %v", tool.Name, err)
	}
	return res
}

func TestMemoryWriteSearchForget(t *testing.T) {
	mgr := testMemoryManager(t)
	write := NewMemoryWriteTool(mgr)
	search := NewMemorySearchTool(mgr)
	forget := NewMemoryForgetTool(mgr)

	res := executeTool(t, write, `{"text":"Use pnpm, not npm.","scope":"project","kind":"decision","tags":["pnpm"]}`)
	if res.IsError || !strings.Contains(res.Content, "Stored memory m_") {
		t.Fatalf("write = %+v", res)
	}
	var stored struct {
		ID      string        `json:"id"`
		Created bool          `json:"created"`
		Record  memory.Record `json:"record"`
	}
	if err := json.Unmarshal(res.Structured, &stored); err != nil {
		t.Fatal(err)
	}
	if !stored.Created || stored.ID == "" || stored.Record.Tags[0] != "pnpm" {
		t.Fatalf("structured = %+v", stored)
	}

	dup := executeTool(t, write, `{"text":" use   PNPM, not npm. "}`)
	if !strings.Contains(dup.Content, "Already stored as "+stored.ID) {
		t.Fatalf("duplicate = %q", dup.Content)
	}

	found := executeTool(t, search, `{"query":"pnpm"}`)
	if found.IsError || !strings.Contains(found.Content, stored.ID) {
		t.Fatalf("search = %+v", found)
	}
	var hits struct {
		Results []map[string]any `json:"results"`
	}
	if err := json.Unmarshal(found.Structured, &hits); err != nil {
		t.Fatal(err)
	}
	if len(hits.Results) != 1 || hits.Results[0]["id"] != stored.ID {
		t.Fatalf("results = %+v", hits.Results)
	}

	removed := executeTool(t, forget, `{"id":"`+stored.ID+`"}`)
	if removed.IsError || !strings.Contains(removed.Content, "Forgot memory") {
		t.Fatalf("forget = %+v", removed)
	}
	if again := executeTool(t, search, `{"query":"pnpm"}`); !strings.Contains(again.Content, "No memory matches") {
		t.Fatalf("search after forget = %q", again.Content)
	}
}

func TestMemoryToolsRejectBadInput(t *testing.T) {
	mgr := testMemoryManager(t)
	if res := executeTool(t, NewMemorySearchTool(mgr), `{"query":"  "}`); !res.IsError {
		t.Fatal("an empty query was accepted")
	}
	if res := executeTool(t, NewMemorySearchTool(mgr), `{"query":"x","scope":"global"}`); !res.IsError {
		t.Fatal("an unknown scope was accepted")
	}
	secret := "api_key = " + strings.Repeat("x", 16)
	if res := executeTool(t, NewMemoryWriteTool(mgr), `{"text":"`+secret+`"}`); !res.IsError {
		t.Fatal("a credential-shaped note was accepted")
	}
	if res := executeTool(t, NewMemoryForgetTool(mgr), `{"id":"m_missing"}`); !res.IsError {
		t.Fatal("a missing id was reported as deleted")
	}
}

func TestMemorySearchScopeFilter(t *testing.T) {
	mgr := testMemoryManager(t)
	if _, _, err := mgr.Write(memory.Record{Scope: memory.ScopeUser, Text: "User prefers Chinese replies."}); err != nil {
		t.Fatal(err)
	}
	search := NewMemorySearchTool(mgr)
	res := executeTool(t, search, `{"query":"Chinese","scope":"project"}`)
	if !strings.Contains(res.Content, "No memory matches") {
		t.Fatalf("project-scoped search = %q", res.Content)
	}
	res = executeTool(t, search, `{"query":"Chinese","scope":"user"}`)
	if !strings.Contains(res.Content, "Memory matches: 1") {
		t.Fatalf("user-scoped search = %q", res.Content)
	}
}
